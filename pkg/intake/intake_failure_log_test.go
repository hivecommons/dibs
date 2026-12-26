package intake

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// A failed extraction is answered 400, so the log line is the only signal.
func TestExtractWorkerFailureLogsCauseWithoutDocumentText(t *testing.T) {
	useTestWorker(t)
	logs := captureLogs(t)

	if _, err := ProcessWithContext(context.Background(), "idea.txt", "text/plain", testWorkerInput("exit")); err == nil {
		t.Fatal("ProcessWithContext succeeded, want extraction failure")
	}

	r, ok := logs.find("intake extraction worker failed")
	if !ok {
		t.Fatalf("no worker failure record; got %+v", logs.records)
	}
	if got := recordAttr(r, "ext"); got != ".txt" {
		t.Fatalf("ext attr = %q, want .txt", got)
	}
	if got := recordAttr(r, "err"); got != "exit status 3" {
		t.Fatalf("err attr = %q, want only the exit status", got)
	}
	if got := recordAttr(r, "timed_out"); got != "false" {
		t.Fatalf("timed_out attr = %q, want false", got)
	}
}

func TestTranscriptionUpstreamErrorLogsStatus(t *testing.T) {
	sttServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"secret upstream detail"}`))
	})
	logs := captureLogs(t)

	if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
		t.Fatal("TranscribeWithContext succeeded, want upstream failure")
	}

	r, ok := logs.find("intake transcription upstream error")
	if !ok {
		t.Fatalf("no upstream error record; got %+v", logs.records)
	}
	if got := recordAttr(r, "status"); got != "401" {
		t.Fatalf("status attr = %q, want 401", got)
	}
	r.Attrs(func(a slog.Attr) bool {
		if strings.Contains(a.Value.String(), "secret upstream detail") {
			t.Fatalf("upstream body leaked into log attr %q", a.Key)
		}
		return true
	})
}

// A proxy or gateway in front of the STT service can answer with a
// non-JSON body; the failure must still be logged.
func TestTranscriptionUpstreamErrorLogsStatusForNonJSONBody(t *testing.T) {
	for name, body := range map[string]string{
		"html":  "<html><body>401 Unauthorized secret upstream detail</body></html>",
		"text":  "Unauthorized secret upstream detail",
		"empty": "",
	} {
		t.Run(name, func(t *testing.T) {
			sttServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				w.Write([]byte(body))
			})
			logs := captureLogs(t)

			if _, err := TranscribeWithContext(context.Background(), "idea.wav", "audio/wav", []byte(wavHeader)); err == nil {
				t.Fatal("TranscribeWithContext succeeded, want upstream failure")
			}

			r, ok := logs.find("intake transcription upstream error")
			if !ok {
				t.Fatalf("no upstream error record; got %+v", logs.records)
			}
			if got := recordAttr(r, "status"); got != "401" {
				t.Fatalf("status attr = %q, want 401", got)
			}
			r.Attrs(func(a slog.Attr) bool {
				if strings.Contains(a.Value.String(), "secret upstream detail") {
					t.Fatalf("upstream body leaked into log attr %q", a.Key)
				}
				return true
			})
		})
	}
}
