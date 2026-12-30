package main

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

func TestRunWarnsWhenNoModerationAdmins(t *testing.T) {
	for admins, want := range map[string]bool{"": true, "octocat": false} {
		setupEnv(t, t.TempDir())
		t.Setenv("DIBS_ADMINS", admins)
		t.Setenv("IDEATE_ADMINS", "")
		var logs syncWriter
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })
		err := run(nil, io.Discard, io.Discard, testServe(nil, nil))
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		if got := strings.Contains(logs.String(), "no moderation admins configured"); got != want {
			t.Errorf("DIBS_ADMINS=%q: warned = %v, want %v", admins, got, want)
		}
	}
}

// syncWriter guards the buffer against background jobs that log concurrently.
// String reads under the same lock, so a test can poll the captured log for
// a line while a background goroutine is still writing it.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncWriter) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
