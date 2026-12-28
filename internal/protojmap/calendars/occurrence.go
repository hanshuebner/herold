package calendars

// Occurrences of recurring events. A CalendarEvent/query with
// expandRecurrences returns one synthetic id per occurrence
// (draft-ietf-jmap-calendars 5.11); /get resolves such an id to the
// occurrence and /set writes its changes into the master's
// recurrenceOverrides.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	// occurrenceSep joins the master id and the recurrence id. Both
	// parts stay within the Id alphabet of RFC 8620 1.2.
	occurrenceSep = "_"
	// recurrenceIDLayout is the recurrence id as it appears in an
	// occurrence id: the LocalDateTime in the master's time zone.
	recurrenceIDLayout = "20060102T150405"
	localDateTime      = "2006-01-02T15:04:05"
)

// masterOnly names the properties that belong to the series as a whole;
// a recurrenceOverrides patch leaves them alone (RFC 8984 4.3.5).
var masterOnly = map[string]bool{
	"@type": true, "uid": true, "prodId": true, "method": true,
	"privacy": true, "relatedTo": true, "replyTo": true, "sentBy": true,
	"timeZones": true, "recurrenceId": true, "recurrenceIdTimeZone": true,
	"recurrenceRules": true, "excludedRecurrenceRules": true,
	"recurrenceOverrides": true, "calendarId": true,
}

// occurrenceID is the synthetic id of the occurrence rid of event id.
func occurrenceID(id store.CalendarEventID, master *jscalendar.Event, rid time.Time) jmapID {
	return jmapIDFromEvent(id) + occurrenceSep + rid.In(master.Zone()).Format(recurrenceIDLayout)
}

// splitEventID reads an event id or an occurrence id. recurrenceID is
// empty for an event id.
func splitEventID(raw jmapID) (id store.CalendarEventID, recurrenceID string, ok bool) {
	base, rid, synthetic := strings.Cut(raw, occurrenceSep)
	if synthetic && rid == "" {
		return 0, "", false
	}
	id, ok = eventIDFromJMAP(base)
	return id, rid, ok
}

// occurrence is one instance of a recurring event, taken apart into the
// series body and the instance's override patch.
type occurrence struct {
	id     jmapID
	rid    time.Time
	master jscalendar.Event
	// stored is the master body as persisted.
	stored map[string]json.RawMessage
	// base is the instance before its override is applied.
	base map[string]json.RawMessage
	// patch is the instance's recurrenceOverrides entry.
	patch map[string]json.RawMessage
}

// loadOccurrence resolves recurrenceID against row ev. found is false
// when the series has no such occurrence or it is excluded.
func loadOccurrence(ev store.CalendarEvent, recurrenceID string) (occ occurrence, found bool, err error) {
	if err := occ.master.UnmarshalJSON(ev.JSCalendarJSON); err != nil {
		return occ, false, fmt.Errorf("calendars: parse stored event: %w", err)
	}
	loc := occ.master.Zone()
	t, perr := time.ParseInLocation(recurrenceIDLayout, recurrenceID, loc)
	// The round trip admits exactly the form occurrenceID emits.
	if perr != nil || t.In(loc).Format(recurrenceIDLayout) != recurrenceID {
		return occ, false, nil
	}
	occ.rid = t.UTC()
	has, err := occ.master.HasOccurrence(occ.rid)
	if err != nil {
		if errors.Is(err, jscalendar.ErrUnsupportedRecurrence) {
			return occ, false, nil
		}
		return occ, false, fmt.Errorf("calendars: expand event: %w", err)
	}
	if !has {
		return occ, false, nil
	}
	occ.id = occurrenceID(ev.ID, &occ.master, occ.rid)
	if err := json.Unmarshal(ev.JSCalendarJSON, &occ.stored); err != nil {
		return occ, false, fmt.Errorf("calendars: parse stored event: %w", err)
	}

	occ.base = make(map[string]json.RawMessage, len(occ.stored)+2)
	for k, v := range occ.stored {
		occ.base[k] = v
	}
	delete(occ.base, "recurrenceRules")
	delete(occ.base, "excludedRecurrenceRules")
	delete(occ.base, "recurrenceOverrides")
	local := jsonString(occ.rid.In(loc).Format(localDateTime))
	occ.base["start"] = local
	occ.base["recurrenceId"] = local
	if occ.master.TimeZone != "" {
		occ.base["recurrenceIdTimeZone"] = jsonString(occ.master.TimeZone)
	}

	occ.patch = map[string]json.RawMessage{}
	overrides, err := rawOverrides(occ.stored)
	if err != nil {
		return occ, false, err
	}
	for _, key := range occ.overrideKeys(overrides) {
		var block map[string]json.RawMessage
		if err := json.Unmarshal(overrides[key], &block); err != nil {
			return occ, false, fmt.Errorf("calendars: parse override %q: %w", key, err)
		}
		for k, v := range block {
			occ.patch[k] = v
		}
	}
	return occ, true, nil
}

// overrideKeys returns the keys of overrides that name this occurrence.
func (o *occurrence) overrideKeys(overrides map[string]json.RawMessage) []string {
	var out []string
	for key := range overrides {
		t, err := jscalendar.ResolveLocalDateTime(key, o.master.TimeZone)
		if err == nil && t.Equal(o.rid) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// instance applies patch to the base instance. Entries that name a
// property of the whole series, or a path that does not exist, are
// reported in bad and left out.
func (o *occurrence) instance(patch map[string]json.RawMessage) (out map[string]json.RawMessage, bad []string) {
	out = make(map[string]json.RawMessage, len(o.base))
	for k, v := range o.base {
		out[k] = v
	}
	for _, path := range sortedPaths(patch) {
		segs := pointerSegments(path)
		if segs[0] == "excluded" || segs[0] == "@removed" {
			continue
		}
		if masterOnly[segs[0]] || !setPointer(out, segs, patch[path]) {
			bad = append(bad, path)
		}
	}
	return out, bad
}

// render produces the wire form of the occurrence.
func (o *occurrence) render(ev store.CalendarEvent) (json.RawMessage, error) {
	out, _ := o.instance(o.patch)
	out["baseEventId"] = jsonString(jmapIDFromEvent(ev.ID))
	return renderBody(out, ev, o.id)
}

// loadOwnedOccurrence loads the event and occurrence a /set argument
// names. ok is false when either is not accessible.
func (h *handlerSet) loadOwnedOccurrence(
	ctx context.Context,
	pid store.PrincipalID,
	id store.CalendarEventID,
	recurrenceID string,
) (store.CalendarEvent, occurrence, bool, error) {
	ev, err := h.store.Meta().GetCalendarEvent(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ev, occurrence{}, false, nil
		}
		return ev, occurrence{}, false, fmt.Errorf("calendars: load event: %w", err)
	}
	if ev.PrincipalID != pid {
		return ev, occurrence{}, false, nil
	}
	occ, found, err := loadOccurrence(ev, recurrenceID)
	return ev, occ, found, err
}

// updateOccurrence applies the PatchObject raw to one occurrence by
// merging it into the master's recurrenceOverrides entry.
func (h *handlerSet) updateOccurrence(
	ctx context.Context,
	pid store.PrincipalID,
	id store.CalendarEventID,
	recurrenceID string,
	raw json.RawMessage,
) (*setError, error) {
	ev, occ, found, err := h.loadOwnedOccurrence(ctx, pid, id, recurrenceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &setError{Type: "notFound"}, nil
	}
	if serr, err := h.refuseImported(ctx, ev.CalendarID); serr != nil || err != nil {
		return serr, err
	}
	var changes map[string]json.RawMessage
	if err := json.Unmarshal(raw, &changes); err != nil {
		return &setError{Type: "invalidPatch", Description: err.Error()}, nil
	}
	current, _ := occ.instance(occ.patch)
	current["calendarId"] = jsonString(jmapIDFromCalendar(ev.CalendarID))

	for _, path := range sortedPaths(changes) {
		value := changes[path]
		top := pointerSegments(path)[0]
		switch {
		case top == "id" || top == "baseEventId" || top == "myRights":
			continue
		case masterOnly[top] || top == "excluded" || top == "@removed":
			// A client may echo the value it read.
			if have, ok := getPointer(current, pointerSegments(path)); ok && jsonEqual(have, value) {
				continue
			}
			return &setError{
				Type: "invalidProperties", Properties: []string{path},
				Description: path + " cannot be changed on a single occurrence",
			}, nil
		}
		if !mergePatch(occ.patch, path, value) {
			return &setError{Type: "invalidPatch", Description: "cannot apply " + path}, nil
		}
	}
	// Keep the override to what differs from the series.
	for path, value := range occ.patch {
		have, ok := getPointer(occ.base, pointerSegments(path))
		if (ok && jsonEqual(have, value)) || (!ok && string(value) == "null") {
			delete(occ.patch, path)
		}
	}

	result, bad := occ.instance(occ.patch)
	if len(bad) > 0 {
		return &setError{Type: "invalidPatch", Description: "cannot apply " + strings.Join(bad, ", ")}, nil
	}
	if serr := validateInstance(result); serr != nil {
		return serr, nil
	}

	patch := occ.patch
	if len(patch) == 0 {
		// An occurrence the rules do not produce exists through its
		// override entry, so the entry stays.
		produced, err := occ.master.RuleProduces(occ.rid)
		if err != nil {
			return nil, fmt.Errorf("calendars: expand event: %w", err)
		}
		if produced {
			patch = nil
		}
	}
	return h.writeOverride(ctx, pid, ev, occ, patch)
}

// destroyOccurrence removes one occurrence from its series.
func (h *handlerSet) destroyOccurrence(
	ctx context.Context,
	pid store.PrincipalID,
	id store.CalendarEventID,
	recurrenceID string,
) (*setError, error) {
	ev, occ, found, err := h.loadOwnedOccurrence(ctx, pid, id, recurrenceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return &setError{Type: "notFound"}, nil
	}
	if serr, err := h.refuseImported(ctx, ev.CalendarID); serr != nil || err != nil {
		return serr, err
	}
	produced, err := occ.master.RuleProduces(occ.rid)
	if err != nil {
		return nil, fmt.Errorf("calendars: expand event: %w", err)
	}
	var patch map[string]json.RawMessage
	if produced {
		patch = map[string]json.RawMessage{"excluded": json.RawMessage("true")}
	}
	return h.writeOverride(ctx, pid, ev, occ, patch)
}

// writeOverride replaces the occurrence's recurrenceOverrides entry with
// patch (nil removes it) and persists the master.
func (h *handlerSet) writeOverride(
	ctx context.Context,
	pid store.PrincipalID,
	ev store.CalendarEvent,
	occ occurrence,
	patch map[string]json.RawMessage,
) (*setError, error) {
	overrides, err := rawOverrides(occ.stored)
	if err != nil {
		return nil, err
	}
	for _, key := range occ.overrideKeys(overrides) {
		delete(overrides, key)
	}
	if patch != nil {
		block, err := json.Marshal(patch)
		if err != nil {
			return nil, fmt.Errorf("calendars: marshal override: %w", err)
		}
		overrides[occ.rid.In(occ.master.Zone()).Format(localDateTime)] = block
	}
	if len(overrides) == 0 {
		delete(occ.stored, "recurrenceOverrides")
	} else {
		all, err := json.Marshal(overrides)
		if err != nil {
			return nil, fmt.Errorf("calendars: marshal overrides: %w", err)
		}
		occ.stored["recurrenceOverrides"] = all
	}
	return h.persistEvent(ctx, pid, ev, occ.stored)
}

// validateInstance checks the time properties of a patched occurrence.
func validateInstance(instance map[string]json.RawMessage) *setError {
	var start, zone string
	if v, ok := instance["timeZone"]; ok {
		if err := json.Unmarshal(v, &zone); err != nil {
			return &setError{Type: "invalidProperties", Properties: []string{"timeZone"}}
		}
	}
	if err := json.Unmarshal(instance["start"], &start); err != nil {
		return &setError{Type: "invalidProperties", Properties: []string{"start"}}
	}
	if _, err := jscalendar.ResolveLocalDateTime(start, zone); err != nil {
		return &setError{Type: "invalidProperties", Properties: []string{"start"}, Description: err.Error()}
	}
	if v, ok := instance["duration"]; ok {
		var d jscalendar.Duration
		if err := d.UnmarshalJSON(v); err != nil {
			return &setError{Type: "invalidProperties", Properties: []string{"duration"}, Description: err.Error()}
		}
	}
	return nil
}

// overrideString reads the string property key of an override block,
// falling back to the series value.
func overrideString(block map[string]json.RawMessage, key, fallback string) string {
	v, ok := block[key]
	if !ok {
		return fallback
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return fallback
	}
	return s
}

// rawOverrides reads recurrenceOverrides with the keys as written.
func rawOverrides(body map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	if v, ok := body["recurrenceOverrides"]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &out); err != nil {
			return nil, fmt.Errorf("calendars: parse recurrenceOverrides: %w", err)
		}
	}
	return out, nil
}

// pointerSegments splits a PatchObject key, a JSON Pointer without the
// leading slash (RFC 8620 5.3).
func pointerSegments(path string) []string {
	segs := strings.Split(path, "/")
	for i, s := range segs {
		segs[i] = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
	}
	return segs
}

// sortedPaths returns the patch keys in ascending order, so a property
// is applied before the paths inside it.
func sortedPaths(patch map[string]json.RawMessage) []string {
	out := make([]string, 0, len(patch))
	for k := range patch {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func getPointer(obj map[string]json.RawMessage, segs []string) (json.RawMessage, bool) {
	v, ok := obj[segs[0]]
	if !ok || len(segs) == 1 {
		return v, ok
	}
	var child map[string]json.RawMessage
	if err := json.Unmarshal(v, &child); err != nil {
		return nil, false
	}
	return getPointer(child, segs[1:])
}

// setPointer sets or (value null) removes the property at segs. It
// reports false when a parent on the path is not an object.
func setPointer(obj map[string]json.RawMessage, segs []string, value json.RawMessage) bool {
	if len(segs) == 1 {
		if string(value) == "null" {
			delete(obj, segs[0])
		} else {
			obj[segs[0]] = value
		}
		return true
	}
	var child map[string]json.RawMessage
	if err := json.Unmarshal(obj[segs[0]], &child); err != nil || child == nil {
		return false
	}
	if !setPointer(child, segs[1:], value) {
		return false
	}
	raw, err := json.Marshal(child)
	if err != nil {
		return false
	}
	obj[segs[0]] = raw
	return true
}

// mergePatch adds path=value to an override patch, keeping it free of
// paths that lie inside one another: a change below an existing entry
// goes into that entry's value, and a change above entries replaces them.
func mergePatch(patch map[string]json.RawMessage, path string, value json.RawMessage) bool {
	for have := range patch {
		if rest, ok := strings.CutPrefix(path, have+"/"); ok {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(patch[have], &obj); err != nil || obj == nil {
				return false
			}
			if !setPointer(obj, pointerSegments(rest), value) {
				return false
			}
			raw, err := json.Marshal(obj)
			if err != nil {
				return false
			}
			patch[have] = raw
			return true
		}
	}
	for have := range patch {
		if strings.HasPrefix(have, path+"/") {
			delete(patch, have)
		}
	}
	patch[path] = value
	return true
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func jsonString(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}
