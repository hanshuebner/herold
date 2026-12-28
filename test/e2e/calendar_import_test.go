package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/calendars"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/gimport"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// gTimed is a timed Google event resource in Europe/Berlin.
func gTimed(summary, start, end string, recurrence ...string) map[string]any {
	ev := map[string]any{
		"summary": summary,
		"start":   map[string]any{"dateTime": start, "timeZone": "Europe/Berlin"},
		"end":     map[string]any{"dateTime": end, "timeZone": "Europe/Berlin"},
	}
	if len(recurrence) > 0 {
		ev["recurrence"] = recurrence
	}
	return ev
}

func gOriginal(start string) map[string]any {
	return map[string]any{"dateTime": start, "timeZone": "Europe/Berlin"}
}

// TestCalendarImport_GoogleEndToEnd drives the Google calendar import against
// fakegcal and the real herold-calendar-google plugin: consent, first import,
// changed, moved and deleted events, a repeating event with exceptions, an
// expired sync token, the refusal of client changes, duplicates and revoked
// access (issue #594).
func TestCalendarImport_GoogleEndToEnd(t *testing.T) {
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
		fake := fakegcal.New(t, fakegcal.Options{ClientID: gcalClientID, ClientSecret: gcalSecret, PageSize: 2})
		cal := startGoogleCalendarPlugin(t, fake)
		svc := &calendargrant.Service{Store: st, DataKey: bytes.Repeat([]byte{7}, 32), Clock: real}

		h, _ := testharness.Start(t, testharness.Options{
			Store: st,
			Listeners: []testharness.ListenerSpec{
				{Name: "admin", Protocol: "http"}, {Name: "jmap", Protocol: "jmap"},
			},
		})
		dir := directory.New(st.Meta(), h.Logger, h.Clock, nil)
		rp := directoryoidc.New(st.Meta(), nil, &http.Client{Timeout: 5 * time.Second}, h.Clock)
		admin := protoadmin.NewServer(st, dir, rp, nil, h.Clock, protoadmin.Options{
			BootstrapPerWindow:      1,
			BootstrapWindow:         5 * time.Minute,
			RequestsPerMinutePerKey: 1000,
			CalendarGrants:          protoadmin.CalendarGrantOptions{Service: svc, Plugin: cal},
		})
		if err := h.AttachAdmin("admin", admin, protoadmin.ListenerModePlain); err != nil {
			t.Fatalf("AttachAdmin: %v", err)
		}
		js := protojmap.NewServer(st, dir, nil, h.Logger, h.Clock, protojmap.Options{
			DefaultMethodDeadline: testharness.JMAPTestMethodDeadline,
		})
		calendars.Register(js.Registry(), st, h.Logger, h.Clock)
		if err := h.AttachJMAP("jmap", js, protojmap.ListenerModePlain); err != nil {
			t.Fatalf("AttachJMAP: %v", err)
		}
		aclient, abase := h.DialAdminByName(ctx, "admin")
		noFollow := *aclient
		noFollow.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		jclient, jbase := h.DialJMAPByName(ctx, "jmap")

		// Consent: oauth client, begin, the fake's authorize, the callback.
		post := func(path, key string, body any) []byte {
			t.Helper()
			b, _ := json.Marshal(body)
			req, err := http.NewRequest(http.MethodPost, abase+path, bytes.NewReader(b))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			res, err := aclient.Do(req)
			if err != nil {
				t.Fatalf("POST %s: %v", path, err)
			}
			defer res.Body.Close()
			out, _ := io.ReadAll(res.Body)
			if res.StatusCode >= 300 {
				t.Fatalf("POST %s: %d %s", path, res.StatusCode, out)
			}
			return out
		}
		var boot struct {
			PrincipalID uint64 `json:"principal_id"`
			Key         string `json:"initial_api_key"`
		}
		if err := json.Unmarshal(post("/api/v1/bootstrap", "", map[string]any{"email": "alice@example.test"}), &boot); err != nil {
			t.Fatalf("bootstrap: %v", err)
		}
		pid := store.PrincipalID(boot.PrincipalID)
		post("/api/v1/calendar/oauth-clients", boot.Key, map[string]any{
			"client_id": gcalClientID, "client_secret": gcalSecret,
			"auth_url": fake.AuthURL(), "token_url": fake.TokenURL(), "revoke_url": fake.RevokeURL(),
		})
		grants := "/api/v1/principals/" + strconv.FormatUint(uint64(pid), 10) + "/calendar-grants"
		consent := func() {
			t.Helper()
			var begin struct {
				RedirectURL string `json:"redirect_url"`
			}
			if err := json.Unmarshal(post(grants+"/google/begin", boot.Key, nil), &begin); err != nil {
				t.Fatalf("begin: %v", err)
			}
			direct := &http.Client{CheckRedirect: noFollow.CheckRedirect, Timeout: 10 * time.Second}
			authRes, err := direct.Get(begin.RedirectURL)
			if err != nil {
				t.Fatalf("authorize: %v", err)
			}
			authRes.Body.Close()
			cb, err := url.Parse(authRes.Header.Get("Location"))
			if err != nil {
				t.Fatalf("callback url: %v", err)
			}
			cbRes, err := noFollow.Get(abase + cb.RequestURI())
			if err != nil {
				t.Fatalf("callback: %v", err)
			}
			cbRes.Body.Close()
			if loc := cbRes.Header.Get("Location"); !strings.Contains(loc, "calendar_grant=connected") {
				t.Fatalf("callback redirect = %d %q", cbRes.StatusCode, loc)
			}

		}
		consent()

		const jkey = "hk_calendar_import_test"
		if _, err := st.Meta().InsertAPIKey(ctx, store.APIKey{
			PrincipalID: pid, Hash: protoadmin.HashAPIKey(jkey), Name: "jmap",
		}); err != nil {
			t.Fatalf("InsertAPIKey: %v", err)
		}
		call := func(method string, args map[string]any, out any) {
			t.Helper()
			args["accountId"] = string(protojmap.AccountIDForPrincipal(pid))
			body, _ := json.Marshal(map[string]any{
				"using":       []protojmap.CapabilityID{protojmap.CapabilityCore, protojmap.CapabilityJMAPCalendars},
				"methodCalls": []any{[]any{method, args, "c0"}},
			})
			req, err := http.NewRequest(http.MethodPost, jbase+"/jmap", bytes.NewReader(body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+jkey)
			req.Header.Set("Content-Type", "application/json")
			res, err := jclient.Do(req)
			if err != nil {
				t.Fatalf("%s: %v", method, err)
			}
			defer res.Body.Close()
			raw, _ := io.ReadAll(res.Body)
			var env struct {
				MethodResponses []protojmap.Invocation `json:"methodResponses"`
			}
			if err := json.Unmarshal(raw, &env); err != nil || len(env.MethodResponses) != 1 || env.MethodResponses[0].Name != method {
				t.Fatalf("%s: %d %s", method, res.StatusCode, raw)
			}
			if err := json.Unmarshal(env.MethodResponses[0].Args, out); err != nil {
				t.Fatalf("%s: decode: %v: %s", method, err, raw)
			}
		}
		calendarsByName := func() map[string]map[string]any {
			t.Helper()
			var out struct {
				List []map[string]any `json:"list"`
			}
			call("Calendar/get", map[string]any{"ids": nil}, &out)
			m := map[string]map[string]any{}
			for _, c := range out.List {
				m[c["name"].(string)] = c
			}
			return m
		}
		// occurrences lists "start title" of every occurrence in 2026.
		occurrences := func() ([]string, map[string]string) {
			t.Helper()
			var q struct {
				IDs []string `json:"ids"`
			}
			call("CalendarEvent/query", map[string]any{
				"expandRecurrences": true,
				"filter":            map[string]any{"startAfter": "2026-01-01T00:00:00Z", "startBefore": "2027-01-01T00:00:00Z"},
			}, &q)
			var g struct {
				List []map[string]any `json:"list"`
			}
			call("CalendarEvent/get", map[string]any{"ids": q.IDs}, &g)
			var out []string
			ids := map[string]string{}
			for _, ev := range g.List {
				s := ev["start"].(string) + " " + ev["title"].(string)
				out = append(out, s)
				ids[s] = ev["id"].(string)
			}
			sort.Strings(out)
			return out, ids
		}
		expect := func(when string, want ...string) {
			t.Helper()
			sort.Strings(want)
			if got, _ := occurrences(); !slices.Equal(got, want) {
				t.Fatalf("%s:\n got  %q\n want %q", when, got, want)
			}
		}

		// Google's content before the first import.
		fake.AddCalendar(fakegcal.Calendar{ID: "work@group.test", Summary: "Work", AccessRole: "reader", BackgroundColor: "#112233"})
		dentist := fake.PutEvent("primary", gTimed("Dentist", "2026-03-02T09:00:00+01:00", "2026-03-02T10:00:00+01:00"))
		lunch := fake.PutEvent("primary", gTimed("Lunch", "2026-03-03T12:00:00+01:00", "2026-03-03T13:00:00+01:00"))
		series := fake.PutEvent("primary", gTimed("Standup", "2026-03-09T09:00:00+01:00", "2026-03-09T09:15:00+01:00", "RRULE:FREQ=WEEKLY;COUNT=4"))
		fake.PutException("primary", series, gOriginal("2026-03-16T09:00:00+01:00"),
			gTimed("Standup late", "2026-03-16T11:00:00+01:00", "2026-03-16T11:15:00+01:00"))
		fake.CancelInstance("primary", series, gOriginal("2026-03-23T09:00:00+01:00"))
		fake.PutEvent("work@group.test", map[string]any{
			"summary": "Holiday",
			"start":   map[string]any{"date": "2026-04-06"}, "end": map[string]any{"date": "2026-04-07"},
		})
		// Herold wrote this one to Google itself.
		written := fake.PutEvent("primary", gTimed("Written by Herold", "2026-05-04T09:00:00+02:00", "2026-05-04T10:00:00+02:00"))
		if err := st.Meta().UpsertCalendarEventLink(ctx, store.CalendarEventLink{
			PrincipalID: pid, Provider: store.CalendarProviderGoogle, ICalUID: "written@herold.test", RemoteEventID: written,
		}); err != nil {
			t.Fatalf("link: %v", err)
		}
		// This one is already in an own calendar, as an invitation.
		var own struct {
			Created map[string]map[string]any `json:"created"`
		}
		call("Calendar/set", map[string]any{"create": map[string]any{"c": map[string]any{"name": "Own"}}}, &own)
		ownCal := own.Created["c"]["id"].(string)
		addOwn := func(uid, title, start string) {
			t.Helper()
			var out struct {
				Created map[string]any `json:"created"`
			}
			call("CalendarEvent/set", map[string]any{"create": map[string]any{"e": map[string]any{
				"@type": "Event", "calendarId": ownCal, "uid": uid, "title": title,
				"start": start, "duration": "PT1H", "timeZone": "Europe/Berlin",
			}}}, &out)
			if out.Created["e"] == nil {
				t.Fatalf("create own event %s", uid)
			}
		}
		addOwn("invite@example.test", "Invitation", "2026-05-11T09:00:00")
		invite := gTimed("Invitation", "2026-05-11T09:00:00+02:00", "2026-05-11T10:00:00+02:00")
		invite["iCalUID"] = "invite@example.test"
		fake.PutEvent("primary", invite)

		worker := gimport.New(gimport.Options{Store: st, Tokens: svc, Calendar: cal, Logger: h.Logger})
		sync := func() {
			t.Helper()
			if err := worker.SyncOnce(ctx, pid); err != nil {
				t.Fatalf("sync: %v", err)
			}
		}

		sync()
		expect("first import",
			"2026-03-02T09:00:00 Dentist", "2026-03-03T12:00:00 Lunch",
			"2026-03-09T09:00:00 Standup", "2026-03-16T11:00:00 Standup late", "2026-03-30T09:00:00 Standup",
			"2026-04-06T00:00:00 Holiday", "2026-05-11T09:00:00 Invitation")
		cals := calendarsByName()
		work := cals["Work"]
		if work == nil || work["color"] != "#112233" {
			t.Fatalf("imported calendar Work = %v", work)
		}
		primary := cals[fake.AccountEmail()]
		for _, c := range []map[string]any{work, primary} {
			r := c["myRights"].(map[string]any)
			if r["mayReadItems"] != true || r["mayAddItems"] != false || r["mayUpdateAll"] != false ||
				r["mayRemoveAll"] != false || r["mayDelete"] != false {
				t.Fatalf("myRights of imported calendar = %v", r)
			}
		}

		// An imported calendar says where it comes from; an own one does not.
		source := func(remoteID, account string) map[string]any {
			return map[string]any{"provider": "google", "account": account, "remoteId": remoteID}
		}
		if got := work["source"]; !reflect.DeepEqual(got, source("work@group.test", fake.AccountEmail())) {
			t.Fatalf("source of Work = %v", got)
		}
		if got, ok := cals["Own"]["source"]; !ok || got != nil {
			t.Fatalf("source of the own calendar = %v, present %v", got, ok)
		}

		// Changed, moved, deleted; the series is renamed and keeps its
		// exceptions, and gains one.
		fake.PutEvent("primary", withID(gTimed("Dentist (changed)", "2026-03-02T09:00:00+01:00", "2026-03-02T10:00:00+01:00"), dentist))
		fake.PutEvent("primary", withID(gTimed("Lunch", "2026-03-04T12:30:00+01:00", "2026-03-04T13:30:00+01:00"), lunch))
		fake.PutEvent("primary", withID(gTimed("Sync", "2026-03-09T09:00:00+01:00", "2026-03-09T09:15:00+01:00", "RRULE:FREQ=WEEKLY;COUNT=4"), series))
		sync()
		expect("after changes",
			"2026-03-02T09:00:00 Dentist (changed)", "2026-03-04T12:30:00 Lunch",
			"2026-03-09T09:00:00 Sync", "2026-03-16T11:00:00 Standup late", "2026-03-30T09:00:00 Sync",
			"2026-04-06T00:00:00 Holiday", "2026-05-11T09:00:00 Invitation")
		fake.DeleteEvent("primary", dentist)
		fake.CancelInstance("primary", series, gOriginal("2026-03-30T09:00:00+02:00"))
		sync()
		afterDelete := []string{
			"2026-03-04T12:30:00 Lunch", "2026-03-09T09:00:00 Sync", "2026-03-16T11:00:00 Standup late",
			"2026-04-06T00:00:00 Holiday", "2026-05-11T09:00:00 Invitation",
		}
		expect("after delete", afterDelete...)

		// An expired token leads to a full read, which also removes what is
		// gone at Google.
		fake.ExpireSyncTokens("")
		fake.DeleteEvent("primary", lunch)
		sync()
		expect("after expired token", afterDelete[1:]...)

		// Client changes to imported data are refused.
		_, ids := occurrences()
		holiday := ids["2026-04-06T00:00:00 Holiday"]
		occ := ids["2026-03-09T09:00:00 Sync"]
		master, _, _ := strings.Cut(occ, "_")
		var set struct {
			NotCreated   map[string]map[string]any `json:"notCreated"`
			NotUpdated   map[string]map[string]any `json:"notUpdated"`
			NotDestroyed map[string]map[string]any `json:"notDestroyed"`
		}
		call("CalendarEvent/set", map[string]any{
			"create": map[string]any{"e": map[string]any{"@type": "Event", "calendarId": work["id"], "title": "x", "start": "2026-06-01T09:00:00"}},
			"update": map[string]any{holiday: map[string]any{"title": "x"}, occ: map[string]any{"title": "x"}},
		}, &set)
		if set.NotCreated["e"]["type"] != "forbidden" || set.NotUpdated[holiday]["type"] != "forbidden" || set.NotUpdated[occ]["type"] != "forbidden" {
			t.Fatalf("event create/update = %+v", set)
		}
		call("CalendarEvent/set", map[string]any{"destroy": []string{master, occ}}, &set)
		if set.NotDestroyed[master]["type"] != "forbidden" || set.NotDestroyed[occ]["type"] != "forbidden" {
			t.Fatalf("event destroy = %+v", set)
		}
		workID := work["id"].(string)
		call("Calendar/set", map[string]any{"update": map[string]any{workID: map[string]any{"name": "x"}}, "destroy": []string{workID}}, &set)
		if set.NotUpdated[workID]["type"] != "forbidden" || set.NotDestroyed[workID]["type"] != "forbidden" {
			t.Fatalf("calendar set = %+v", set)
		}
		expect("after refused changes", afterDelete[1:]...)

		// An invitation arriving after the import replaces the imported copy.
		later := gTimed("Later", "2026-05-18T09:00:00+02:00", "2026-05-18T10:00:00+02:00")
		later["iCalUID"] = "later@example.test"
		fake.PutEvent("primary", later)
		sync()
		addOwn("later@example.test", "Later", "2026-05-18T09:00:00")
		sync()
		expect("after the invitation", append(slices.Clone(afterDelete[1:]), "2026-05-18T09:00:00 Later")...)

		// Switching a calendar off empties it on the next pass; switching it on
		// reads it in full.
		rows, err := st.Meta().ListImportedCalendars(ctx, pid, store.CalendarProviderGoogle)
		if err != nil {
			t.Fatalf("list imported: %v", err)
		}
		var workRow store.CalendarID
		for _, c := range rows {
			if c.Name == "Work" {
				workRow = c.ID
			}
		}
		toggle := func(enabled bool) {
			t.Helper()
			b, _ := json.Marshal(map[string]any{"enabled": enabled})
			req, err := http.NewRequest(http.MethodPatch,
				abase+grants+"/google/calendars/"+strconv.FormatUint(uint64(workRow), 10), bytes.NewReader(b))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+boot.Key)
			res, err := aclient.Do(req)
			if err != nil {
				t.Fatalf("toggle: %v", err)
			}
			defer res.Body.Close()
			if res.StatusCode >= 300 {
				out, _ := io.ReadAll(res.Body)
				t.Fatalf("toggle: %d %s", res.StatusCode, out)
			}
			sync()
		}
		withHoliday, _ := occurrences()
		withoutHoliday := slices.DeleteFunc(slices.Clone(withHoliday), func(s string) bool { return strings.HasSuffix(s, " Holiday") })
		toggle(false)
		expect("calendar switched off", withoutHoliday...)
		if _, ok := calendarsByName()["Work"]; !ok {
			t.Fatalf("switched off calendar Work is gone")
		}
		toggle(true)
		expect("calendar switched on", withHoliday...)

		// A calendar removed at Google is removed here.
		fake.RemoveCalendar("work@group.test")
		sync()
		if _, ok := calendarsByName()["Work"]; ok {
			t.Fatalf("calendar Work still present")
		}

		// Connecting another account: the source follows the grant, and
		// Calendar/changes reports the calendar.
		var before struct {
			State string `json:"state"`
		}
		call("Calendar/get", map[string]any{"ids": []string{}}, &before)
		first := fake.AccountEmail()
		fake.SetAccountEmail("other@gmail.example")
		consent()
		followed := calendarsByName()[first]
		if got := followed["source"]; !reflect.DeepEqual(got, source(first, "other@gmail.example")) {
			t.Fatalf("source after reconnect = %v", got)
		}
		var changes struct {
			Updated []string `json:"updated"`
		}
		call("Calendar/changes", map[string]any{"sinceState": before.State}, &changes)
		if !slices.Contains(changes.Updated, followed["id"].(string)) {
			t.Fatalf("changes after reconnect = %v", changes.Updated)
		}

		// Revoked access stops the import and records why.
		fake.RevokeAll()
		err = worker.SyncOnce(ctx, pid)
		if err == nil || !(errors.Is(err, imip.ErrNoCalendarGrant) || strings.Contains(err.Error(), "unauthorized")) {
			t.Fatalf("sync after revoke: %v", err)
		}
		g, err := st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle)
		if err != nil || g.Status != store.CalendarGrantStatusNeedsConsent {
			t.Fatalf("grant after revoke = %+v err=%v", g, err)
		}
		req, err := http.NewRequest(http.MethodGet, abase+grants, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+boot.Key)
		res, err := aclient.Do(req)
		if err != nil {
			t.Fatalf("grant view: %v", err)
		}
		view, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(view), `"status":"needs-consent"`) {
			t.Fatalf("grant view after revoke: %d %s", res.StatusCode, view)
		}
		imported, err := st.Meta().ListImportedCalendars(ctx, pid, store.CalendarProviderGoogle)
		if err != nil || len(imported) != 1 || imported[0].Import.LastError == "" || imported[0].Import.LastSyncAt.IsZero() {
			t.Fatalf("imported calendars after revoke = %+v err=%v", imported, err)
		}
	})
}

// withID names the Google event a resource replaces.
func withID(ev map[string]any, id string) map[string]any {
	ev["id"] = id
	ev["iCalUID"] = id + "@google.com"
	return ev
}
