package main

import (
	"time"

	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

// demoCalendarID is the second calendar of the demo account.
const demoCalendarID = "team@group.calendar.google.com"

// seedDemo gives the account a second calendar and events around now in both
// calendars, weekly and daily series among them, so an import shows content in
// the current week.
func seedDemo(s *fakegcal.Server, now time.Time) {
	s.AddCalendar(fakegcal.Calendar{
		ID: demoCalendarID, Summary: "Team", TimeZone: "Europe/Berlin",
		BackgroundColor: "#f4511e", AccessRole: "reader",
	})
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	timed := func(summary string, day, hour int, rules ...string) map[string]any {
		start := today.AddDate(0, 0, day).Add(time.Duration(hour) * time.Hour)
		at := func(t time.Time) map[string]any {
			return map[string]any{"dateTime": t.Format("2006-01-02T15:04:05"), "timeZone": "Europe/Berlin"}
		}
		ev := map[string]any{"summary": summary, "start": at(start), "end": at(start.Add(time.Hour))}
		if len(rules) > 0 {
			ev["recurrence"] = rules
		}
		return ev
	}
	primary := s.AccountEmail()
	s.PutEvent(primary, timed("Dentist", 0, 15))
	s.PutEvent(primary, timed("Lunch with Robin", 1, 12))
	s.PutEvent(primary, timed("Weekly review", -7, 10, "RRULE:FREQ=WEEKLY"))
	s.PutEvent(demoCalendarID, timed("Team standup", -7, 9, "RRULE:FREQ=DAILY"))
	s.PutEvent(demoCalendarID, timed("Release planning", 0, 14))
}
