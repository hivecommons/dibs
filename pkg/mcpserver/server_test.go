package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/deps"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestTools(t *testing.T) *tools {
	t.Helper()
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	reg, err := registry.New(t.TempDir())
	if err != nil {
		t.Fatalf("registry.New: %v", err)
	}
	if err := reg.Merge([]registry.RepoProfile{{RepoID: "kubestellar/dibs", HiveID: "h1", Owner: "alice", AcceptingIdeas: true, Topics: []string{"ideas"}}}); err != nil {
		t.Fatalf("registry.Merge: %v", err)
	}
	return &tools{cfg: Config{
		Hub: &auth.FakeHub{
			Sessions:     map[string]auth.Identity{"cookie-token": {Username: "carol", DisplayName: "Carol"}},
			BearerTokens: map[string]auth.Identity{"github-token": {Username: "alice", DisplayName: "Alice"}},
		},
		Deps: deps.Deps{Store: st, Registry: reg}, BasePath: "",
	}}
}

func callReq(token string) *mcpsdk.CallToolRequest {
	header := http.Header{forwardedHost: []string{"dibs.example.test"}}
	if token != "" {
		header.Set(authorizationHeader, bearerPrefix+token)
	}
	return &mcpsdk.CallToolRequest{Extra: &mcpsdk.RequestExtra{Header: header}}
}

func TestSubmitIdeaUsesBearerIdentityAndStoreValidation(t *testing.T) {
	tls := newTestTools(t)
	outReq := callReq("github-token")
	_, out, err := tls.submitIdea(context.Background(), outReq, submitIdeaInput{Title: "Agent idea", Description: "Let agents send ideas", Tags: []string{"mcp", "#agents", "mcp"}})
	if err != nil {
		t.Fatalf("submitIdea: %v", err)
	}
	if out.ID == "" || out.Status != store.StatusDraft || out.URL != "https://dibs.example.test/api/ideas/"+out.ID {
		t.Fatalf("unexpected submit output: %+v", out)
	}
	if len(out.Tags) != 2 || out.Tags[0] != "mcp" || out.Tags[1] != "agents" {
		t.Fatalf("tags not normalized: %+v", out.Tags)
	}
	idea, err := tls.cfg.Store.Get(out.ID)
	if err != nil {
		t.Fatalf("Store.Get: %v", err)
	}
	if idea.Author != "alice" || idea.AuthorDisplay != "Alice" || idea.Visibility != store.VisibilityPrivate || idea.Body != "Let agents send ideas" {
		t.Fatalf("idea not created from MCP input: %+v", idea)
	}
}

func TestSubmitIdeaFallsBackToCookieValueBearer(t *testing.T) {
	tls := newTestTools(t)
	_, out, err := tls.submitIdea(context.Background(), callReq("cookie-token"), submitIdeaInput{Title: "Cookie", Description: "Copied cookie value"})
	if err != nil {
		t.Fatalf("submitIdea cookie fallback: %v", err)
	}
	idea, err := tls.cfg.Store.Get(out.ID)
	if err != nil {
		t.Fatalf("Store.Get: %v", err)
	}
	if idea.Author != "carol" {
		t.Fatalf("author = %q, want carol", idea.Author)
	}
}

func TestAuthenticatedAndReadOnlyTools(t *testing.T) {
	tls := newTestTools(t)
	created := &store.Idea{Author: "alice", AuthorDisplay: "Alice", Title: "Public", Body: "Public detail", Visibility: store.VisibilityPublic, Status: store.StatusOffered, ModerationState: store.ModerationApproved}
	if err := tls.cfg.Store.Create(created); err != nil {
		t.Fatalf("Store.Create public: %v", err)
	}
	private := &store.Idea{Author: "alice", Title: "Private", Body: "Secret", Visibility: store.VisibilityPrivate, Status: store.StatusDraft}
	if err := tls.cfg.Store.Create(private); err != nil {
		t.Fatalf("Store.Create private: %v", err)
	}

	_, repos, err := tls.listRepos(context.Background(), callReq(""), listReposInput{})
	if err != nil {
		t.Fatalf("listRepos unauthenticated: %v", err)
	}
	if len(repos.Repos) != 1 || repos.Repos[0].RepoID != "kubestellar/dibs" {
		t.Fatalf("unexpected repos: %+v", repos)
	}

	_, publicOut, err := tls.getIdea(context.Background(), callReq(""), getIdeaInput{ID: created.ID})
	if err != nil {
		t.Fatalf("get public idea unauthenticated: %v", err)
	}
	if publicOut.ID != created.ID || publicOut.Phase != store.StatusOffered {
		t.Fatalf("unexpected public idea: %+v", publicOut)
	}

	if _, _, err := tls.getIdea(context.Background(), callReq(""), getIdeaInput{ID: private.ID}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get private unauthenticated err = %v, want ErrNotFound", err)
	}

	_, mine, err := tls.listMyIdeas(context.Background(), callReq("github-token"), listMyIdeasInput{})
	if err != nil {
		t.Fatalf("listMyIdeas: %v", err)
	}
	if len(mine.Ideas) != 2 {
		t.Fatalf("listMyIdeas returned %d ideas, want 2: %+v", len(mine.Ideas), mine.Ideas)
	}
}

func TestSubmitIdeaRequiresAuthentication(t *testing.T) {
	tls := newTestTools(t)
	if _, _, err := tls.submitIdea(context.Background(), callReq(""), submitIdeaInput{Title: "Nope", Description: "No token"}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("submitIdea unauthenticated err = %v, want ErrUnauthenticated", err)
	}
}

func TestBrowserGETServesInstructions(t *testing.T) {
	h := NewHandler(Config{})
	req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("browser GET /mcp = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "claude mcp add") || !strings.Contains(body, "https://dibs.hivecommons.dev/mcp") {
		t.Fatalf("instructions page missing connect snippet:\n%s", body)
	}
}

func TestInstructionsMintURLIsAbsolute(t *testing.T) {
	h := NewHandler(Config{BasePath: "/tools/dibs"})
	req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	want := `https://dibs.hivecommons.dev/tools/dibs/api/agent-tokens</code>`
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("mint command missing absolute URL %s:\n%s", want, rec.Body.String())
	}
}

func TestInstructionsHomeLinkHonorsBasePath(t *testing.T) {
	cases := []struct{ basePath, want string }{
		{"", `<a href="/">`},
		{"/tools/dibs", `<a href="/tools/dibs/">`},
		{"/tools/dibs/", `<a href="/tools/dibs/">`},
	}
	for _, tc := range cases {
		h := NewHandler(Config{BasePath: tc.basePath})
		req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("BasePath %q: page missing %s:\n%s", tc.basePath, tc.want, rec.Body.String())
		}
	}
}

func TestMCPClientGETNotHijacked(t *testing.T) {
	h := NewHandler(Config{})
	req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
	req.Header.Set("Accept", "text/event-stream")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "claude mcp add") {
		t.Fatal("SSE GET was served the HTML instructions page")
	}
}

func TestInstructionsPageEscapesForwardedHeaders(t *testing.T) {
	h := NewHandler(Config{})
	req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
	req.Header.Set("Accept", "text/html")
	// A forged scheme must be dropped (only http/https pass), never
	// reflected: the page is served with a public cache lifetime, so header
	// reflection would let one request poison a shared cache with markup.
	req.Header.Set("X-Forwarded-Proto", `"><script>alert(1)</script>`)
	req.Host = `dibs.hivecommons.dev"><img src=x onerror=alert(1)>`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if strings.Contains(body, "<script>alert(1)") || strings.Contains(body, "<img src=x") {
		t.Fatalf("instructions page reflected unescaped header content:\n%s", body)
	}
	if !strings.Contains(body, "https://dibs.hivecommons.dev") {
		t.Fatalf("instructions page lost the https endpoint URL:\n%s", body)
	}
}

func TestInstructionsPageHonorsForwardedProto(t *testing.T) {
	h := NewHandler(Config{})
	req := httptest.NewRequest(http.MethodGet, "https://dibs.hivecommons.dev/mcp", nil)
	req.Header.Set("Accept", "text/html")
	req.Header.Set("X-Forwarded-Proto", "http")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "http://dibs.hivecommons.dev/mcp") {
		t.Fatal("instructions page ignored a legitimate X-Forwarded-Proto: http")
	}
}

type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range h.headers {
		r.Header.Set(k, v)
	}
	return h.base.RoundTrip(r)
}

func submitIdeaURLOverHTTP(t *testing.T, extra map[string]string) (string, string) {
	t.Helper()
	tls := newTestTools(t)
	srv := httptest.NewServer(NewHandler(tls.cfg))
	t.Cleanup(srv.Close)

	headers := map[string]string{authorizationHeader: bearerPrefix + "github-token"}
	for k, v := range extra {
		headers[k] = v
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "test", Version: "v0"}, nil)
	session, err := client.Connect(context.Background(), &mcpsdk.StreamableClientTransport{
		Endpoint:   srv.URL,
		HTTPClient: &http.Client{Transport: headerTransport{base: http.DefaultTransport, headers: headers}},
	}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer session.Close()
	res, err := session.CallTool(context.Background(), &mcpsdk.CallToolParams{
		Name:      "submit_idea",
		Arguments: map[string]any{"title": "Over HTTP", "description": "Real request host"},
	})
	if err != nil || res.IsError {
		t.Fatalf("CallTool: err=%v res=%+v", err, res)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var out submitIdeaOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode output %s: %v", raw, err)
	}
	return out.URL, strings.TrimPrefix(srv.URL, "http://")
}

func TestSubmitIdeaURLUsesRequestHostWithoutForwardedHost(t *testing.T) {
	got, host := submitIdeaURLOverHTTP(t, nil)
	if !strings.HasPrefix(got, "http://"+host+"/api/ideas/") {
		t.Fatalf("URL = %q, want http scheme and host %q", got, host)
	}
}

func TestSubmitIdeaURLPrefersForwardedHostOverRequestHost(t *testing.T) {
	got, _ := submitIdeaURLOverHTTP(t, map[string]string{forwardedHost: "edge.example.test, inner.example.test"})
	if !strings.HasPrefix(got, "https://edge.example.test/api/ideas/") {
		t.Fatalf("URL = %q, want forwarded host", got)
	}
}

func TestSubmitIdeaURLRejectsForgedForwardedHeaders(t *testing.T) {
	got, host := submitIdeaURLOverHTTP(t, map[string]string{forwardedProto: "javascript", forwardedHost: "evil.test/x@y"})
	if !strings.HasPrefix(got, "http://"+host+"/api/ideas/") {
		t.Fatalf("URL = %q, want request-derived scheme and host %q", got, host)
	}
}

func TestSubmitIdeaURLHonorsForwardedProto(t *testing.T) {
	got, host := submitIdeaURLOverHTTP(t, map[string]string{forwardedProto: " HTTPS, http"})
	if !strings.HasPrefix(got, "https://"+host+"/api/ideas/") {
		t.Fatalf("URL = %q, want https scheme and host %q", got, host)
	}
}

func TestListReposHidesPassedIdeas(t *testing.T) {
	tls := newTestTools(t)
	reg := tls.cfg.Registry
	if err := reg.AddPassedIdea("kubestellar/dibs", "alice", "secret-idea-id"); err != nil {
		t.Fatalf("AddPassedIdea: %v", err)
	}
	_, out, err := tls.listRepos(context.Background(), callReq(""), listReposInput{})
	if err != nil {
		t.Fatalf("listRepos: %v", err)
	}
	if len(out.Repos) != 1 || len(out.Repos[0].PassedIdeas) != 0 {
		t.Fatalf("listRepos leaked passedIdeas: %+v", out.Repos)
	}
}
