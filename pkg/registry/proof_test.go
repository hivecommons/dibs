package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProofOwner(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"plain", "owner: bob\n", "bob"},
		{"comments and blanks", "# proof of ownership\n\nowner: bob\n", "bob"},
		{"double quotes", "owner: \"bob\"\n", "bob"},
		{"single quotes", "owner: 'bob'\n", "bob"},
		{"other keys ignored", "repo: outside/project\nowner: bob\n", "bob"},
		{"first owner wins", "owner: bob\nowner: eve\n", "bob"},
		{"no owner key", "repo: outside/project\n", ""},
		{"empty value", "owner:\n", ""},
		{"prefixed key is not owner", "xowner: bob\n", ""},
		{"windows line endings", "owner: bob\r\n", "bob"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ProofOwner(c.content); got != c.want {
				t.Fatalf("ProofOwner(%q) = %q, want %q", c.content, got, c.want)
			}
		})
	}
}

// proofServer serves GitHub contents-API responses for ReadProof tests.
// status 0 means "serve content".
func proofServer(t *testing.T, status int, body any, headers map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/outside/project/contents/.dibs.yml" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("Accept = %q", got)
		}
		if auth := r.Header.Get("Authorization"); auth != "" && !strings.HasPrefix(auth, "Bearer ") {
			t.Errorf("Authorization = %q", auth)
		}
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		if status != 0 {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	return srv
}

func proofPayload(content string) any {
	return map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(content)), "encoding": "base64"}
}

func TestHTTPProofClientReadProof(t *testing.T) {
	ctx := context.Background()
	t.Run("happy path with token", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/repos/outside/project/contents/.dibs.yml" {
				t.Errorf("unexpected path %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if got := r.Header.Get("Authorization"); got != "Bearer tok" {
				t.Errorf("Authorization = %q, want Bearer tok", got)
			}
			_ = json.NewEncoder(w).Encode(proofPayload("owner: bob\n"))
		}))
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL, Token: "tok"}
		owner, err := c.ReadProof(ctx, "outside/project")
		if err != nil || owner != "bob" {
			t.Fatalf("ReadProof = %q, %v; want bob, nil", owner, err)
		}
	})
	t.Run("newlines inside base64", func(t *testing.T) {
		srv := proofServer(t, 0, map[string]any{
			"content":  strings.ReplaceAll(base64.StdEncoding.EncodeToString([]byte("owner: bob\n")), "A", "A\n"),
			"encoding": "base64",
		}, nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		owner, err := c.ReadProof(ctx, "outside/project")
		if err != nil || owner != "bob" {
			t.Fatalf("ReadProof = %q, %v; want bob, nil", owner, err)
		}
	})
	t.Run("missing file is 404", func(t *testing.T) {
		srv := proofServer(t, http.StatusNotFound, nil, nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofMissing) {
			t.Fatalf("err = %v, want ErrProofMissing", err)
		}
	})
	t.Run("rate limited is unreadable", func(t *testing.T) {
		srv := proofServer(t, http.StatusTooManyRequests, nil, map[string]string{"Retry-After": "60"})
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("server error is unreadable", func(t *testing.T) {
		srv := proofServer(t, http.StatusInternalServerError, nil, nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("malformed json is unreadable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("not json"))
		}))
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("unexpected encoding is unreadable", func(t *testing.T) {
		srv := proofServer(t, 0, map[string]any{"content": "bob", "encoding": "none"}, nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("bad base64 is unreadable", func(t *testing.T) {
		srv := proofServer(t, 0, map[string]any{"content": "!!not base64!!", "encoding": "base64"}, nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("unreachable host is unreadable", func(t *testing.T) {
		srv := proofServer(t, 0, proofPayload("owner: bob\n"), nil)
		srv.Close() // closed: connection refused
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("cancelled context is unreadable", func(t *testing.T) {
		srv := proofServer(t, 0, proofPayload("owner: bob\n"), nil)
		defer srv.Close()
		c := &HTTPProofClient{GitHubAPI: srv.URL}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := c.ReadProof(ctx, "outside/project"); !errors.Is(err, ErrProofUnreadable) {
			t.Fatalf("err = %v, want ErrProofUnreadable", err)
		}
	})
	t.Run("bad repo ID shape", func(t *testing.T) {
		c := &HTTPProofClient{}
		for _, id := range []string{"noplatform", "a/b/c", "org/..", "org/.", "../escape", "or g/repo", "org/repo?x=1", "org/repo#frag", "gitlab.com/org/repo", "example.org/repo"} {
			if _, err := c.ReadProof(ctx, id); err == nil || errors.Is(err, ErrProofMissing) || errors.Is(err, ErrProofUnreadable) {
				t.Fatalf("ReadProof(%q) err = %v, want a shape error", id, err)
			}
		}
	})
}
