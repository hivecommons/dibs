package intake

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// logCapture records every record the default slog logger emits while it
// is installed, so tests can assert what a 500 logged without changing
// where logs go in production.
type logCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (c *logCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *logCapture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, r.Clone())
	return nil
}

func (c *logCapture) WithAttrs(attrs []slog.Attr) slog.Handler { return c }
func (c *logCapture) WithGroup(name string) slog.Handler       { return c }

func (c *logCapture) find(msg string) (slog.Record, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range c.records {
		if r.Message == msg {
			return r, true
		}
	}
	return slog.Record{}, false
}

func recordAttr(r slog.Record, key string) string {
	var out string
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			out = a.Value.String()
		}
		return true
	})
	return out
}

func captureLogs(t *testing.T) *logCapture {
	t.Helper()
	c := &logCapture{}
	old := slog.Default()
	slog.SetDefault(slog.New(c))
	t.Cleanup(func() { slog.SetDefault(old) })
	return c
}

// TestUploadUntypedErrorLogsCause pins the contract of internalError
// (hivecommons/dibs#762): an untyped processing failure logs the
// underlying error with the method and route pattern — never the raw
// path — while the response body stays the same fixed "intake failed".
func TestUploadUntypedErrorLogsCause(t *testing.T) {
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	})
	logs := captureLogs(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/intake", HandleUpload)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, uploadRequest(t, "idea.wav", []byte(wavHeader)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "intake failed") {
		t.Fatalf("body = %s, want intake failed", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "not json") {
		t.Fatalf("body leaked upstream text: %s", rec.Body.String())
	}

	r, ok := logs.find("intake internal error")
	if !ok {
		t.Fatalf("no intake internal error record logged; got %+v", logs.records)
	}
	if m := recordAttr(r, "method"); m != http.MethodPost {
		t.Fatalf("method attr = %q, want POST", m)
	}
	if route := recordAttr(r, "route"); route != "POST /api/intake" {
		t.Fatalf("route attr = %q, want the route pattern POST /api/intake", route)
	}
	if e := recordAttr(r, "err"); e == "" {
		t.Fatalf("err attr missing from record %+v", r)
	}
}

// TestUploadUntypedErrorRequestIDMatchesBody pins the correlation contract
// of hivecommons/dibs#873: the 500 body echoes the request ID of the log
// line, so a user reporting the failure names exactly one log line.
func TestUploadUntypedErrorRequestIDMatchesBody(t *testing.T) {
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	})
	logs := captureLogs(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/intake", HandleUpload)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, uploadRequest(t, "idea.wav", []byte(wavHeader)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body %s", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	if body["error"] != "intake failed" {
		t.Fatalf("body error = %q, want intake failed", body["error"])
	}
	id := body["request_id"]
	if id == "" {
		t.Fatalf("body %s has no request_id", rec.Body.String())
	}
	r, ok := logs.find("intake internal error")
	if !ok {
		t.Fatalf("no intake internal error record logged; got %+v", logs.records)
	}
	if logged := recordAttr(r, "req_id"); logged != id {
		t.Fatalf("log req_id = %q, body request_id = %q, want equal", logged, id)
	}
}

// TestChunkFinishReadFailureLogsCause covers the assembled-recording read
// failure: the finish request already owns a single-use session, so the
// 500 body stays generic and the log line carries the cause plus the
// route pattern (not the session-bearing raw path).
func TestChunkFinishReadFailureLogsCause(t *testing.T) {
	mux, _ := chunkSetup(t)
	fakeSTT(t, &sttCapture{})
	logs := captureLogs(t)

	id := startSession(t, mux, "audio/webm")
	if rec := put(mux, id, 0, "AAAA"); rec.Code != 200 {
		t.Fatalf("chunk 0 = %d %s", rec.Code, rec.Body)
	}
	// Simulate the temp file vanishing under the server (swept tmp dir,
	// pod restart): the session still tracks its size, so finish cannot
	// reassemble the recording.
	if s := lookupChunkSession(id); s == nil || os.Remove(s.path) != nil {
		t.Fatalf("could not remove session temp file")
	}

	rec := do(mux, "POST", "/api/intake/audio/"+id+"/finish", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("finish = %d, want 500; body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "intake failed") {
		t.Fatalf("body = %s, want intake failed", rec.Body.String())
	}

	r, ok := logs.find("intake internal error")
	if !ok {
		t.Fatalf("no intake internal error record logged; got %+v", logs.records)
	}
	if route := recordAttr(r, "route"); route != "POST /api/intake/audio/{id}/finish" {
		t.Fatalf("route attr = %q, want the route pattern, not the raw path", route)
	}
	if e := recordAttr(r, "err"); e == "" {
		t.Fatalf("err attr missing from record %+v", r)
	}
	// The session is gone either way: single use.
	if s := lookupChunkSession(id); s != nil {
		t.Fatalf("session %s survived a failed finish", id)
	}
}
