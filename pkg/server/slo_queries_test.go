package server

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// runbooks/slo.md gives PromQL for measuring each SLI from /metrics. Like the
// alert rules, those queries name metrics, labels and label values that
// nothing else ties to what /metrics emits, so a rename would leave the SLO
// doc measuring nothing.

const sloPath = "../../runbooks/slo.md"

var fencedBlockRe = regexp.MustCompile("(?s)```[a-z]*\n(.*?)```")

func sloQueries(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(sloPath)
	if err != nil {
		t.Fatalf("read %s: %v", sloPath, err)
	}
	var out []string
	for _, m := range fencedBlockRe.FindAllStringSubmatch(string(raw), -1) {
		if selectorRe.MatchString(m[1]) && !strings.Contains(m[1], "kubectl") {
			out = append(out, m[1])
		}
	}
	return out
}

func TestSLOQueriesSelectEmittedMetrics(t *testing.T) {
	ex := scrapeAllFamilies(t)
	queries := sloQueries(t)
	if len(queries) == 0 {
		t.Fatalf("no PromQL blocks found in %s", sloPath)
	}
	for _, q := range queries {
		for _, sel := range selectorRe.FindAllStringSubmatch(q, -1) {
			name, matchers := sel[1], sel[2]
			labels, ok := ex[name]
			if !ok {
				t.Errorf("%s selects %s, which /metrics never emits", sloPath, name)
				continue
			}
			for _, m := range matcherRe.FindAllStringSubmatch(matchers, -1) {
				label, op, value := m[1], m[2], m[3]
				values, ok := labels[label]
				if !ok {
					t.Errorf("%s: %s has no label %q (emitted: %v)", sloPath, name, label, keys(labels))
					continue
				}
				switch op {
				case "=", "!=":
					if !values[value] {
						t.Errorf("%s: %s{%s%s%q}: value never emitted (seen: %v)", sloPath, name, label, op, value, keys(values))
					}
				case "=~":
					re, err := regexp.Compile("^(?:" + value + ")$")
					if err != nil {
						t.Errorf("%s: %s{%s=~%q}: %v", sloPath, name, label, value, err)
						continue
					}
					matched := false
					for v := range values {
						matched = matched || re.MatchString(v)
					}
					if !matched {
						t.Errorf("%s: %s{%s=~%q} matches no emitted value (seen: %v)", sloPath, name, label, value, keys(values))
					}
				}
			}
		}
		for _, bc := range byClauseRe.FindAllStringSubmatch(q, -1) {
			for _, by := range splitLabelList(bc[1]) {
				for _, sel := range selectorRe.FindAllStringSubmatch(q, -1) {
					if _, ok := ex[sel[1]][by]; !ok && ex[sel[1]] != nil {
						t.Errorf("%s: aggregates by %q but %s has no such label", sloPath, by, sel[1])
					}
				}
			}
		}
	}
}

// Every SLI in the table that names a /metrics source must have a query in
// the doc, so the objective can be checked without scraping logs.
func TestSLOLatencyMeasurableFromMetrics(t *testing.T) {
	joined := strings.Join(sloQueries(t), "\n")
	for _, want := range []string{
		"dibs_http_requests_total",
		"dibs_http_request_duration_seconds_sum",
		"dibs_http_request_duration_seconds_count",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("%s has no PromQL query selecting %s", sloPath, want)
		}
	}
}
