package ratelimit

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// newLimiter opens a limiter on dir whose clock reads *now.
func newLimiter(t *testing.T, dir string, budgets map[Op]Budget, now *time.Time) *Limiter {
	t.Helper()
	l, err := New(dir, budgets)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	l.now = func() time.Time { return *now }
	return l
}

func mustReserve(t *testing.T, l *Limiter, op Op, user string) {
	t.Helper()
	if err := l.Reserve(op, user); err != nil {
		t.Fatalf("Reserve(%s, %s): %v", op, user, err)
	}
}

func wantLimited(t *testing.T, l *Limiter, op Op, user string, retry time.Duration) {
	t.Helper()
	var limited *LimitedError
	if err := l.Reserve(op, user); !errors.As(err, &limited) {
		t.Fatalf("Reserve(%s, %s) = %v, want a LimitedError", op, user, err)
	}
	if limited.RetryAfter != retry {
		t.Fatalf("RetryAfter = %v, want %v", limited.RetryAfter, retry)
	}
}

func TestReserveHourWindowBoundary(t *testing.T) {
	now := t0
	l := newLimiter(t, t.TempDir(), map[Op]Budget{OpCreate: {PerHour: 2, PerDay: 10}}, &now)
	mustReserve(t, l, OpCreate, "alice")
	now = t0.Add(10 * time.Minute)
	mustReserve(t, l, OpCreate, "alice")
	wantLimited(t, l, OpCreate, "alice", 50*time.Minute)
	now = t0.Add(time.Hour - time.Nanosecond)
	wantLimited(t, l, OpCreate, "alice", time.Nanosecond)
	// The first attempt leaves the window exactly one hour after it was made,
	// and refused attempts were not charged.
	now = t0.Add(time.Hour)
	mustReserve(t, l, OpCreate, "alice")
	wantLimited(t, l, OpCreate, "alice", 10*time.Minute)
}

func TestReserveDayWindowAndLongestWaitWins(t *testing.T) {
	now := t0
	l := newLimiter(t, t.TempDir(), map[Op]Budget{OpCreate: {PerHour: 1, PerDay: 2}}, &now)
	mustReserve(t, l, OpCreate, "alice")
	now = t0.Add(2 * time.Hour)
	mustReserve(t, l, OpCreate, "alice")
	// Both windows are full; the hour frees in 1h, the day in 22h.
	wantLimited(t, l, OpCreate, "alice", 22*time.Hour)
	now = t0.Add(24*time.Hour - time.Second)
	wantLimited(t, l, OpCreate, "alice", time.Second)
	now = t0.Add(24 * time.Hour)
	mustReserve(t, l, OpCreate, "alice")
}

func TestReserveSeparatesOperationsAndIdentities(t *testing.T) {
	now := t0
	one := Budget{PerHour: 1, PerDay: 1}
	l := newLimiter(t, t.TempDir(), map[Op]Budget{OpCreate: one, OpIntake: one}, &now)
	mustReserve(t, l, OpCreate, "Alice")
	// GitHub logins are case-insensitive, so this is the same ideator.
	wantLimited(t, l, OpCreate, "aLICE", 24*time.Hour)
	mustReserve(t, l, OpIntake, "alice")
	mustReserve(t, l, OpCreate, "bob")
	// Provider subjects are opaque: case distinguishes them.
	mustReserve(t, l, OpCreate, "oidc:SubA")
	mustReserve(t, l, OpCreate, "oidc:suba")
	wantLimited(t, l, OpCreate, "oidc:SubA", 24*time.Hour)
}

func TestReserveSurvivesRestartAndLoweredLimit(t *testing.T) {
	now := t0
	dir := t.TempDir()
	l := newLimiter(t, dir, map[Op]Budget{OpRefine: {PerHour: 3}}, &now)
	for range 3 {
		mustReserve(t, l, OpRefine, "alice")
		now = now.Add(time.Minute)
	}
	l = newLimiter(t, dir, map[Op]Budget{OpRefine: {PerHour: 3}}, &now)
	wantLimited(t, l, OpRefine, "alice", 57*time.Minute)
	// With the limit lowered to 1, all three attempts must expire.
	l = newLimiter(t, dir, map[Op]Budget{OpRefine: {PerHour: 1}}, &now)
	wantLimited(t, l, OpRefine, "alice", 59*time.Minute)
}

func TestReserveParallelNeverExceedsBudget(t *testing.T) {
	now := t0
	l := newLimiter(t, t.TempDir(), map[Op]Budget{OpCreate: {PerHour: 5, PerDay: 20}}, &now)
	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if l.Reserve(OpCreate, "alice") == nil {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got != 5 {
		t.Fatalf("allowed %d parallel attempts, want 5", got)
	}
}

func TestReserveUnlimitedRecordsNothing(t *testing.T) {
	now := t0
	dir := t.TempDir()
	l := newLimiter(t, dir, map[Op]Budget{OpCreate: {}}, &now)
	for range 50 {
		mustReserve(t, l, OpCreate, "alice")
	}
	if _, err := os.Stat(filepath.Join(dir, fileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlimited operation wrote state: %v", err)
	}
}

func TestReservePrunesExpiredAttempts(t *testing.T) {
	now := t0
	dir := t.TempDir()
	l := newLimiter(t, dir, DefaultBudgets(), &now)
	mustReserve(t, l, OpCreate, "alice")
	mustReserve(t, l, OpEdit, "alice")
	now = t0.Add(24 * time.Hour)
	mustReserve(t, l, OpCreate, "bob")
	raw, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatal(err)
	}
	if got, want := compact.String(), `{"create":{"bob":["2026-12-02T12:00:00Z"]}}`; got != want {
		t.Fatalf("state = %s, want %s", got, want)
	}
}

func TestReserveStorageFailureIsRefusedAndUncharged(t *testing.T) {
	now := t0
	dir := filepath.Join(t.TempDir(), "data")
	l := newLimiter(t, dir, map[Op]Budget{OpCreate: {PerHour: 1}}, &now)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	err := l.Reserve(OpCreate, "alice")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if rej := RejectionFor(err); rej == nil || rej.Status != http.StatusServiceUnavailable || strings.Contains(rej.Message, dir) {
		t.Fatalf("rejection = %+v, want a generic 503", rej)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustReserve(t, l, OpCreate, "alice")
}

func TestReserveUnencodableTimeIsUnavailable(t *testing.T) {
	now := time.Date(10001, 1, 1, 0, 0, 0, 0, time.UTC) // RFC 3339 stops at year 9999
	l := newLimiter(t, t.TempDir(), DefaultBudgets(), &now)
	if err := l.Reserve(OpCreate, "alice"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestNewErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(filepath.Join(file, "sub"), nil); err == nil {
		t.Error("New under a regular file succeeded")
	}
	corrupt := t.TempDir()
	if err := os.WriteFile(filepath.Join(corrupt, fileName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(corrupt, nil); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("corrupt state: err = %v", err)
	}
	unreadable := t.TempDir()
	if err := os.Mkdir(filepath.Join(unreadable, fileName), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := New(unreadable, nil); err == nil {
		t.Error("New with an unreadable state file succeeded")
	}
}

func TestNewAcceptsNullState(t *testing.T) {
	now := t0
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustReserve(t, newLimiter(t, dir, DefaultBudgets(), &now), OpCreate, "alice")
}

func TestBudgetsFromEnv(t *testing.T) {
	t.Setenv("DIBS_RATE_CREATE_PER_HOUR", " 7 ")
	t.Setenv("DIBS_RATE_CREATE_PER_DAY", "0")
	t.Setenv("DIBS_RATE_INTAKE_PER_HOUR", "-1")
	t.Setenv("DIBS_RATE_REFINE_PER_DAY", "lots")
	got := BudgetsFromEnv()
	want := DefaultBudgets()
	want[OpCreate] = Budget{PerHour: 7, PerDay: 0}
	for op, b := range want {
		if got[op] != b {
			t.Errorf("%s = %+v, want %+v", op, got[op], b)
		}
	}
}

// TestRejectionWriteEchoesRequestID pins the body contract of
// hivecommons/dibs#873: a rejection carrying a RequestID (the 503
// store-failure refusal) echoes it, while one without (a 429 exhausted
// budget, which is not logged and has nothing to reference) keeps the
// plain error body these answers have always had.
func TestRejectionWriteEchoesRequestID(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Rejection{Status: http.StatusServiceUnavailable, Message: "m", RequestID: "abc123def456"}).Write(rec)
	body := decodeJSON(t, rec)
	if body["request_id"] != "abc123def456" || body["error"] != "m" {
		t.Fatalf("503 body = %v, want error m and request_id abc123def456", body)
	}

	rec = httptest.NewRecorder()
	(&Rejection{Status: http.StatusTooManyRequests, Message: "m"}).Write(rec)
	body = decodeJSON(t, rec)
	if _, ok := body["request_id"]; ok {
		t.Fatalf("429 body = %v, want no request_id", body)
	}
	if body["error"] != "m" {
		t.Fatalf("429 body = %v, want error m", body)
	}
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestRejectionForLimitedRoundsUp(t *testing.T) {
	for _, tc := range []struct {
		wait   time.Duration
		header string
		text   string
	}{
		{time.Nanosecond, "1", "Try again in 1 minute."},
		{90*time.Second + time.Millisecond, "91", "Try again in 2 minutes."},
		{time.Hour, "3600", "Try again in 1 hour."},
		{time.Hour + time.Nanosecond, "3601", "Try again in 1 hour 1 minute."},
		{22*time.Hour + time.Second, "79201", "Try again in 22 hours 1 minute."},
		{24 * time.Hour, "86400", "Try again in 24 hours."},
	} {
		rec := httptest.NewRecorder()
		RejectionFor(&LimitedError{Op: OpCreate, RetryAfter: tc.wait}).Write(rec)
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != tc.header {
			t.Errorf("%v: status %d, Retry-After %q, want 429 and %q", tc.wait, rec.Code, rec.Header().Get("Retry-After"), tc.header)
		}
		if !strings.Contains(rec.Body.String(), "limit for new ideas. "+tc.text) {
			t.Errorf("%v: body = %s", tc.wait, rec.Body.String())
		}
	}
	for _, err := range []error{nil, errors.New("other")} {
		if rej := RejectionFor(err); rej != nil {
			t.Errorf("RejectionFor(%v) = %+v, want nil", err, rej)
		}
	}
}

// An operation missing from one of these would be unlimited, unnamed in its
// refusal or absent from the metric.
func TestEveryOpHasBudgetNounAndMetric(t *testing.T) {
	budgets := DefaultBudgets()
	if len(budgets) != len(ops) || len(opNouns) != len(ops) {
		t.Errorf("%d ops, %d budgets, %d nouns, want equal counts", len(ops), len(budgets), len(opNouns))
	}
	for _, op := range ops {
		if b := budgets[op]; b.PerHour <= 0 || b.PerDay <= 0 {
			t.Errorf("%s has no default budget: %+v", op, b)
		}
		if opNouns[op] == "" {
			t.Errorf("%s has no noun", op)
		}
	}
}

func TestWritePrometheusCountsRefusalsWithoutIdentity(t *testing.T) {
	before := limitedTotals.snapshot()[OpEdit]
	now := t0
	l := newLimiter(t, t.TempDir(), map[Op]Budget{OpEdit: {PerHour: 1}}, &now)
	mustReserve(t, l, OpEdit, "secret-user")
	wantLimited(t, l, OpEdit, "secret-user", time.Hour)
	if got := limitedTotals.snapshot()[OpEdit]; got != before+1 {
		t.Fatalf("refusals = %d, want %d", got, before+1)
	}
	var out strings.Builder
	WritePrometheus(&out)
	if !strings.Contains(out.String(), `dibs_rate_limited_total{operation="edit"} `) || strings.Contains(out.String(), "secret-user") {
		t.Fatalf("metrics output:\n%s", out.String())
	}
}
