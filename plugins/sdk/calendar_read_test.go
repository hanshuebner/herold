package sdk_test

import (
	"context"
	"encoding/json"
	"testing"

	plug "github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/plugins/sdk"
)

func (c *calendarHandler) CalendarListCalendars(_ context.Context, in sdk.CalendarListCalendarsParams) (sdk.CalendarListCalendarsResult, error) {
	if c.err != nil {
		return sdk.CalendarListCalendarsResult{}, c.err
	}
	return sdk.CalendarListCalendarsResult{Calendars: []sdk.CalendarInfo{{ID: in.AccessToken, Summary: "Work", Primary: true}}}, nil
}

func (c *calendarHandler) CalendarListChanges(_ context.Context, in sdk.CalendarListChangesParams) (sdk.CalendarListChangesResult, error) {
	c.changes = in
	if c.err != nil {
		return sdk.CalendarListChangesResult{}, c.err
	}
	return sdk.CalendarListChangesResult{
		Events:        []sdk.CalendarChange{{RemoteEventID: "e1", Status: "cancelled"}},
		NextSyncToken: "s2",
	}, nil
}

func TestSDK_Calendar_Reads(t *testing.T) {
	h := &calendarHandler{}
	resps := runHarness(t, calendarManifest(), h, []string{
		`{"jsonrpc":"2.0","id":1,"method":"calendar.list_calendars","params":{"access_token":"tok"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"calendar.list_changes","params":{"access_token":"tok","calendar_id":"c1","sync_token":"s1","page_token":"p1"}}`,
	})
	if len(resps) != 2 {
		t.Fatalf("got %d responses, want 2", len(resps))
	}
	got := map[string]string{}
	for _, r := range resps {
		if r.Error != nil {
			t.Fatalf("error: %v", r.Error)
		}
		got[string(r.ID)] = string(r.Result)
	}
	if want := `{"calendars":[{"id":"tok","summary":"Work","primary":true}]}`; got["1"] != want {
		t.Fatalf("list_calendars = %s", got["1"])
	}
	if want := `{"events":[{"remote_event_id":"e1","status":"cancelled"}],"next_sync_token":"s2"}`; got["2"] != want {
		t.Fatalf("list_changes = %s", got["2"])
	}
	want := sdk.CalendarListChangesParams{AccessToken: "tok", CalendarID: "c1", SyncToken: "s1", PageToken: "p1"}
	if h.changes != want {
		t.Fatalf("handler saw %+v", h.changes)
	}
}

func TestSDK_Calendar_ReadErrorKinds(t *testing.T) {
	h := &calendarHandler{err: sdk.NewKindError(sdk.KindSyncTokenExpired, "gone")}
	resps := runHarness(t, calendarManifest(), h, []string{
		`{"jsonrpc":"2.0","id":1,"method":"calendar.list_changes","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"calendar.list_calendars","params":{}}`,
	})
	if len(resps) != 2 {
		t.Fatalf("got %d responses, want 2", len(resps))
	}
	for _, r := range resps {
		var d plug.CalendarErrorData
		if r.Error == nil || json.Unmarshal(r.Error.Data, &d) != nil || d.Kind != "sync-token-expired" {
			t.Fatalf("unexpected: %+v", r)
		}
	}
}
