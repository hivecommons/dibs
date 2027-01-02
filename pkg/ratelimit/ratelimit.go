// Package ratelimit enforces the per-ideator budgets of
// docs/idea-intake-trust.md: rolling hour and day windows per authenticated
// identity and operation. Charged attempts are persisted in one JSON file
// under DATA_DIR, so neither a restart nor a new session resets a budget.
//
// Like the other file stores it assumes one server process owns the data
// directory; independent replicas would each count on their own.
package ratelimit

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/dibs/pkg/envutil"
	"github.com/hivecommons/dibs/pkg/fsutil"
)

// Op names one separately budgeted operation. The values are persisted and
// used as metric labels, so the set stays small and fixed.
type Op string

const (
	// OpCreate is creating an idea, public or private, over REST or MCP.
	OpCreate Op = "create"
	// OpIntake is one document or audio upload, or one chunked recording.
	OpIntake Op = "intake"
	// OpRefine is one LLM refinement.
	OpRefine Op = "refine"
	// OpEdit is one change to an idea's content, across all the author's ideas.
	OpEdit Op = "edit"
	// OpAgentToken is minting an agent token. The store write is cheap but
	// fsynced, so the loop is bounded like every other persisting write.
	// Revoking an agent token is deliberately not charged: a revoke only
	// shrinks the store, and a leaked token must stay revocable after the
	// mint budget is spent.
	OpAgentToken Op = "agent_token"
	// OpRegister is registering a repo as a matching venue (#928).
	OpRegister Op = "register"
)

// opNouns completes "You have reached the limit for ...".
var opNouns = map[Op]string{
	OpCreate:     "new ideas",
	OpIntake:     "uploads and recordings",
	OpRefine:     "AI refinements",
	OpEdit:       "idea edits",
	OpAgentToken: "agent token mints",
	OpRegister:   "repo registrations",
}

const (
	hourWindow = time.Hour
	dayWindow  = 24 * time.Hour
	fileName   = "rate-limits.json"
)

// Budget is the attempts allowed per rolling window; 0 means that window is
// unlimited.
type Budget struct {
	PerHour int
	PerDay  int
}

// DefaultBudgets are the starting defaults of the trust design.
func DefaultBudgets() map[Op]Budget {
	return map[Op]Budget{
		OpCreate: {PerHour: 5, PerDay: 20},
		OpIntake: {PerHour: 10, PerDay: 30},
		OpRefine: {PerHour: 10, PerDay: 30},
		OpEdit:   {PerHour: 20, PerDay: 60},
		// Minting is a one-time setup action; the cap of 10 active tokens
		// per owner already bounds the useful work.
		OpAgentToken: {PerHour: 10, PerDay: 30},
		OpRegister:   {PerHour: 3, PerDay: 10},
	}
}

// BudgetsFromEnv returns DefaultBudgets with each limit overridden by
// DIBS_RATE_<OP>_PER_HOUR / DIBS_RATE_<OP>_PER_DAY. A value that is not a
// non-negative integer is logged and ignored, so a typo never lifts a limit.
func BudgetsFromEnv() map[Op]Budget {
	budgets := DefaultBudgets()
	for op, b := range budgets {
		prefix := "DIBS_RATE_" + strings.ToUpper(string(op))
		budgets[op] = Budget{
			PerHour: envLimit(prefix+"_PER_HOUR", b.PerHour),
			PerDay:  envLimit(prefix+"_PER_DAY", b.PerDay),
		}
	}
	return budgets
}

func envLimit(key string, def int) int {
	raw := strings.TrimSpace(envutil.Get(key))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		slog.Warn("ignoring invalid rate limit", "env", key, "value", raw, "default", def)
		return def
	}
	return n
}

// LimitedError reports an exhausted budget. Nothing was charged.
type LimitedError struct {
	Op Op
	// RetryAfter is how long until every window allows another attempt.
	RetryAfter time.Duration
}

func (e *LimitedError) Error() string {
	return "You have reached the limit for " + opNouns[e.Op] + ". Try again in " + humanize(e.RetryAfter) + "."
}

// ErrUnavailable means an attempt could not be recorded. Callers must refuse
// the work rather than run it unmetered.
var ErrUnavailable = errors.New("rate limit store unavailable")

// Rejection is how a refused attempt is answered over HTTP.
type Rejection struct {
	Status int
	// RetryAfter is the Retry-After header in seconds (0 omits it).
	RetryAfter int
	Message    string
	// RequestID, when set, is echoed in the body so a refusal can be
	// matched to the log line that carries the same ID. Only the
	// store-failure (503) refusal sets it; an exhausted budget is not
	// logged, so it has nothing to reference.
	RequestID string
}

// Write sends the rejection as a JSON error.
func (rej *Rejection) Write(w http.ResponseWriter) {
	if rej.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(rej.RetryAfter))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(rej.Status)
	body := map[string]string{"error": rej.Message}
	if rej.RequestID != "" {
		body["request_id"] = rej.RequestID
	}
	_ = json.NewEncoder(w).Encode(body)
}

// RejectionFor maps an error from Reserve to its HTTP answer: 429 for an
// exhausted budget, 503 when the attempt could not be recorded, and nil for
// any other error.
func RejectionFor(err error) *Rejection {
	var limited *LimitedError
	switch {
	case errors.As(err, &limited):
		return &Rejection{Status: http.StatusTooManyRequests, RetryAfter: ceilDiv(limited.RetryAfter, time.Second), Message: limited.Error()}
	case errors.Is(err, ErrUnavailable):
		return &Rejection{Status: http.StatusServiceUnavailable, Message: "rate limiting is temporarily unavailable, retry later"}
	}
	return nil
}

// ceilDiv returns d in units, rounded up and at least 1, so a client that
// waits exactly that long is never early.
func ceilDiv(d, unit time.Duration) int {
	return max(1, int((d+unit-1)/unit))
}

// humanize renders d rounded up to the minute, such as "1 hour 1 minute".
func humanize(d time.Duration) string {
	total := ceilDiv(d, time.Minute)
	hours, minutes := total/60, total%60
	switch {
	case hours == 0:
		return plural(minutes, "minute")
	case minutes == 0:
		return plural(hours, "hour")
	}
	return plural(hours, "hour") + " " + plural(minutes, "minute")
}

func plural(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// attempts holds the charged attempts, oldest first, per operation and
// identity.
type attempts map[Op]map[string][]time.Time

// Limiter is a mutex-guarded set of rolling windows backed by
// dir/rate-limits.json.
type Limiter struct {
	mu      sync.Mutex
	path    string
	budgets map[Op]Budget
	charged attempts
	now     func() time.Time
}

// New opens (creating if needed) the limiter state under dir.
func New(dir string, budgets map[Op]Budget) (*Limiter, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("ratelimit: creating data dir: %w", err)
	}
	l := &Limiter{path: filepath.Join(dir, fileName), budgets: budgets, charged: attempts{}, now: time.Now}
	raw, err := os.ReadFile(l.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// fresh state
	case err != nil:
		return nil, fmt.Errorf("ratelimit: reading %s: %w", fileName, err)
	default:
		if err := json.Unmarshal(raw, &l.charged); err != nil {
			return nil, fmt.Errorf("ratelimit: corrupt %s: %w", fileName, err)
		}
		if l.charged == nil { // the file held a JSON null
			l.charged = attempts{}
		}
	}
	return l, nil
}

// key canonicalizes an identity (auth.Identity.Username). GitHub logins are
// case-insensitive; a provider-qualified subject ("provider:sub") is opaque
// and kept as is.
func key(user string) string {
	if strings.Contains(user, ":") {
		return user
	}
	return strings.ToLower(user)
}

// Reserve charges one attempt at op to user before the work starts. It
// returns a *LimitedError, charging nothing, when either window is full, and
// an error wrapping ErrUnavailable when the attempt cannot be persisted.
// There is no refund: an attempt that later fails still counts.
func (l *Limiter) Reserve(op Op, user string) error {
	b := l.budgets[op]
	if b.PerHour <= 0 && b.PerDay <= 0 {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now().UTC()
	k := key(user)
	past := l.charged[op][k]
	if wait := max(retryAfter(past, b.PerHour, hourWindow, now), retryAfter(past, b.PerDay, dayWindow, now)); wait > 0 {
		limitedTotals.add(op)
		return &LimitedError{Op: op, RetryAfter: wait}
	}
	next := l.prunedLocked(now)
	if next[op] == nil {
		next[op] = map[string][]time.Time{}
	}
	next[op][k] = append(next[op][k], now)
	if err := l.persist(next); err != nil {
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	l.charged = next
	return nil
}

// retryAfter is how long until fewer than limit of the attempts in past are
// inside the window ending now; 0 means another attempt is allowed. An
// attempt leaves the window exactly one window length after it was made.
func retryAfter(past []time.Time, limit int, window time.Duration, now time.Time) time.Duration {
	if limit <= 0 || len(past) < limit {
		return 0
	}
	return max(0, past[len(past)-limit].Add(window).Sub(now))
}

// prunedLocked copies the state without attempts no window can still count.
// It copies so that a failed write leaves the current state untouched.
func (l *Limiter) prunedLocked(now time.Time) attempts {
	out := attempts{}
	for op, users := range l.charged {
		for user, times := range users {
			live := slices.DeleteFunc(slices.Clone(times), func(t time.Time) bool { return now.Sub(t) >= dayWindow })
			if len(live) == 0 {
				continue
			}
			if out[op] == nil {
				out[op] = map[string][]time.Time{}
			}
			out[op][user] = live
		}
	}
	return out
}

func (l *Limiter) persist(state attempts) error {
	return fsutil.AtomicWriteJSON(l.path, state)
}
