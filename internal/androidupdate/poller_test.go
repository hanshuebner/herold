package androidupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/testfakes/fakereleases"
)

func TestVersionCode(t *testing.T) {
	good := map[string]int{
		"0.11.5":   1105,
		"1.0.0":    10000,
		"99.0.0":   990000,
		"2.13.27":  21327,
		"10.99.99": 109999,
	}
	for in, want := range good {
		got, err := VersionCode(in)
		if err != nil || got != want {
			t.Errorf("VersionCode(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "1.2", "1.2.3.4", "a.b.c", "1.100.0", "1.0.100", "01.2.3", "-1.0.0"} {
		if _, err := VersionCode(bad); err == nil {
			t.Errorf("VersionCode(%q) accepted", bad)
		}
	}
}

func assets(version string) []apiAsset {
	n := apkName(version)
	return []apiAsset{{Name: n, DownloadURL: "u/" + n}, {Name: n + ".sha256", DownloadURL: "u/" + n + ".sha256"}}
}

func TestSelectRelease(t *testing.T) {
	rels := []apiRelease{
		{TagName: "v1.0.0", Assets: assets("1.0.0")},                                             // wrong tag family
		{TagName: "android-v0.13.0", Prerelease: true, Assets: assets("0.13.0")},                 // prerelease
		{TagName: "android-v0.14.0", Assets: assets("0.14.0")[:1]},                               // no checksum
		{TagName: "android-v0.15.0", Assets: assets("0.14.9")},                                   // assets for another version
		{TagName: "android-v0.11.5", Assets: assets("0.11.5")},                                   // eligible
		{TagName: "android-v0.11.10", Assets: assets("0.11.10")},                                 // eligible, newest (numeric, not lexical)
		{TagName: "android-v0.11.9", Assets: assets("0.11.9")},                                   // eligible, older
		{TagName: "android-v0.11.10-rc1", Assets: assets("0.11.10")},                             // not a plain X.Y.Z tag
		{TagName: "android-v1.200.0", Assets: assets("1.200.0")},                                 // out of versionCode range
		{TagName: "android-v0.11.11", Assets: []apiAsset{{Name: "other.apk", DownloadURL: "x"}}}, // wrong assets
	}
	c, ok := selectRelease(rels)
	if !ok {
		t.Fatal("no release selected")
	}
	if c.name != "0.11.10" || c.code != 1110 {
		t.Errorf("selected %s (%d), want 0.11.10 (1110)", c.name, c.code)
	}
	if _, ok := selectRelease(rels[:4]); ok {
		t.Error("selected a release from an ineligible-only list")
	}
	if _, ok := selectRelease(nil); ok {
		t.Error("selected a release from an empty list")
	}
}

func TestParseChecksum(t *testing.T) {
	sum := hex.EncodeToString(make([]byte, 32))
	if got, err := parseChecksum(sum+"  herold-android-1.0.0.apk\n", "herold-android-1.0.0.apk"); err != nil || got != sum {
		t.Errorf("good checksum: %q, %v", got, err)
	}
	if _, err := parseChecksum(sum+"  other.apk\n", "herold-android-1.0.0.apk"); err == nil {
		t.Error("accepted checksum naming another file")
	}
	for _, bad := range []string{"", "xyz  herold-android-1.0.0.apk", sum[:60] + "  herold-android-1.0.0.apk"} {
		if _, err := parseChecksum(bad, "herold-android-1.0.0.apk"); err == nil {
			t.Errorf("accepted malformed checksum %q", bad)
		}
	}
}

type recordingAnnouncer struct {
	mu   sync.Mutex
	rels []Release
}

func (r *recordingAnnouncer) Announce(_ context.Context, rel Release) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rels = append(r.rels, rel)
	return nil
}

func (r *recordingAnnouncer) all() []Release {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Release(nil), r.rels...)
}

func newPoller(t *testing.T, fake *fakereleases.Server, dir string, ann Announcer, clk clock.Clock) *Poller {
	t.Helper()
	p, err := New(Options{
		ReleasesURL: fake.ReleasesURL(),
		Token:       func() (string, error) { return "tok", nil },
		Dir:         dir,
		Interval:    time.Hour,
		Clock:       clk,
		Announcer:   ann,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

func TestPollOnce_VerifiesAndAnnounces(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{RequireToken: "tok"})
	apk := []byte("apk-bytes-1")
	want := fake.AddAndroidRelease("0.11.5", apk)
	ann := &recordingAnnouncer{}
	dir := t.TempDir()
	p := newPoller(t, fake, dir, ann, clock.NewFake(time.Unix(0, 0)))

	if _, ok := p.Current(); ok {
		t.Fatal("Current before any poll")
	}
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	rel, ok := p.Current()
	if !ok || rel.VersionName != "0.11.5" || rel.VersionCode != 1105 || rel.SHA256 != want {
		t.Fatalf("Current = %+v, %v", rel, ok)
	}
	f, size, err := p.OpenAPK()
	if err != nil {
		t.Fatalf("OpenAPK: %v", err)
	}
	defer f.Close()
	if size != int64(len(apk)) {
		t.Errorf("size = %d, want %d", size, len(apk))
	}
	if got := ann.all(); len(got) != 1 || got[0] != rel {
		t.Errorf("announced %+v, want exactly %+v", got, rel)
	}

	// A second poll with nothing newer downloads nothing and announces nothing.
	downloads := fake.DownloadCalls()
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("second PollOnce: %v", err)
	}
	if fake.DownloadCalls() != downloads || len(ann.all()) != 1 {
		t.Errorf("repoll downloaded or announced again (downloads %d -> %d, announced %d)",
			downloads, fake.DownloadCalls(), len(ann.all()))
	}

	// A newer release replaces the old one on disk and is announced.
	fake.AddAndroidRelease("0.11.6", []byte("apk-bytes-2"))
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("third PollOnce: %v", err)
	}
	if rel, _ := p.Current(); rel.VersionName != "0.11.6" {
		t.Errorf("Current = %+v, want 0.11.6", rel)
	}
	if len(ann.all()) != 2 {
		t.Errorf("announced %d times, want 2", len(ann.all()))
	}
	if _, err := os.Stat(filepath.Join(dir, apkName("0.11.5"))); !os.IsNotExist(err) {
		t.Errorf("superseded APK still on disk: %v", err)
	}

	// A restart restores the verified release without announcing it again.
	ann2 := &recordingAnnouncer{}
	p2 := newPoller(t, fake, dir, ann2, clock.NewFake(time.Unix(0, 0)))
	if rel, ok := p2.Current(); !ok || rel.VersionName != "0.11.6" {
		t.Fatalf("restored Current = %+v, %v", rel, ok)
	}
	if err := p2.PollOnce(context.Background()); err != nil {
		t.Fatalf("restart PollOnce: %v", err)
	}
	if len(ann2.all()) != 0 {
		t.Errorf("restart re-announced: %+v", ann2.all())
	}
}

func TestPollOnce_ChecksumMismatchKeepsPrevious(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	fake.AddAndroidRelease("0.11.5", []byte("good-apk"))
	ann := &recordingAnnouncer{}
	dir := t.TempDir()
	p := newPoller(t, fake, dir, ann, clock.NewFake(time.Unix(0, 0)))
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}

	// Newer release whose published digest does not match its APK.
	bad := sha256.Sum256([]byte("something else"))
	name := apkName("0.11.6")
	fake.AddRelease(fakereleases.Release{
		Tag: "android-v0.11.6",
		Assets: []fakereleases.Asset{
			{Name: name, Data: []byte("tampered-apk")},
			{Name: name + ".sha256", Data: []byte(hex.EncodeToString(bad[:]) + "  " + name + "\n")},
		},
	})
	if err := p.PollOnce(context.Background()); err == nil {
		t.Fatal("PollOnce accepted a checksum mismatch")
	}
	rel, ok := p.Current()
	if !ok || rel.VersionName != "0.11.5" {
		t.Errorf("Current = %+v, %v; want previous 0.11.5 kept", rel, ok)
	}
	if len(ann.all()) != 1 {
		t.Errorf("announced %d, want only the first release", len(ann.all()))
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() == name || filepath.Ext(e.Name()) == ".part" {
			t.Errorf("rejected download left behind: %s", e.Name())
		}
	}
}

func TestPollOnce_ChecksumMismatchWithNoPreviousServesNothing(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	name := apkName("1.0.0")
	bad := sha256.Sum256([]byte("x"))
	fake.AddRelease(fakereleases.Release{
		Tag: "android-v1.0.0",
		Assets: []fakereleases.Asset{
			{Name: name, Data: []byte("apk")},
			{Name: name + ".sha256", Data: []byte(hex.EncodeToString(bad[:]) + "  " + name)},
		},
	})
	p := newPoller(t, fake, t.TempDir(), nil, clock.NewFake(time.Unix(0, 0)))
	if err := p.PollOnce(context.Background()); err == nil {
		t.Fatal("PollOnce accepted a checksum mismatch")
	}
	if _, ok := p.Current(); ok {
		t.Error("Current set after a rejected download")
	}
	if _, _, err := p.OpenAPK(); !os.IsNotExist(err) {
		t.Errorf("OpenAPK err = %v, want not-exist", err)
	}
}

func TestPollOnce_NoEligibleRelease(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	fake.AddRelease(fakereleases.Release{Tag: "v1.2.3"})
	p := newPoller(t, fake, t.TempDir(), nil, clock.NewFake(time.Unix(0, 0)))
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if _, ok := p.Current(); ok {
		t.Error("Current set without an eligible release")
	}
}

// TestPollOnce_UnusableAnswerKeepsPrevious polls addresses that answer with
// something other than the release list. The poll reports an error and the
// verified build stays available.
func TestPollOnce_UnusableAnswerKeepsPrevious(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	fake.AddAndroidRelease("0.11.5", []byte("good-apk"))
	dir := t.TempDir()
	if err := newPoller(t, fake, dir, nil, clock.NewFake(time.Unix(0, 0))).PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	answers := map[string]struct {
		status int
		body   string
	}{
		"not found":             {http.StatusNotFound, `{"error":"Not found"}`},
		"unauthorized":          {http.StatusUnauthorized, `{"error":"Token not valid"}`},
		"server error":          {http.StatusInternalServerError, ""},
		"page":                  {http.StatusOK, "<!DOCTYPE html><title>Releases</title>"},
		"object":                {http.StatusOK, `{"releases":[]}`},
		"releases without tags": {http.StatusOK, `[{"tag_name":"android-v0.11.6","assets":[]}]`},
	}
	for name, a := range answers {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(a.status)
				_, _ = w.Write([]byte(a.body))
			}))
			t.Cleanup(srv.Close)
			p, err := New(Options{ReleasesURL: srv.URL + "/api/v1/repos/o/r/releases", Dir: dir, Clock: clock.NewFake(time.Unix(0, 0))})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := p.PollOnce(context.Background()); err == nil {
				t.Error("PollOnce accepted the answer")
			}
			if rel, ok := p.Current(); !ok || rel.VersionName != "0.11.5" {
				t.Errorf("Current = %+v, %v; want 0.11.5 kept", rel, ok)
			}
		})
	}
}

func TestPollOnce_TamperedStoredBuildIsIgnoredOnRestart(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	fake.AddAndroidRelease("0.11.5", []byte("good-apk"))
	dir := t.TempDir()
	p := newPoller(t, fake, dir, nil, clock.NewFake(time.Unix(0, 0)))
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, apkName("0.11.5")), []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	p2 := newPoller(t, fake, dir, nil, clock.NewFake(time.Unix(0, 0)))
	if _, ok := p2.Current(); ok {
		t.Error("restored a build that fails its digest")
	}
}

func TestPollOnce_TokenOnlyGoesToReleasesHost(t *testing.T) {
	var mu sync.Mutex
	var otherAuth []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		otherAuth = append(otherAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		http.NotFound(w, r)
	}))
	t.Cleanup(other.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := apkName("1.0.0")
		_, _ = w.Write([]byte(`[{"tag":"android-v1.0.0","assets":[` +
			`{"name":"` + n + `","url":"` + other.URL + `/a"},` +
			`{"name":"` + n + `.sha256","url":"` + other.URL + `/b"}]}]`))
	}))
	t.Cleanup(api.Close)
	p, err := New(Options{
		ReleasesURL: api.URL + "/releases",
		Token:       func() (string, error) { return "secret", nil },
		Dir:         t.TempDir(),
		Clock:       clock.NewFake(time.Unix(0, 0)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.PollOnce(context.Background()); err == nil {
		t.Fatal("expected download failure from the other host")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(otherAuth) == 0 {
		t.Fatal("other host was never contacted")
	}
	for _, a := range otherAuth {
		if a != "" {
			t.Errorf("token leaked to another host: %q", a)
		}
	}
}

func TestRun_PollsOnClockSchedule(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := newPoller(t, fake, t.TempDir(), nil, clk)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	waitFor(t, func() bool { return fake.ListCalls() == 1 && clk.NumWaiters() == 1 })
	clk.Advance(30 * time.Minute)
	if fake.ListCalls() != 1 {
		t.Fatalf("polled before the interval elapsed: %d", fake.ListCalls())
	}
	clk.Advance(30 * time.Minute)
	waitFor(t, func() bool { return fake.ListCalls() == 2 && clk.NumWaiters() == 1 })
	cancel()
	if err := <-done; err != context.Canceled {
		t.Errorf("Run returned %v, want context.Canceled", err)
	}
}

// waitFor spins until cond holds; the conditions are driven by goroutine
// scheduling only (the fake clock never advances on its own), so a bounded
// yield loop is deterministic in outcome.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(time.Millisecond)
	}
}
