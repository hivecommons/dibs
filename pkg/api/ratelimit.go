package api

import (
	"log/slog"
	"net/http"

	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/reqid"
)

// limited charges one attempt at op to the caller before next runs, so a
// refused request is never parsed, stored or sent to a provider.
func (a *API) limited(op ratelimit.Op, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if writeRateLimitError(w, r, a.reserve(r, op)) {
			return
		}
		next(w, r)
	}
}

// reserve charges the session's identity, never a client-supplied author.
func (a *API) reserve(r *http.Request, op ratelimit.Op) error {
	if a.Limiter == nil {
		return nil
	}
	return a.Limiter.Reserve(op, identity(r).Username)
}

// writeRateLimitError answers a refusal from reserve and reports whether err
// was one; any other error (or nil) is left to the caller. A failed store
// logs its cause under a fresh request ID, echoed in the 503 body so a user
// report maps to that log line (hivecommons/dibs#873).
func writeRateLimitError(w http.ResponseWriter, r *http.Request, err error) bool {
	rej := ratelimit.RejectionFor(err)
	if rej == nil {
		return false
	}
	if rej.Status == http.StatusServiceUnavailable {
		rej.RequestID = reqid.New()
		slog.Error("rate limit store failed", "method", r.Method, "route", r.Pattern, "req_id", rej.RequestID, "err", err)
	}
	rej.Write(w)
	return true
}
