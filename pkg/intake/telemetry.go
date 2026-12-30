package intake

import (
	"fmt"
	"io"
	"sort"
	"sync"
)

// Fixed extraction outcome labels: the only values ever used as counter
// keys, so the counter stays bounded (no per-file or per-extension labels).
// They separate a document the worker could not parse (a user error,
// answered 400) from the worker itself failing (timeout, memory budget,
// broken binary), which the 400 alone cannot show (hivecommons/dibs#821).
const (
	outcomeExtractOK          = "ok"
	outcomeExtractUnparsable  = "unparsable"
	outcomeExtractWorkerError = "worker_error"
)

// Fixed transcription outcome labels, same bounded-label rule as the
// extraction outcomes (hivecommons/dibs#903). They separate the
// speech-to-text upstream answering failure (an expired DIBS_STT_KEY
// answering 401 to everything, quota exhaustion answering 429, an upstream
// 5xx — answered 502) from the transport failing to reach it at all
// (answered 500) and from a 2xx body that is not JSON (also answered 500),
// which the status codes alone cannot show: the 502s drown in the generic
// DibsHigh5xxRatio alert on a low-volume audio path.
const (
	outcomeTranscribeOK             = "ok"
	outcomeTranscribeUpstreamError  = "upstream_error"
	outcomeTranscribeTransportError = "transport_error"
	outcomeTranscribeUnparsable     = "unparsable"
)

// outcomeCounter counts one intake stage's outcomes so a broken extraction
// worker or speech-to-text upstream is visible without grepping per-upload
// log lines. Totals are cumulative since process start, for /metrics.
type outcomeCounter struct {
	mu     sync.Mutex
	totals map[string]int64
}

var (
	extractionStats    = &outcomeCounter{totals: map[string]int64{}}
	transcriptionStats = &outcomeCounter{totals: map[string]int64{}}
)

func (c *outcomeCounter) record(outcome string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.totals == nil {
		c.totals = map[string]int64{}
	}
	c.totals[outcome]++
}

// WritePrometheus writes the cumulative intake outcome totals — document
// extraction and audio transcription — in Prometheus text exposition
// format.
func WritePrometheus(w io.Writer) {
	extractionStats.writeProm(w, "dibs_intake_extraction_total", "Document extraction outcomes by outcome.")
	transcriptionStats.writeProm(w, "dibs_intake_transcription_total", "Audio transcription outcomes by outcome.")
}

func (c *outcomeCounter) writeProm(w io.Writer, name, help string) {
	c.mu.Lock()
	keys := make([]string, 0, len(c.totals))
	vals := make(map[string]int64, len(c.totals))
	for k, n := range c.totals {
		keys = append(keys, k)
		vals[k] = n
	}
	c.mu.Unlock()
	sort.Strings(keys)
	fmt.Fprintf(w, "# HELP %s %s\n", name, help)
	fmt.Fprintf(w, "# TYPE %s counter\n", name)
	for _, k := range keys {
		fmt.Fprintf(w, "%s{outcome=%q} %d\n", name, k, vals[k])
	}
}

// totalsSnapshot returns a copy of the cumulative outcome totals, for tests.
func (c *outcomeCounter) totalsSnapshot() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int64, len(c.totals))
	for k, n := range c.totals {
		out[k] = n
	}
	return out
}
