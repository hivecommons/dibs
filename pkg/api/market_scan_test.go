package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hivecommons/dibs/pkg/store"
)

// countingStore wraps an IdeaStore and counts the listing calls, so a test
// can pin how many directory scans a public request makes.
type countingStore struct {
	IdeaStore
	listAll, listPublic, listSettled int
}

func (c *countingStore) ListAll() ([]*store.Idea, error) {
	c.listAll++
	return c.IdeaStore.ListAll()
}

func (c *countingStore) ListPublic() ([]*store.Idea, error) {
	c.listPublic++
	return c.IdeaStore.ListPublic()
}

func (c *countingStore) ListSettled() ([]*store.Idea, error) {
	c.listSettled++
	return c.IdeaStore.ListSettled()
}

// TestPublicMarketSurfacesScanTheStoreOnce pins the single-scan contract
// (hivecommons/dibs#892): the board and the ticker each take exactly one
// listing pass — the ticker derives both its entries and the repo tickers
// from the same ListAll — where the ticker used to pay three full
// directory scans (ListPublic, ListSettled, ListAll) and the board two.
func TestPublicMarketSurfacesScanTheStoreOnce(t *testing.T) {
	a, _ := newAPIFixture(t)
	mustCreate(t, a, "alice", "Public idea", store.VisibilityPublic, store.StatusDraft)
	cs := &countingStore{IdeaStore: a.Store}
	a.Store = cs

	rec := httptest.NewRecorder()
	a.HandleTicker(rec, httptest.NewRequest("GET", "/api/ticker", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ticker: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if cs.listAll != 1 || cs.listPublic != 0 || cs.listSettled != 0 {
		t.Fatalf("ticker scans: ListAll=%d ListPublic=%d ListSettled=%d, want 1/0/0", cs.listAll, cs.listPublic, cs.listSettled)
	}

	cs.listAll, cs.listPublic, cs.listSettled = 0, 0, 0
	rec = httptest.NewRecorder()
	a.HandleBoard(rec, httptest.NewRequest("GET", "/api/board", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("board: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if cs.listAll != 1 || cs.listPublic != 0 || cs.listSettled != 0 {
		t.Fatalf("board scans: ListAll=%d ListPublic=%d ListSettled=%d, want 1/0/0", cs.listAll, cs.listPublic, cs.listSettled)
	}
}
