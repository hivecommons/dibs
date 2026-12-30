package store

import (
	"fmt"
	"io"
	"sync/atomic"
)

// rollbackFailures counts idea-file rollbacks that could not restore the
// previous on-disk state after a failed index write (issue #856). Before it
// existed that divergence was invisible end to end: the request had already
// failed with a 5xx, /readyz stayed ok, and only a restart's reconcile
// re-aligned the rewound in-memory index with the idea files.
var rollbackFailures atomic.Int64

// WritePrometheus writes the store's cumulative counters in Prometheus text
// exposition format. The rollback counter is emitted from process start
// (zero when unseen) so increase() queries see a stable series, mirroring
// the notification counter (pkg/notify/telemetry.go).
func WritePrometheus(w io.Writer) {
	fmt.Fprintln(w, "# HELP dibs_store_rollback_failures_total Idea-file rollbacks after a failed index write that could not restore the previous state; memory and disk stay divergent until a restart.")
	fmt.Fprintln(w, "# TYPE dibs_store_rollback_failures_total counter")
	fmt.Fprintf(w, "dibs_store_rollback_failures_total %d\n", rollbackFailures.Load())
}
