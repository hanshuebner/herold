package main

// toics.go renders a Calendar API v3 Event resource as iCalendar, the reverse
// of convert.go.

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hanshuebner/herold/plugins/sdk"
)

// apiEvent is the subset of the Event resource events.list answers with that
// the plugin reads.
type apiEvent struct {
	ID                string          `json:"id"`
	ICalUID           string          `json:"iCalUID"`
	Status            string          `json:"status"`
	Summary           string          `json:"summary"`
	Location          string          `json:"location"`
	Description       string          `json:"description"`
	Start             *eventTime      `json:"start"`
	End               *eventTime      `json:"end"`
	Sequence          int             `json:"sequence"`
	Transparency      string          `json:"transparency"`
	Recurrence        []string        `json:"recurrence"`
	RecurringEventID  string          `json:"recurringEventId"`
	OriginalStartTime *eventTime      `json:"originalStartTime"`
	Attendees         []eventAttendee `json:"attendees"`
	Organizer         *eventOrganizer `json:"organizer"`
	Updated           string          `json:"updated"`
}

// change renders e as one entry of calendar.list_changes.
func (e apiEvent) change() sdk.CalendarChange {
	c := sdk.CalendarChange{
		RemoteEventID:    e.ID,
		ICalUID:          e.ICalUID,
		Status:           e.Status,
		RecurringEventID: e.RecurringEventID,
	}
	if c.Status == "" {
		c.Status = "confirmed"
	}
	if t := e.OriginalStartTime; t != nil {
		c.OriginalStart = &sdk.CalendarEventTime{Date: t.Date, DateTime: t.DateTime, TimeZone: t.TimeZone}
	}
	if c.Status != "cancelled" {
		ics, ok := e.ics()
		if !ok {
			sdk.Logf("warn", "%s: event %s has no usable start; sent without iCalendar text", pluginName, e.ID)
		}
		c.ICS = ics
	}
	return c
}

// ics renders e as a VCALENDAR with one VEVENT. ok is false when the event has
// no UID or no readable start.
func (e apiEvent) ics() (string, bool) {
	uid := cleanValue(e.ICalUID)
	if uid == "" || e.Start == nil {
		return "", false
	}
	start, ok := icsTime("DTSTART", *e.Start)
	if !ok {
		return "", false
	}
	var b strings.Builder
	line := func(s string) { foldLine(&b, s) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//herold//" + pluginName + "//EN")
	line("BEGIN:VEVENT")
	line("UID:" + uid)
	stamp := time.Unix(0, 0).UTC()
	if t, err := time.Parse(time.RFC3339, e.Updated); err == nil {
		stamp = t.UTC()
	}
	line("DTSTAMP:" + stamp.Format(layoutDateTime) + "Z")
	if e.OriginalStartTime != nil {
		if rid, ok := icsTime("RECURRENCE-ID", *e.OriginalStartTime); ok {
			line(rid)
		}
	}
	line(start)
	if e.End != nil {
		if end, ok := icsTime("DTEND", *e.End); ok {
			line(end)
		}
	}
	line("SEQUENCE:" + strconv.Itoa(max(e.Sequence, 0)))
	if e.Summary != "" {
		line("SUMMARY:" + escapeText(e.Summary))
	}
	if e.Location != "" {
		line("LOCATION:" + escapeText(e.Location))
	}
	if e.Description != "" {
		line("DESCRIPTION:" + escapeText(e.Description))
	}
	switch e.Status {
	case "confirmed", "tentative":
		line("STATUS:" + strings.ToUpper(e.Status))
	}
	if e.Transparency == "transparent" {
		line("TRANSP:TRANSPARENT")
	}
	for _, r := range e.Recurrence {
		if isRecurrenceLine(r) {
			line(r)
		}
	}
	if o := e.Organizer; o != nil {
		if addr := cleanAddr(o.Email); addr != "" {
			line("ORGANIZER" + cnParam(o.DisplayName) + ":mailto:" + addr)
		}
	}
	for _, a := range e.Attendees {
		addr := cleanAddr(a.Email)
		if addr == "" {
			continue
		}
		p := "ATTENDEE" + cnParam(a.DisplayName)
		switch a.ResponseStatus {
		case "accepted":
			p += ";PARTSTAT=ACCEPTED"
		case "declined":
			p += ";PARTSTAT=DECLINED"
		case "tentative":
			p += ";PARTSTAT=TENTATIVE"
		default:
			p += ";PARTSTAT=NEEDS-ACTION"
		}
		if a.Optional {
			p += ";ROLE=OPT-PARTICIPANT"
		}
		line(p + ":mailto:" + addr)
	}
	line("END:VEVENT")
	line("END:VCALENDAR")
	return b.String(), true
}

// icsTime renders an Event start, end or originalStartTime as the property
// name. A date-time in a known IANA zone is written as local time with TZID,
// any other one in UTC.
func icsTime(name string, t eventTime) (string, bool) {
	if t.Date != "" {
		d, err := time.Parse("2006-01-02", t.Date)
		if err != nil {
			return "", false
		}
		return name + ";VALUE=DATE:" + d.Format(layoutDate), true
	}
	var loc *time.Location
	if t.TimeZone != "" && t.TimeZone != "UTC" && t.TimeZone != "Local" {
		if l, err := time.LoadLocation(t.TimeZone); err == nil {
			loc = l
		}
	}
	v, err := time.Parse(time.RFC3339, t.DateTime)
	if err != nil {
		// A date-time without an offset is local to the named zone.
		in := loc
		if in == nil {
			in = time.UTC
		}
		if v, err = time.ParseInLocation("2006-01-02T15:04:05", t.DateTime, in); err != nil {
			return "", false
		}
	}
	if loc == nil {
		return name + ":" + v.UTC().Format(layoutDateTime) + "Z", true
	}
	return name + ";TZID=" + t.TimeZone + ":" + v.In(loc).Format(layoutDateTime), true
}

// isRecurrenceLine accepts the content lines the Event resource's recurrence
// member carries.
func isRecurrenceLine(s string) bool {
	if strings.ContainsAny(s, "\r\n") {
		return false
	}
	for _, p := range []string{"RRULE", "EXRULE", "RDATE", "EXDATE"} {
		if len(s) > len(p) && strings.HasPrefix(s, p) && (s[len(p)] == ':' || s[len(p)] == ';') {
			return true
		}
	}
	return false
}

// cleanValue drops control characters, which would end or corrupt a content
// line.
func cleanValue(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s))
}

func cleanAddr(s string) string {
	s = cleanValue(s)
	if !strings.Contains(s, "@") || strings.ContainsAny(s, " \"") {
		return ""
	}
	return s
}

// cnParam renders a display name as a quoted CN parameter.
func cnParam(name string) string {
	name = cleanValue(strings.ReplaceAll(name, `"`, "'"))
	if name == "" {
		return ""
	}
	return `;CN="` + name + `"`
}

// escapeText applies the RFC 5545 TEXT escapes.
func escapeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\\' || r == ';' || r == ',':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t' || (r >= 0x20 && r != 0x7f):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// foldLine writes one content line folded at 75 octets on rune boundaries.
func foldLine(b *strings.Builder, s string) {
	const limit = 75
	room := limit
	for len(s) > room {
		cut := room
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 {
			cut = room
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n ")
		s = s[cut:]
		room = limit - 1
	}
	b.WriteString(s)
	b.WriteString("\r\n")
}
