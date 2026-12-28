package sdk_test

import (
	"context"
	"encoding/json"
	"testing"

	plug "github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/plugins/sdk"
)

type calendarHandler struct {
	handler
	upsert  sdk.CalendarUpsertEventParams
	changes sdk.CalendarListChangesParams
	err     error
}

func (c *calendarHandler) CalendarUpsertEvent(_ context.Context, in sdk.CalendarUpsertEventParams) (sdk.CalendarUpsertEventResult, error) {
	c.upsert = in
	if c.err != nil {
		return sdk.CalendarUpsertEventResult{}, c.err
	}
	return sdk.CalendarUpsertEventResult{RemoteEventID: "ev1"}, nil
}

func (c *calendarHandler) CalendarDeleteEvent(_ context.Context, _ sdk.CalendarDeleteEventParams) error {
	return c.err
}

func calendarManifest() sdk.Manifest {
	return sdk.Manifest{
		Name: "calplug", Version: "v", Type: plug.TypeCalendar,
		Lifecycle: plug.LifecycleLongRunning, ABIVersion: plug.ABIVersion,
	}
}

func TestSDK_Calendar_UpsertAndDelete(t *testing.T) {
	h := &calendarHandler{}
	resps := runHarness(t, calendarManifest(), h, []string{
		`{"jsonrpc":"2.0","id":1,"method":"calendar.upsert_event","params":{"access_token":"tok","calendar_id":"primary","ical_uid":"u1","sequence":3,"ics":"BEGIN:VCALENDAR","remote_event_id":"r9"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"calendar.delete_event","params":{"access_token":"tok","calendar_id":"primary","remote_event_id":"r9"}}`,
	})
	if len(resps) != 2 {
		t.Fatalf("got %d responses, want 2", len(resps))
	}
	if resps[0].Error != nil || string(resps[0].Result) != `{"remote_event_id":"ev1"}` {
		t.Fatalf("upsert: err=%v result=%s", resps[0].Error, resps[0].Result)
	}
	if got := h.upsert; got.AccessToken != "tok" || got.ICalUID != "u1" || got.Sequence != 3 || got.RemoteEventID != "r9" || got.ICS != "BEGIN:VCALENDAR" {
		t.Fatalf("handler saw %+v", got)
	}
	if resps[1].Error != nil || string(resps[1].Result) != `{}` {
		t.Fatalf("delete: err=%v result=%s", resps[1].Error, resps[1].Result)
	}
}

func TestSDK_Calendar_ErrorKinds(t *testing.T) {
	for _, kind := range []string{sdk.KindUnauthorized, sdk.KindNotFound, sdk.KindTransient, sdk.KindInvalid} {
		h := &calendarHandler{err: sdk.NewKindError(kind, "boom %d", 1)}
		resps := runHarness(t, calendarManifest(), h, []string{
			`{"jsonrpc":"2.0","id":1,"method":"calendar.upsert_event","params":{}}`,
			`{"jsonrpc":"2.0","id":2,"method":"calendar.delete_event","params":{}}`,
		})
		if len(resps) != 2 {
			t.Fatalf("%s: got %d responses", kind, len(resps))
		}
		for _, r := range resps {
			if r.Error == nil {
				t.Fatalf("%s: expected error", kind)
			}
			var d plug.CalendarErrorData
			if err := json.Unmarshal(r.Error.Data, &d); err != nil || d.Kind != kind {
				t.Fatalf("%s: data = %s", kind, r.Error.Data)
			}
			if r.Error.Message != "boom 1" {
				t.Fatalf("%s: message = %q", kind, r.Error.Message)
			}
		}
	}
}

func TestSDK_Calendar_PlainErrorHasNoKind(t *testing.T) {
	h := &calendarHandler{err: context.DeadlineExceeded}
	resps := runHarness(t, calendarManifest(), h, []string{
		`{"jsonrpc":"2.0","id":1,"method":"calendar.delete_event","params":{}}`,
	})
	if len(resps) != 1 || resps[0].Error == nil || len(resps[0].Error.Data) != 0 {
		t.Fatalf("unexpected: %+v", resps)
	}
}

func TestSDK_Calendar_HandlerMissing(t *testing.T) {
	resps := runHarness(t, calendarManifest(), &handler{}, []string{
		`{"jsonrpc":"2.0","id":1,"method":"calendar.upsert_event","params":{}}`,
	})
	if len(resps) != 1 || resps[0].Error == nil || resps[0].Error.Code != plug.ErrCodeMethodNotFound {
		t.Fatalf("unexpected: %+v", resps)
	}
}
