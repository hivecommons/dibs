package intake

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// resetExtractionStats isolates this file's counter assertions from the
// other tests in the package: these tests are sequential (parallel tests are
// only released once every sequential test has finished), so nothing else
// records while one of them runs.
func resetExtractionStats(t *testing.T) {
	t.Helper()
	extractionStats = &outcomeCounter{totals: map[string]int64{}}
}

// resetTranscriptionStats does the same for the transcription counter.
func resetTranscriptionStats(t *testing.T) {
	t.Helper()
	transcriptionStats = &outcomeCounter{totals: map[string]int64{}}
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
	extractionStats = &outcomeCounter{totals: map[string]int64{
		outcomeExtractOK: 1, outcomeExtractUnparsable: 2, outcomeExtractWorkerError: 3,
	}}
	resetTranscriptionStats(t)
	want := "# HELP dibs_intake_extraction_total Document extraction outcomes by outcome.\n" +
		"# TYPE dibs_intake_extraction_total counter\n" +
		`dibs_intake_extraction_total{outcome="ok"} 1` + "\n" +
		`dibs_intake_extraction_total{outcome="unparsable"} 2` + "\n" +
		`dibs_intake_extraction_total{outcome="worker_error"} 3` + "\n" +
		"# HELP dibs_intake_transcription_total Audio transcription outcomes by outcome.\n" +
		"# TYPE dibs_intake_transcription_total counter\n"
	var b bytes.Buffer
	WritePrometheus(&b)
	if b.String() != want {
		t.Fatalf("WritePrometheus =\n%s\nwant\n%s", b.String(), want)
	}
	// A zero-value counter initializes its totals on first record.
	c := &outcomeCounter{}
	c.record(outcomeExtractOK)
	if got := c.totalsSnapshot(); !maps.Equal(got, map[string]int64{outcomeExtractOK: 1}) {
		t.Fatalf("zero-value record = %v, want one ok", got)
	}
}

// TestTranscriptionOutcomesClassification pins how a transcription attempt
// is classified: a non-2xx from the speech-to-text service is an
// upstream_error whichever body it carries, a transport failure to reach it
// is a transport_error, a 2xx body that is not JSON is unparsable, and a
// clean transcript is ok (hivecommons/dibs#903).
func TestTranscriptionOutcomesClassification(t *testing.T) {
	resetTranscriptionStats(t)
	resetExtractionStats(t)

	// ok.
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"hello"}`))
	})
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err != nil {
		t.Fatalf("ok sample: %v", err)
	}
	// upstream_error: a 401 (an expired DIBS_STT_KEY) with a JSON body.
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"message":"bad key"}}`))
	})
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("upstream_error sample: want an error")
	}
	// upstream_error too: a non-2xx whose body is not JSON (an HTML proxy
	// page) — the upstream still failed, whatever it answered with.
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte("<html>slow down</html>"))
	})
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("upstream_error non-JSON sample: want an error")
	}
	// unparsable: a 2xx body that is not JSON.
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not json"))
	})
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("unparsable sample: want an error")
	}
	// transport_error: the STT server is unreachable.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	t.Setenv("DIBS_STT_URL", url)
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("transport_error sample: want an error")
	}

	assertTranscriptionTotals(t, map[string]int64{
		outcomeTranscribeOK:             1,
		outcomeTranscribeUpstreamError:  2,
		outcomeTranscribeUnparsable:     1,
		outcomeTranscribeTransportError: 1,
	})
	assertExtractionTotals(t, map[string]int64{})
}

// TestTranscriptionOutcomeCanceledNotCounted: a client that disconnects
// before the request is sent is neither an upstream nor a transport
// failure, matching the extraction worker, which also skips canceled
// requests.
func TestTranscriptionOutcomeCanceledNotCounted(t *testing.T) {
	resetTranscriptionStats(t)
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := TranscribeWithContext(ctx, "idea.wav", "audio/wav", []byte(wavHeader)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	assertTranscriptionTotals(t, map[string]int64{})
}

// TestTranscriptionNotConfiguredNotCounted: with no DIBS_STT_URL the audio
// path is disabled by configuration (POST /api/intake/config reports
// audio:false), not broken by an outage, so nothing is counted.
func TestTranscriptionNotConfiguredNotCounted(t *testing.T) {
	resetTranscriptionStats(t)
	t.Setenv("DIBS_STT_URL", "")
	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("want not-configured error")
	}
	assertTranscriptionTotals(t, map[string]int64{})
}

func TestTranscriptionWritePrometheus(t *testing.T) {
	resetExtractionStats(t)
	transcriptionStats = &outcomeCounter{totals: map[string]int64{
		outcomeTranscribeOK: 1, outcomeTranscribeUpstreamError: 2,
		outcomeTranscribeTransportError: 3, outcomeTranscribeUnparsable: 4,
	}}
	want := "# HELP dibs_intake_extraction_total Document extraction outcomes by outcome.\n" +
		"# TYPE dibs_intake_extraction_total counter\n" +
		"# HELP dibs_intake_transcription_total Audio transcription outcomes by outcome.\n" +
		"# TYPE dibs_intake_transcription_total counter\n" +
		`dibs_intake_transcription_total{outcome="ok"} 1` + "\n" +
		`dibs_intake_transcription_total{outcome="transport_error"} 3` + "\n" +
		`dibs_intake_transcription_total{outcome="unparsable"} 4` + "\n" +
		`dibs_intake_transcription_total{outcome="upstream_error"} 2` + "\n"
	var b bytes.Buffer
	WritePrometheus(&b)
	if b.String() != want {
		t.Fatalf("WritePrometheus =\n%s\nwant\n%s", b.String(), want)
	}
}

// assertTranscriptionTotals is assertExtractionTotals for the transcription
// counter.
func assertTranscriptionTotals(t *testing.T, want map[string]int64) {
	t.Helper()
	if got := transcriptionStats.totalsSnapshot(); !maps.Equal(got, want) {
		t.Fatalf("transcription totals = %v, want %v", got, want)
	}
}
