package intake

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ledongthuc/pdf"
)

// ExtractPDF pulls plain text out of a PDF page by page, stopping as soon
// as extractRunesLimit runes have been collected. Reader.GetPlainText would
// materialize every page's decompressed text in one buffer, so a crafted
// PDF whose FlateDecode streams expand ~1000:1 could turn a within-cap
// upload into multi-GB allocations; the caller only ever keeps
// MaxReturnedRunes anyway. The cross-page cap below is not enough on its
// own, because GetPlainText still buffers a SINGLE page's whole decoded
// text before that cap is consulted — so one page whose content stream
// inflates ~1000:1 is its own OOM bomb (hivecommons/dibs#583). Each page's
// decompressed content stream is therefore budgeted first, exactly as
// ExtractDOCX budgets word/document.xml. A font's ToUnicode CMap is the
// other stream GetPlainText lexes (the first Tf operator naming the font
// decodes it in full, one token at a time, with no size limit), so it is
// budgeted the same way before the font is registered. The parser also
// panics on malformed input (reader-level entry points have no recover),
// so panics are converted to ordinary errors here. Before any of that, the
// highest object number the file declares in its cross-reference data is
// bounded: pdf.NewReader sizes its object table to that number up front, and
// an allocation failure is not a recoverable panic, so the check has to run
// before NewReader rather than rely on the budgets below.
func ExtractPDF(data []byte) (text string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			text, err = "", fmt.Errorf("malformed PDF: %v", rec)
		}
	}()
	if pdfDeclaredObjectsExceeds(data, maxPDFObjects) {
		return "", fmt.Errorf("malformed PDF: declares more than %d objects", maxPDFObjects)
	}
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	fonts := make(map[string]*pdf.Font)
	var b strings.Builder
	runes := 0
pages:
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		// A page whose decompressed content stream exceeds the budget is a
		// decompression bomb: stop here and return the text gathered from
		// earlier within-budget pages, the same graceful truncation the
		// rune cap performs. GetPlainText would otherwise buffer the whole
		// page before the cap below could bound it.
		if pdfPageContentExceeds(p, maxPDFPageContentBytes) {
			break
		}
		for _, name := range p.Fonts() {
			if _, ok := fonts[name]; !ok {
				f := p.Font(name)
				// Same bomb, different stream: Font.Encoder lexes the whole
				// ToUnicode CMap on first use. Stop with what was gathered
				// so far rather than let GetPlainText inflate it.
				if pdfStreamExceeds(f.V.Key("ToUnicode"), maxPDFPageContentBytes) {
					break pages
				}
				fonts[name] = &f
			}
		}
		pageText, err := p.GetPlainText(fonts)
		if err != nil {
			return "", err
		}
		runes += writeLimitedRunes(&b, pageText, extractRunesLimit-runes)
		if runes >= extractRunesLimit {
			break
		}
	}
	return b.String(), nil
}

// pdfPageContentExceeds reports whether the DECOMPRESSED size of page p's
// content stream(s) exceeds budget.
func pdfPageContentExceeds(p pdf.Page, budget int64) bool {
	return pdfStreamExceeds(p.V.Key("Contents"), budget)
}

// pdfStreamExceeds reports whether the DECOMPRESSED size of stream value c
// (a single stream or an array of streams, as PDF allows for page
// contents) exceeds budget. It reads through an io.LimitedReader so a bomb
// is detected without inflating the whole stream into memory: at most
// budget+1 decompressed bytes are ever pulled. A null or non-stream value
// is never exceeded.
//
// Value.Reader panics on streams it cannot decode (unknown filter, bad
// zlib header). Those are not bombs: the function reports false and lets
// GetPlainText, which recovers the same panic into an ordinary error,
// surface them to the caller as before.
func pdfStreamExceeds(c pdf.Value, budget int64) (exceeds bool) {
	defer func() {
		if recover() != nil {
			exceeds = false
		}
	}()
	var total int64
	measure := func(v pdf.Value) bool {
		rc := v.Reader()
		defer rc.Close()
		n, _ := io.Copy(io.Discard, io.LimitReader(rc, budget-total+1))
		total += n
		return total > budget
	}
	switch c.Kind() {
	case pdf.Array:
		for i := 0; i < c.Len(); i++ {
			if measure(c.Index(i)) {
				return true
			}
		}
	case pdf.Stream:
		return measure(c)
	}
	return false
}

var (
	pdfXrefKeyword = []byte("xref")
	pdfDictOpen    = []byte("<<")
)

const (
	// pdfScanWorkFactor and pdfScanWorkFloor bound the bytes
	// pdfDeclaredObjectsExceeds may tokenize, as a multiple of the input
	// size plus a floor for tiny inputs. Every xref keyword and every name
	// starts a fresh scan, so a file whose candidate sections overlap (which
	// no real producer emits, but comments can be used to build) could
	// otherwise cost quadratic time to vet.
	pdfScanWorkFactor = 8
	pdfScanWorkFloor  = 1 << 16
)

// pdfDeclaredObjectsExceeds reports whether the raw PDF bytes declare an
// object number of limit or more in any of the forms pdf.NewReader sizes its
// object table from: a classic xref subsection header "<start> <count>", an
// xref stream /Index array of start/count pairs, or /Size (the bound used
// when an xref stream has no /Index), or an xref stream /W array whose field
// widths (each, or in sum) exceed maxPDFXrefFieldWidth. It does not call the PDF library, so
// it is safe to run on input the reader has not yet accepted.
//
// The bytes are tokenized the way the reader's own lexer does it (same
// whitespace set, % comments skipped, #xx escapes in names, strings as
// single tokens), so a declaration the reader would accept cannot be
// disguised with CR-only line endings, NUL separators, comments or escaped
// names. The reader seeks straight to the startxref offset and never
// tokenizes what precedes it, so a fresh scan is started at every xref
// keyword and every name regardless of context. Subsection entries are
// skipped token by token, as the reader does, so entry offsets that
// legitimately exceed limit are never mistaken for headers.
//
// /W is the one key that is not vetted regardless of context: CIDFont
// dictionaries use the same name for glyph widths, which routinely exceed
// any sane xref field width. The reader only sizes a buffer from /W after
// checking the enclosing stream dictionary has /Type /XRef, so a fresh scan
// is started at every << and /W is vetted only when the same dictionary
// carries that type. Input that exhausts the scan budget is reported as
// exceeding.
func pdfDeclaredObjectsExceeds(data []byte, limit int64) bool {
	work := pdfScanWorkFactor*len(data) + pdfScanWorkFloor
	for off := 0; ; {
		i := bytes.Index(data[off:], pdfXrefKeyword)
		if i < 0 {
			break
		}
		off += i + len(pdfXrefKeyword)
		if off < len(data) && !pdfSpace(data[off]) && !pdfDelim(data[off]) {
			continue // part of a longer keyword such as startxref
		}
		s := &pdfScanner{data: data, pos: off, work: &work}
		if pdfXrefTableExceeds(s, limit) || work < 0 {
			return true
		}
	}
	for off := 0; ; {
		i := bytes.IndexByte(data[off:], '/')
		if i < 0 {
			break
		}
		s := &pdfScanner{data: data, pos: off + i, work: &work}
		key := s.next()
		off = s.pos
		switch string(key) {
		case "/Size":
			if tok := s.next(); pdfInteger(tok) && pdfBoundExceeds(tok, nil, limit) {
				return true
			}
		case "/Index":
			if pdfXrefIndexExceeds(s, limit) {
				return true
			}
		}
		if work < 0 {
			return true
		}
	}
	for off := 0; ; {
		i := bytes.Index(data[off:], pdfDictOpen)
		if i < 0 {
			break
		}
		off += i + len(pdfDictOpen)
		s := &pdfScanner{data: data, pos: off, work: &work}
		if pdfXrefStreamWidthExceeds(s, maxPDFXrefFieldWidth) || work < 0 {
			return true
		}
	}
	return false
}

// pdfXrefTableExceeds consumes the subsections following an xref keyword the
// way readXrefTableData does: "<start> <count>" then count entries of
// "<offset> <gen> f|n", until the trailer keyword. It stops at the first
// token the reader would reject, since the reader allocates nothing past it.
func pdfXrefTableExceeds(s *pdfScanner, limit int64) bool {
	for {
		start := s.next()
		if string(start) == "trailer" || !pdfInteger(start) {
			return false
		}
		count := s.next()
		if !pdfInteger(count) {
			return false
		}
		if pdfBoundExceeds(start, count, limit) {
			return true
		}
		n, _ := strconv.ParseInt(string(count), 10, 64)
		for i := int64(0); i < n; i++ {
			if !pdfInteger(s.next()) || !pdfInteger(s.next()) {
				return false
			}
			if alloc := s.next(); string(alloc) != "f" && string(alloc) != "n" {
				return false
			}
		}
	}
}

// pdfXrefIndexExceeds consumes the array following an /Index name as pairs
// of integers, stopping at the first token that is not one (the closing
// bracket, or a value the reader would reject).
func pdfXrefIndexExceeds(s *pdfScanner, limit int64) bool {
	if string(s.next()) != "[" {
		return false
	}
	for {
		start := s.next()
		if !pdfInteger(start) {
			return false
		}
		count := s.next()
		if !pdfInteger(count) {
			return false
		}
		if pdfBoundExceeds(start, count, limit) {
			return true
		}
	}
}

// pdfXrefStreamWidthExceeds consumes the dictionary following a << token the
// way readDict does, key by key, and reports whether it is an xref stream
// dictionary (/Type /XRef) whose /W array exceeds limit. Only top-level keys
// count, since the reader looks /Type and /W up in the stream's own
// dictionary. It stops at the closing >>, at end of input, or at the first
// key that is not a name, which makes the reader abandon the dictionary
// (and keeps the scan cheap when << is found inside binary stream data).
func pdfXrefStreamWidthExceeds(s *pdfScanner, limit int64) bool {
	var isXRef, wide bool
	for {
		key := s.next()
		if len(key) == 0 || key[0] != '/' {
			return isXRef && wide
		}
		switch string(key) {
		case "/Type":
			tok := s.next()
			isXRef = isXRef || string(tok) == "/XRef"
			s.skipObject(tok)
		case "/W":
			wide = wide || pdfXrefWidthExceeds(s, limit)
		default:
			s.skipObject(s.next())
		}
		if isXRef && wide {
			return true
		}
	}
}

// pdfXrefWidthExceeds consumes the array following a /W name as integers,
// stopping at the first token that is not one. It reports whether any entry
// is negative or above limit, or the entries sum to more than limit.
// Digit strings too long for an int64 count as exceeding. The array is
// consumed in full even once it has exceeded, so a caller walking the
// enclosing dictionary stays aligned on its keys.
func pdfXrefWidthExceeds(s *pdfScanner, limit int64) bool {
	if string(s.next()) != "[" {
		return false
	}
	var sum int64
	exceeds := false
	for {
		tok := s.next()
		if !pdfInteger(tok) {
			return exceeds
		}
		if exceeds {
			continue
		}
		w, err := strconv.ParseInt(string(tok), 10, 64)
		if err != nil || w < 0 || w > limit {
			exceeds = true
			continue
		}
		if sum += w; sum > limit {
			exceeds = true
		}
	}
}

// pdfBoundExceeds reports whether start+count (count may be nil) reaches
// limit. Digit strings too long for an int64 are themselves beyond the limit.
func pdfBoundExceeds(start, count []byte, limit int64) bool {
	s, err := strconv.ParseInt(string(start), 10, 64)
	if err != nil || s >= limit {
		return true
	}
	if count == nil {
		return false
	}
	c, err := strconv.ParseInt(string(count), 10, 64)
	return err != nil || c >= limit || s+c >= limit
}

// pdfInteger reports whether tok is an integer token to the PDF reader: an
// optional sign followed by one or more digits.
func pdfInteger(tok []byte) bool {
	if len(tok) > 0 && (tok[0] == '+' || tok[0] == '-') {
		tok = tok[1:]
	}
	if len(tok) == 0 {
		return false
	}
	for _, c := range tok {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// pdfSpace and pdfDelim mirror the reader's whitespace and delimiter sets.
func pdfSpace(b byte) bool {
	switch b {
	case '\x00', '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

func pdfDelim(b byte) bool {
	switch b {
	case '<', '>', '(', ')', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

// pdfScanner splits raw PDF bytes into tokens the way the reader's lexer
// does, including (...) and <...> strings, which are consumed as single
// tokens exactly as readLiteralString and readHexString do. An unbalanced
// string delimiter in stream data (which the reader never tokenizes) runs
// the current scan to end of input, but it cannot hide a later
// cross-reference section: pdfDeclaredObjectsExceeds starts a fresh scanner
// at every xref keyword, every name and every <<, so the next scan begins
// after the delimiter. Every scanner draws on a shared work budget.
type pdfScanner struct {
	data []byte
	pos  int
	work *int
}

// next returns the next token, or nil at end of input or once the work
// budget is spent. Names keep their leading slash with #xx escapes decoded.
func (s *pdfScanner) next() []byte {
	from := s.pos
	tok := s.scan()
	if *s.work -= s.pos - from; *s.work < 0 {
		return nil
	}
	return tok
}

func (s *pdfScanner) scan() []byte {
	for s.pos < len(s.data) {
		c := s.data[s.pos]
		if pdfSpace(c) {
			s.pos++
		} else if c == '%' {
			for s.pos < len(s.data) && s.data[s.pos] != '\r' && s.data[s.pos] != '\n' {
				s.pos++
			}
		} else {
			break
		}
	}
	if s.pos >= len(s.data) {
		return nil
	}
	start := s.pos
	c := s.data[start]
	switch {
	case (c == '<' || c == '>') && start+1 < len(s.data) && s.data[start+1] == c:
		s.pos += 2
	case c == '/':
		return s.name()
	case c == '(':
		s.literalString()
	case c == '<':
		s.hexString()
	case pdfDelim(c):
		s.pos++
	default:
		for s.pos < len(s.data) && !pdfSpace(s.data[s.pos]) && !pdfDelim(s.data[s.pos]) {
			s.pos++
		}
	}
	return s.data[start:s.pos]
}

// literalString consumes a (...) string the way readLiteralString does:
// parentheses nest, a backslash escapes the byte after it, and an unbalanced
// string runs to end of input.
func (s *pdfScanner) literalString() {
	depth := 0
	for s.pos < len(s.data) {
		switch s.data[s.pos] {
		case '\\':
			s.pos++
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				s.pos++
				return
			}
		}
		s.pos++
	}
	// A trailing backslash skips past the end of input; clamp so scan()'s
	// slice stays in bounds.
	if s.pos > len(s.data) {
		s.pos = len(s.data)
	}
}

// hexString consumes a <...> string the way readHexString does: everything
// up to and including the next '>'.
func (s *pdfScanner) hexString() {
	s.pos++
	for s.pos < len(s.data) {
		if s.data[s.pos] == '>' {
			s.pos++
			return
		}
		s.pos++
	}
}

// skipObject consumes the remainder of the object whose first token is tok:
// nothing for a scalar, the balanced contents for an array or dictionary.
func (s *pdfScanner) skipObject(tok []byte) {
	depth := 0
	for {
		switch string(tok) {
		case "[", "<<":
			depth++
		case "]", ">>":
			depth--
		}
		if depth <= 0 {
			return
		}
		if tok = s.next(); tok == nil {
			return
		}
	}
}

func (s *pdfScanner) name() []byte {
	start := s.pos
	s.pos++
	escaped := false
	for s.pos < len(s.data) && !pdfSpace(s.data[s.pos]) && !pdfDelim(s.data[s.pos]) {
		escaped = escaped || s.data[s.pos] == '#'
		s.pos++
	}
	raw := s.data[start:s.pos]
	if !escaped {
		return raw
	}
	tok := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '#' && i+2 < len(raw) {
			if x, err := strconv.ParseUint(string(raw[i+1:i+3]), 16, 8); err == nil {
				tok = append(tok, byte(x))
				i += 2
				continue
			}
		}
		tok = append(tok, raw[i])
	}
	return tok
}
