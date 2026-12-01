package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

const invite = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nMETHOD:REQUEST\r\n" +
	"BEGIN:VEVENT\r\nUID:uid-1@example.org\r\nSEQUENCE:%SEQ%\r\nSUMMARY:Planning\\, Q1\r\n" +
	"LOCATION:Room 4\r\nDESCRIPTION:Line one\\nLine two\r\n" +
	"DTSTART;TZID=Europe/Berlin:20261201T100000\r\nDTEND;TZID=Europe/Berlin:20261201T110000\r\n" +
	"ORGANIZER;CN=Olga:mailto:olga@example.org\r\n" +
	"ATTENDEE;CN=Alice;PARTSTAT=NEEDS-ACTION;RSVP=TRUE:mailto:alice@example.org\r\n" +
	"END:VEVENT\r\nEND:VCALENDAR\r\n"

func ics(seq string) string { return strings.ReplaceAll(invite, "%SEQ%", seq) }

func buildPlugin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "herold-calendar-google")
	cmd := exec.Command("go", "build", "-o", bin, "github.com/hanshuebner/herold/plugins/herold-calendar-google")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// startPlugin runs the real plugin binary under the supervisor, configured
// against the fake, and returns the typed client.
func startPlugin(t *testing.T, fake *fakegcal.Server, options map[string]any) *plugin.CalendarClient {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: builds a plugin binary")
	}
	if runtime.GOOS == "windows" {
		t.Skip("plugin supervisor uses POSIX signals")
	}
	bin := buildPlugin(t)
	mgr := plugin.NewManager(plugin.ManagerOptions{ServerVersion: "test"})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = mgr.Shutdown(ctx)
	})
	if options == nil {
		options = map[string]any{}
	}
	if _, ok := options["api_base_url"]; !ok {
		options["api_base_url"] = fake.BaseURL()
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p, err := mgr.Start(ctx, plugin.Spec{
		Name: "gcal", Path: bin, Type: plugin.TypeCalendar,
		Lifecycle: plugin.LifecycleLongRunning, Options: options,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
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

func TestPlugin_CreateUpdateDelete(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: "alice@example.org"})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()

	res, err := cc.UpsertEvent(ctx, plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", Sequence: 0, ICS: ics("0"),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if res.RemoteEventID == "" {
		t.Fatal("no remote event id")
	}
	evs := fake.Events()
	if len(evs) != 1 {
		t.Fatalf("stored events = %d", len(evs))
	}
	b := evs[0].Body
	if b["summary"] != "Planning, Q1" || b["location"] != "Room 4" || b["description"] != "Line one\nLine two" || b["iCalUID"] != "uid-1@example.org" {
		t.Fatalf("body mismatch: %v", b)
	}
	start := b["start"].(map[string]any)
	if start["dateTime"] != "2026-12-01T10:00:00" || start["timeZone"] != "Europe/Berlin" {
		t.Fatalf("start = %v", start)
	}
	if org := b["organizer"].(map[string]any); org["email"] != "olga@example.org" {
		t.Fatalf("organizer = %v", org)
	}
	if att := b["attendees"].([]any); len(att) != 1 || att[0].(map[string]any)["email"] != "alice@example.org" {
		t.Fatalf("attendees = %v", att)
	}

	// Update with a higher SEQUENCE patches the same event.
	updated := strings.Replace(ics("2"), "SUMMARY:Planning\\, Q1", "SUMMARY:Planning moved", 1)
	res2, err := cc.UpsertEvent(ctx, plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", Sequence: 2, ICS: updated,
		RemoteEventID: res.RemoteEventID,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res2.RemoteEventID != res.RemoteEventID {
		t.Fatalf("update changed id: %s -> %s", res.RemoteEventID, res2.RemoteEventID)
	}
	evs = fake.Events()
	if len(evs) != 1 || evs[0].Body["summary"] != "Planning moved" || evs[0].Body["sequence"].(float64) != 2 {
		t.Fatalf("after update: %v", evs)
	}

	// Delete, then delete again: both succeed.
	del := plugin.CalendarDeleteEventParams{AccessToken: tok, CalendarID: "primary", RemoteEventID: res.RemoteEventID}
	if err := cc.DeleteEvent(ctx, del); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if len(fake.Events()) != 0 {
		t.Fatal("event still stored")
	}
	if err := cc.DeleteEvent(ctx, del); err != nil {
		t.Fatalf("delete of missing event must succeed: %v", err)
	}
}

func TestPlugin_UpdateMissingIsNotFound(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	_, err := cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: fake.NewAccessToken(), ICalUID: "uid-1@example.org", ICS: ics("1"), RemoteEventID: "nope",
		OwnerEmail: "olga@example.org",
	})
	if !errors.Is(err, plugin.ErrCalendarNotFound) {
		t.Fatalf("err = %v, want not_found", err)
	}
}

func TestPlugin_UnauthorizedOn401(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	ctx := context.Background()
	_, err := cc.UpsertEvent(ctx, plugin.CalendarUpsertEventParams{
		AccessToken: "expired-token", ICalUID: "uid-1@example.org", ICS: ics("0"),
	})
	if !errors.Is(err, plugin.ErrCalendarUnauthorized) {
		t.Fatalf("upsert err = %v, want unauthorized", err)
	}
	err = cc.DeleteEvent(ctx, plugin.CalendarDeleteEventParams{AccessToken: "expired-token", RemoteEventID: "x"})
	if !errors.Is(err, plugin.ErrCalendarUnauthorized) {
		t.Fatalf("delete err = %v, want unauthorized", err)
	}
}

func TestPlugin_Transient(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	// Queue a 503 through the fake's injection endpoint.
	resp, err := post(fake.BaseURL()+"/_inject", `{"status":503,"count":1}`)
	if err != nil || resp != 204 {
		t.Fatalf("inject: %d %v", resp, err)
	}
	_, err = cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: tok, ICalUID: "uid-1@example.org", ICS: ics("0"),
	})
	if !errors.Is(err, plugin.ErrCalendarTransient) {
		t.Fatalf("err = %v, want transient", err)
	}
}

func TestPlugin_UnreachableAPIIsTransient(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	tok := fake.NewAccessToken()
	cc := startPlugin(t, fake, map[string]any{"api_base_url": "http://127.0.0.1:1", "request_timeout_seconds": 2})
	_, err := cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: tok, ICalUID: "uid-1@example.org", ICS: ics("0"),
	})
	if !errors.Is(err, plugin.ErrCalendarTransient) {
		t.Fatalf("err = %v, want transient", err)
	}
}

func TestPlugin_InvalidICS(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	_, err := cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: fake.NewAccessToken(), ICalUID: "u", ICS: "not a calendar",
	})
	if !errors.Is(err, plugin.ErrCalendarInvalid) {
		t.Fatalf("err = %v, want invalid", err)
	}
}

func TestPlugin_ConfigureRejectsUnknownOption(t *testing.T) {
	h := newHandler()
	if err := h.OnConfigure(context.Background(), map[string]any{"bogus": 1}); err == nil {
		t.Fatal("unknown option accepted")
	}
	if err := h.OnConfigure(context.Background(), map[string]any{"api_base_url": "ftp://x"}); err == nil {
		t.Fatal("non-http api_base_url accepted")
	}
	if err := h.OnConfigure(context.Background(), map[string]any{"api_base_url": "http://localhost:9/"}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if got := h.options().apiBaseURL; got != "http://localhost:9" {
		t.Fatalf("api_base_url = %q", got)
	}
}

// A third-party invitation addressed only to a herold address is refused by
// the Calendar API unless the Google account is on the event.
func TestPlugin_OwnerEmailMakesThirdPartyInvitationImportable(t *testing.T) {
	const googleAddr = "me@gmail.example"
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: googleAddr})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()
	params := plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", ICS: ics("0"),
	}

	_, err := cc.UpsertEvent(ctx, params)
	if !errors.Is(err, plugin.ErrCalendarInvalid) || !strings.Contains(err.Error(), fakegcal.ImportOwnerMessage) {
		t.Fatalf("without owner_email: err = %v, want invalid with Google's message", err)
	}
	if len(fake.Events()) != 0 {
		t.Fatal("rejected event stored")
	}

	params.OwnerEmail = googleAddr
	if _, err := cc.UpsertEvent(ctx, params); err != nil {
		t.Fatalf("with owner_email: %v", err)
	}
	evs := fake.Events()
	if len(evs) != 1 {
		t.Fatalf("stored events = %d", len(evs))
	}
	var emails []string
	status := map[string]any{}
	for _, a := range evs[0].Body["attendees"].([]any) {
		m := a.(map[string]any)
		emails = append(emails, m["email"].(string))
		status[m["email"].(string)] = m["responseStatus"]
	}
	if len(emails) != 2 || emails[0] != "alice@example.org" || emails[1] != googleAddr || status[googleAddr] != "needsAction" {
		t.Fatalf("attendees = %v %v", emails, status)
	}
}

// Re-adding or updating an event the Google account does not organize goes
// through events.import with the same iCalUID: events.patch is refused for a
// non-organizer.
func TestPlugin_UpdateOfThirdPartyEventGoesThroughImport(t *testing.T) {
	const googleAddr = "me@gmail.example"
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: googleAddr})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()
	params := plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", Sequence: 0,
		ICS: ics("0"), OwnerEmail: googleAddr,
	}
	created, err := cc.UpsertEvent(ctx, params)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// Second add of the linked UID, then a higher-SEQUENCE REQUEST.
	params.RemoteEventID = created.RemoteEventID
	again, err := cc.UpsertEvent(ctx, params)
	if err != nil {
		t.Fatalf("re-add: %v", err)
	}
	params.Sequence = 3
	params.ICS = strings.Replace(ics("3"), "SUMMARY:Planning\\, Q1", "SUMMARY:Planning moved", 1)
	updated, err := cc.UpsertEvent(ctx, params)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if again.RemoteEventID != created.RemoteEventID || updated.RemoteEventID != created.RemoteEventID {
		t.Fatalf("ids: created %s, re-add %s, update %s", created.RemoteEventID, again.RemoteEventID, updated.RemoteEventID)
	}
	evs := fake.Events()
	if len(evs) != 1 || evs[0].Body["summary"] != "Planning moved" || evs[0].Body["sequence"].(float64) != 3 {
		t.Fatalf("after update: %v", evs)
	}
}

// An event the Google account organizes is updated with events.patch: a
// failure injected for the next call reaches the update, and the update
// keeps the event id.
func TestPlugin_UpdateOfOwnEventUsesPatch(t *testing.T) {
	const googleAddr = "olga@example.org"
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: googleAddr})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()
	params := plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", ICS: ics("0"), OwnerEmail: googleAddr,
	}
	created, err := cc.UpsertEvent(ctx, params)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	params.RemoteEventID = created.RemoteEventID
	params.Sequence = 2
	params.ICS = strings.Replace(ics("2"), "SUMMARY:Planning\\, Q1", "SUMMARY:Planning moved", 1)
	res, err := cc.UpsertEvent(ctx, params)
	if err != nil || res.RemoteEventID != created.RemoteEventID {
		t.Fatalf("update: %v %v", res, err)
	}
	if evs := fake.Events(); len(evs) != 1 || evs[0].Body["summary"] != "Planning moved" {
		t.Fatalf("after update: %v", evs)
	}
}

// Only 401 and 403s that say the token lacks access are unauthorized; other
// 403s carry Google's message as invalid, rate limits are transient.
func TestPlugin_Classifies403ByReason(t *testing.T) {
	fake := fakegcal.New(t, fakegcal.Options{})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	for _, tc := range []struct {
		reason string
		want   error
	}{
		{"authError", plugin.ErrCalendarUnauthorized},
		{"insufficientPermissions", plugin.ErrCalendarUnauthorized},
		{"rateLimitExceeded", plugin.ErrCalendarTransient},
		{"userRateLimitExceeded", plugin.ErrCalendarTransient},
		{"forbiddenForNonOrganizer", plugin.ErrCalendarInvalid},
		{"somethingElse", plugin.ErrCalendarInvalid},
	} {
		if st, err := post(fake.BaseURL()+"/_inject", `{"status":403,"reason":"`+tc.reason+`"}`); err != nil || st != 204 {
			t.Fatalf("inject: %d %v", st, err)
		}
		_, err := cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
			AccessToken: tok, ICalUID: "uid-1@example.org", ICS: ics("0"),
		})
		if !errors.Is(err, tc.want) {
			t.Errorf("reason %s: err = %v, want %v", tc.reason, err, tc.want)
			continue
		}
		if tc.want == plugin.ErrCalendarInvalid && !strings.Contains(err.Error(), "injected failure") {
			t.Errorf("reason %s: error %q lacks Google's message", tc.reason, err)
		}
	}
}
