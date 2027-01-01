package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

// TestStartServer_ImportsGoogleCalendar boots the server with the calendar
// plugin, connects an account against fakegcal and watches the import worker
// bring its events in (issue #596). The worker starts at the supervisor's next
// reconcile, so the test takes about half a minute.
//
// The plugin is held back until an import cycle of the connected grant has
// logged that it is not ready, so that cycle always meets a plugin that is
// still starting (issue #600).
func TestStartServer_ImportsGoogleCalendar(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: builds a plugin binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("plugin supervisor uses POSIX signals")
	}
	for _, backend := range classifyMatrixBackends() {
		t.Run(backend, func(t *testing.T) { testImportsGoogleCalendar(t, backend) })
	}
}

func testImportsGoogleCalendar(t *testing.T, backend string) {
	const clientID, clientSecret = "boot-gcal-client", "boot-gcal-secret"
	fake := fakegcal.New(t, fakegcal.Options{ClientID: clientID, ClientSecret: clientSecret})
	fake.PutEvent("primary", map[string]any{
		"summary": "Dentist",
		"start":   map[string]any{"dateTime": "2026-03-02T09:00:00+01:00", "timeZone": "Europe/Berlin"},
		"end":     map[string]any{"dateTime": "2026-03-02T10:00:00+01:00", "timeZone": "Europe/Berlin"},
	})
	bin := filepath.Join(t.TempDir(), "herold-calendar-google")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/hanshuebner/herold/plugins/herold-calendar-google").CombinedOutput(); err != nil {
		t.Fatalf("go build plugin: %v\n%s", err, out)
	}

	// The configured plugin is a script that becomes the plugin once the gate
	// file exists.
	gate := filepath.Join(t.TempDir(), "gate")
	held := filepath.Join(t.TempDir(), "held-plugin")
	script := "#!/bin/sh\nwhile [ ! -e '" + gate + "' ]; do sleep 0.05; done\nexec '" + bin + "'\n"
	if err := os.WriteFile(held, []byte(script), 0o700); err != nil {
		t.Fatalf("write plugin script: %v", err)
	}

	t.Setenv("HEROLD_BOOT_GCAL_DATA_KEY", strings.Repeat("07", 32))
	_, cfg := minimalConfigFixture(t)
	cfg.Server.Secrets.DataKeyRef = "$HEROLD_BOOT_GCAL_DATA_KEY"
	cfg.Plugin = append(cfg.Plugin, sysconfig.PluginConfig{
		Name: "gcal", Path: held, Type: "calendar", Lifecycle: "long-running",
		Options: map[string]string{"api_base_url": fake.BaseURL()},
	})
	if backend == "postgres" {
		dsn := os.Getenv("HEROLD_PG_DSN")
		blobDir := t.TempDir()
		truncatePostgres(t, dsn, blobDir)
		cfg.Server.Storage.Backend = "postgres"
		cfg.Server.Storage.Postgres.DSN = dsn
		cfg.Server.Storage.Postgres.BlobDir = blobDir
	}
	logs := &syncBuffer{}
	addrs, done, cancel := startTestServerWithLogger(t, cfg, slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Errorf("server did not shut down")
		}
	})
	adminBase := "http://" + addrs["admin"]
	pid, key, _, _ := bootstrapAndGetAPIKey(t, addrs["admin"])

	client := &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	do := func(method, target string, body any) (*http.Response, []byte) {
		t.Helper()
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, target, r)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, target, err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 400 {
			t.Fatalf("%s %s: %d %s", method, target, res.StatusCode, out)
		}
		return res, out
	}
	do(http.MethodPost, adminBase+"/api/v1/calendar/oauth-clients", map[string]any{
		"client_id": clientID, "client_secret": clientSecret,
		"auth_url": fake.AuthURL(), "token_url": fake.TokenURL(), "revoke_url": fake.RevokeURL(),
	})
	grants := adminBase + "/api/v1/principals/" + strconv.FormatUint(pid, 10) + "/calendar-grants"
	var begin struct {
		RedirectURL string `json:"redirect_url"`
	}
	_, out := do(http.MethodPost, grants+"/google/begin", nil)
	if err := json.Unmarshal(out, &begin); err != nil {
		t.Fatalf("begin: %v: %s", err, out)
	}
	res, _ := do(http.MethodGet, begin.RedirectURL, nil)
	callback, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatalf("callback url: %v", err)
	}
	res, _ = do(http.MethodGet, adminBase+callback.RequestURI(), nil)
	if loc := res.Header.Get("Location"); !strings.Contains(loc, "calendar_grant=connected") {
		t.Fatalf("callback redirect = %d %q", res.StatusCode, loc)
	}

	// The events show up in JMAP without any further action.
	account := protojmap.AccountIDForPrincipal(store.PrincipalID(pid))
	titles := func() []string {
		t.Helper()
		_, out := do(http.MethodPost, "http://"+addrs["public"]+"/jmap", map[string]any{
			"using": []string{"urn:ietf:params:jmap:core", "urn:ietf:params:jmap:calendars"},
			"methodCalls": []any{
				[]any{"CalendarEvent/query", map[string]any{"accountId": account}, "q"},
				[]any{"CalendarEvent/get", map[string]any{"accountId": account, "#ids": map[string]any{
					"resultOf": "q", "name": "CalendarEvent/query", "path": "/ids",
				}}, "g"},
			},
		})
		var env struct {
			MethodResponses [][]json.RawMessage `json:"methodResponses"`
		}
		var got struct {
			List []struct {
				Title string `json:"title"`
			} `json:"list"`
		}
		if err := json.Unmarshal(out, &env); err != nil || len(env.MethodResponses) != 2 {
			t.Fatalf("jmap: %s", out)
		}
		if err := json.Unmarshal(env.MethodResponses[1][1], &got); err != nil {
			t.Fatalf("jmap get: %v: %s", err, out)
		}
		var names []string
		for _, e := range got.List {
			names = append(names, e.Title)
		}
		return names
	}
	for until := time.Now().Add(time.Minute); !strings.Contains(logs.String(), "gimport: calendar plugin not ready"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("no import cycle ran while the plugin was held back: %s", logs.String())
		}
	}
	// The wait for a starting plugin is not shown to the user.
	if _, out := do(http.MethodGet, grants, nil); bytes.Contains(out, []byte(`"last_error"`)) {
		t.Fatalf("grants while the plugin starts: %s", out)
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatalf("release plugin: %v", err)
	}

	deadline := time.Now().Add(2 * time.Minute)
	for !slices.Equal(titles(), []string{"Dentist"}) {
		if time.Now().After(deadline) {
			t.Fatalf("events after 2 minutes = %q", titles())
		}
		time.Sleep(time.Second)
	}
}

// truncatePostgres empties the database the boot tests share, so the server
// starts without principals.
func truncatePostgres(t *testing.T, dsn, blobDir string) {
	t.Helper()
	ctx := context.Background()
	st, err := storepg.Open(ctx, dsn, blobDir, discardLogger(), clock.NewReal())
	if err != nil {
		t.Fatalf("storepg.Open: %v", err)
	}
	defer func() { _ = st.Close() }()
	tr, ok := st.(interface{ TruncateAll(context.Context) error })
	if !ok {
		t.Fatalf("postgres store cannot truncate")
	}
	if err := tr.TruncateAll(ctx); err != nil {
		t.Fatalf("TruncateAll: %v", err)
	}
}
