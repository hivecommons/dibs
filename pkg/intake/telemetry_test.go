package intake

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"testing"
	"time"
)

// resetExtractionStats isolates this file's counter assertions from the
// other tests in the package: these tests are sequential (parallel tests are
// only released once every sequential test has finished), so nothing else
// records while one of them runs.
func resetExtractionStats(t *testing.T) {
	t.Helper()
	extractionStats = &extractionOutcomes{totals: map[string]int64{}}
}

func assertExtractionTotals(t *testing.T, want map[string]int64) {
	t.Helper()
	if got := extractionStats.totalsSnapshot(); !maps.Equal(got, want) {
		t.Fatalf("extraction totals = %v, want %v", got, want)
	}
}

// TestExtractionOutcomesWorkerClassification pins how a finished worker run
// is classified: exit status 1 is the document (unparsable), any other
// worker-side failure is the worker, and a clean run is ok.
func TestExtractionOutcomesWorkerClassification(t *testing.T) {
	resetExtractionStats(t)
	useTestWorker(t)
	t.Setenv("DIBS_INTAKE_MAX_MB", "1")

	if _, err := extractInWorker(context.Background(), *extractWorkerExe.Load(), ".txt", []byte("plain idea")); err != nil {
		t.Fatalf("clean run: %v", err)
	}
	if _, err := extractInWorker(context.Background(), *extractWorkerExe.Load(), ".xyz", []byte("x")); err == nil {
		t.Fatal("unsupported extension: want extraction error")
	}
	for _, mode := range []string{"exit", "flood"} {
		if _, err := extractInWorker(context.Background(), *extractWorkerExe.Load(), ".txt", testWorkerInput(mode)); err == nil {
			t.Fatalf("%s mode: want extraction error", mode)
		}
	}
	assertExtractionTotals(t, map[string]int64{
		outcomeExtractOK:          1,
		outcomeExtractUnparsable:  1,
		outcomeExtractWorkerError: 2,
	})
}

// TestExtractionOutcomeWorkerTimeout: the 30s worker budget expiring is a
// worker failure, not a document failure.
func TestExtractionOutcomeWorkerTimeout(t *testing.T) {
	resetExtractionStats(t)
	useTestWorker(t)
	old := workerTimeout
	workerTimeout = 300 * time.Millisecond
	t.Cleanup(func() { workerTimeout = old })
	if _, err := extractInWorker(context.Background(), *extractWorkerExe.Load(), ".txt", testWorkerInput("hang")); err == nil {
		t.Fatal("hanging worker: want extraction error")
	}
	assertExtractionTotals(t, map[string]int64{outcomeExtractWorkerError: 1})
}

// TestExtractionOutcomeWorkerStartFailure: a worker binary that cannot even
// start (a broken rollout) counts as a worker error.
func TestExtractionOutcomeWorkerStartFailure(t *testing.T) {
	resetExtractionStats(t)
	if _, err := extractInWorker(context.Background(), "/nonexistent/dibs-worker", ".txt", []byte("x")); err == nil {
		t.Fatal("nonexistent worker: want extraction error")
	}
	assertExtractionTotals(t, map[string]int64{outcomeExtractWorkerError: 1})
}

// TestExtractionOutcomeCanceledNotCounted: a client that disconnects
// mid-extraction is neither a bad document nor a broken worker, matching the
// WARN log, which also skips canceled requests.
func TestExtractionOutcomeCanceledNotCounted(t *testing.T) {
	resetExtractionStats(t)
	useTestWorker(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	if _, err := extractInWorker(ctx, *extractWorkerExe.Load(), ".txt", testWorkerInput("hang")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	assertExtractionTotals(t, map[string]int64{})
}

// TestExtractionOutcomeBusyNotCounted: a busy worker is answered 503 and so
// already reaches the 5xx alert; it is not an extraction outcome.
func TestExtractionOutcomeBusyNotCounted(t *testing.T) {
	resetExtractionStats(t)
	workerSlots <- struct{}{}
	defer func() { <-workerSlots }()
	old := workerSlotWait
	workerSlotWait = 20 * time.Millisecond
	t.Cleanup(func() { workerSlotWait = old })
	if _, err := extractInWorker(context.Background(), "/nonexistent/dibs-worker", ".txt", []byte("x")); !errors.Is(err, ErrWorkerBusy) {
		t.Fatalf("err = %v, want ErrWorkerBusy", err)
	}
	assertExtractionTotals(t, map[string]int64{})
}

// TestExtractionOutcomesInProcess: without a worker, extraction errors are
// document failures (there is no worker to break) and successes are ok.
func TestExtractionOutcomesInProcess(t *testing.T) {
	resetExtractionStats(t)
	SetExtractWorker("")
	resp, err := ProcessWithContext(context.Background(), "idea.txt", "text/plain", []byte("# Idea\nbody"))
	if err != nil || resp.Text != "# Idea\nbody" {
		t.Fatalf("text upload = %+v, %v; want the text back", resp, err)
	}
	if _, err := ProcessWithContext(context.Background(), "idea.pdf", "application/pdf", []byte("%PDF-1.4\ngarbage")); err == nil {
		t.Fatal("garbage PDF: want extraction error")
	}
	assertExtractionTotals(t, map[string]int64{
		outcomeExtractOK:         1,
		outcomeExtractUnparsable: 1,
	})
}

func TestExtractionWritePrometheus(t *testing.T) {
	extractionStats = &extractionOutcomes{totals: map[string]int64{
		outcomeExtractOK: 1, outcomeExtractUnparsable: 2, outcomeExtractWorkerError: 3,
	}}
	want := "# HELP dibs_intake_extraction_total Document extraction outcomes by outcome.\n" +
		"# TYPE dibs_intake_extraction_total counter\n" +
		`dibs_intake_extraction_total{outcome="ok"} 1` + "\n" +
		`dibs_intake_extraction_total{outcome="unparsable"} 2` + "\n" +
		`dibs_intake_extraction_total{outcome="worker_error"} 3` + "\n"
	var b bytes.Buffer
	WritePrometheus(&b)
	if b.String() != want {
		t.Fatalf("WritePrometheus =\n%s\nwant\n%s", b.String(), want)
	}
	// A zero-value counter initializes its totals on first record.
	c := &extractionOutcomes{}
	c.record(outcomeExtractOK)
	if got := c.totalsSnapshot(); !maps.Equal(got, map[string]int64{outcomeExtractOK: 1}) {
		t.Fatalf("zero-value record = %v, want one ok", got)
	}
}
