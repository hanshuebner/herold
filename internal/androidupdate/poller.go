package androidupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
)

// DefaultInterval is the poll cadence applied when Options.Interval is
// zero.
const DefaultInterval = time.Hour

const (
	// maxAPKBytes bounds one APK download.
	maxAPKBytes = 256 << 20
	// maxChecksumBytes bounds the .sha256 asset.
	maxChecksumBytes = 4 << 10
	// maxListBytes bounds the releases list response.
	maxListBytes = 8 << 20
	// listLimit is the page size requested from the releases API, the
	// largest it grants; the newest releases come first, so one page
	// covers the candidates.
	listLimit = 100
	// stateFile records the verified release inside Options.Dir.
	stateFile = "current.json"
)

var tagRE = regexp.MustCompile(`^android-v(\d+)\.(\d+)\.(\d+)$`)

// Release is one verified Android build held on disk.
type Release struct {
	// VersionName is "X.Y.Z".
	VersionName string `json:"versionName"`
	// VersionCode is X*10000 + Y*100 + Z.
	VersionCode int `json:"versionCode"`
	// SHA256 is the lower-case hex digest of the APK.
	SHA256 string `json:"sha256"`
}

// VersionCode derives the Android versionCode from "X.Y.Z" using the
// formula in mobile/androidApp/build.gradle.kts: X*10000 + Y*100 + Z.
// Minor and patch above 99 would collide with the next major/minor and are
// rejected.
func VersionCode(name string) (int, error) {
	parts := strings.Split(name, ".")
	if len(parts) != 3 {
		return 0, fmt.Errorf("androidupdate: version %q is not X.Y.Z", name)
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || p != strconv.Itoa(v) {
			return 0, fmt.Errorf("androidupdate: version %q is not X.Y.Z", name)
		}
		n[i] = v
	}
	if n[1] > 99 || n[2] > 99 || n[0] > 200000 {
		return 0, fmt.Errorf("androidupdate: version %q out of range for versionCode", name)
	}
	return n[0]*10000 + n[1]*100 + n[2], nil
}

// Announcer is told about each newly verified release, after it is
// available through the endpoint.
type Announcer interface {
	Announce(ctx context.Context, rel Release) error
}

// Options configures a Poller.
type Options struct {
	// ReleasesURL is the releases list of the project that publishes the
	// builds, https://HOST/OWNER/NAME/releases. Required.
	ReleasesURL string
	// Token returns the API token sent with release and asset requests.
	// Nil or an empty result sends no Authorization header. It is called
	// on every poll so a rotated token file is picked up.
	Token func() (string, error)
	// Dir is the directory holding downloaded builds. Required.
	Dir string
	// Interval is the poll cadence; zero means DefaultInterval.
	Interval time.Duration
	// Clock drives the poll schedule; nil means the real clock.
	Clock clock.Clock
	// Logger; nil means slog.Default.
	Logger *slog.Logger
	// HTTPClient performs the requests; nil means a client with a
	// five-minute timeout.
	HTTPClient *http.Client
	// Announcer is notified of newly verified releases; may be nil.
	Announcer Announcer
}

// Poller fetches, verifies, and holds the newest Android release.
type Poller struct {
	opts   Options
	logger *slog.Logger
	clk    clock.Clock

	mu  sync.RWMutex
	cur *Release
}

// New builds a Poller and loads the previously verified release from
// Options.Dir, re-checking its digest.
func New(opts Options) (*Poller, error) {
	if opts.ReleasesURL == "" {
		return nil, errors.New("androidupdate: ReleasesURL is required")
	}
	if opts.Dir == "" {
		return nil, errors.New("androidupdate: Dir is required")
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Clock == nil {
		opts.Clock = clock.NewReal()
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 5 * time.Minute}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(opts.Dir, 0o750); err != nil {
		return nil, fmt.Errorf("androidupdate: create %s: %w", opts.Dir, err)
	}
	p := &Poller{opts: opts, logger: logger, clk: opts.Clock}
	p.loadState()
	return p, nil
}

func apkName(version string) string { return "herold-android-" + version + ".apk" }

func (p *Poller) apkPath(version string) string {
	return filepath.Join(p.opts.Dir, apkName(version))
}

// loadState restores the verified release recorded by an earlier run, but
// only when the APK on disk still matches its recorded digest.
func (p *Poller) loadState() {
	raw, err := os.ReadFile(filepath.Join(p.opts.Dir, stateFile))
	if err != nil {
		return
	}
	var rel Release
	if err := json.Unmarshal(raw, &rel); err != nil {
		p.logger.Warn("androidupdate: ignoring unreadable state", slog.String("err", err.Error()))
		return
	}
	got, err := fileSHA256(p.apkPath(rel.VersionName))
	if err != nil || got != rel.SHA256 {
		p.logger.Warn("androidupdate: stored build fails verification; ignoring",
			slog.String("version", rel.VersionName))
		return
	}
	p.cur = &rel
}

// Current returns the verified release, if any.
func (p *Poller) Current() (Release, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.cur == nil {
		return Release{}, false
	}
	return *p.cur, true
}

// OpenAPK opens the verified APK and reports its size.
func (p *Poller) OpenAPK() (*os.File, int64, error) {
	rel, ok := p.Current()
	if !ok {
		return nil, 0, os.ErrNotExist
	}
	f, err := os.Open(p.apkPath(rel.VersionName))
	if err != nil {
		return nil, 0, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, st.Size(), nil
}

// Run polls once immediately and then every Interval until ctx is done.
func (p *Poller) Run(ctx context.Context) error {
	for {
		if err := p.PollOnce(ctx); err != nil && ctx.Err() == nil {
			p.logger.Warn("androidupdate: poll failed", slog.String("err", err.Error()))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.clk.After(p.opts.Interval):
		}
	}
}

type apiAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"url"`
}

type apiRelease struct {
	TagName    string     `json:"tag"`
	Prerelease bool       `json:"prerelease"`
	Assets     []apiAsset `json:"assets"`
}

// candidate is a release that satisfies the selection rules.
type candidate struct {
	name        string
	code        int
	apkURL      string
	checksumURL string
}

// selectRelease returns the eligible release with the highest
// versionCode: non-prerelease, tag android-vX.Y.Z, carrying
// both herold-android-X.Y.Z.apk and herold-android-X.Y.Z.apk.sha256.
func selectRelease(rels []apiRelease) (candidate, bool) {
	var best candidate
	found := false
	for _, r := range rels {
		if r.Prerelease {
			continue
		}
		m := tagRE.FindStringSubmatch(r.TagName)
		if m == nil {
			continue
		}
		name := m[1] + "." + m[2] + "." + m[3]
		code, err := VersionCode(name)
		if err != nil {
			continue
		}
		var c candidate
		for _, a := range r.Assets {
			switch a.Name {
			case apkName(name):
				c.apkURL = a.DownloadURL
			case apkName(name) + ".sha256":
				c.checksumURL = a.DownloadURL
			}
		}
		if c.apkURL == "" || c.checksumURL == "" {
			continue
		}
		c.name, c.code = name, code
		if !found || c.code > best.code {
			best, found = c, true
		}
	}
	return best, found
}

// PollOnce lists the releases, and when a newer eligible release exists
// downloads and verifies it, makes it current, and announces it. A digest
// mismatch discards the download and keeps the previous release.
func (p *Poller) PollOnce(ctx context.Context) error {
	token := ""
	if p.opts.Token != nil {
		t, err := p.opts.Token()
		if err != nil {
			return fmt.Errorf("androidupdate: resolve token: %w", err)
		}
		token = t
	}
	rels, err := p.listReleases(ctx, token)
	if err != nil {
		return err
	}
	c, ok := selectRelease(rels)
	if !ok {
		return nil
	}
	if cur, have := p.Current(); have && c.code <= cur.VersionCode {
		return nil
	}
	rel, err := p.fetch(ctx, token, c)
	if err != nil {
		return err
	}
	p.mu.Lock()
	prev := p.cur
	p.cur = &rel
	p.mu.Unlock()
	p.logger.Info("androidupdate: new release verified",
		slog.String("version", rel.VersionName), slog.Int("versionCode", rel.VersionCode))
	if prev != nil && prev.VersionName != rel.VersionName {
		_ = os.Remove(p.apkPath(prev.VersionName))
	}
	if p.opts.Announcer != nil {
		if err := p.opts.Announcer.Announce(ctx, rel); err != nil {
			p.logger.Warn("androidupdate: announce failed", slog.String("err", err.Error()))
		}
	}
	return nil
}

func (p *Poller) listReleases(ctx context.Context, token string) ([]apiRelease, error) {
	u, err := url.Parse(p.opts.ReleasesURL)
	if err != nil {
		return nil, fmt.Errorf("androidupdate: releases url: %w", err)
	}
	q := u.Query()
	q.Set("limit", strconv.Itoa(listLimit))
	u.RawQuery = q.Encode()
	body, err := p.get(ctx, u.String(), token, maxListBytes, nil)
	if err != nil {
		return nil, fmt.Errorf("androidupdate: list releases: %w", err)
	}
	var rels []apiRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return nil, fmt.Errorf("androidupdate: decode releases: %w", err)
	}
	for _, r := range rels {
		if r.TagName == "" {
			return nil, fmt.Errorf("androidupdate: %s answers with releases that have no tag; "+
				"releases_api_url must be https://HOST/OWNER/NAME/releases", redact(p.opts.ReleasesURL))
		}
	}
	return rels, nil
}

// get fetches rawURL and returns the body, or streams it into dst when dst
// is non-nil (the returned body is then nil).
func (p *Poller) get(ctx context.Context, rawURL, token string, limit int64, dst io.Writer) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// The releases address answers a browser with a page and a client that
	// accepts JSON with the list.
	req.Header.Set("Accept", "application/json")
	// The token only goes to the host that serves the releases API.
	if token != "" && sameHost(rawURL, p.opts.ReleasesURL) {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := p.opts.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("GET %s: status %d", redact(rawURL), resp.StatusCode)
	}
	if dst == nil {
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > limit {
			return nil, fmt.Errorf("GET %s: response exceeds %d bytes", redact(rawURL), limit)
		}
		return b, nil
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if n > limit {
		return nil, fmt.Errorf("GET %s: response exceeds %d bytes", redact(rawURL), limit)
	}
	return nil, nil
}

func sameHost(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	return errA == nil && errB == nil && ua.Host == ub.Host
}

func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<url>"
	}
	u.RawQuery = ""
	u.User = nil
	return u.String()
}

// fetch downloads the checksum and the APK for c, verifies the digest, and
// moves the APK into place and records it as the current build.
func (p *Poller) fetch(ctx context.Context, token string, c candidate) (Release, error) {
	sumBody, err := p.get(ctx, c.checksumURL, token, maxChecksumBytes, nil)
	if err != nil {
		return Release{}, fmt.Errorf("androidupdate: fetch checksum: %w", err)
	}
	want, err := parseChecksum(string(sumBody), apkName(c.name))
	if err != nil {
		return Release{}, err
	}
	tmp, err := os.CreateTemp(p.opts.Dir, "download-*.part")
	if err != nil {
		return Release{}, fmt.Errorf("androidupdate: temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	h := sha256.New()
	if _, err := p.get(ctx, c.apkURL, token, maxAPKBytes, io.MultiWriter(tmp, h)); err != nil {
		cleanup()
		return Release{}, fmt.Errorf("androidupdate: fetch apk: %w", err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want {
		cleanup()
		p.logger.Error("androidupdate: sha256 mismatch; discarding download",
			slog.String("version", c.name), slog.String("want", want), slog.String("got", got))
		return Release{}, fmt.Errorf("androidupdate: sha256 mismatch for %s", apkName(c.name))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return Release{}, fmt.Errorf("androidupdate: close temp: %w", err)
	}
	if err := os.Rename(tmpName, p.apkPath(c.name)); err != nil {
		_ = os.Remove(tmpName)
		return Release{}, fmt.Errorf("androidupdate: install apk: %w", err)
	}
	rel := Release{VersionName: c.name, VersionCode: c.code, SHA256: got}
	if err := p.writeState(rel); err != nil {
		return Release{}, err
	}
	return rel, nil
}

func (p *Poller) writeState(rel Release) error {
	raw, err := json.Marshal(rel)
	if err != nil {
		return err
	}
	tmp := filepath.Join(p.opts.Dir, stateFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o640); err != nil {
		return fmt.Errorf("androidupdate: write state: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(p.opts.Dir, stateFile)); err != nil {
		return fmt.Errorf("androidupdate: commit state: %w", err)
	}
	return nil
}

// parseChecksum extracts the hex digest from sha256sum output
// ("<hex>  <name>"), requiring that it names the expected file when a name
// is present.
func parseChecksum(body, name string) (string, error) {
	fields := strings.Fields(body)
	if len(fields) == 0 {
		return "", errors.New("androidupdate: empty checksum file")
	}
	sum := strings.ToLower(fields[0])
	if len(sum) != 64 {
		return "", fmt.Errorf("androidupdate: checksum %q is not a sha256 digest", fields[0])
	}
	if _, err := hex.DecodeString(sum); err != nil {
		return "", fmt.Errorf("androidupdate: checksum %q is not hex", fields[0])
	}
	if len(fields) > 1 {
		got := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(got) != name {
			return "", fmt.Errorf("androidupdate: checksum names %q, want %q", got, name)
		}
	}
	return sum, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
