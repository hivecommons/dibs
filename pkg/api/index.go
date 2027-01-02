// Repo value index: the derived "stock price" of a hive-managed repo,
// powering the landing's terminal chart and the repo tickers on the tape.
//
// The index is an explicit weighted composite over aggregate daily activity:
// regular GitHub issues, regular merged PRs, ClankeR-created PRs,
// Dibs-filed idea issues, and ClankeR-merged PRs. The weights and formula
// live in pkg/indexformula and are shared by backfilled GitHub history and
// live Dibs-native idea filing movement.
//
//	index(day) = indexBase + Σ daily composite contributions,
//	then smoothed with a trailing 3-day mean.
//
// Buckets are daily over the last indexDays days; events older than the
// window fold into the base so long-lived repos keep their level.
package api

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hivecommons/dibs/pkg/indexformula"
	"github.com/hivecommons/dibs/pkg/registry"
	"github.com/hivecommons/dibs/pkg/store"
)

// Index derivation constants (see package comment).
const (
	indexBase    = 100.0
	indexDays    = 30
	smoothWindow = 3
)

// repoEvent is one weighted activity event against a repo.
type repoEvent struct {
	at          time.Time
	weight      float64
	count       int
	issuesHuman int
	prsClanker  int
}

func (e repoEvent) barCount() int {
	if e.count > 0 {
		return e.count
	}
	return 1
}

// IndexPoint is one smoothed daily index value.
type IndexPoint struct {
	T     string  `json:"t"` // YYYY-MM-DD (UTC)
	Value float64 `json:"value"`
}

// IndexBar is one day's activity bars for the sub-chart.
type IndexBar struct {
	T           string `json:"t"`
	IssuesHuman int    `json:"issuesHuman"` // non-bot issues, including human Dibs idea filings
	PRsClanker  int    `json:"prsClanker"`  // ClankeR PRs by creation day
}

// RepoIndex is the full chart payload for one repo.
type RepoIndex struct {
	RepoID  string       `json:"repoID"`
	Symbol  string       `json:"symbol"`
	Points  []IndexPoint `json:"points"`
	Bars    []IndexBar   `json:"bars"`
	Current float64      `json:"current"`
	Delta   float64      `json:"delta"` // today vs yesterday
}

// RepoTicker is one listed security on the tape / chip row.
type RepoTicker struct {
	RepoID   string  `json:"repoID"`
	Symbol   string  `json:"symbol"`
	Value    float64 `json:"value"`
	Delta    float64 `json:"delta"`
	Activity int     `json:"activity"` // events in the window — sort key
	// ContributeURL is the hive's public /contribute page, so market
	// surfaces can link straight there (public, hub-fed).
	ContributeURL string `json:"contributeURL,omitempty"`
}

// repoSymbols returns each repo's persisted ticker symbol. The fallback path
// keeps older tests/fakes with zero-value RepoProfiles deterministic, but
// production symbols are assigned and persisted by registry.Registry.
func repoSymbols(repos []registry.RepoProfile) map[string]string {
	byID := map[string]registry.RepoProfile{}
	ids := make([]string, 0, len(repos))
	for _, rp := range repos {
		byID[rp.RepoID] = rp
		ids = append(ids, rp.RepoID)
	}
	sort.Strings(ids)
	taken := map[string]bool{}
	out := map[string]string{}
	for _, id := range ids {
		sym := byID[id].Symbol
		if sym == "" {
			sym = registry.UniqueRepoTickerSymbol(id, func(s string) bool { return taken[s] })
		}
		taken[sym] = true
		out[id] = sym
	}
	return out
}

// repoEvents collects live Dibs-native idea filings from the store.
// Aggregate-only: nothing about any idea's content or visibility leaves
// this function — just timestamps and weights. Quarantined (non-approved)
// settled ideas contribute nothing: the public index describes cleared
// content.
func repoEvents(ideas []*store.Idea, repoID string, coveredIdeas *ideaCoverage) []repoEvent {
	coveredIdeas = coveredIdeas.clone()
	var evs []repoEvent
	for _, idea := range ideas {
		if !idea.ModerationApproved() {
			continue
		}
		if strings.EqualFold(idea.TargetRepo, repoID) && idea.Status == store.StatusSettled {
			settledAt := idea.SettledTime()
			date := settledAt.UTC().Format("2006-01-02")
			if coveredIdeas.covers(date, settledAt) {
				continue
			}
			evs = append(evs, repoEvent{
				at: settledAt, weight: indexformula.Contribution(indexformula.Counts{IdeasFiled: 1}),
				issuesHuman: 1,
			})
		}
	}
	sort.Slice(evs, func(i, j int) bool { return evs[i].at.Before(evs[j].at) })
	return evs
}

type ideaCoverage struct {
	byDate    map[string]int
	total     int
	startDate string
	endDate   string
	fetchedAt time.Time
}

func (c *ideaCoverage) clone() *ideaCoverage {
	if c == nil {
		return nil
	}
	out := *c
	out.byDate = make(map[string]int, len(c.byDate))
	for date, n := range c.byDate {
		out.byDate[date] = n
	}
	return &out
}

func (c *ideaCoverage) covers(date string, at time.Time) bool {
	if c == nil || c.total == 0 || at.After(c.fetchedAt) {
		return false
	}
	if c.byDate[date] > 0 {
		c.byDate[date]--
		c.total--
		return true
	}
	if c.startDate != "" && c.startDate <= date && date <= c.endDate {
		c.total--
		return true
	}
	return false
}

func historyIdeaCoverage(hist RepoHistory, repoID string) *ideaCoverage {
	if hist == nil {
		return nil
	}
	h, ok := hist.Get(repoID)
	if !ok || len(h.Days) == 0 {
		return nil
	}
	out := &ideaCoverage{byDate: map[string]int{}, startDate: h.Days[0].Date, endDate: h.Days[len(h.Days)-1].Date, fetchedAt: h.FetchedAt}
	for _, d := range h.Days {
		if d.IdeasFiled > 0 {
			out.byDate[d.Date] += d.IdeasFiled
			out.total += d.IdeasFiled
		}
	}
	return out
}

func combinedRepoEvents(ideas []*store.Idea, hist RepoHistory, repoID string) []repoEvent {
	evs := append(repoEvents(ideas, repoID, historyIdeaCoverage(hist, repoID)), historyEvents(hist, repoID)...)
	sort.Slice(evs, func(i, j int) bool { return evs[i].at.Before(evs[j].at) })
	return evs
}

// historyEvents converts backfilled GitHub activity into weighted composite
// events using the same formula as live Dibs-native movement.
func historyEvents(hist RepoHistory, repoID string) []repoEvent {
	if hist == nil {
		return nil
	}
	h, ok := hist.Get(repoID)
	if !ok {
		return nil
	}
	evs := make([]repoEvent, 0, len(h.Days)*2)
	for _, d := range h.Days {
		at, err := time.Parse("2006-01-02", d.Date)
		if err != nil {
			continue
		}
		issueCounts := indexformula.Counts{RegularIssuesCreated: d.RegularIssuesCreated, IdeasFiled: d.IdeasFiled}
		if w := indexformula.Contribution(issueCounts); w != 0 {
			evs = append(evs, repoEvent{at: at, weight: w, count: indexformula.Activity(issueCounts), issuesHuman: d.IssuesHuman})
		}
		prCounts := indexformula.Counts{
			RegularPRsMerged:  d.MergedPRs,
			ClankerPRsCreated: d.ClankerPRsCreated,
			ClankerPRsMerged:  d.ClankerPRsMerged,
		}
		if w := indexformula.Contribution(prCounts); w != 0 || d.PRsClanker != 0 {
			count := indexformula.Activity(prCounts)
			if d.PRsClanker > count {
				count = d.PRsClanker
			}
			evs = append(evs, repoEvent{at: at, weight: w, count: count, prsClanker: d.PRsClanker})
		}
	}
	return evs
}

// buildIndex turns events into the smoothed daily series ending at now.
// Pure function of its inputs — the determinism the chart tests pin down.
func buildIndex(evs []repoEvent, now time.Time) ([]IndexPoint, []IndexBar, float64, float64, int) {
	day := now.UTC().Truncate(24 * time.Hour)
	start := day.AddDate(0, 0, -(indexDays - 1))

	// Events before the window fold into the base level; events inside it
	// land in their day's bucket.
	base := indexBase
	daily := make([]float64, indexDays)
	bars := make([]IndexBar, indexDays)
	activity := 0
	for i := range bars {
		bars[i].T = start.AddDate(0, 0, i).Format("2006-01-02")
	}
	for _, e := range evs {
		d := e.at.UTC().Truncate(24 * time.Hour)
		switch {
		case d.Before(start):
			base += e.weight
		case !d.After(day):
			i := int(d.Sub(start).Hours() / 24)
			daily[i] += e.weight
			activity += e.barCount()
			bars[i].IssuesHuman += e.issuesHuman
			bars[i].PRsClanker += e.prsClanker
		}
	}

	// Cumulative raw series, then a trailing-mean smooth.
	raw := make([]float64, indexDays)
	sum := base
	for i := range raw {
		sum += daily[i]
		raw[i] = sum
	}
	points := make([]IndexPoint, indexDays)
	for i := range points {
		lo := i - (smoothWindow - 1)
		if lo < 0 {
			lo = 0
		}
		s := 0.0
		for j := lo; j <= i; j++ {
			s += raw[j]
		}
		points[i] = IndexPoint{
			T:     bars[i].T,
			Value: round1(s / float64(i-lo+1)),
		}
	}
	current := points[indexDays-1].Value
	delta := round1(current - points[indexDays-2].Value)
	return points, bars, current, delta, activity
}

func round1(f float64) float64 {
	if f < 0 {
		return -round1(-f)
	}
	return float64(int64(f*10+0.5)) / 10
}

// repoTickers computes every registered repo's ticker, most active first
// (ties: RepoID asc) so the chart can default to the busiest market. The
// caller supplies the ideas the tickers are derived from, so a request
// that needs both the tape entries and the repo tickers scans the store
// once instead of once per derived view (hivecommons/dibs#892).
func (a *API) repoTickers(ideas []*store.Idea) []RepoTicker {
	repos := a.Registry.List(false)
	syms := repoSymbols(repos)
	now := timeNow()
	out := make([]RepoTicker, 0, len(repos))
	for _, rp := range repos {
		evs := combinedRepoEvents(ideas, a.History, rp.RepoID)
		_, _, current, delta, activity := buildIndex(evs, now)
		out = append(out, RepoTicker{
			RepoID: rp.RepoID, Symbol: syms[rp.RepoID],
			Value: current, Delta: delta, Activity: activity,
			ContributeURL: rp.ContributeURL,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Activity != out[j].Activity {
			return out[i].Activity > out[j].Activity
		}
		return out[i].RepoID < out[j].RepoID
	})
	return out
}

// HandleRepoIndex serves GET /api/repos/{org}/{repo}/index — the chart
// series for one listed repo. Public: aggregate numbers only. A repo whose
// self-registration is not approved is not a listed repo (#928).
func (a *API) HandleRepoIndex(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	rp, err := a.Registry.Get(repoID)
	if err != nil || !rp.Listed() {
		if err != nil && !errors.Is(err, registry.ErrNotFound) {
			internalError(w, r, err)
			return
		}
		writeError(w, http.StatusNotFound, "repo not found")
		return
	}
	// Registry lookup is case-insensitive; events and symbols are keyed by
	// the registered spelling.
	repoID = rp.RepoID
	ideas, err := a.Store.ListAll()
	if err != nil {
		internalError(w, r, err)
		return
	}
	evs := combinedRepoEvents(ideas, a.History, repoID)
	points, bars, current, delta, _ := buildIndex(evs, timeNow())
	syms := repoSymbols(a.Registry.List(false))
	writeJSON(w, http.StatusOK, RepoIndex{
		RepoID: repoID, Symbol: syms[repoID],
		Points: points, Bars: bars, Current: current, Delta: delta,
	})
}
