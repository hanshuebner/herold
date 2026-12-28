package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

const (
	gcalUID      = "e2e-gcal@example.test"
	gcalClientID = "e2e-client"
	gcalSecret   = "e2e-secret"
)

// gcalICS renders one scheduling object for gcalUID.
func gcalICS(method string, seq int, summary string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:" + method + "\r\n" +
		"BEGIN:VEVENT\r\nUID:" + gcalUID + "\r\nDTSTAMP:20260101T000000Z\r\n" +
		"DTSTART:20260315T100000Z\r\nDTEND:20260315T110000Z\r\n" +
		"SUMMARY:" + summary + "\r\nSEQUENCE:" + fmt.Sprint(seq) + "\r\n" +
		"ORGANIZER:mailto:organizer@example.test\r\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:alice@example.test\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
}

// TestCalendarGoogle_ConsentAddUpdateCancel drives the Google Calendar target
// end to end against fakegcal and the real herold-calendar-google plugin:
// consent through the fake's authorize and token endpoints, add through the
// events endpoint, an update through a higher-SEQUENCE REQUEST handled by the
// imip worker, and a CANCEL that deletes the event. Every step is asserted
// through the fake's stored events (re #574).
func TestCalendarGoogle_ConsentAddUpdateCancel(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: builds a plugin binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("plugin supervisor uses POSIX signals")
	}
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		st := fixtures.Prepare(t, newStore)
		ctx := context.Background()
		real := clock.NewReal()

		fake := fakegcal.New(t, fakegcal.Options{ClientID: gcalClientID, ClientSecret: gcalSecret})
		cal := startGoogleCalendarPlugin(t, fake)

		svc := &calendargrant.Service{Store: st, DataKey: bytes.Repeat([]byte{7}, 32), Clock: real}

		fclk := fixtures.NewFakeClock()
		h, _ := testharness.Start(t, testharness.Options{
			Store:     st,
			Clock:     fclk,
			Listeners: []testharness.ListenerSpec{{Name: "admin", Protocol: "http"}},
		})
		dir := directory.New(st.Meta(), nil, fclk, nil)
		rp := directoryoidc.New(st.Meta(), nil, &http.Client{Timeout: 5 * time.Second}, fclk)
		srv := protoadmin.NewServer(st, dir, rp, nil, fclk, protoadmin.Options{
			BootstrapPerWindow:      1,
			BootstrapWindow:         5 * time.Minute,
			RequestsPerMinutePerKey: 1000,
			CalendarGrants:          protoadmin.CalendarGrantOptions{Service: svc, Plugin: cal},
		})
		if err := h.AttachAdmin("admin", srv, protoadmin.ListenerModePlain); err != nil {
			t.Fatalf("AttachAdmin: %v", err)
		}
		client, base := h.DialAdminByName(ctx, "admin")
		noFollow := *client
		noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

		do := func(c *http.Client, method, path, key string, body any) (*http.Response, []byte) {
			t.Helper()
			var rdr io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				rdr = bytes.NewReader(b)
			}
			req, err := http.NewRequest(method, base+path, rdr)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			res, err := c.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			defer res.Body.Close()
			buf, _ := io.ReadAll(res.Body)
			return res, buf
		}

		// Bootstrap the first principal (admin and super-admin) and give it an inbox.
		res, buf := do(client, "POST", "/api/v1/bootstrap", "", map[string]any{"email": "alice@example.test"})
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("bootstrap: %d %s", res.StatusCode, buf)
		}
		var boot struct {
			PrincipalID   uint64 `json:"principal_id"`
			InitialAPIKey string `json:"initial_api_key"`
		}
		if err := json.Unmarshal(buf, &boot); err != nil {
			t.Fatalf("bootstrap decode: %v", err)
		}
		key, pid := boot.InitialAPIKey, store.PrincipalID(boot.PrincipalID)
		mb, err := st.Meta().GetMailboxByName(ctx, pid, "INBOX")
		if err != nil {
			t.Fatalf("INBOX: %v", err)
		}
		grantsPath := fmt.Sprintf("/api/v1/principals/%d/calendar-grants", pid)

		// Admin configures the OAuth client row pointing at the fake.
		res, buf = do(client, "POST", "/api/v1/calendar/oauth-clients", key, map[string]any{
			"client_id": gcalClientID, "client_secret": gcalSecret,
			"auth_url": fake.AuthURL(), "token_url": fake.TokenURL(), "revoke_url": fake.RevokeURL(),
		})
		if res.StatusCode != http.StatusCreated {
			t.Fatalf("put oauth client: %d %s", res.StatusCode, buf)
		}
		if bytes.Contains(buf, []byte(gcalSecret)) {
			t.Fatalf("client secret leaked in response: %s", buf)
		}

		// The imip worker runs with auto-sync enabled for the whole test.
		worker := imip.New(imip.WithGoogleSync(imip.Options{
			Store:        st,
			Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
			Clock:        real,
			PollInterval: 20 * time.Millisecond,
			CursorKey:    "e2e-calendar-google",
		}, imip.GoogleSync{Tokens: svc, Calendar: cal}))
		wctx, wcancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := worker.Run(wctx); err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("imip worker: %v", err)
			}
		}()
		t.Cleanup(func() { wcancel(); <-done })

		deliver := func(method string, seq int, summary string) store.MessageID {
			t.Helper()
			raw := "From: organizer@example.test\r\nTo: alice@example.test\r\nSubject: Invitation\r\n" +
				"MIME-Version: 1.0\r\nContent-Type: text/calendar; method=" + method + "; charset=utf-8\r\n\r\n" +
				gcalICS(method, seq, summary)
			ref, err := st.Blobs().Put(ctx, strings.NewReader(raw))
			if err != nil {
				t.Fatalf("put blob: %v", err)
			}
			_, _, err = st.Meta().InsertMessage(ctx, store.Message{
				Size: ref.Size, Blob: ref,
				Envelope: store.Envelope{From: "organizer@example.test", To: "alice@example.test", Subject: "Invitation"},
			}, []store.MessageMailbox{{MailboxID: mb.ID}})
			if err != nil {
				t.Fatalf("insert message: %v", err)
			}
			m, err := st.Meta().GetMessageByBlobHash(ctx, pid, ref.Hash)
			if err != nil {
				t.Fatalf("GetMessageByBlobHash: %v", err)
			}
			return m.ID
		}
		summaries := func() []string {
			var out []string
			for _, ev := range fake.Events() {
				s, _ := ev.Body["summary"].(string)
				out = append(out, s)
			}
			return out
		}
		waitSummaries := func(want ...string) {
			t.Helper()
			deadline := time.Now().Add(10 * time.Second)
			for {
				got := summaries()
				if fmt.Sprint(got) == fmt.Sprint(want) {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("fake Google summaries = %q, want %q", got, want)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}

		// No grant yet: the events endpoint asks for consent.
		first := deliver("REQUEST", 0, "Planning")
		eventsBody := map[string]any{"email_id": fmt.Sprint(uint64(first)), "part_id": "1"}
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		if res.StatusCode != http.StatusConflict || !strings.HasSuffix(problemType(t, buf), "/needs_consent") {
			t.Fatalf("events without grant: %d %s", res.StatusCode, buf)
		}

		// Consent: begin, the fake's authorize, the herold callback.
		res, buf = do(client, "POST", grantsPath+"/google/begin", key, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("begin: %d %s", res.StatusCode, buf)
		}
		var begin struct {
			RedirectURL string `json:"redirect_url"`
		}
		if err := json.Unmarshal(buf, &begin); err != nil {
			t.Fatalf("begin decode: %v", err)
		}
		bu, err := url.Parse(begin.RedirectURL)
		if err != nil || !strings.HasPrefix(begin.RedirectURL, fake.AuthURL()) {
			t.Fatalf("redirect_url = %q", begin.RedirectURL)
		}
		for k, want := range map[string]string{"scope": "openid email https://www.googleapis.com/auth/calendar.events https://www.googleapis.com/auth/calendar.calendarlist.readonly", "access_type": "offline", "prompt": "consent", "code_challenge_method": "S256", "response_type": "code"} {
			if got := bu.Query().Get(k); got != want {
				t.Errorf("authorize param %s = %q, want %q", k, got, want)
			}
		}
		direct := &http.Client{CheckRedirect: noFollow.CheckRedirect, Timeout: 10 * time.Second}
		authRes, err := direct.Get(begin.RedirectURL)
		if err != nil {
			t.Fatalf("authorize: %v", err)
		}
		authRes.Body.Close()
		cbURL := authRes.Header.Get("Location")
		if authRes.StatusCode != http.StatusFound || !strings.Contains(cbURL, "/api/v1/calendar-grants/google/callback") {
			t.Fatalf("authorize redirect = %d %q", authRes.StatusCode, cbURL)
		}
		cbPath, err := url.Parse(cbURL)
		if err != nil {
			t.Fatalf("callback url: %v", err)
		}
		cbRes, err := noFollow.Get(base + cbPath.RequestURI())
		if err != nil {
			t.Fatalf("callback: %v", err)
		}
		cbRes.Body.Close()
		if loc := cbRes.Header.Get("Location"); cbRes.StatusCode != http.StatusFound || !strings.Contains(loc, "calendar_grant=connected") {
			t.Fatalf("callback redirect = %d %q", cbRes.StatusCode, loc)
		}
		g, err := st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle)
		if err != nil {
			t.Fatalf("grant not stored: %v", err)
		}
		if g.AccountEmail != fake.AccountEmail() {
			t.Fatalf("grant account email = %q, want the fake's %q", g.AccountEmail, fake.AccountEmail())
		}
		if bytes.Contains(g.RefreshTokenSealed, []byte("1//")) {
			t.Fatalf("refresh token stored unsealed")
		}
		res, buf = do(client, "GET", grantsPath, key, nil)
		var grants []struct {
			Provider    string `json:"provider"`
			Status      string `json:"status"`
			ConnectedAt string `json:"connected_at"`
		}
		if err := json.Unmarshal(buf, &grants); err != nil || len(grants) != 1 || grants[0].Provider != "google" || grants[0].Status != "active" {
			t.Fatalf("grants: %d %s", res.StatusCode, buf)
		}

		// Add through the events endpoint.
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("events: %d %s", res.StatusCode, buf)
		}
		var added struct {
			RemoteEventID string `json:"remote_event_id"`
		}
		if err := json.Unmarshal(buf, &added); err != nil || added.RemoteEventID == "" {
			t.Fatalf("events response: %s", buf)
		}
		waitSummaries("Planning")
		if evs := fake.Events(); evs[0].ID != added.RemoteEventID {
			t.Fatalf("remote id = %q, want %q", evs[0].ID, added.RemoteEventID)
		}
		// The invitation names only the herold address and a third-party
		// organizer; the stored event has the Google account as attendee.
		attendees := func() []string {
			var out []string
			atts, _ := fake.Events()[0].Body["attendees"].([]any)
			for _, a := range atts {
				m, _ := a.(map[string]any)
				if em, _ := m["email"].(string); em != "" {
					out = append(out, em)
				}
			}
			return out
		}
		if got := attendees(); !slices.Contains(got, fake.AccountEmail()) || !slices.Contains(got, "alice@example.test") {
			t.Fatalf("stored attendees = %q, want the herold address and the Google account %q", got, fake.AccountEmail())
		}

		// Without owner_email the same invitation is Google's 400.
		_, err = cal.UpsertEvent(ctx, plugin.CalendarUpsertEventParams{
			AccessToken: fake.NewAccessToken(), CalendarID: "primary", ICalUID: gcalUID + "-no-owner",
			ICS: strings.Replace(gcalICS("REQUEST", 0, "No owner"), gcalUID, gcalUID+"-no-owner", 1),
		})
		if !errors.Is(err, plugin.ErrCalendarInvalid) || !strings.Contains(err.Error(), fakegcal.ImportOwnerMessage) {
			t.Fatalf("import without owner_email: %v, want the 400 %q", err, fakegcal.ImportOwnerMessage)
		}
		link, err := st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID)
		if err != nil || link.RemoteEventID != added.RemoteEventID || link.Sequence != 0 {
			t.Fatalf("link = %+v err=%v", link, err)
		}

		// Adding the linked third-party invitation again updates Google's copy
		// through import (events.patch is refused for a non-organizer) and
		// leaves the grant active.
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("second add of the linked invitation: %d %s", res.StatusCode, buf)
		}
		var readded struct {
			RemoteEventID string `json:"remote_event_id"`
		}
		if err := json.Unmarshal(buf, &readded); err != nil || readded.RemoteEventID != added.RemoteEventID {
			t.Fatalf("second add response %s, want remote id %q", buf, added.RemoteEventID)
		}
		waitSummaries("Planning")
		requireGrantStatus := func(want, when string) {
			t.Helper()
			gr, err := st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle)
			if err != nil || gr.Status != want {
				t.Fatalf("grant %s = %+v err=%v, want status %s", when, gr, err, want)
			}
		}
		requireGrantStatus(store.CalendarGrantStatusActive, "after the second add")

		// A grant stored without the account address needs consent again.
		legacy := g
		legacy.AccountEmail = ""
		if err := st.Meta().UpsertCalendarGrant(ctx, legacy); err != nil {
			t.Fatalf("store legacy grant: %v", err)
		}
		res, buf = do(client, "GET", grantsPath, key, nil)
		if !strings.Contains(string(buf), `"status":"needs-consent"`) {
			t.Fatalf("grants of a grant without address: %d %s", res.StatusCode, buf)
		}
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		if res.StatusCode != http.StatusConflict || !strings.HasSuffix(problemType(t, buf), "/needs_consent") {
			t.Fatalf("events for a grant without address: %d %s", res.StatusCode, buf)
		}
		if err := st.Meta().UpsertCalendarGrant(ctx, g); err != nil {
			t.Fatalf("restore grant: %v", err)
		}

		// Update: a higher SEQUENCE reaches Google through the imip worker.
		deliver("REQUEST", 1, "Planning (moved)")
		waitSummaries("Planning (moved)")
		// The worker records the link after Google answers, so the fake shows
		// the update before the link carries the new sequence.
		updateDeadline := time.Now().Add(5 * time.Second)
		for {
			link, err = st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID)
			if err == nil && link.Sequence == 1 {
				break
			}
			if time.Now().After(updateDeadline) {
				t.Fatalf("link after update = %+v err=%v", link, err)
			}
			time.Sleep(20 * time.Millisecond)
		}

		requireGrantStatus(store.CalendarGrantStatusActive, "after the update")
		if evs := fake.Events(); len(evs) != 1 || evs[0].ID != added.RemoteEventID || evs[0].Body["sequence"].(float64) != 1 {
			t.Fatalf("Google copy after the update = %+v", evs)
		}

		// Cancel: the event is deleted and the link removed.
		deliver("CANCEL", 2, "Planning (moved)")
		waitSummaries()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, err = st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID)
			if errors.Is(err, store.ErrNotFound) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("link still present after CANCEL: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
		}

		// Google refusing the event itself is a 422 whose detail carries
		// Google's status and message, so the card can show why.
		injRes, err := http.Post(fake.BaseURL()+"/_inject", "application/json",
			strings.NewReader(`{"status":409,"count":1}`))
		if err != nil {
			t.Fatalf("inject: %v", err)
		}
		injRes.Body.Close()
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		var refused struct {
			Type   string `json:"type"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal(buf, &refused); err != nil || res.StatusCode != http.StatusUnprocessableEntity ||
			!strings.HasSuffix(refused.Type, "/invalid_invitation") ||
			!strings.Contains(refused.Detail, "status 409") || !strings.Contains(refused.Detail, "injected failure") {
			t.Fatalf("events refused by Google: %d %s", res.StatusCode, buf)
		}

		// A 403 whose reason is not about the token is a 422 carrying
		// Google's message; the grant stays active.
		injRes, err = http.Post(fake.BaseURL()+"/_inject", "application/json",
			strings.NewReader(`{"status":403,"count":1,"reason":"forbiddenForNonOrganizer"}`))
		if err != nil {
			t.Fatalf("inject: %v", err)
		}
		injRes.Body.Close()
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		refused.Type, refused.Detail = "", ""
		if err := json.Unmarshal(buf, &refused); err != nil || res.StatusCode != http.StatusUnprocessableEntity ||
			!strings.HasSuffix(refused.Type, "/invalid_invitation") ||
			!strings.Contains(refused.Detail, "status 403") || !strings.Contains(refused.Detail, "forbiddenForNonOrganizer") ||
			!strings.Contains(refused.Detail, "injected failure") {
			t.Fatalf("events refused with a non-token 403: %d %s", res.StatusCode, buf)
		}
		requireGrantStatus(store.CalendarGrantStatusActive, "after a non-token 403")
		requireAudit := func(action, wantInMessage string) {
			t.Helper()
			entries, err := st.Meta().ListAuditLog(ctx, store.AuditLogFilter{Action: action})
			if err != nil || len(entries) == 0 {
				t.Fatalf("audit %s: %v entries=%d", action, err, len(entries))
			}
			e := entries[0]
			if !strings.Contains(e.Message, wantInMessage) || e.Metadata["email"] != wantInMessage || !strings.Contains(e.Metadata["detail"], "calendar API status 4") {
				t.Fatalf("audit %s = %+v, want it to name %q", action, e, wantInMessage)
			}
		}
		requireAudit("calendar.event.refused", fake.AccountEmail())

		// A refusal of the token sends the grant to needs-consent.
		fake.RevokeAll()
		res, buf = do(client, "POST", grantsPath+"/google/events", key, eventsBody)
		if res.StatusCode != http.StatusConflict || !strings.HasSuffix(problemType(t, buf), "/needs_consent") {
			t.Fatalf("events after revoke: %d %s", res.StatusCode, buf)
		}
		if g, err = st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle); err != nil || g.Status != store.CalendarGrantStatusNeedsConsent {
			t.Fatalf("grant after refusal = %+v err=%v", g, err)
		}
		requireAudit("calendar.grant.needs_consent", fake.AccountEmail())

		// Delete removes the grant.
		res, buf = do(client, "DELETE", grantsPath+"/google", key, nil)
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("delete grant: %d %s", res.StatusCode, buf)
		}
		if _, err = st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("grant after delete: %v", err)
		}
	})
}

func problemType(t *testing.T, body []byte) string {
	t.Helper()
	var p struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("problem decode: %v: %s", err, body)
	}
	return p.Type
}

// startGoogleCalendarPlugin runs the real herold-calendar-google plugin under
// the supervisor, pointed at the fake, and returns the typed client.
func startGoogleCalendarPlugin(t *testing.T, fake *fakegcal.Server) *plugin.CalendarClient {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "herold-calendar-google")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/hanshuebner/herold/plugins/herold-calendar-google").CombinedOutput(); err != nil {
		t.Fatalf("go build plugin: %v\n%s", err, out)
	}
	mgr := plugin.NewManager(plugin.ManagerOptions{ServerVersion: "test"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p, err := mgr.Start(ctx, plugin.Spec{
		Name: "gcal", Path: bin, Type: plugin.TypeCalendar,
		Lifecycle: plugin.LifecycleLongRunning,
		Options:   map[string]any{"api_base_url": fake.BaseURL()},
	})
	if err != nil {
		t.Fatalf("plugin Start: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for p.State() != plugin.StateHealthy {
		if time.Now().After(deadline) {
			t.Fatalf("plugin not healthy: state=%s lastErr=%s", p.State(), p.LastError())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return mgr.CalendarClient("gcal")
}
