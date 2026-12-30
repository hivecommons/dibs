package api

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/deps"
	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/store"
)

// limitedFixture is newAPIFixture with a budget of one attempt per operation.
// It returns the limiter's data directory too.
func limitedFixture(t *testing.T) (*API, *http.ServeMux, string) {
	t.Helper()
	a, mux := newAPIFixture(t)
	dir := filepath.Join(t.TempDir(), "limits")
	one := ratelimit.Budget{PerHour: 1, PerDay: 1}
	l, err := ratelimit.New(dir, map[ratelimit.Op]ratelimit.Budget{
		ratelimit.OpCreate: one, ratelimit.OpIntake: one, ratelimit.OpRefine: one, ratelimit.OpEdit: one,
	})
	if err != nil {
		t.Fatalf("ratelimit.New: %v", err)
	}
	a.Limiter = l
	return a, mux, dir
}

func want429(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "Try again in") {
		t.Fatalf("Retry-After %q, body %s", rec.Header().Get("Retry-After"), rec.Body.String())
	}
}

// fakeSTT enables audio intake against a counting transcription server.
func fakeSTT(t *testing.T) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"text":"spoken idea"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("DIBS_STT_URL", srv.URL)
	return &calls
}

func uploadAudio(t *testing.T, mux *http.ServeMux, id *auth.Identity) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "idea.ogg")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("OggS\x00audio"))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/intake", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req.WithContext(auth.WithIdentity(req.Context(), id)))
	return rec
}

func TestCreateIdeaRateLimited(t *testing.T) {
	a, mux, _ := limitedFixture(t)
	body := `{"title":"T","body":"B","visibility":"private","author":"someone-else"}`
	if rec := do(t, mux, ident("bob"), "POST", "/api/ideas", body); rec.Code != http.StatusCreated {
		t.Fatalf("first create = %d: %s", rec.Code, rec.Body.String())
	}
	want429(t, do(t, mux, ident("Bob"), "POST", "/api/ideas", body))
	ideas, err := a.Store.ListAll()
	if err != nil || len(ideas) != 1 {
		t.Fatalf("stored %d ideas (%v), want 1", len(ideas), err)
	}
	if rec := do(t, mux, ident("carol"), "POST", "/api/ideas", body); rec.Code != http.StatusCreated {
		t.Fatalf("another ideator = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestMalformedAttemptsConsumeBudget(t *testing.T) {
	_, mux, _ := limitedFixture(t)
	for _, path := range []string{"/api/ideas", "/api/refine", "/api/intake"} {
		if rec := do(t, mux, ident("bob"), "POST", path, "{"); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s malformed = %d, want 400", path, rec.Code)
		}
		want429(t, do(t, mux, ident("bob"), "POST", path, "{"))
	}
}

func TestIntakeRateLimitedBeforeTranscription(t *testing.T) {
	_, mux, _ := limitedFixture(t)
	calls := fakeSTT(t)
	if rec := uploadAudio(t, mux, ident("bob")); rec.Code != http.StatusOK {
		t.Fatalf("upload = %d: %s", rec.Code, rec.Body.String())
	}
	want429(t, uploadAudio(t, mux, ident("bob")))
	// Uploads and recordings share the intake budget.
	want429(t, do(t, mux, ident("bob"), "POST", "/api/intake/audio", `{"mime_type":"audio/ogg"}`))
	if got := calls.Load(); got != 1 {
		t.Fatalf("transcription calls = %d, want 1", got)
	}
}

func TestChunkedRecordingChargedOnce(t *testing.T) {
	_, mux, _ := limitedFixture(t)
	calls := fakeSTT(t)
	bob := ident("bob")
	rec := do(t, mux, bob, "POST", "/api/intake/audio", `{"mime_type":"audio/ogg"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d: %s", rec.Code, rec.Body.String())
	}
	session := "/api/intake/audio/" + decodeBody[struct{ ID string }](t, rec).ID
	for _, chunk := range []string{"0", "1", "2"} {
		if rec := do(t, mux, bob, "PUT", session+"/chunks/"+chunk, "OggS-slice-"+chunk); rec.Code != http.StatusOK {
			t.Fatalf("chunk %s = %d: %s", chunk, rec.Code, rec.Body.String())
		}
	}
	if rec := do(t, mux, bob, "POST", session+"/finish", ""); rec.Code != http.StatusOK {
		t.Fatalf("finish = %d: %s", rec.Code, rec.Body.String())
	}
	want429(t, do(t, mux, bob, "POST", "/api/intake/audio", `{"mime_type":"audio/ogg"}`))
	if got := calls.Load(); got != 1 {
		t.Fatalf("transcription calls = %d, want 1", got)
	}
}

func TestEditIdeaRateLimitsContentOnly(t *testing.T) {
	a, mux, _ := limitedFixture(t)
	bob := ident("bob")
	idea := &store.Idea{Author: "bob", Title: "T", Body: "B", Visibility: store.VisibilityPrivate}
	if err := a.Store.Create(idea); err != nil {
		t.Fatal(err)
	}
	path := "/api/ideas/" + idea.ID
	// Visibility changes echo the content and cost nothing.
	for _, vis := range []string{"public", "private", "public"} {
		if rec := do(t, mux, bob, "PUT", path, `{"title":"T","body":"B","visibility":"`+vis+`"}`); rec.Code != http.StatusOK {
			t.Fatalf("visibility change = %d: %s", rec.Code, rec.Body.String())
		}
	}
	if rec := do(t, mux, bob, "PUT", path, `{"title":"T2","body":"B","visibility":"public"}`); rec.Code != http.StatusOK {
		t.Fatalf("first edit = %d: %s", rec.Code, rec.Body.String())
	}
	want429(t, do(t, mux, bob, "PUT", path, `{"title":"T3","body":"B","visibility":"private"}`))
	got, err := a.Store.Get(idea.ID)
	if err != nil || got.Title != "T2" || got.Visibility != store.VisibilityPublic {
		t.Fatalf("refused edit changed the idea: %+v (%v)", got, err)
	}
	if rec := do(t, mux, bob, "PUT", path, `{"title":"T2","body":"B","visibility":"private"}`); rec.Code != http.StatusOK {
		t.Fatalf("visibility change after the limit = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRateLimitStoreFailureRefusesWork(t *testing.T) {
	a, mux, dir := limitedFixture(t)
	idea := &store.Idea{Author: "bob", Title: "T", Body: "B", Visibility: store.VisibilityPrivate}
	if err := a.Store.Create(idea); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	for _, req := range [][2]string{
		{"POST", "/api/ideas"}, {"POST", "/api/refine"}, {"POST", "/api/intake"},
		{"POST", "/api/intake/audio"}, {"PUT", "/api/ideas/" + idea.ID},
	} {
		rec := do(t, mux, ident("bob"), req[0], req[1], `{"title":"New","body":"B","visibility":"private"}`)
		if rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), dir) {
			t.Errorf("%s %s = %d: %s, want a generic 503", req[0], req[1], rec.Code, rec.Body.String())
		}
	}
	if ideas, err := a.Store.ListAll(); err != nil || len(ideas) != 1 || ideas[0].Title != "T" {
		t.Fatalf("work was admitted without a budget: %+v (%v)", ideas, err)
	}
}

// TestRateLimitStoreFailureRequestIDMatchesBody pins the correlation
// contract of hivecommons/dibs#873 for the 503 refusal: the body echoes
// the request ID of the `rate limit store failed` log line.
func TestRateLimitStoreFailureRequestIDMatchesBody(t *testing.T) {
	_, mux, dir := limitedFixture(t)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	logs := captureLogs(t)

	rec := do(t, mux, ident("bob"), "POST", "/api/ideas", `{"title":"T","body":"B","visibility":"private"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create = %d: %s, want a 503", rec.Code, rec.Body.String())
	}
	body := decodeBody[map[string]string](t, rec)
	id := body["request_id"]
	if id == "" {
		t.Fatalf("body %s has no request_id", rec.Body.String())
	}
	r, ok := logs.find("rate limit store failed")
	if !ok {
		t.Fatalf("no rate limit store failed record logged; got %+v", logs.records)
	}
	if m := recordAttr(r, "method"); m != http.MethodPost {
		t.Fatalf("method attr = %q, want POST", m)
	}
	if logged := recordAttr(r, "req_id"); logged != id {
		t.Fatalf("log req_id = %q, body request_id = %q, want equal", logged, id)
	}
}

func TestNewFromDepsWiresLimiter(t *testing.T) {
	if a := NewFromDeps(deps.Deps{}); a.Limiter != nil {
		t.Fatal("nil limiter became a non-nil interface")
	}
	l, err := ratelimit.New(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if a := NewFromDeps(deps.Deps{Limiter: l}); a.Limiter == nil {
		t.Fatal("limiter not wired")
	}
}
