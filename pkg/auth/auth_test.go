package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/agenttoken"
)

// fakeHubServer stands up an httptest hub implementing the whoami contract.
func fakeHubServer(t *testing.T, sessions map[string]Identity) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != WhoAmIPath {
			http.NotFound(w, r)
			return
		}
		c, err := r.Cookie(SessionCookieName)
		if err != nil {
			http.Error(w, `{"error":"no session"}`, http.StatusUnauthorized)
			return
		}
		id, ok := sessions[c.Value]
		if !ok {
			http.Error(w, `{"error":"expired"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(id)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestHTTPHubClientWhoAmI(t *testing.T) {
	hub := fakeHubServer(t, map[string]Identity{
		"good-session": {Username: "alice", DisplayName: "Alice A", Email: "a@example.com", AvatarURL: "https://img/a.png"},
	})
	c := &HTTPHubClient{BaseURL: hub.URL}

	id, err := c.WhoAmI(context.Background(), "good-session")
	if err != nil {
		t.Fatalf("valid session: %v", err)
	}
	if id.Username != "alice" || id.DisplayName != "Alice A" || id.Email != "a@example.com" || id.AvatarURL != "https://img/a.png" {
		t.Fatalf("identity mismatch: %+v", id)
	}

	if _, err := c.WhoAmI(context.Background(), "expired-session"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired session: want ErrUnauthenticated, got %v", err)
	}
	if _, err := c.WhoAmI(context.Background(), ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty session: want ErrUnauthenticated, got %v", err)
	}
}

func TestHTTPHubClientWhoAmIBearer(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != WhoAmIPath {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer good-token" {
			http.Error(w, `{"error":"expired"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Identity{Username: "bear", DisplayName: "Bearer User"})
	}))
	defer hub.Close()

	c := &HTTPHubClient{BaseURL: hub.URL}
	id, err := c.WhoAmIBearer(context.Background(), "good-token")
	if err != nil {
		t.Fatalf("valid bearer token: %v", err)
	}
	if id.Username != "bear" || id.DisplayName != "Bearer User" {
		t.Fatalf("identity mismatch: %+v", id)
	}
	if _, err := c.WhoAmIBearer(context.Background(), "bad-token"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("bad bearer token: want ErrUnauthenticated, got %v", err)
	}
	if _, err := c.WhoAmIBearer(context.Background(), ""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty bearer token: want ErrUnauthenticated, got %v", err)
	}
}

func newTestMiddleware(hub HubClient) *Middleware {
	return &Middleware{
		Hub:    hub,
		HubURL: "https://hive.kubestellar.io",
		IsAPI:  func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/ideas/api/") },
	}
}

func echoIdentity() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := FromContext(r.Context())
		if id == nil {
			http.Error(w, "no identity on context", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(id.Username))
	})
}

func TestMiddlewareValidSession(t *testing.T) {
	hub := fakeHubServer(t, map[string]Identity{"s1": {Username: "bob"}})
	mw := newTestMiddleware(&HTTPHubClient{BaseURL: hub.URL})

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "s1"})
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "bob" {
		t.Fatalf("identity not attached: %q", rec.Body.String())
	}
}

func TestMiddlewareNoCookieAPI(t *testing.T) {
	hub := fakeHubServer(t, map[string]Identity{})
	mw := newTestMiddleware(&HTTPHubClient{BaseURL: hub.URL})

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("401 body is not JSON: %v", err)
	}
	if body["error"] == "" {
		t.Fatalf("401 body missing error field: %v", body)
	}
}

func TestMiddlewareExpiredSessionPage(t *testing.T) {
	hub := fakeHubServer(t, map[string]Identity{}) // every session is expired
	mw := newTestMiddleware(&HTTPHubClient{BaseURL: hub.URL})

	req := httptest.NewRequest("GET", "/ideas/", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "stale"})
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "hive.kubestellar.io") || !strings.Contains(body, "Sign in") {
		t.Fatalf("interstitial missing sign-in link: %s", body)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("page rejection should be HTML, got %q", rec.Header().Get("Content-Type"))
	}
}

func TestMiddlewareHubDown(t *testing.T) {
	// Point at a closed server: middleware must fail closed with 502, not 500
	// or (worse) pass through.
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	mw := newTestMiddleware(&HTTPHubClient{BaseURL: srv.URL})

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "s1"})
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
}

func TestMiddlewareBearerWhenNoCookie(t *testing.T) {
	hub := &FakeHub{
		Sessions:     map[string]Identity{"s1": {Username: "bob"}},
		BearerTokens: map[string]Identity{"gh-token": {Username: "alice"}},
	}
	mw := newTestMiddleware(hub)

	req := httptest.NewRequest("GET", "/ideas/api/agent-tokens", nil)
	req.Header.Set("Authorization", "Bearer gh-token")
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "alice" {
		t.Fatalf("bearer identity not attached: %q", rec.Body.String())
	}
}

func TestMiddlewareCookieWinsOverBearer(t *testing.T) {
	hub := &FakeHub{
		Sessions:     map[string]Identity{"s1": {Username: "bob"}},
		BearerTokens: map[string]Identity{"gh-token": {Username: "alice"}},
	}
	mw := newTestMiddleware(hub)

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "s1"})
	req.Header.Set("Authorization", "Bearer gh-token")
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "bob" {
		t.Fatalf("cookie must take precedence: status %d body %q", rec.Code, rec.Body.String())
	}
}

func TestMiddlewareBadBearerRejected(t *testing.T) {
	hub := &FakeHub{BearerTokens: map[string]Identity{"gh-token": {Username: "alice"}}}
	mw := newTestMiddleware(hub)

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// An agent token must fail closed on the private API even when the hub would
// accept it: the secret is scoped to the MCP endpoint and is never forwarded
// anywhere else (hivecommons/dibs#926), so the bearer path may not even ask
// the hub about it.
func TestMiddlewareAgentTokenNeverForwarded(t *testing.T) {
	secret := agenttoken.TokenPrefix + "would-be-accepted"
	hub := &FakeHub{BearerTokens: map[string]Identity{secret: {Username: "alice"}}}
	mw := newTestMiddleware(hub)

	req := httptest.NewRequest("GET", "/ideas/api/agent-tokens", nil)
	req.Header.Set("Authorization", "Bearer "+secret)
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: a dibs_ secret must not reach the hub", rec.Code)
	}
}

type cookieOnlyHub struct{ inner *FakeHub }

func (c cookieOnlyHub) WhoAmI(ctx context.Context, session string) (*Identity, error) {
	return c.inner.WhoAmI(ctx, session)
}

func TestMiddlewareBearerNeedsBearerCapableHub(t *testing.T) {
	hub := &cookieOnlyHub{inner: &FakeHub{
		Sessions:     map[string]Identity{"s1": {Username: "bob"}},
		BearerTokens: map[string]Identity{"gh-token": {Username: "alice"}},
	}}
	mw := newTestMiddleware(hub)

	req := httptest.NewRequest("GET", "/ideas/api/ideas", nil)
	req.Header.Set("Authorization", "Bearer gh-token")
	rec := httptest.NewRecorder()
	mw.Wrap(echoIdentity()).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: a hub without bearer support must not leak the token to the cookie path", rec.Code)
	}
}

func TestBearerTokenParsing(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"", ""},
		{"Basic dXNlcjpwYXNz", ""},
		{"Bearer", ""},
		{"Bearer ", ""},
		{"Bearer  padded  ", "padded"},
		{"bearer lower", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		if tc.header != "" {
			req.Header.Set("Authorization", tc.header)
		}
		if got := bearerToken(req); got != tc.want {
			t.Errorf("bearerToken(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}
