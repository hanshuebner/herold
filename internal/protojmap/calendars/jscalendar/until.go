package jscalendar

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// recurrenceRules.until is a LocalDateTime on the clock of the event's time
// zone. Two sources deliver an instant in UTC: a client that writes it with a
// "Z" suffix, and stored rows of earlier versions, which read it as UTC.

// untilClockProperty marks a body whose until values are clock readings of
// the event's zone. MarshalJSON writes it with every until, so a stored body
// without it holds what an earlier version wrote.
const untilClockProperty = "netzhansa.com:untilClock"

// hasUntil reports whether one of the rules ends at an until.
func hasUntil(lists ...[]RecurrenceRule) bool {
	for _, rules := range lists {
		for _, r := range rules {
			if r.Until != nil {
				return true
			}
		}
	}
	return false
}

// placeInstants turns each until that raw carries with a "Z" suffix into the
// clock reading of loc. rules is the parsed form of raw.
func placeInstants(raw json.RawMessage, rules []RecurrenceRule, loc *time.Location) {
	var in []struct {
		Until string `json:"until"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in) != len(rules) {
		return
	}
	for i := range rules {
		if rules[i].Until != nil && strings.HasSuffix(in[i].Until, "Z") {
			t := clockReading(rules[i].Until.In(loc), time.UTC)
			rules[i].Until = &t
		}
	}
}

// RebaseStoredUntil converts the until values of a stored body that an
// earlier version wrote, which read them as UTC, to the clock of the event's
// zone, so that the series ends at the same instant. rules is the body's new
// recurrenceRules value; changed is false for a marked body and for one whose
// until values read the same in both, such as a floating event's.
func RebaseStoredUntil(body []byte) (out, rules []byte, changed bool, err error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, nil, false, fmt.Errorf("jscalendar: stored event: %w", err)
	}
	if _, done := m[untilClockProperty]; done {
		return nil, nil, false, nil
	}
	loc := (&Event{TimeZone: projectString(m, "timeZone")}).Zone()
	if loc == time.UTC {
		return nil, nil, false, nil
	}
	for _, name := range []string{"recurrenceRules", "excludedRecurrenceRules"} {
		var list []map[string]json.RawMessage
		if json.Unmarshal(m[name], &list) != nil {
			continue
		}
		for _, rule := range list {
			s := projectString(rule, "until")
			if s == "" {
				continue
			}
			t, err := resolveLocalDateTimeString(s, "")
			if err != nil {
				continue
			}
			rule["until"] = mustMarshal(t.In(loc).Format("2006-01-02T15:04:05"))
			changed = true
		}
		if changed {
			m[name] = mustMarshal(list)
		}
	}
	if !changed {
		return nil, nil, false, nil
	}
	m[untilClockProperty] = json.RawMessage("true")
	return canonicalJSONObject(m), m["recurrenceRules"], true, nil
}
