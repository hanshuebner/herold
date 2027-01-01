package plugin

import (
	"context"
	"errors"
	"testing"
)

func TestManifest_Validate_Calendar(t *testing.T) {
	m := Manifest{Name: "p", Version: "1.0.0", ABIVersion: ABIVersion, Type: TypeCalendar, Lifecycle: LifecycleLongRunning}
	if err := m.Validate(); err != nil {
		t.Fatalf("calendar manifest rejected: %v", err)
	}
	m.Type = "calendars"
	if err := m.Validate(); err == nil {
		t.Fatal("unknown type accepted")
	}
}

func TestClassifyCalendarErr(t *testing.T) {
	mk := func(data string) error {
		return classifyCalendarErr(&Error{Code: ErrCodeInternalError, Message: "m", Data: []byte(data)})
	}
	cases := []struct {
		err  error
		want error
	}{
		{mk(`{"kind":"unauthorized"}`), ErrCalendarUnauthorized},
		{mk(`{"kind":"not_found"}`), ErrCalendarNotFound},
		{mk(`{"kind":"transient"}`), ErrCalendarTransient},
		{mk(`{"kind":"invalid"}`), ErrCalendarInvalid},
		{mk(`{"kind":"weird"}`), ErrCalendarTransient},
		{mk(``), ErrCalendarTransient},
		{classifyCalendarErr(&Error{Code: ErrCodeTimeout, Message: "t"}), ErrCalendarTransient},
	}
	for i, c := range cases {
		if !errors.Is(c.err, c.want) {
			t.Errorf("case %d: %v does not match %v", i, c.err, c.want)
		}
	}
}

func TestCalendarClient_UnknownPluginIsTransient(t *testing.T) {
	m := NewManager(ManagerOptions{})
	_, err := m.CalendarClient("nope").UpsertEvent(context.Background(), CalendarUpsertEventParams{})
	if !errors.Is(err, ErrCalendarTransient) || !errors.Is(err, ErrCalendarNotReady) {
		t.Fatalf("err = %v", err)
	}
	// A failure the plugin answers with is a different one.
	if errors.Is(classifyCalendarErr(errors.New("rate limit")), ErrCalendarNotReady) {
		t.Fatalf("a failed call matches ErrCalendarNotReady")
	}
}
