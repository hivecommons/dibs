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
		var logs bytes.Buffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&syncWriter{w: &logs}, nil)))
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
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
