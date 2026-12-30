// Package intake extracts idea text from uploaded documents or transcribed audio.
package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hivecommons/dibs/pkg/envutil"
	"github.com/hivecommons/dibs/pkg/reqid"
)

const (
	DefaultMaxUploadMB = 25
	MaxReturnedRunes   = 20000
	extractRunesLimit  = MaxReturnedRunes + 1
	// maxDOCXXMLBytes caps the DECOMPRESSED word/document.xml bytes fed to
	// the XML decoder (see ExtractDOCX). Far above any real document that
	// yields MaxReturnedRunes of text, far below the pod memory limit.
	maxDOCXXMLBytes = 16 << 20
	// maxPDFPageContentBytes caps the DECOMPRESSED content stream of a single
	// PDF page before its text is extracted (see ExtractPDF). Same budget and
	// rationale as maxDOCXXMLBytes: far above any real page that yields
	// MaxReturnedRunes of text, far below the pod memory limit.
	maxPDFPageContentBytes = 16 << 20
	// maxPDFObjects is the highest object number a PDF may declare in its
	// cross-reference data before ExtractPDF refuses it. The reader sizes its
	// object table to that number (40 bytes per entry) before reading a single
	// page, so an upload of a few hundred bytes could otherwise demand
	// gigabytes. 1,048,576 objects (~40 MB of table) is far above what an upload
	// under the default 25 MB cap (DIBS_INTAKE_MAX_MB) can legitimately contain.
	maxPDFObjects = 1 << 20
	// maxPDFXrefFieldWidth bounds the xref stream /W array, both per entry
	// and in sum. The reader allocates a buffer of the summed widths before
	// reading any entry, so /W [1 2000000000000 1] demands terabytes. Real
	// files use widths of a few bytes.
	maxPDFXrefFieldWidth = 64
	// sttTimeout bounds one transcription call. A 60 minute recording at the
	// recorder's 32 kbps is ~14 MB; STT backends can take minutes to decode
	// that, so one minute (the old value) would fail long recordings.
	sttTimeout = 5 * time.Minute
	// DefaultUploadReadTimeout bounds how long HandleUpload waits for the
	// whole multipart body. MaxBytesReader caps the bytes, not the time: a
	// client that trickles a 26 MiB body one byte at a time would otherwise
	// hold the handler open indefinitely. Five minutes is generous for the
	// cap on a slow link (~700 kbit/s) and hopeless for a trickle. The
	// http.Server deliberately has no global ReadTimeout because /mcp
	// streams SSE, so this route bounds its own read.
	DefaultUploadReadTimeout = 5 * time.Minute
)

// uploadReadTimeout is DefaultUploadReadTimeout unless a test shortens it.
var uploadReadTimeout = DefaultUploadReadTimeout

// boundBodyRead sets a read deadline d from now on the connection serving w,
// so a client that trickles its request body cannot hold the handler open
// indefinitely: http.MaxBytesReader caps the bytes, not the time, and the
// http.Server has no global ReadTimeout (/mcp streams SSE). Every intake
// route that reads a body calls it before reading. ErrNotSupported
// (httptest.ResponseRecorder, wrappers without Unwrap) only means the
// deadline cannot be applied here; the caller's byte cap still holds, so the
// request proceeds unbounded in time rather than failing.
func boundBodyRead(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
}

var (
	DocumentExts = map[string]bool{".txt": true, ".md": true, ".html": true, ".htm": true, ".pdf": true, ".docx": true, ".rtf": true}
	AudioExts    = map[string]bool{".mp3": true, ".m4a": true, ".wav": true, ".ogg": true, ".webm": true, ".mp4": true, ".flac": true}
)

type Response struct {
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	Truncated bool   `json:"truncated"`
}

// Error is a typed intake failure: it is answered with its own status and
// message. RequestID, when set, is a fresh reqid.New() the failing site also
// logged, so the error body a user reports names exactly one log line
// (hivecommons/dibs#903, after #873 did the same for the 500s).
type Error struct {
	Status    int
	Msg       string
	RequestID string
}

func (e *Error) Error() string { return e.Msg }

func MaxUploadBytes() int64 {
	mb := DefaultMaxUploadMB
	if raw := strings.TrimSpace(envutil.Get("DIBS_INTAKE_MAX_MB")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			mb = n
		} else {
			slog.Warn("ignoring invalid DIBS_INTAKE_MAX_MB", "value", raw, "default", DefaultMaxUploadMB)
		}
	}
	return int64(mb) * 1024 * 1024
}

func AudioEnabled() bool { return strings.TrimSpace(envutil.Get("DIBS_STT_URL")) != "" }

func HandleConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"audio": AudioEnabled()})
}

func HandleUpload(w http.ResponseWriter, r *http.Request) {
	limit := MaxUploadBytes()
	boundBodyRead(w, uploadReadTimeout)
	r.Body = http.MaxBytesReader(w, r.Body, limit+1024*1024)
	if err := r.ParseMultipartForm(limit); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "intake upload is too large")
		} else {
			writeError(w, http.StatusBadRequest, "malformed multipart request")
		}
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, `multipart field "file" is required`)
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "reading uploaded file")
		return
	}
	if int64(len(data)) > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "intake upload is too large")
		return
	}
	resp, err := ProcessWithContext(r.Context(), header.Filename, header.Header.Get("Content-Type"), data)
	if err != nil {
		var ie *Error
		if errors.As(err, &ie) {
			writeTypedError(w, ie)
		} else {
			internalError(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func ProcessWithContext(ctx context.Context, filename, declaredType string, data []byte) (Response, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	sniff := http.DetectContentType(firstBytes(data, 512))
	if DocumentExts[ext] {
		if !sniffMatchesDocument(ext, sniff, declaredType) {
			return Response{}, &Error{Status: http.StatusUnsupportedMediaType, Msg: "unsupported or mismatched document type"}
		}
		text, err := extractDocument(ctx, ext, data)
		if errors.Is(err, ErrWorkerBusy) {
			return Response{}, &Error{Status: http.StatusServiceUnavailable, Msg: "intake is busy, retry later"}
		}
		if err != nil {
			return Response{}, &Error{Status: http.StatusBadRequest, Msg: "could not extract text from document"}
		}
		text, truncated := capRunes(cleanText(text), MaxReturnedRunes)
		return Response{Text: text, Kind: "document", Truncated: truncated}, nil
	}
	if AudioExts[ext] {
		if !sniffMatchesAudio(ext, sniff, declaredType) {
			return Response{}, &Error{Status: http.StatusUnsupportedMediaType, Msg: "unsupported or mismatched audio type"}
		}
		text, err := TranscribeWithContext(ctx, filename, declaredType, data)
		if err != nil {
			return Response{}, err
		}
		text, truncated := capRunes(cleanText(text), MaxReturnedRunes)
		return Response{Text: text, Kind: "audio", Truncated: truncated}, nil
	}
	return Response{}, &Error{Status: http.StatusUnsupportedMediaType, Msg: "unsupported intake file type"}
}

func ExtractDocument(ext string, data []byte) (string, error) {
	switch ext {
	case ".txt", ".md":
		return string(data), nil
	case ".html", ".htm":
		return StripTags(string(data)), nil
	case ".pdf":
		return ExtractPDF(data)
	case ".docx":
		return ExtractDOCX(data)
	case ".rtf":
		return StripRTF(string(data)), nil
	default:
		return "", fmt.Errorf("unsupported extension %s", ext)
	}
}

func TranscribeWithContext(ctx context.Context, filename, contentType string, data []byte) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(envutil.Get("DIBS_STT_URL")), "/")
	if baseURL == "" {
		return "", &Error{Status: http.StatusNotImplemented, Msg: "audio transcription is not configured"}
	}
	key := strings.TrimSpace(envutil.Get("DIBS_STT_KEY"))
	model := strings.TrimSpace(envutil.Get("DIBS_STT_MODEL"))
	if model == "" {
		model = "whisper-1"
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("model", model)
	// Quiet mics get fully discarded by server-side voice-activity detection;
	// let whisper decide what is speech.
	_ = mw.WriteField("vad_filter", "false")
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+escapeQuotes(filename)+`"`)
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	part, err := mw.CreatePart(h)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := (&http.Client{Timeout: sttTimeout}).Do(req)
	if err != nil {
		// A client that disconnects mid-transcription is not an outage
		// (matching the extraction worker, which also skips canceled
		// requests); everything else — DNS, refused connection, the
		// sttTimeout budget expiring — is the transport failing.
		if !errors.Is(err, context.Canceled) {
			transcriptionStats.record(outcomeTranscribeTransportError)
		}
		return "", err
	}
	defer resp.Body.Close()
	upstreamFailed := resp.StatusCode < 200 || resp.StatusCode >= 300
	var reqID string
	if upstreamFailed {
		// Counted and logged before the decode so a non-JSON error body (an
		// HTML proxy page, plain text, empty) is still seen. Status only: the
		// upstream body may echo the request. The request ID ties the Warn
		// line to the 502 body (hivecommons/dibs#903), as #873 did for 500s.
		transcriptionStats.record(outcomeTranscribeUpstreamError)
		reqID = reqid.New()
		slog.Warn("intake transcription upstream error", "status", resp.StatusCode, "req_id", reqID)
	}
	var out struct {
		Text  string `json:"text"`
		Error any    `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1024*1024)).Decode(&out); err != nil {
		if !upstreamFailed {
			transcriptionStats.record(outcomeTranscribeUnparsable)
		}
		return "", err
	}
	if upstreamFailed {
		return "", &Error{Status: http.StatusBadGateway, Msg: "audio transcription failed", RequestID: reqID}
	}
	transcriptionStats.record(outcomeTranscribeOK)
	return out.Text, nil
}

func sniffMatchesDocument(ext, sniff, declared string) bool {
	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	sniff = strings.ToLower(sniff)
	switch ext {
	case ".pdf":
		return sniff == "application/pdf" || declared == "application/pdf"
	case ".docx":
		return sniff == "application/zip" || sniff == "application/octet-stream" || strings.Contains(declared, "wordprocessingml.document") || declared == "application/zip"
	case ".html", ".htm":
		return strings.HasPrefix(sniff, "text/") || declared == "text/html"
	case ".txt", ".md", ".rtf":
		return strings.HasPrefix(sniff, "text/") || sniff == "application/octet-stream" || strings.HasPrefix(declared, "text/") || declared == "application/rtf"
	default:
		return false
	}
}

func sniffMatchesAudio(ext, sniff, declared string) bool {
	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	sniff = strings.ToLower(sniff)
	if strings.HasPrefix(declared, "audio/") || declared == "video/webm" || declared == "application/ogg" {
		return true
	}
	switch ext {
	case ".wav":
		return strings.Contains(sniff, "wave") || strings.Contains(sniff, "wav") || sniff == "application/octet-stream"
	case ".mp3":
		return sniff == "audio/mpeg" || sniff == "application/octet-stream"
	case ".ogg", ".flac", ".m4a", ".webm", ".mp4":
		return strings.HasPrefix(sniff, "audio/") || strings.HasPrefix(sniff, "video/") || sniff == "application/octet-stream" || sniff == "application/ogg"
	default:
		return false
	}
}

func capRunes(s string, max int) (string, bool) {
	if utf8.RuneCountInString(s) <= max {
		return s, false
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= max {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String(), true
}

func writeLimitedRunes(b *strings.Builder, s string, remaining int) int {
	written := 0
	for _, r := range s {
		if remaining <= 0 {
			return written
		}
		b.WriteRune(r)
		remaining--
		written++
	}
	return written
}

func cleanText(s string) string {
	var b strings.Builder
	lastSpace := false
	newlines := 0
	for _, r := range strings.TrimSpace(s) {
		if r == '\r' {
			continue
		}
		if r == '\n' {
			if newlines < 2 {
				b.WriteByte('\n')
			}
			newlines++
			lastSpace = false
			continue
		}
		newlines = 0
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		lastSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func firstBytes(data []byte, n int) []byte {
	if len(data) < n {
		return data
	}
	return data[:n]
}

func escapeQuotes(s string) string {
	return strings.NewReplacer("\\", "\\\\", `"`, `\"`).Replace(s)
}

func parseHexByte(a, b byte) (byte, bool) {
	hi, ok := hexVal(a)
	if !ok {
		return 0, false
	}
	lo, ok := hexVal(b)
	if !ok {
		return 0, false
	}
	return hi<<4 | lo, true
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// writeTypedError answers an *Error, echoing its request ID in the body when
// it has one, so a user report of the failure names exactly one log line
// (hivecommons/dibs#903) — the same correlation internalError gives the 500s
// (hivecommons/dibs#873).
func writeTypedError(w http.ResponseWriter, ie *Error) {
	if ie.RequestID != "" {
		writeJSON(w, ie.Status, map[string]string{"error": ie.Msg, "request_id": ie.RequestID})
		return
	}
	writeError(w, ie.Status, ie.Msg)
}

// internalError records why an intake handler failed — the underlying error
// with the request method and route pattern (the pattern, never the raw
// path, so a recording session ID cannot reach the log) and a fresh
// request ID — then writes the same fixed 500 message these sites have
// always returned (hivecommons/dibs#762), now carrying that ID so a user
// report maps to this log line (hivecommons/dibs#873).
func internalError(w http.ResponseWriter, r *http.Request, err error) {
	id := reqid.New()
	slog.Error("intake internal error", "method", r.Method, "route", r.Pattern, "req_id", id, "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "intake failed", "request_id": id})
}
