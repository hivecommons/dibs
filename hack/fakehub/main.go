// Command fakehub is a tiny dev-only stand-in for the hive hub, implementing
// the two endpoints Dibs consumes:
//
//	GET /api/saas/whoami        — any non-empty hive_hub_user cookie → the dev user;
//	                              an Authorization bearer token names the user the
//	                              same way (parity with the hub's GitHub-token path)
//	GET /api/saas/dibs/repos  — the repo feed fixture (testdata/dibs-repos.json)
//
// Usage:
//
//	go run ./hack/fakehub               # listens on :9999
//	HUB_URL=http://127.0.0.1:9999 DATA_DIR=./data go run ./cmd/dibs
//	curl -H 'Cookie: hive_hub_user=dev' http://127.0.0.1:8080/api/me
//	curl -H 'Authorization: Bearer dev' http://127.0.0.1:8080/api/me
package main

import (
	_ "embed"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
)

func main() {
	addr := os.Getenv("FAKEHUB_ADDR")
	if addr == "" {
		addr = ":9999"
	}
	log.Printf("fakehub listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, newHandler()))
}

// reposFixture is the hub feed, recorded from a real hub build (see
// testdata/README.md).
//
//go:embed testdata/dibs-repos.json
var reposFixture []byte

// newHandler builds the fakehub mux. It is split from main so tests can
// drive it through httptest against the real pkg/auth and pkg/registry hub
// clients, keeping fakehub's response shapes in step with what Dibs decodes.
func newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/saas/whoami", func(w http.ResponseWriter, r *http.Request) {
		user := ""
		if c, err := r.Cookie("hive_hub_user"); err == nil {
			user = c.Value
		}
		if user == "" {
			// Bearer parity with the real hub (which accepts GitHub tokens):
			// the token value itself names the dev user.
			if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
				user = strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
			}
		}
		if user == "" {
			http.Error(w, `{"error":"not authenticated"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"username":     user,
			"display_name": "Dev " + user,
			"email":        user + "@example.com",
			"avatar_url":   "https://github.com/" + user + ".png",
		})
	})
	mux.HandleFunc("GET /api/saas/dibs/repos", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reposFixture)
	})
	return mux
}
