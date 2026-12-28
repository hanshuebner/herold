package jscalendar

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// Selection of occurrences by the time they take up. A floating event (no
// time zone) has a clock reading only, so the caller names the zone that
// places it.

// zoneSlack is more than a zone or a nominal day moves an instant against
// the same clock reading in UTC.
const zoneSlack = 26 * time.Hour

// maxOverlapCandidates bounds the expansion Overlapping selects from.
const maxOverlapCandidates = 100000

// Overlapping returns the occurrences of a recurring event that end after
// `after` and start before `before`, ordered by start; one of no length
// matches when it starts in [after, before). Start and End are instants,
// with floating times read in the zone floating.
func (e *Event) Overlapping(after, before time.Time, floating *time.Location) ([]Occurrence, error) {
	longest := e.Duration.Value
	for _, patch := range e.RecurrenceOverrides {
		var d Duration
		if v, ok := patch["duration"]; ok && json.Unmarshal(v, &d) == nil && d.Value > longest {
			longest = d.Value
		}
	}
	if longest < 0 {
		longest = 0
	}
	all, err := e.Expand(after.Add(-longest-zoneSlack), before.Add(zoneSlack), maxOverlapCandidates)
	if err != nil {
		return nil, err
	}
	var out []Occurrence
	for _, o := range all {
		o = e.Place(o, floating)
		if o.Start.Before(before) && (o.End.After(after) || !o.Start.Before(after)) {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

// First returns the start and end of the event itself, for a series those of
// its first instance as the master describes it.
func (e *Event) First(floating *time.Location) Occurrence {
	return e.Place(Occurrence{EventID: e.UID}, floating)
}

// Place sets Start and End of o to the instants the occurrence takes up,
// reading a floating time in the zone floating. A zero RecurrenceID stands
// for the event itself.
func (e *Event) Place(o Occurrence, floating *time.Location) Occurrence {
	var patch map[string]json.RawMessage
	start := e.Start
	if !o.RecurrenceID.IsZero() {
		patch = e.RecurrenceOverrides[o.RecurrenceID.UTC()]
		start = o.RecurrenceID
	}
	zone, duration := e.TimeZone, e.Duration
	wall := start.In(e.Zone())
	if v, ok := patch["timeZone"]; ok {
		zone = unquote(v)
	}
	if v, ok := patch["start"]; ok {
		if t, err := resolveLocalDateTimeString(unquote(v), ""); err == nil {
			wall = t
		}
	}
	if v, ok := patch["duration"]; ok {
		var d Duration
		if json.Unmarshal(v, &d) == nil {
			duration = d
		}
	}
	loc := floating
	if zone != "" || loc == nil {
		loc = (&Event{TimeZone: zone}).Zone()
	}
	o.Start = time.Date(wall.Year(), wall.Month(), wall.Day(),
		wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), loc).UTC()
	o.End = duration.endInstant(o.Start, loc)
	return o
}

// endInstant returns the end of an event that starts at start: the days of
// the duration on the clock of loc, the rest as elapsed time (RFC 8984
// 1.4.6).
func (d Duration) endInstant(start time.Time, loc *time.Location) time.Time {
	if d.Value <= 0 {
		return start
	}
	date, _, _ := strings.Cut(d.Text, "T")
	if !strings.ContainsAny(date, "WD") {
		return start.Add(d.Value)
	}
	nominal, err := parseISO8601Duration(date)
	if err != nil || nominal > d.Value {
		return start.Add(d.Value)
	}
	days := int(nominal / (24 * time.Hour))
	return start.In(loc).AddDate(0, 0, days).Add(d.Value - nominal).UTC()
}
