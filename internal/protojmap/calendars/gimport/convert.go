package gimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	localDateTime = "2006-01-02T15:04:05"
	// exceptionsProperty lists the recurrenceOverrides keys that stem from
	// the provider's exceptions. An incremental change of the series keeps
	// those entries; the other entries come from the series' EXDATE lines.
	exceptionsProperty = "netzhansa.com:exceptions"
	// seriesIDProperty marks an event standing for a single occurrence with
	// the provider id of its series; seriesUIDProperty holds the series'
	// iCalUID when the event's uid is told apart from it.
	seriesIDProperty  = "netzhansa.com:seriesId"
	seriesUIDProperty = "netzhansa.com:seriesUid"
)

// patchProperties are the properties an exception may change on one
// occurrence of its series.
var patchProperties = []string{
	"title", "description", "locations", "start", "duration",
	"timeZone", "status", "participants", "showWithoutTime",
}

// errNoEvent marks a change that carries no usable event.
var errNoEvent = errors.New("gimport: change carries no event")

// eventBody converts the VEVENT of a change into a JSCalendar event.
func eventBody(ch plugin.CalendarChange) (jscalendar.Event, error) {
	if ch.ICS == "" {
		return jscalendar.Event{}, errNoEvent
	}
	cal, err := jscalendar.ParseICS(strings.NewReader(ch.ICS))
	if err != nil {
		return jscalendar.Event{}, fmt.Errorf("gimport: parse ics: %w", err)
	}
	if len(cal.Events) == 0 {
		return jscalendar.Event{}, errNoEvent
	}
	ev, err := cal.Events[0].ToJSCalendarEvent("")
	if err != nil {
		return jscalendar.Event{}, fmt.Errorf("gimport: convert ics: %w", err)
	}
	ev.ShowWithoutTime = strings.Contains(ch.ICS, "DTSTART;VALUE=DATE:")
	delete(ev.RawJSON, "ical:recurrence-id")
	return ev, nil
}

// objectOf renders ev as its JSON members.
func objectOf(ev *jscalendar.Event) (map[string]json.RawMessage, error) {
	b, err := ev.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("gimport: marshal event: %w", err)
	}
	out := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("gimport: reread event: %w", err)
	}
	return out, nil
}

// originalInstant is the instant the series rule gives the occurrence.
func originalInstant(t plugin.CalendarEventTime) (time.Time, error) {
	if t.Date != "" {
		return time.Parse("2006-01-02", t.Date)
	}
	if v, err := time.Parse(time.RFC3339, t.DateTime); err == nil {
		return v.UTC(), nil
	}
	loc := time.UTC
	if l, err := time.LoadLocation(t.TimeZone); err == nil {
		loc = l
	}
	v, err := time.ParseInLocation(localDateTime, t.DateTime, loc)
	return v.UTC(), err
}

// series is a recurring event being assembled: the master body and its
// recurrenceOverrides.
type series struct {
	master     jscalendar.Event
	body       map[string]json.RawMessage
	overrides  map[string]json.RawMessage
	exceptions map[string]bool
}

// newSeries reads a master body, either freshly converted or stored.
func newSeries(body map[string]json.RawMessage) (*series, error) {
	s := &series{body: body, overrides: map[string]json.RawMessage{}, exceptions: map[string]bool{}}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("gimport: marshal master: %w", err)
	}
	if err := s.master.UnmarshalJSON(b); err != nil {
		return nil, fmt.Errorf("gimport: parse master: %w", err)
	}
	if v, ok := body["recurrenceOverrides"]; ok {
		if err := json.Unmarshal(v, &s.overrides); err != nil {
			return nil, fmt.Errorf("gimport: parse overrides: %w", err)
		}
	}
	if v, ok := body[exceptionsProperty]; ok {
		var keys []string
		if err := json.Unmarshal(v, &keys); err != nil {
			return nil, fmt.Errorf("gimport: parse %s: %w", exceptionsProperty, err)
		}
		for _, k := range keys {
			s.exceptions[k] = true
		}
	}
	return s, nil
}

// keep carries the exception entries of the previously stored series over to
// s, for the occurrences the new rules still produce.
func (s *series) keep(old *series) error {
	for key := range old.exceptions {
		block, ok := old.overrides[key]
		if !ok {
			continue
		}
		rid, err := time.ParseInLocation(localDateTime, key, s.master.Zone())
		if err != nil {
			continue
		}
		produced, err := s.master.RuleProduces(rid.UTC())
		if err != nil {
			return fmt.Errorf("gimport: expand series: %w", err)
		}
		// An RDATE line adds its occurrence as an override entry.
		_, added := s.master.RecurrenceOverrides[rid.UTC()]
		if produced || added {
			s.overrides[key] = block
			s.exceptions[key] = true
		}
	}
	return nil
}

// apply records one exception change as the override of its occurrence: a
// cancelled one excludes it, any other patches the members that differ from
// the series.
func (s *series) apply(ch plugin.CalendarChange) error {
	if ch.OriginalStart == nil {
		return nil
	}
	rid, err := originalInstant(*ch.OriginalStart)
	if err != nil {
		return fmt.Errorf("gimport: original start: %w", err)
	}
	key := rid.In(s.master.Zone()).Format(localDateTime)
	patch := map[string]json.RawMessage{}
	if ch.Status == plugin.CalendarEventStatusCancelled {
		patch["excluded"] = json.RawMessage("true")
	} else {
		ex, err := eventBody(ch)
		if errors.Is(err, errNoEvent) {
			return nil
		}
		if err != nil {
			return err
		}
		ex.TimeZone = s.master.TimeZone
		have, err := objectOf(&ex)
		if err != nil {
			return err
		}
		base := map[string]json.RawMessage{}
		for k, v := range s.body {
			base[k] = v
		}
		start, err := json.Marshal(rid.In(s.master.Zone()).Format(localDateTime))
		if err != nil {
			return err
		}
		base["start"] = start
		for _, p := range patchProperties {
			v, ok := have[p]
			b, inBase := base[p]
			switch {
			case ok && (!inBase || string(v) != string(b)):
				patch[p] = v
			case !ok && inBase && (p == "description" || p == "locations"):
				patch[p] = json.RawMessage("null")
			}
		}
	}
	block, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("gimport: marshal override: %w", err)
	}
	s.overrides[key] = block
	s.exceptions[key] = true
	return nil
}

// row builds the store row of the assembled event, with the master body's
// recurrenceOverrides in place.
func (s *series) row() (store.CalendarEvent, error) {
	delete(s.body, "recurrenceOverrides")
	delete(s.body, exceptionsProperty)
	if len(s.overrides) > 0 {
		b, err := json.Marshal(s.overrides)
		if err != nil {
			return store.CalendarEvent{}, fmt.Errorf("gimport: marshal overrides: %w", err)
		}
		s.body["recurrenceOverrides"] = b
	}
	if len(s.exceptions) > 0 {
		keys := make([]string, 0, len(s.exceptions))
		for k := range s.exceptions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b, err := json.Marshal(keys)
		if err != nil {
			return store.CalendarEvent{}, fmt.Errorf("gimport: marshal exception keys: %w", err)
		}
		s.body[exceptionsProperty] = b
	}
	raw, err := json.Marshal(s.body)
	if err != nil {
		return store.CalendarEvent{}, fmt.Errorf("gimport: marshal event: %w", err)
	}
	var ev jscalendar.Event
	if err := ev.UnmarshalJSON(raw); err != nil {
		return store.CalendarEvent{}, fmt.Errorf("gimport: parse event: %w", err)
	}
	if err := ev.Validate(); err != nil {
		return store.CalendarEvent{}, fmt.Errorf("gimport: invalid event: %w", err)
	}
	body, err := ev.MarshalJSON()
	if err != nil {
		return store.CalendarEvent{}, fmt.Errorf("gimport: marshal event: %w", err)
	}
	row := store.CalendarEvent{
		UID:            ev.UID,
		JSCalendarJSON: body,
		Summary:        ev.Title,
		Start:          ev.Start,
		End:            ev.Start,
		IsRecurring:    ev.IsRecurring(),
		OrganizerEmail: ev.OrganizerEmail(),
		Status:         ev.Status(),
	}
	if ev.Duration.Value > 0 {
		row.End = ev.Start.Add(ev.Duration.Value)
	}
	if row.IsRecurring {
		if row.RRuleJSON, err = json.Marshal(ev.RecurrenceRules); err != nil {
			return store.CalendarEvent{}, fmt.Errorf("gimport: marshal rules: %w", err)
		}
	}
	return row, nil
}
