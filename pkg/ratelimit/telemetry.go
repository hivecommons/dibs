package ratelimit

import (
	"fmt"
	"io"
	"maps"
	"sync"
)

// ops lists every Op in a stable order.
var ops = []Op{OpCreate, OpIntake, OpRefine, OpEdit, OpAgentToken, OpRegister}

// limitedCounter counts refused attempts per operation since process start.
type limitedCounter struct {
	mu     sync.Mutex
	counts map[Op]int64
}

var limitedTotals = &limitedCounter{counts: map[Op]int64{}}

func (c *limitedCounter) add(op Op) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counts[op]++
}

func (c *limitedCounter) snapshot() map[Op]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.counts)
}

// WritePrometheus writes the cumulative refused-attempt totals in Prometheus
// text exposition format. The operation is the only label: identities never
// reach a metric.
func WritePrometheus(w io.Writer) {
	counts := limitedTotals.snapshot()
	fmt.Fprintln(w, "# HELP dibs_rate_limited_total Attempts refused by a per-ideator budget, by operation.")
	fmt.Fprintln(w, "# TYPE dibs_rate_limited_total counter")
	for _, op := range ops {
		fmt.Fprintf(w, "dibs_rate_limited_total{operation=%q} %d\n", string(op), counts[op])
	}
}
