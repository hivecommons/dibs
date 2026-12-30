package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hivecommons/dibs/pkg/auth"
	"github.com/hivecommons/dibs/pkg/registry"
)

// Parity checks between the recorded hub responses and what Dibs decodes.
// If the hub renames or drops a field, re-recording the fixtures makes these
// fail instead of Dibs silently decoding zero values.
//
// The key sets below state the producer's contract explicitly
// (hivecommons/hive: dibsRepoEntry in src/pkg/hub/saas_hives_api.go,
// handleSaaSWhoami in src/pkg/hub/saas_auth.go) rather than deriving it from
// Dibs' own structs. RepoProfile and Identity also decode Dibs-local fields
// (symbol, topics, acceptingIdeas, appetite, passedIdeas; admin) that the hub
// must never send: a hub-fed acceptingIdeas would flip a repo's ideas opt-in
// and a hub-fed admin flag would grant it, both silently, so a key outside
// these sets fails the gate instead of decoding into local state.

// hubRepoKeys are every key the hub may send in a feed entry.
// hubRepoRequired are the ones the hub always sends non-empty; description
// and contributeURL are omitempty on the hub (contributeURL is empty when a
// hive has no public base; Dibs fills empty descriptions itself).
var (
	hubRepoKeys     = []string{"repoID", "hiveID", "owner", "description", "contributeURL"}
	hubRepoRequired = []string{"repoID", "hiveID", "owner"}
)

// hubWhoamiKeys are every key the hub sends in a whoami response; the
// producer marshals a fixed map, so all four are always present, and only
// username is guaranteed non-empty.
var hubWhoamiKeys = []string{"username", "display_name", "email", "avatar_url"}

func keySet(keys []string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	return m
}

func jsonFields(t reflect.Type) map[string]bool {
	m := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			m[name] = true
		}
	}
	return m
}

func TestFixtures_KeysMatchHubContract(t *testing.T) {
	var repos []map[string]any
	raw, err := os.ReadFile("testdata/dibs-repos.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &repos); err != nil || len(repos) == 0 {
		t.Fatalf("repos fixture: %v (%d entries)", err, len(repos))
	}
	known := keySet(hubRepoKeys)
	for _, r := range repos {
		for k := range r {
			if !known[k] {
				t.Errorf("hub sends repo key %q outside the hub contract; if the hub grew it, decode it in RepoProfile deliberately and add it to hubRepoKeys", k)
			}
		}
		for _, k := range hubRepoRequired {
			if s, _ := r[k].(string); s == "" {
				t.Errorf("hub repo %v lacks %q", r["repoID"], k)
			}
		}
	}
	// The mirror check: every hub-fed key must still decode. If Dibs renames
	// or drops a struct field, this fails instead of the hub's value silently
	// decoding to a zero value.
	decodable := jsonFields(reflect.TypeOf(registry.RepoProfile{}))
	for _, k := range hubRepoKeys {
		if !decodable[k] {
			t.Errorf("hub feeds repo key %q that registry.RepoProfile does not decode", k)
		}
	}

	var who map[string]any
	raw, err = os.ReadFile("testdata/whoami.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &who); err != nil {
		t.Fatal(err)
	}
	knownID := keySet(hubWhoamiKeys)
	for k := range who {
		if !knownID[k] {
			t.Errorf("hub sends whoami key %q outside the hub contract; if the hub grew it, decode it in Identity deliberately and add it to hubWhoamiKeys", k)
		}
	}
	for _, k := range hubWhoamiKeys {
		if _, ok := who[k]; !ok {
			t.Errorf("whoami fixture lacks %q", k)
		}
	}
	if who["username"] == nil || who["username"] == "" {
		t.Error("whoami fixture has no username")
	}
	decodableID := jsonFields(reflect.TypeOf(auth.Identity{}))
	for _, k := range hubWhoamiKeys {
		if !decodableID[k] {
			t.Errorf("hub feeds whoami key %q that auth.Identity does not decode", k)
		}
	}
}

// TestFixtures_Anonymised keeps the recording workflow's anonymisation rule
// (#835: no real user, email, avatar or hive names in the repository)
// structural on the whoami side, where the personal fields live:
// hack/record-hub-fixtures.sh rewrites email, display_name and avatar_url to
// placeholders as it records, and this fails a recording that bypassed the
// script. The repos feed cannot carry personal fields at all —
// TestFixtures_KeysMatchHubContract rejects every key outside the five
// contract keys.
func TestFixtures_Anonymised(t *testing.T) {
	raw, err := os.ReadFile("testdata/whoami.json")
	if err != nil {
		t.Fatal(err)
	}
	var who map[string]any
	if err := json.Unmarshal(raw, &who); err != nil {
		t.Fatal(err)
	}
	if email, _ := who["email"].(string); email != "" && !strings.HasSuffix(email, "@example.com") {
		t.Errorf("whoami email %q is not an @example.com placeholder; real addresses must not land in the repo", email)
	}
	if av, _ := who["avatar_url"].(string); strings.Contains(av, "githubusercontent.com") {
		t.Errorf("whoami avatar_url %q looks like a real GitHub avatar CDN URL; rewrite it to a placeholder", av)
	}
}

func TestFixtures_DecodeThroughClients(t *testing.T) {
	whoami, err := os.ReadFile("testdata/whoami.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case auth.WhoAmIPath:
			_, _ = w.Write(whoami)
		case registry.ReposPath:
			_, _ = w.Write(reposFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	id, err := (&auth.HTTPHubClient{BaseURL: srv.URL, Client: srv.Client()}).WhoAmI(context.Background(), "x")
	if err != nil {
		t.Fatalf("WhoAmI: %v", err)
	}
	repos, err := (&registry.HTTPHubClient{BaseURL: srv.URL, Client: srv.Client(), GitHubAPI: srv.URL}).ListRepos(context.Background())
	if err != nil {
		t.Fatalf("ListRepos: %v", err)
	}
	if len(repos) == 0 {
		t.Fatal("no repos decoded")
	}
	for _, rp := range repos {
		if rp.RepoID == "" || rp.HiveID == "" || rp.Owner == "" {
			t.Errorf("decoded repo has zero always-sent hub field: %+v", rp)
		}
	}
	if id.Username == "" {
		t.Fatal("whoami decoded no username")
	}
	// The hub derives the feed owner and the whoami username through the same
	// stable-key normalization, so a repo owned by the session user carries
	// the whoami username byte-for-byte. Dibs' own "your repos" match is
	// case-insensitive (pkg/api matches rp.Owner with strings.EqualFold), so
	// a divergence would still pair the repos here while breaking the byte
	// identity the hub guarantees. Entries owned by other users say nothing
	// about this session, so only the matching entries are pinned.
	for _, rp := range repos {
		if strings.EqualFold(rp.Owner, id.Username) && rp.Owner != id.Username {
			t.Errorf("repo %s owner %q differs from whoami username %q: the hub normalizes both through the same stable-key pass, so they must be byte-identical", rp.RepoID, rp.Owner, id.Username)
		}
	}
}
