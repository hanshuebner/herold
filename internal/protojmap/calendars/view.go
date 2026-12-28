package calendars

// The properties a CalendarEvent/get asks to see.

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

// maxEventsUnnamed bounds CalendarEvent/get without ids.
const maxEventsUnnamed = 1000

var errTooManyEvents = errors.New("calendars: too many events")

// projectedProperties are computed by the server; a /set that echoes them
// leaves the stored event alone.
var projectedProperties = map[string]bool{
	"id": true, "myRights": true, "baseEventId": true, "utcStart": true, "utcEnd": true,
}

type eventView struct {
	// properties are the named ones; nil means all but utcStart and utcEnd.
	properties map[string]bool
	floating   *time.Location
}

// apply restricts a rendered event of row ev to the named properties and
// computes utcStart and utcEnd when they are among them. A non-zero
// recurrenceID marks an occurrence, which has instants of its own.
func (v eventView) apply(rendered json.RawMessage, ev store.CalendarEvent, recurrenceID time.Time) (json.RawMessage, error) {
	if v.properties == nil {
		return rendered, nil
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(rendered, &out); err != nil {
		return nil, fmt.Errorf("calendars: parse rendered event: %w", err)
	}
	if v.properties["utcStart"] || v.properties["utcEnd"] {
		var jev jscalendar.Event
		if err := jev.UnmarshalJSON(ev.JSCalendarJSON); err != nil {
			return nil, fmt.Errorf("calendars: parse stored event: %w", err)
		}
		if !jev.Start.IsZero() {
			at := jev.Place(jscalendar.Occurrence{RecurrenceID: recurrenceID}, v.floating)
			out["utcStart"] = jsonString(at.Start.UTC().Format(time.RFC3339))
			out["utcEnd"] = jsonString(at.End.UTC().Format(time.RFC3339))
		}
	}
	for name := range out {
		if !v.properties[name] {
			delete(out, name)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("calendars: marshal event: %w", err)
	}
	return b, nil
}
