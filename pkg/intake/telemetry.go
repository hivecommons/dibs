package intake

import (
	"fmt"
	"io"
	"sort"
	"sync"
)

// Fixed outcome labels: the only values ever used as counter keys, so the
// counter stays bounded (no per-file or per-extension labels). They separate
// a document the worker could not parse (a user error, answered 400) from
// the worker itself failing (timeout, memory budget, broken binary), which
// the 400 alone cannot show (hivecommons/dibs#821).
const (
	outcomeExtractOK          = "ok"
	outcomeExtractUnparsable  = "unparsable"
	outcomeExtractWorkerError = "worker_error"
)

// extractionOutcomes counts document extraction outcomes so a broken
// extraction worker is visible without grepping per-upload log lines.
// Totals are cumulative since process start, for /metrics.
type extractionOutcomes struct {
	mu     sync.Mutex
	totals map[string]int64
}

var extractionStats = &extractionOutcomes{totals: map[string]int64{}}

func (c *extractionOutcomes) record(outcome string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.totals == nil {
		c.totals = map[string]int64{}
	}
	c.totals[outcome]++
}

// WritePrometheus writes the cumulative extraction outcome totals in
// Prometheus text exposition format.
func WritePrometheus(w io.Writer) { extractionStats.writeProm(w) }

func (c *extractionOutcomes) writeProm(w io.Writer) {
	c.mu.Lock()
	keys := make([]string, 0, len(c.totals))
	vals := make(map[string]int64, len(c.totals))
	for k, n := range c.totals {
		keys = append(keys, k)
		vals[k] = n
	}
	c.mu.Unlock()
	sort.Strings(keys)
	fmt.Fprintln(w, "# HELP dibs_intake_extraction_total Document extraction outcomes by outcome.")
	fmt.Fprintln(w, "# TYPE dibs_intake_extraction_total counter")
	for _, k := range keys {
		fmt.Fprintf(w, "dibs_intake_extraction_total{outcome=%q} %d\n", k, vals[k])
	}
}

// totalsSnapshot returns a copy of the cumulative outcome totals, for tests.
func (c *extractionOutcomes) totalsSnapshot() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(c.totals))
	for k, n := range c.totals {
		out[k] = n
	}
	return out
}
