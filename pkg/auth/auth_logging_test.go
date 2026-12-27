package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHubCheckFailureLogging(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	cases := []struct {
		name   string
		status int
		ctx    context.Context
		want   string
	}{
		{"unexpected status", http.StatusServiceUnavailable, context.Background(), "unexpected status 503"},
		{"rejected session", http.StatusUnauthorized, context.Background(), ""},
		{"client hung up", http.StatusOK, cancelled, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(old) })
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			c := &HTTPHubClient{BaseURL: srv.URL}

			_, cookieErr := c.WhoAmI(tc.ctx, "secret-session")
			_, bearerErr := c.WhoAmIBearer(tc.ctx, "secret-token")
			if cookieErr == nil || bearerErr == nil {
				t.Fatal("expected both checks to fail")
			}
			if tc.status == http.StatusUnauthorized && !errors.Is(cookieErr, ErrUnauthenticated) {
				t.Fatalf("err = %v, want ErrUnauthenticated", cookieErr)
			}

			logs := buf.String()
			if tc.want == "" {
				if logs != "" {
					t.Fatalf("unexpected log: %s", logs)
				}
				return
			}
			if got := strings.Count(logs, "auth hub check failed"); got != 2 {
				t.Fatalf("got %d log lines, want 2: %s", got, logs)
			}
			if !strings.Contains(logs, tc.want) || strings.Contains(logs, "secret-") {
				t.Fatalf("bad log: %s", logs)
			}
		})
	}
}
