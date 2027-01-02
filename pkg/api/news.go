package api

import (
	"net/http"

	"github.com/hivecommons/dibs/pkg/news"
	"github.com/hivecommons/dibs/pkg/registry"
)

// HandleRepoNews returns cached repo news cards newest first. A repo whose
// self-registration is not approved is not a listed repo (#928).
func (a *API) HandleRepoNews(w http.ResponseWriter, r *http.Request) {
	repoID := r.PathValue("org") + "/" + r.PathValue("repo")
	if a.Registry != nil {
		rp, err := a.Registry.Get(repoID)
		if err != nil || !rp.Listed() {
			if err != nil && err != registry.ErrNotFound {
				internalError(w, r, err)
				return
			}
			writeError(w, http.StatusNotFound, "repo not found")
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
