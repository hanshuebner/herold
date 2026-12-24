// Package fakereleases is a stand-in for the releases API of
// code.netzhansa.com for tests and development. It lets herold's Android
// update poller (internal/androidupdate) be exercised end to end without
// the real server (re #583).
//
// The server answers GET <ReleasesPath> with the release list as JSON (tag,
// prerelease, assets with name, size, sha256 and url), a page of limit
// releases at a time, and serves each asset's bytes under
// <ReleasesPath>/download/<tag>/<name>. Like the real server it answers a
// request that neither accepts JSON nor carries a bearer token with an HTML
// page. Releases are added programmatically with AddRelease; a required
// bearer token can be configured to exercise the poller's token handling.
//
// For tests, use New which registers cleanup on testing.TB. For standalone
// dev-tooling outside a test, use NewServer and call Close when done.
package fakereleases

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// ReleasesPath is the path of the releases list, /{owner}/{name}/releases.
const ReleasesPath = "/herold/herold/releases"

const downloadPath = ReleasesPath + "/download/"

// Asset is one downloadable file attached to a release.
type Asset struct {
	Name string
	Data []byte
}

// Release describes one release the fake serves.
type Release struct {
	// Tag is the release tag, e.g. "android-v99.0.0".
	Tag        string
	Prerelease bool
	Assets     []Asset
}

// Options configures a Server. The zero value is usable.
type Options struct {
	// RequireToken, when non-empty, makes every request fail with 401
	// unless it carries "Authorization: Bearer <RequireToken>".
	RequireToken string
}

// Server is a running fake releases API.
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
		return nil, fmt.Errorf("fakereleases: listen: %w", err)
	}
	s := &Server{ln: ln, token: opts.RequireToken}
	mux := http.NewServeMux()
	mux.HandleFunc(ReleasesPath, s.handleList)
	mux.HandleFunc(downloadPath, s.handleDownload)
	s.srv = &http.Server{Handler: mux}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// New starts a fake and registers cleanup on t.
func New(t testing.TB, opts Options) *Server {
	t.Helper()
	s, err := NewServer(opts)
	if err != nil {
		t.Fatalf("fakereleases.New: %v", err)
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
// returns newest first).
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
	return r.Header.Get("Authorization") == "Bearer "+s.token
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"Token not valid","detail":"Create one at /account."}`))
}

// wantsJSON tells whether the client asks for the list as JSON: by name, or
// as a program with a bearer token.
func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json") ||
		strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// number reads a positive number of the query, or takes otherwise.
func number(r *http.Request, name string, otherwise int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 1 {
		return otherwise
	}
	return n
}

type wireAsset struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

type wireRelease struct {
	Tag        string      `json:"tag"`
	Name       string      `json:"name"`
	Prerelease bool        `json:"prerelease"`
	Assets     []wireAsset `json:"assets"`
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		unauthorized(w)
		return
	}
	s.listCalls.Add(1)
	if !wantsJSON(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!DOCTYPE html><title>Releases</title>"))
		return
	}
	limit := min(number(r, "limit", 20), 100)
	skip := (number(r, "page", 1) - 1) * limit
	s.mu.Lock()
	out := make([]wireRelease, 0, len(s.releases))
	for i := len(s.releases) - 1 - skip; i >= 0 && len(out) < limit; i-- {
		rel := s.releases[i]
		wr := wireRelease{Tag: rel.Tag, Name: rel.Tag, Prerelease: rel.Prerelease, Assets: []wireAsset{}}
		for _, a := range rel.Assets {
			sum := sha256.Sum256(a.Data)
			wr.Assets = append(wr.Assets, wireAsset{
				Name:   a.Name,
				Size:   len(a.Data),
				SHA256: hex.EncodeToString(sum[:]),
				URL:    fmt.Sprintf("http://%s%s%s/%s", r.Host, downloadPath, rel.Tag, a.Name),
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
		unauthorized(w)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, downloadPath), "/", 2)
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
