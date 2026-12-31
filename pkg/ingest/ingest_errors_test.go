package ingest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

type listErrSource struct{ err error }

func (s listErrSource) List(context.Context, time.Time) ([]Item, error) { return nil, s.err }

func TestRunOnceListError(t *testing.T) {
	boom := errors.New("list failed")
	in := newTestIngester(t, listErrSource{err: boom}, &recordSink{})
	if _, err := in.RunOnce(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want list error", err)
	}
}

func TestRunOnceSubmitErrorKeepsItemUnseen(t *testing.T) {
	boom := errors.New("sink down")
	src := &fakeSource{items: []Item{fakeItem{id: "a", when: testNow.Add(-time.Hour)}}}
	in := newTestIngester(t, src, &recordSink{err: boom})
	res, err := in.RunOnce(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want sink error", err)
	}
	if res.Submitted != 0 {
		t.Fatalf("submitted = %d, want 0", res.Submitted)
	}
	cur, err := LoadCursor(in.CursorPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cur.Seen["a"]; ok {
		t.Fatal("failed submission was recorded as seen; it would never be retried")
	}
}

func TestRunOnceSubmitSaveError(t *testing.T) {
	src := &fakeSource{items: []Item{fakeItem{id: "a", when: testNow.Add(-time.Hour)}}}
	in := newTestIngester(t, src, &recordSink{})
	src.onList = func() { _ = os.MkdirAll(in.CursorPath, 0o700) }
	if _, err := in.RunOnce(context.Background()); err == nil {
		t.Fatal("unwritable cursor after submit: want error")
	}
}
