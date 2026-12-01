package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	// Embedded zone data lets TZID values resolve without a system tzdata.
	_ "time/tzdata"
)

// eventTime is the Calendar API start/end object. Exactly one of Date and
// DateTime is set.
type eventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"dateTime,omitempty"`
	TimeZone string `json:"timeZone,omitempty"`
}

type eventAttendee struct {
	Email          string `json:"email"`
	DisplayName    string `json:"displayName,omitempty"`
	ResponseStatus string `json:"responseStatus,omitempty"`
	Optional       bool   `json:"optional,omitempty"`
	Organizer      bool   `json:"organizer,omitempty"`
}

type eventOrganizer struct {
	Email       string `json:"email"`
	DisplayName string `json:"displayName,omitempty"`
}

// calendarEvent is the subset of the Calendar API v3 Event resource the
// plugin writes.
type calendarEvent struct {
	ICalUID      string          `json:"iCalUID,omitempty"`
	Summary      string          `json:"summary,omitempty"`
	Location     string          `json:"location,omitempty"`
	Description  string          `json:"description,omitempty"`
	Start        eventTime       `json:"start"`
	End          eventTime       `json:"end"`
	Sequence     int             `json:"sequence"`
	Status       string          `json:"status,omitempty"`
	Transparency string          `json:"transparency,omitempty"`
	Recurrence   []string        `json:"recurrence,omitempty"`
	Attendees    []eventAttendee `json:"attendees,omitempty"`
	Organizer    *eventOrganizer `json:"organizer,omitempty"`
}

// patchBody renders e as an events.patch body. Optional members that are
// empty are sent as JSON null so that an update clears what the new revision
// of the invitation no longer carries. iCalUID is immutable and omitted.
func (e calendarEvent) patchBody() map[string]any {
	m := map[string]any{
		"summary":      e.Summary,
		"start":        e.Start,
		"end":          e.End,
		"sequence":     e.Sequence,
		"location":     nilIfEmpty(e.Location),
		"description":  nilIfEmpty(e.Description),
		"recurrence":   nil,
		"attendees":    nil,
		"organizer":    nil,
		"status":       nilIfEmpty(e.Status),
		"transparency": nilIfEmpty(e.Transparency),
	}
	if len(e.Recurrence) > 0 {
		m["recurrence"] = e.Recurrence
	}
	if len(e.Attendees) > 0 {
		m["attendees"] = e.Attendees
	}
	if e.Organizer != nil {
		m["organizer"] = e.Organizer
	}
	return m
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// errNoEvent is returned when the iCalendar text carries no usable VEVENT.
var errNoEvent = errors.New("ics: no VEVENT with DTSTART")

type icsParam struct{ name, value string }

type icsProp struct {
	name   string
	params []icsParam
	value  string
	// raw is the unfolded content line, kept for recurrence pass-through.
	raw string
}

func (p icsProp) param(name string) string {
	for _, q := range p.params {
		if q.name == name {
			return q.value
		}
	}
	return ""
}

// unfold joins RFC 5545 folded lines and splits the text into content lines.
func unfold(ics string) []string {
	ics = strings.ReplaceAll(ics, "\r\n", "\n")
	ics = strings.ReplaceAll(ics, "\r", "\n")
	var out []string
	for _, l := range strings.Split(ics, "\n") {
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') && len(out) > 0 {
			out[len(out)-1] += l[1:]
			continue
		}
		out = append(out, l)
	}
	return out
}

// parseProp splits one content line into name, parameters and value.
func parseProp(line string) (icsProp, bool) {
	// The name/params section ends at the first colon outside a quoted
	// parameter value.
	inQuote := false
	colon := -1
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case ':':
			if !inQuote {
				colon = i
			}
		}
		if colon >= 0 {
			break
		}
	}
	if colon <= 0 {
		return icsProp{}, false
	}
	head, value := line[:colon], line[colon+1:]
	parts := splitUnquoted(head, ';')
	p := icsProp{name: strings.ToUpper(strings.TrimSpace(parts[0])), value: value, raw: line}
	for _, kv := range parts[1:] {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		v := kv[eq+1:]
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		p.params = append(p.params, icsParam{name: strings.ToUpper(kv[:eq]), value: v})
	}
	return p, true
}

func splitUnquoted(s string, sep byte) []string {
	var out []string
	inQuote := false
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case sep:
			if !inQuote {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// unescapeText resolves RFC 5545 TEXT escapes.
func unescapeText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n', 'N':
				b.WriteByte('\n')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// vevents returns the property lists of every top-level VEVENT.
func vevents(ics string) [][]icsProp {
	var (
		out     [][]icsProp
		props   []icsProp
		inEvent bool
		depth   int
	)
	for _, l := range unfold(ics) {
		u := strings.ToUpper(strings.TrimSpace(l))
		switch {
		case u == "BEGIN:VEVENT" && !inEvent:
			inEvent, props, depth = true, nil, 0
		case inEvent && strings.HasPrefix(u, "BEGIN:"):
			depth++
		case inEvent && u == "END:VEVENT" && depth == 0:
			inEvent = false
			out = append(out, props)
		case inEvent && strings.HasPrefix(u, "END:"):
			depth--
		case inEvent && depth == 0:
			if p, ok := parseProp(l); ok {
				props = append(props, p)
			}
		}
	}
	return out
}

// icsToEvent converts the series master VEVENT of a VCALENDAR (or the first
// VEVENT with a DTSTART when only overrides are present) into a Calendar API
// event.
func icsToEvent(ics string) (calendarEvent, error) {
	evs := vevents(ics)
	for _, props := range evs {
		if hasProp(props, "DTSTART") && !hasProp(props, "RECURRENCE-ID") {
			return buildEvent(props)
		}
	}
	for _, props := range evs {
		if hasProp(props, "DTSTART") {
			return buildEvent(props)
		}
	}
	return calendarEvent{}, errNoEvent
}

func hasProp(props []icsProp, name string) bool {
	for _, p := range props {
		if p.name == name {
			return true
		}
	}
	return false
}

func findProp(props []icsProp, name string) (icsProp, bool) {
	for _, p := range props {
		if p.name == name {
			return p, true
		}
	}
	return icsProp{}, false
}

func buildEvent(props []icsProp) (calendarEvent, error) {
	var ev calendarEvent
	if p, ok := findProp(props, "UID"); ok {
		ev.ICalUID = strings.TrimSpace(p.value)
	}
	if p, ok := findProp(props, "SUMMARY"); ok {
		ev.Summary = unescapeText(p.value)
	}
	if p, ok := findProp(props, "LOCATION"); ok {
		ev.Location = unescapeText(p.value)
	}
	if p, ok := findProp(props, "DESCRIPTION"); ok {
		ev.Description = unescapeText(p.value)
	}
	if p, ok := findProp(props, "SEQUENCE"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(p.value)); err == nil && n >= 0 {
			ev.Sequence = n
		}
	}
	if p, ok := findProp(props, "STATUS"); ok {
		switch strings.ToUpper(strings.TrimSpace(p.value)) {
		case "CONFIRMED":
			ev.Status = "confirmed"
		case "TENTATIVE":
			ev.Status = "tentative"
		case "CANCELLED":
			ev.Status = "cancelled"
		}
	}
	if p, ok := findProp(props, "TRANSP"); ok {
		switch strings.ToUpper(strings.TrimSpace(p.value)) {
		case "OPAQUE":
			ev.Transparency = "opaque"
		case "TRANSPARENT":
			ev.Transparency = "transparent"
		}
	}

	ds, ok := findProp(props, "DTSTART")
	if !ok {
		return calendarEvent{}, errNoEvent
	}
	start, startT, allDay, err := parseTime(ds)
	if err != nil {
		return calendarEvent{}, err
	}
	ev.Start = start

	switch {
	case hasProp(props, "DTEND"):
		de, _ := findProp(props, "DTEND")
		end, _, _, err := parseTime(de)
		if err != nil {
			return calendarEvent{}, err
		}
		ev.End = end
	case hasProp(props, "DURATION"):
		dp, _ := findProp(props, "DURATION")
		d, err := parseDuration(strings.TrimSpace(dp.value))
		if err != nil {
			return calendarEvent{}, err
		}
		ev.End = shifted(start, startT, allDay, d)
	case allDay:
		ev.End = shifted(start, startT, true, 24*time.Hour)
	default:
		ev.End = start
	}

	for _, p := range props {
		switch p.name {
		case "RRULE", "EXRULE", "RDATE", "EXDATE":
			ev.Recurrence = append(ev.Recurrence, p.raw)
		case "ORGANIZER":
			if email := mailtoAddr(p.value); email != "" {
				ev.Organizer = &eventOrganizer{Email: email, DisplayName: p.param("CN")}
			}
		case "ATTENDEE":
			email := mailtoAddr(p.value)
			if email == "" {
				continue
			}
			a := eventAttendee{Email: email, DisplayName: p.param("CN"), ResponseStatus: "needsAction"}
			switch strings.ToUpper(p.param("PARTSTAT")) {
			case "ACCEPTED":
				a.ResponseStatus = "accepted"
			case "DECLINED":
				a.ResponseStatus = "declined"
			case "TENTATIVE":
				a.ResponseStatus = "tentative"
			}
			a.Optional = strings.EqualFold(p.param("ROLE"), "OPT-PARTICIPANT")
			ev.Attendees = append(ev.Attendees, a)
		}
	}
	return ev, nil
}

func mailtoAddr(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	if !strings.Contains(v, "@") {
		return ""
	}
	return v
}

const (
	layoutDate     = "20060102"
	layoutDateTime = "20060102T150405"
)

// parseTime converts a DTSTART/DTEND property into the Calendar API time
// object plus the instant (in the event's zone) it denotes.
func parseTime(p icsProp) (eventTime, time.Time, bool, error) {
	v := strings.TrimSpace(p.value)
	if strings.EqualFold(p.param("VALUE"), "DATE") || (len(v) == 8 && !strings.Contains(v, "T")) {
		t, err := time.Parse(layoutDate, v)
		if err != nil {
			return eventTime{}, time.Time{}, false, fmt.Errorf("ics: bad date %q", v)
		}
		return eventTime{Date: t.Format("2006-01-02")}, t, true, nil
	}
	if strings.HasSuffix(v, "Z") || strings.HasSuffix(v, "z") {
		t, err := time.Parse(layoutDateTime, v[:len(v)-1])
		if err != nil {
			return eventTime{}, time.Time{}, false, fmt.Errorf("ics: bad date-time %q", v)
		}
		return eventTime{DateTime: t.Format("2006-01-02T15:04:05") + "Z", TimeZone: "UTC"}, t, false, nil
	}
	loc := time.UTC
	zone := "UTC"
	if tz := p.param("TZID"); tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc, zone = l, tz
		}
	}
	t, err := time.ParseInLocation(layoutDateTime, v, loc)
	if err != nil {
		return eventTime{}, time.Time{}, false, fmt.Errorf("ics: bad date-time %q", v)
	}
	return eventTime{DateTime: t.Format("2006-01-02T15:04:05"), TimeZone: zone}, t, false, nil
}

// shifted returns base moved by d, in the same representation as base.
func shifted(base eventTime, t time.Time, allDay bool, d time.Duration) eventTime {
	n := t.Add(d)
	if allDay {
		return eventTime{Date: n.Format("2006-01-02")}
	}
	out := eventTime{DateTime: n.Format("2006-01-02T15:04:05"), TimeZone: base.TimeZone}
	if strings.HasSuffix(base.DateTime, "Z") {
		out.DateTime += "Z"
	}
	return out
}

// parseDuration parses an RFC 5545 DURATION value such as P1DT2H30M or -PT15M.
func parseDuration(s string) (time.Duration, error) {
	orig := s
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if !strings.HasPrefix(s, "P") {
		return 0, fmt.Errorf("ics: bad duration %q", orig)
	}
	s = s[1:]
	var total time.Duration
	inTime := false
	num := ""
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == 'T':
			inTime = true
		case c >= '0' && c <= '9':
			num += string(c)
		default:
			n, err := strconv.ParseInt(num, 10, 64)
			if err != nil || n > 100000 {
				return 0, fmt.Errorf("ics: bad duration %q", orig)
			}
			num = ""
			switch {
			case c == 'W' && !inTime:
				total += time.Duration(n) * 7 * 24 * time.Hour
			case c == 'D' && !inTime:
				total += time.Duration(n) * 24 * time.Hour
			case c == 'H' && inTime:
				total += time.Duration(n) * time.Hour
			case c == 'M' && inTime:
				total += time.Duration(n) * time.Minute
			case c == 'S' && inTime:
				total += time.Duration(n) * time.Second
			default:
				return 0, fmt.Errorf("ics: bad duration %q", orig)
			}
		}
	}
	if num != "" {
		return 0, fmt.Errorf("ics: bad duration %q", orig)
	}
	if neg {
		total = -total
	}
	return total, nil
}

// ensureOwnerAttendee adds ownerEmail to the event's attendees when it is
// neither the organizer nor an attendee, so the Calendar API accepts the
// import into the owner's calendar. The owner attendee, added or already
// named, carries status as its responseStatus; an empty status is
// needsAction for an added attendee and leaves a named attendee's invitation
// status in place. An empty ownerEmail leaves the event untouched.
func (e *calendarEvent) ensureOwnerAttendee(ownerEmail, status string) {
	owner := strings.TrimSpace(ownerEmail)
	if len(owner) >= 7 && strings.EqualFold(owner[:7], "mailto:") {
		owner = owner[7:]
	}
	if owner == "" {
		return
	}
	for i := range e.Attendees {
		if strings.EqualFold(e.Attendees[i].Email, owner) {
			if status != "" {
				e.Attendees[i].ResponseStatus = status
			}
			return
		}
	}
	if e.Organizer != nil && strings.EqualFold(e.Organizer.Email, owner) {
		return
	}
	if status == "" {
		status = "needsAction"
	}
	e.Attendees = append(e.Attendees, eventAttendee{Email: owner, ResponseStatus: status})
}

// organizedBy reports whether ownerEmail may update the event with
// events.patch: it is the event's organizer, or the event names no organizer
// (Google then treats the calendar's owner as the organizer).
func (e calendarEvent) organizedBy(ownerEmail string) bool {
	if e.Organizer == nil || strings.TrimSpace(e.Organizer.Email) == "" {
		return true
	}
	owner := strings.TrimSpace(ownerEmail)
	if len(owner) >= 7 && strings.EqualFold(owner[:7], "mailto:") {
		owner = owner[7:]
	}
	return owner != "" && strings.EqualFold(e.Organizer.Email, owner)
}
