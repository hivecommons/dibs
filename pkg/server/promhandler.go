package server

import (
	"io"
	"net/http"

	"github.com/hivecommons/dibs/pkg/intake"
	"github.com/hivecommons/dibs/pkg/match"
	"github.com/hivecommons/dibs/pkg/notify"
	"github.com/hivecommons/dibs/pkg/ratelimit"
	"github.com/hivecommons/dibs/pkg/store"
)

// MetricsHandler serves the cumulative, bounded counters in Prometheus text
// exposition format at /metrics. It is meant for a separate internal
// listener (DIBS_METRICS_ADDR), not the public mux, so ingress never
// reaches it. extra writers add series that need server state, such as
// ModerationMetrics.
func MetricsHandler(extra ...func(io.Writer)) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		reqStats.writeProm(w)
		jobStats.writeProm(w)
		match.WritePrometheus(w)
		intake.WritePrometheus(w)
		ratelimit.WritePrometheus(w)
		notify.WritePrometheus(w)
		store.WritePrometheus(w)
		for _, write := range extra {
			write(w)
		}
	})
	return mux
}
