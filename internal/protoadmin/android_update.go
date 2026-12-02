package protoadmin

import (
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/hanshuebner/herold/internal/androidupdate"
)

// AndroidUpdateSource is the verified-release holder behind the Android
// update endpoints (re #583). *androidupdate.Poller implements it.
type AndroidUpdateSource interface {
	// Current returns the verified release, if any.
	Current() (androidupdate.Release, bool)
	// OpenAPK opens the verified APK and reports its size.
	OpenAPK() (*os.File, int64, error)
}

// androidUpdateDownloadPath is the server-relative URL clients download
// the verified APK from.
const androidUpdateDownloadPath = "/api/v1/android/update/apk"

type androidUpdateResponse struct {
	VersionName string `json:"versionName"`
	VersionCode int    `json:"versionCode"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"downloadUrl"`
}

// handleAndroidUpdate serves GET /api/v1/android/update: 200 with the
// verified release, 204 when the feature is off or nothing is verified yet.
func (s *Server) handleAndroidUpdate(w http.ResponseWriter, r *http.Request) {
	if caller, ok := principalFrom(r.Context()); !ok || caller.ID == 0 {
		writeProblem(w, r, http.StatusUnauthorized, "unauthenticated",
			"authentication is required", "")
		return
	}
	src := s.opts.AndroidUpdate
	if src == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	rel, ok := src.Current()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, androidUpdateResponse{
		VersionName: rel.VersionName,
		VersionCode: rel.VersionCode,
		SHA256:      rel.SHA256,
		DownloadURL: androidUpdateDownloadPath,
	})
}

// handleAndroidUpdateAPK serves GET /api/v1/android/update/apk: the
// verified APK, or 404 when none is available. http.ServeContent sets
// Content-Length (and honours Range for resumed downloads).
func (s *Server) handleAndroidUpdateAPK(w http.ResponseWriter, r *http.Request) {
	if caller, ok := principalFrom(r.Context()); !ok || caller.ID == 0 {
		writeProblem(w, r, http.StatusUnauthorized, "unauthenticated",
			"authentication is required", "")
		return
	}
	src := s.opts.AndroidUpdate
	if src == nil {
		writeProblem(w, r, http.StatusNotFound, "not_found", "no Android build is available", "")
		return
	}
	f, _, err := src.OpenAPK()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeProblem(w, r, http.StatusNotFound, "not_found", "no Android build is available", "")
			return
		}
		writeProblem(w, r, http.StatusInternalServerError, "internal", "could not open the Android build", "")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
}
