package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

func TestEnsureOwnerAttendeeStatus(t *testing.T) {
	status := func(e calendarEvent, email string) string {
		for _, a := range e.Attendees {
			if strings.EqualFold(a.Email, email) {
				return a.ResponseStatus
			}
		}
		return "<absent>"
	}
	t.Run("added with the status", func(t *testing.T) {
		e := calendarEvent{Attendees: []eventAttendee{{Email: "alice@example.org", ResponseStatus: "needsAction"}}}
		e.ensureOwnerAttendee("me@gmail.example", "tentative")
		if got := status(e, "me@gmail.example"); got != "tentative" || len(e.Attendees) != 2 {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("named owner takes the status", func(t *testing.T) {
		e := calendarEvent{Attendees: []eventAttendee{{Email: "Me@Gmail.example", ResponseStatus: "needsAction"}, {Email: "bob@example.org", ResponseStatus: "declined"}}}
		e.ensureOwnerAttendee("me@gmail.example", "accepted")
		if status(e, "me@gmail.example") != "accepted" || status(e, "bob@example.org") != "declined" || len(e.Attendees) != 2 {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
	t.Run("empty status adds needsAction and keeps a named status", func(t *testing.T) {
		e := calendarEvent{}
		e.ensureOwnerAttendee("me@gmail.example", "")
		if status(e, "me@gmail.example") != "needsAction" {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
		n := calendarEvent{Attendees: []eventAttendee{{Email: "me@gmail.example", ResponseStatus: "declined"}}}
		n.ensureOwnerAttendee("me@gmail.example", "")
		if status(n, "me@gmail.example") != "declined" {
			t.Fatalf("attendees = %+v", n.Attendees)
		}
	})
	t.Run("organizer owner is not added", func(t *testing.T) {
		e := calendarEvent{Organizer: &eventOrganizer{Email: "me@gmail.example"}}
		e.ensureOwnerAttendee("me@gmail.example", "accepted")
		if len(e.Attendees) != 0 {
			t.Fatalf("attendees = %+v", e.Attendees)
		}
	})
}

// The owner attendee carries response_status on create and on update; an
// unknown status is refused as invalid.
func TestPlugin_ResponseStatusOnOwnerAttendee(t *testing.T) {
	const googleAddr = "me@gmail.example"
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: googleAddr})
	cc := startPlugin(t, fake, nil)
	tok := fake.NewAccessToken()
	ctx := context.Background()
	params := plugin.CalendarUpsertEventParams{
		AccessToken: tok, CalendarID: "primary", ICalUID: "uid-1@example.org", ICS: ics("0"),
		OwnerEmail: googleAddr, ResponseStatus: plugin.CalendarResponseAccepted,
	}
	created, err := cc.UpsertEvent(ctx, params)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if got, ok := fake.Events()[0].AttendeeStatus(googleAddr); !ok || got != "accepted" {
		t.Fatalf("created owner status = %q %v", got, ok)
	}

	params.RemoteEventID = created.RemoteEventID
	params.ResponseStatus = plugin.CalendarResponseTentative
	if _, err := cc.UpsertEvent(ctx, params); err != nil {
		t.Fatalf("update: %v", err)
	}
	if got, _ := fake.Events()[0].AttendeeStatus(googleAddr); got != "tentative" {
		t.Fatalf("updated owner status = %q", got)
	}
	if got, _ := fake.Events()[0].AttendeeStatus("alice@example.org"); got != "needsAction" {
		t.Fatalf("other attendee status = %q", got)
	}

	// Absent status on an update: needsAction for an owner the plugin adds.
	params.ResponseStatus = ""
	if _, err := cc.UpsertEvent(ctx, params); err != nil {
		t.Fatalf("update without status: %v", err)
	}
	if got, _ := fake.Events()[0].AttendeeStatus(googleAddr); got != "needsAction" {
		t.Fatalf("status without response_status = %q", got)
	}

	params.ResponseStatus = "declined"
	if _, err := cc.UpsertEvent(ctx, params); !errors.Is(err, plugin.ErrCalendarInvalid) {
		t.Fatalf("declined = %v, want invalid", err)
	}
}

// An owner the invitation already names as attendee gets the status too.
func TestPlugin_ResponseStatusOnNamedOwner(t *testing.T) {
	const googleAddr = "alice@example.org"
	fake := fakegcal.New(t, fakegcal.Options{UserEmail: googleAddr})
	cc := startPlugin(t, fake, nil)
	_, err := cc.UpsertEvent(context.Background(), plugin.CalendarUpsertEventParams{
		AccessToken: fake.NewAccessToken(), CalendarID: "primary", ICalUID: "uid-1@example.org", ICS: ics("0"),
		OwnerEmail: googleAddr, ResponseStatus: plugin.CalendarResponseTentative,
	})
	if err != nil {
		t.Fatal(err)
	}
	evs := fake.Events()
	if got, _ := evs[0].AttendeeStatus(googleAddr); got != "tentative" || len(evs[0].Body["attendees"].([]any)) != 1 {
		t.Fatalf("attendees = %v", evs[0].Body["attendees"])
	}
}
