package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/dibs/pkg/match"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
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

// drop removes the first record with the message, so a later request's
// record becomes the one find returns.
func (c *logCapture) drop(msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, r := range c.records {
		if r.Message == msg {
			c.records = append(c.records[:i], c.records[i+1:]...)
			return
		}
	}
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

// TestInternalErrorLogsCause pins the contract of internalError
// (hivecommons/dibs#762): an unexpected failure logs the underlying error
// with the method and route pattern — never the raw path — while the
// response body stays the same fixed "internal error".
func TestInternalErrorLogsCause(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := newAPIFixture(t)
	withFaultStore(a, "ListAll")
	logs := captureLogs(t)

	rec := do(t, mux, ident("root"), "GET", "/api/admin/ideas", "")
	want500(t, rec, "admin list")
	if got := rec.Body.String(); !strings.Contains(got, `"internal error"`) {
		t.Fatalf("body = %s, want fixed internal error", got)
	}
	if strings.Contains(rec.Body.String(), errBoom.Error()) {
		t.Fatalf("leaked internal error text: %s", rec.Body.String())
	}

	r, ok := logs.find("api internal error")
	if !ok {
		t.Fatalf("no api internal error record logged; got %+v", logs.records)
	}
	if m := recordAttr(r, "method"); m != http.MethodGet {
		t.Fatalf("method attr = %q, want GET", m)
	}
	if route := recordAttr(r, "route"); route != "GET /api/admin/ideas" {
		t.Fatalf("route attr = %q, want the route pattern GET /api/admin/ideas", route)
	}
	if e := recordAttr(r, "err"); e != errBoom.Error() {
		t.Fatalf("err attr = %q, want the underlying %q", e, errBoom.Error())
	}
	if id := recordAttr(r, "req_id"); id == "" {
		t.Fatalf("req_id attr missing from record %+v", r)
	}
}

// TestInternalErrorRequestIDMatchesBody pins the correlation contract of
// hivecommons/dibs#873: the 500 body echoes the request ID of the log line,
// so a user reporting the failure names exactly one log line — and two
// failures on the same route never share an ID.
func TestInternalErrorRequestIDMatchesBody(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := newAPIFixture(t)
	withFaultStore(a, "ListAll")
	logs := captureLogs(t)

	ids := make(map[string]bool)
	for i := 0; i < 2; i++ {
		rec := do(t, mux, ident("root"), "GET", "/api/admin/ideas", "")
		want500(t, rec, "admin list")
		body := decodeBody[map[string]string](t, rec)
		if body["error"] != "internal error" {
			t.Fatalf("body error = %q, want internal error", body["error"])
		}
		id := body["request_id"]
		if id == "" {
			t.Fatalf("body %s has no request_id", rec.Body.String())
		}
		r, ok := logs.find("api internal error")
		if !ok {
			t.Fatalf("no api internal error record logged; got %+v", logs.records)
		}
		if logged := recordAttr(r, "req_id"); logged != id {
			t.Fatalf("log req_id = %q, body request_id = %q, want equal", logged, id)
		}
		if ids[id] {
			t.Fatalf("request_id %q repeated across two failures", id)
		}
		ids[id] = true
		// Drop the record so the next iteration finds its own.
		logs.drop("api internal error")
	}
}

// TestWriteStoreErrorLogsInternalArm covers writeStoreError: the default
// (non-not-found, non-validation) arm of a mapped store error logs the
// cause, while the mapped arms keep their exact bodies.
func TestWriteStoreErrorLogsInternalArm(t *testing.T) {
	a, mux := newAPIFixture(t)
	idea := mustCreate(t, a, "alice", "Deletable", store.VisibilityPublic, store.StatusDraft)
	withFaultStore(a, "Delete")
	logs := captureLogs(t)

	rec := do(t, mux, ident("alice"), "DELETE", "/api/ideas/"+idea.ID, "")
	want500(t, rec, "delete")
	if strings.Contains(rec.Body.String(), errBoom.Error()) {
		t.Fatalf("leaked internal error text: %s", rec.Body.String())
	}
	if _, ok := logs.find("api internal error"); !ok {
		t.Fatalf("delete 500 did not log the underlying error; got %+v", logs.records)
	}

	// The not-found arm maps as before and logs nothing.
	if rec := do(t, mux, ident("alice"), "DELETE", "/api/ideas/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete missing = %d, want 404", rec.Code)
	}
}

// TestAdminRematchFailureLogsCause covers the async arm of
// hivecommons/dibs#762: a failed background rematch already answered 202,
// so the job body stays the generic "rematch failed" and the log line is
// the only trace of the cause, carrying the idea ID and dry-run flag.
func TestAdminRematchFailureLogsCause(t *testing.T) {
	t.Setenv("DIBS_ADMINS", "root")
	a, mux := newAPIFixture(t)
	// Wrap a real engine so the promoted CatalogFingerprint call works;
	// RematchIdea itself fails before touching it.
	a.Engine = &faultMatcher{
		Matcher:    &match.Engine{Store: a.Store.(*store.Store), Registry: a.Registry.(*registry.Registry)},
		rematchErr: errBoom,
	}
	idea := mustCreate(t, a, "alice", "Rematchable", store.VisibilityPublic, store.StatusDraft)
	logs := captureLogs(t)

	rec := do(t, mux, ident("root"), "POST", "/api/admin/ideas/"+idea.ID+"/rematch?dry=1", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start dry run: %d body=%s", rec.Code, rec.Body.String())
	}
	started := decodeBody[adminRematchResponse](t, rec)

	var status adminRematchResponse
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec = do(t, mux, ident("root"), "GET", "/api/admin/ideas/"+idea.ID+"/rematch?job="+started.JobID, "")
		status = decodeBody[adminRematchResponse](t, rec)
		if status.Status == "done" || status.Status == "error" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("rematch never finished: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status.Status != "error" || status.Error != "rematch failed" {
		t.Fatalf("failed job = %+v, want error/rematch failed", status)
	}
	if strings.Contains(status.Error, errBoom.Error()) {
		t.Fatalf("job error leaked cause: %q", status.Error)
	}

	r, ok := logs.find("admin rematch failed")
	if !ok {
		t.Fatalf("no admin rematch failed record logged; got %+v", logs.records)
	}
	if id := recordAttr(r, "idea_id"); id != idea.ID {
		t.Fatalf("idea_id attr = %q, want %q", id, idea.ID)
	}
	if dry := recordAttr(r, "dry_run"); dry != "true" {
		t.Fatalf("dry_run attr = %q, want true", dry)
	}
	if e := recordAttr(r, "err"); e != errBoom.Error() {
		t.Fatalf("err attr = %q, want the underlying %q", e, errBoom.Error())
	}
}
