// Package fakeforgejo is a stand-in for the Forgejo releases API for tests
// and development. It lets herold's Android update poller
// (internal/androidupdate) be exercised end to end without a Forgejo
// instance (re #583).
//
// The server answers GET <ReleasesPath> with the Forgejo release-list JSON
// shape (tag_name, draft, prerelease, assets with name and
// browser_download_url) and serves each asset's bytes under
// /download/<tag>/<name>. Releases are added programmatically with
// AddRelease; a required bearer token can be configured to exercise the
// poller's token handling.
//
// For tests, use New which registers cleanup on testing.TB. For standalone
// dev-tooling outside a test, use NewServer and call Close when done.
package fakeforgejo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// ReleasesPath is the path of the releases list endpoint, matching the
// layout of a real Forgejo repository API.
const ReleasesPath = "/api/v1/repos/herold/herold/releases"

// Asset is one downloadable file attached to a release.
type Asset struct {
	Name string
	Data []byte
}

// Release describes one release the fake serves.
type Release struct {
	// Tag is the release tag, e.g. "android-v99.0.0".
	Tag        string
	Draft      bool
	Prerelease bool
	Assets     []Asset
}

// Options configures a Server. The zero value is usable.
type Options struct {
	// RequireToken, when non-empty, makes every request fail with 401
	// unless it carries "Authorization: token <RequireToken>" or
	// "Authorization: Bearer <RequireToken>".
	RequireToken string
}

// Server is a running fake Forgejo releases API.
type Server struct {
	ln    net.Listener
	srv   *http.Server
	token string

	mu       sync.Mutex
	releases []Release

	listCalls     atomic.Int64
	downloadCalls atomic.Int64
}

// NewServer starts a fake bound to 127.0.0.1 on a kernel-picked port. Call
// Close when done.
func NewServer(opts Options) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("fakeforgejo: listen: %w", err)
	}
	s := &Server{ln: ln, token: opts.RequireToken}
	mux := http.NewServeMux()
	mux.HandleFunc(ReleasesPath, s.handleList)
	mux.HandleFunc("/download/", s.handleDownload)
	s.srv = &http.Server{Handler: mux}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// New starts a fake and registers cleanup on t.
func New(t testing.TB, opts Options) *Server {
	t.Helper()
	s, err := NewServer(opts)
	if err != nil {
		t.Fatalf("fakeforgejo.New: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Close stops the server.
func (s *Server) Close() { _ = s.srv.Close() }

// Addr is the "host:port" the server listens on.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// ReleasesURL is the full releases list URL, suitable for
// [android_update] releases_api_url.
func (s *Server) ReleasesURL() string { return "http://" + s.Addr() + ReleasesPath }

// ListCalls is the number of release-list requests served.
func (s *Server) ListCalls() int { return int(s.listCalls.Load()) }

// DownloadCalls is the number of asset downloads served.
func (s *Server) DownloadCalls() int { return int(s.downloadCalls.Load()) }

// AddRelease appends r to the served list (newest last; the list endpoint
// returns newest first, as Forgejo does).
func (s *Server) AddRelease(r Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases = append(s.releases, r)
}

// AddAndroidRelease adds a complete, well-formed android-vX.Y.Z release
// carrying apk and a matching sha256sum-format checksum asset, and returns
// the checksum it published.
func (s *Server) AddAndroidRelease(version string, apk []byte) string {
	sum := sha256.Sum256(apk)
	hexSum := hex.EncodeToString(sum[:])
	apkName := "herold-android-" + version + ".apk"
	s.AddRelease(Release{
		Tag: "android-v" + version,
		Assets: []Asset{
			{Name: apkName, Data: apk},
			{Name: apkName + ".sha256", Data: []byte(hexSum + "  " + apkName + "\n")},
		},
	})
	return hexSum
}

// Reset removes every release.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases = nil
}

func (s *Server) authorized(r *http.Request) bool {
	if s.token == "" {
		return true
	}
	h := r.Header.Get("Authorization")
	return h == "token "+s.token || h == "Bearer "+s.token
}

type wireAsset struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Size        int    `json:"size"`
	DownloadURL string `json:"browser_download_url"`
}

type wireRelease struct {
	ID         int         `json:"id"`
	TagName    string      `json:"tag_name"`
	Draft      bool        `json:"draft"`
	Prerelease bool        `json:"prerelease"`
	Assets     []wireAsset `json:"assets"`
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.listCalls.Add(1)
	s.mu.Lock()
	out := make([]wireRelease, 0, len(s.releases))
	for i := len(s.releases) - 1; i >= 0; i-- {
		rel := s.releases[i]
		wr := wireRelease{ID: i + 1, TagName: rel.Tag, Draft: rel.Draft, Prerelease: rel.Prerelease, Assets: []wireAsset{}}
		for j, a := range rel.Assets {
			wr.Assets = append(wr.Assets, wireAsset{
				ID:          j + 1,
				Name:        a.Name,
				Size:        len(a.Data),
				DownloadURL: fmt.Sprintf("http://%s/download/%s/%s", r.Host, rel.Tag, a.Name),
			})
		}
		out = append(out, wr)
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/download/"), "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	var data []byte
	found := false
	for _, rel := range s.releases {
		if rel.Tag != parts[0] {
			continue
		}
		for _, a := range rel.Assets {
			if a.Name == parts[1] {
				data, found = a.Data, true
			}
		}
	}
	s.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	s.downloadCalls.Add(1)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	_, _ = w.Write(data)
}
