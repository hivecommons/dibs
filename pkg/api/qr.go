package api

import (
	"net/http"

	qrcode "github.com/skip2/go-qrcode"
)

const defaultContributeURL = "https://hive.hivecommons.dev/#hives"

// HandleRepoQR serves GET /api/repos/{org}/{repo}/qr.png — a public QR code
// pointing scanners directly at the hive's contribute page. A repo whose
// self-registration is not approved is not a listed repo (#928).
func (a *API) HandleRepoQR(w http.ResponseWriter, r *http.Request) {
	rp := a.listedRepo(w, r)
	if rp == nil {
		return
	}
	url := rp.ContributeURL
	if url == "" {
		url = defaultContributeURL
	}
	png, err := qrcode.Encode(url, qrcode.Medium, 512)
	if err != nil {
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
}
