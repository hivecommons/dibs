package ghrate

import (
	"testing"
	"time"
)

// TestKeyedFor pins the host keying: one Limiter per host, the same Limiter
// for the same host in any spelling, and the zero value ready to use.
func TestKeyedFor(t *testing.T) {
	var k Keyed
	a := k.For("github.com")
	if a == nil {
		t.Fatal("For returned a nil Limiter")
	}
	if b := k.For("github.com"); b != a {
		t.Fatal("the same host must map to the same Limiter")
	}
	if c := k.For(" GitHub.COM "); c != a {
		t.Fatal("the host key must be case- and space-insensitive")
	}
	if d := k.For("www.github.com"); d == a {
		t.Fatal("www is a distinct host key here; callers normalize before keying")
	}
	if e := k.For("codeberg.org"); e == a {
		t.Fatal("different hosts must map to different Limiters")
	}
}

// TestKeyedIsolation pins why the keying exists: a back-off observed on one
// forge's host never pauses reads on another.
func TestKeyedIsolation(t *testing.T) {
	var k Keyed
	now := time.Unix(1_700_000_000, 0)
	gh := k.For("github.com")
	gh.Now = func() time.Time { return now }
	gh.Observe(resp(429))
	if !gh.Wait() {
		t.Fatal("github.com must wait after a limited response")
	}
	if cb := k.For("codeberg.org"); cb.Wait() {
		t.Fatal("a github.com limit must not pause another forge's reads")
	}
}
