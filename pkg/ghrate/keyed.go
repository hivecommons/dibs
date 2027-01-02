package ghrate

import (
	"strings"
	"sync"
)

// Keyed holds one Limiter per forge host, so a rate limit observed on one
// forge never pauses reads on another (#927, design D2 in
// docs/forge-and-repo-coverage.md). The zero value is ready to use.
type Keyed struct {
	mu     sync.Mutex
	byHost map[string]*Limiter
}

// For returns the Limiter tracking host (case-insensitive, surrounding
// space ignored); the same host always maps to the same Limiter.
func (k *Keyed) For(host string) *Limiter {
	h := strings.ToLower(strings.TrimSpace(host))
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.byHost == nil {
		k.byHost = make(map[string]*Limiter)
	}
	l := k.byHost[h]
	if l == nil {
		l = &Limiter{}
		k.byHost[h] = l
	}
	return l
}
