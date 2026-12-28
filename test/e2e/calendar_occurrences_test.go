package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/calendars"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// TestCalendarOccurrences_QueryGetSet drives the occurrence ids of an
// expanded CalendarEvent/query through /get, /set and /changes on a
// weekly series with one moved and one excluded occurrence. The window
// spans the end of daylight saving time in Europe/Berlin.
func TestCalendarOccurrences_QueryGetSet(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		st := fixtures.Prepare(t, newStore)
		ctx := context.Background()
		h, _ := testharness.Start(t, testharness.Options{
			Store:     st,
			Listeners: []testharness.ListenerSpec{{Name: "jmap", Protocol: "jmap"}},
		})
		p, err := st.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: "occurrences@example.test",
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		const key = "hk_occurrences_test"
		if _, err := st.Meta().InsertAPIKey(ctx, store.APIKey{
			PrincipalID: p.ID, Hash: protoadmin.HashAPIKey(key), Name: "test",
		}); err != nil {
			t.Fatalf("InsertAPIKey: %v", err)
		}
		dir := directory.New(st.Meta(), h.Logger, h.Clock, nil)
		js := protojmap.NewServer(st, dir, nil, h.Logger, h.Clock, protojmap.Options{
			DefaultMethodDeadline: testharness.JMAPTestMethodDeadline,
		})
		calendars.Register(js.Registry(), st, h.Logger, h.Clock)
		if err := h.AttachJMAP("jmap", js, protojmap.ListenerModePlain); err != nil {
			t.Fatalf("AttachJMAP: %v", err)
		}
		client, base := h.DialJMAPByName(ctx, "jmap")
		account := string(protojmap.AccountIDForPrincipal(p.ID))

		call := func(method string, args map[string]any, out any) {
			t.Helper()
			args["accountId"] = account
			body, err := json.Marshal(map[string]any{
				"using":       []protojmap.CapabilityID{protojmap.CapabilityCore, protojmap.CapabilityJMAPCalendars},
				"methodCalls": []any{[]any{method, args, "c0"}},
			})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			req, err := http.NewRequest(http.MethodPost, base+"/jmap", bytes.NewReader(body))
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			res, err := client.Do(req)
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
		type setResult struct {
			NewState     string                     `json:"newState"`
			Created      map[string]map[string]any  `json:"created"`
			Updated      map[string]any             `json:"updated"`
			Destroyed    []string                   `json:"destroyed"`
			NotCreated   map[string]json.RawMessage `json:"notCreated"`
			NotUpdated   map[string]json.RawMessage `json:"notUpdated"`
			NotDestroyed map[string]json.RawMessage `json:"notDestroyed"`
		}

		var cal setResult
		call("Calendar/set", map[string]any{"create": map[string]any{"c": map[string]any{"name": "Work"}}}, &cal)
		var made setResult
		call("CalendarEvent/set", map[string]any{"create": map[string]any{"e": map[string]any{
			"@type": "Event", "calendarId": cal.Created["c"]["id"],
			"title": "Weekly", "description": "series",
			"start": "2026-10-12T09:00:00", "duration": "PT1H", "timeZone": "Europe/Berlin",
			"recurrenceRules": []any{map[string]any{"@type": "RecurrenceRule", "frequency": "weekly", "count": 4}},
			"recurrenceOverrides": map[string]any{
				"2026-10-19T09:00:00": map[string]any{"start": "2026-10-20T11:00:00", "duration": "PT2H", "title": "Moved"},
				"2026-10-26T09:00:00": map[string]any{"excluded": true},
			},
		}}}, &made)
		master, _ := made.Created["e"]["id"].(string)
		if master == "" {
			t.Fatalf("create: %s", made.NotCreated["e"])
		}

		query := func() []string {
			t.Helper()
			var out struct {
				IDs []string `json:"ids"`
			}
			call("CalendarEvent/query", map[string]any{
				"expandRecurrences": true,
				"filter":            map[string]any{"startAfter": "2026-10-01T00:00:00Z", "startBefore": "2026-12-01T00:00:00Z"},
			}, &out)
			return out.IDs
		}
		get := func(ids ...string) (map[string]map[string]any, []string) {
			t.Helper()
			var out struct {
				List     []map[string]any `json:"list"`
				NotFound []string         `json:"notFound"`
			}
			call("CalendarEvent/get", map[string]any{"ids": ids}, &out)
			byID := map[string]map[string]any{}
			for _, ev := range out.List {
				byID[ev["id"].(string)] = ev
			}
			return byID, out.NotFound
		}
		expect := func(ev map[string]any, want map[string]any) {
			t.Helper()
			for k, v := range want {
				if ev[k] != v {
					t.Errorf("%v %s = %v, want %v", ev["id"], k, ev[k], v)
				}
			}
		}

		first := master + "_20261012T090000"
		moved := master + "_20261019T090000"
		excluded := master + "_20261026T090000"
		last := master + "_20261102T090000"
		ids := query()
		if !slices.Equal(ids, []string{first, moved, last}) {
			t.Fatalf("query ids = %v", ids)
		}
		if again := query(); !slices.Equal(ids, again) {
			t.Fatalf("ids not stable: %v then %v", ids, again)
		}

		got, notFound := get(first, moved, last, excluded, master+"_20261013T090000", master+"_garbage", master+"_")
		if len(got) != 3 || len(notFound) != 4 {
			t.Fatalf("get: list=%v notFound=%v", got, notFound)
		}
		for id, ev := range got {
			expect(ev, map[string]any{"baseEventId": master, "description": "series", "timeZone": "Europe/Berlin"})
			for _, k := range []string{"recurrenceRules", "recurrenceOverrides"} {
				if _, ok := ev[k]; ok {
					t.Errorf("%s carries %s", id, k)
				}
			}
		}
		expect(got[first], map[string]any{"recurrenceId": "2026-10-12T09:00:00", "start": "2026-10-12T09:00:00", "duration": "PT1H", "title": "Weekly"})
		expect(got[moved], map[string]any{"recurrenceId": "2026-10-19T09:00:00", "start": "2026-10-20T11:00:00", "duration": "PT2H", "title": "Moved"})
		// The wall clock holds across the DST change.
		expect(got[last], map[string]any{"recurrenceId": "2026-11-02T09:00:00", "start": "2026-11-02T09:00:00", "duration": "PT1H"})

		var state struct {
			State string `json:"state"`
		}
		call("CalendarEvent/get", map[string]any{"ids": []string{}}, &state)

		var upd setResult
		call("CalendarEvent/set", map[string]any{"update": map[string]any{
			last:     map[string]any{"title": "Only this one", "duration": "PT30M"},
			excluded: map[string]any{"title": "x"},
		}}, &upd)
		if _, ok := upd.Updated[last]; !ok || upd.NotUpdated[excluded] == nil {
			t.Fatalf("set: %+v %s %s", upd.Updated, upd.NotUpdated[last], upd.NotUpdated[excluded])
		}
		got, _ = get(first, moved, last, master)
		expect(got[last], map[string]any{"title": "Only this one", "duration": "PT30M", "start": "2026-11-02T09:00:00"})
		expect(got[first], map[string]any{"title": "Weekly", "duration": "PT1H"})
		expect(got[moved], map[string]any{"title": "Moved", "duration": "PT2H"})
		expect(got[master], map[string]any{"title": "Weekly", "duration": "PT1H", "start": "2026-10-12T09:00:00"})
		if n := len(got[master]["recurrenceOverrides"].(map[string]any)); n != 3 {
			t.Errorf("master overrides = %v", got[master]["recurrenceOverrides"])
		}

		var del setResult
		call("CalendarEvent/set", map[string]any{"destroy": []string{first}}, &del)
		if !slices.Equal(del.Destroyed, []string{first}) {
			t.Fatalf("destroy: %+v %s", del.Destroyed, del.NotDestroyed[first])
		}
		if ids := query(); !slices.Equal(ids, []string{moved, last}) {
			t.Fatalf("query after destroy = %v", ids)
		}
		if _, notFound := get(first); len(notFound) != 1 {
			t.Errorf("destroyed occurrence still found")
		}

		var changes struct {
			Created   []string `json:"created"`
			Updated   []string `json:"updated"`
			Destroyed []string `json:"destroyed"`
		}
		call("CalendarEvent/changes", map[string]any{"sinceState": state.State}, &changes)
		if !slices.Equal(changes.Updated, []string{master}) || len(changes.Created)+len(changes.Destroyed) != 0 {
			t.Errorf("changes = %+v, want the master updated", changes)
		}
	})
}
