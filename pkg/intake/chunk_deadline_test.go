package intake

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// trickleStatus sends a request whose declared Content-Length is far longer
// than the partial body it ever writes, then waits for handler to give up on
// the read. It fails the test if the handler is still waiting after 10s and
// returns the status the handler answered with.
func trickleStatus(t *testing.T, handler http.Handler, method, path, partial string) int {
	t.Helper()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: dibs\r\nContent-Length: 1048576\r\n\r\n%s", method, path, partial); err != nil {
		t.Fatal(err)
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s %s did not return after the read deadline; a trickling client can hold it open indefinitely", method, path)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("reading response after deadline: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestHandleChunkPutReadDeadlineCutsTrickle pins the chunk body read
// deadline: a client holding a valid session id must not be able to pin a
// handler by trickling a chunk body, however many PUTs it opens.
func TestHandleChunkPutReadDeadlineCutsTrickle(t *testing.T) {
	t.Setenv("DIBS_STT_URL", "http://stt.invalid")
	mux, _ := chunkSetup(t)
	id := startSession(t, mux, "audio/webm")
	prev := chunkReadTimeout
	chunkReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { chunkReadTimeout = prev })

	if got := trickleStatus(t, mux, "PUT", "/api/intake/audio/"+id+"/chunks/0", "slow"); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body read aborted by the deadline)", got, http.StatusBadRequest)
	}
	// The cut-off chunk stored nothing; the session still expects chunk 0.
	s := lookupChunkSession(id)
	s.mu.Lock()
	next, size := s.next, s.size
	s.mu.Unlock()
	if next != 0 || size != 0 {
		t.Fatalf("after aborted chunk next=%d size=%d, want 0 0", next, size)
	}
}

// TestHandleChunkStartReadDeadlineCutsTrickle pins the start body read
// deadline for the small JSON body.
func TestHandleChunkStartReadDeadlineCutsTrickle(t *testing.T) {
	t.Setenv("DIBS_STT_URL", "http://stt.invalid")
	mux, _ := chunkSetup(t)
	prev := chunkStartReadTimeout
	chunkStartReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { chunkStartReadTimeout = prev })

	if got := trickleStatus(t, mux, "POST", "/api/intake/audio", `{"mime_type":`); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body read aborted by the deadline)", got, http.StatusBadRequest)
	}
	chunkMu.Lock()
	n := len(chunkSessions)
	chunkMu.Unlock()
	if n != 0 {
		t.Fatalf("cut-off start opened %d sessions, want 0", n)
	}
}

// TestChunkDeadlinesAreGenerousForRealUploads guards the defaults against an
// accidental shrink: a full 2 MiB chunk must fit at 256 kbit/s, and the start
// body must not be bounded more loosely than a whole chunk.
func TestChunkDeadlinesAreGenerousForRealUploads(t *testing.T) {
	const bitsPerSecond = 256_000
	need := time.Duration(int64(MaxChunkBytes) * 8 * int64(time.Second) / bitsPerSecond)
	if DefaultChunkReadTimeout < need {
		t.Fatalf("DefaultChunkReadTimeout = %v, need at least %v for a full chunk at 256 kbit/s", DefaultChunkReadTimeout, need)
	}
	if DefaultChunkStartReadTimeout <= 0 || DefaultChunkStartReadTimeout > DefaultChunkReadTimeout {
		t.Fatalf("DefaultChunkStartReadTimeout = %v, want in (0, %v]", DefaultChunkStartReadTimeout, DefaultChunkReadTimeout)
	}
}
