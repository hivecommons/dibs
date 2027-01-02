package api

import (
	"net/http"

	"github.com/hivecommons/dibs/pkg/news"
)

// HandleRepoNews returns cached repo news cards newest first. A repo whose
// self-registration is not approved is not a listed repo (#928).
func (a *API) HandleRepoNews(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	if a.Registry != nil {
		rp := a.listedRepo(w, r)
		if rp == nil {
			return
		}
		// News is keyed by the registered spelling.
		repoID = rp.RepoID
	}
	if a.News == nil {
		writeJSON(w, http.StatusOK, []news.Item{})
		return
	}
	items := a.News.Get(repoID)
	if items == nil {
		items = []news.Item{}
	}
	writeJSON(w, http.StatusOK, items)
}
