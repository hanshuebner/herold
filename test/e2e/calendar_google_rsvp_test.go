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
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// TestCalendarGoogle_RSVPWritesConnectedCalendar drives the RSVP answers of
// the invitation card against fakegcal and the real herold-calendar-google
// plugin: Accept creates the Google copy with the account attendee accepted,
// Tentative changes it to tentative, a higher-SEQUENCE REQUEST handled by the
// imip worker keeps tentative, and Decline deletes the copy and removes the
// link (re #574).
func TestCalendarGoogle_RSVPWritesConnectedCalendar(t *testing.T) {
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
		noFollow := &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		do := func(method, path, key string, body any) (*http.Response, []byte) {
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
			res, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			defer res.Body.Close()
			buf, _ := io.ReadAll(res.Body)
			return res, buf
		}

		res, buf := do("POST", "/api/v1/bootstrap", "", map[string]any{"email": "alice@example.test"})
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
		if res, buf = do("POST", "/api/v1/calendar/oauth-clients", key, map[string]any{
			"client_id": gcalClientID, "client_secret": gcalSecret,
			"auth_url": fake.AuthURL(), "token_url": fake.TokenURL(), "revoke_url": fake.RevokeURL(),
		}); res.StatusCode != http.StatusCreated {
			t.Fatalf("put oauth client: %d %s", res.StatusCode, buf)
		}

		worker := imip.New(imip.WithGoogleSync(imip.Options{
			Store:        st,
			Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
			Clock:        real,
			PollInterval: 20 * time.Millisecond,
			CursorKey:    "e2e-calendar-google-rsvp",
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

		// Connect the grant through the fake's consent.
		res, buf = do("POST", grantsPath+"/google/begin", key, nil)
		var begin struct {
			RedirectURL string `json:"redirect_url"`
		}
		if err := json.Unmarshal(buf, &begin); err != nil || res.StatusCode != http.StatusOK {
			t.Fatalf("begin: %d %s", res.StatusCode, buf)
		}
		authRes, err := noFollow.Get(begin.RedirectURL)
		if err != nil {
			t.Fatalf("authorize: %v", err)
		}
		authRes.Body.Close()
		cbPath, err := url.Parse(authRes.Header.Get("Location"))
		if err != nil {
			t.Fatalf("callback url: %v", err)
		}
		cbRes, err := noFollow.Get(base + cbPath.RequestURI())
		if err != nil {
			t.Fatalf("callback: %v", err)
		}
		cbRes.Body.Close()
		if loc := cbRes.Header.Get("Location"); !strings.Contains(loc, "calendar_grant=connected") {
			t.Fatalf("callback redirect = %d %q", cbRes.StatusCode, loc)
		}

		eventsPath := grantsPath + "/google/events"
		first := deliver("REQUEST", 0, "Planning")
		rsvp := func(msg store.MessageID, status string) (int, []byte) {
			t.Helper()
			body := map[string]any{"email_id": fmt.Sprint(uint64(msg)), "part_id": "1"}
			if status != "" {
				body["response_status"] = status
			}
			res, buf := do("POST", eventsPath, key, body)
			return res.StatusCode, buf
		}
		ownerStatus := func() string {
			t.Helper()
			evs := fake.Events()
			if len(evs) != 1 {
				t.Fatalf("fake Google events = %d, want 1", len(evs))
			}
			got, ok := evs[0].AttendeeStatus(fake.AccountEmail())
			if !ok {
				t.Fatalf("account attendee missing: %v", evs[0].Body["attendees"])
			}
			return got
		}
		linkStatus := func(want string) {
			t.Helper()
			deadline := time.Now().Add(10 * time.Second)
			for {
				l, err := st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID)
				if err == nil && l.ResponseStatus == want {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("link = %+v err=%v, want response_status %q", l, err, want)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}

		// Decline before anything was added: nothing to remove.
		if st, buf := rsvp(first, "declined"); st != http.StatusOK || strings.TrimSpace(string(buf)) != "{}" {
			t.Fatalf("decline without link: %d %s", st, buf)
		}
		if len(fake.Events()) != 0 {
			t.Fatal("decline without link created an event")
		}

		// Accept creates the Google copy with the account attendee accepted.
		if st, buf := rsvp(first, "accepted"); st != http.StatusOK {
			t.Fatalf("accept: %d %s", st, buf)
		}
		if got := ownerStatus(); got != "accepted" {
			t.Fatalf("owner status after accept = %q", got)
		}
		if got, _ := fake.Events()[0].AttendeeStatus("alice@example.test"); got != "needsAction" {
			t.Fatalf("herold-address attendee status = %q, want the invitation's needsAction", got)
		}
		linkStatus("accepted")
		remoteID := fake.Events()[0].ID

		// Tentative updates the same copy.
		if st, buf := rsvp(first, "tentative"); st != http.StatusOK {
			t.Fatalf("tentative: %d %s", st, buf)
		}
		if evs := fake.Events(); len(evs) != 1 || evs[0].ID != remoteID {
			t.Fatalf("events after tentative = %+v", evs)
		}
		if got := ownerStatus(); got != "tentative" {
			t.Fatalf("owner status after tentative = %q", got)
		}
		linkStatus("tentative")

		// A higher-SEQUENCE REQUEST updates Google's copy and keeps the answer.
		deliver("REQUEST", 1, "Planning (moved)")
		deadline := time.Now().Add(10 * time.Second)
		for {
			l, err := st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID)
			if err == nil && l.Sequence == 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("link after update = %+v err=%v", l, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		evs := fake.Events()
		if len(evs) != 1 || evs[0].Body["summary"] != "Planning (moved)" {
			t.Fatalf("Google copy after the update = %+v", evs)
		}
		if got := ownerStatus(); got != "tentative" {
			t.Fatalf("owner status after the auto-synced update = %q, want tentative", got)
		}
		linkStatus("tentative")

		// Decline deletes the copy and the link.
		if st, buf := rsvp(first, "declined"); st != http.StatusOK || strings.TrimSpace(string(buf)) != "{}" {
			t.Fatalf("decline: %d %s", st, buf)
		}
		if evs := fake.Events(); len(evs) != 0 {
			t.Fatalf("Google events after decline = %+v", evs)
		}
		if _, err := st.Meta().GetCalendarEventLink(ctx, pid, store.CalendarProviderGoogle, gcalUID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("link after decline: %v", err)
		}
	})
}
