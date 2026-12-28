package calendars

// CalendarEvent/query (draft-ietf-jmap-calendars 5.11). Every event the
// account holds is considered; with expandRecurrences each occurrence of a
// series is an entry of its own.

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	// eventPage is the page size of reads from the store.
	eventPage = 1000
	// zoneSlack is more than a time zone or a nominal day moves an event
	// against the start and end the store holds for it.
	zoneSlack = 26 * time.Hour
)

// filterConditions are the FilterCondition properties the query evaluates.
var filterConditions = []string{
	"after", "before", "calendarId", "expandRecurrences", "inCalendar",
	"startAfter", "startBefore", "status", "text", "uid",
}

type evFilterCondition struct {
	InCalendar *jmapID `json:"inCalendar"`
	// CalendarID is Herold's older name of inCalendar.
	CalendarID *jmapID `json:"calendarId"`
	Text       *string `json:"text"`
	UID        *string `json:"uid"`
	// After and Before are LocalDateTime values in the timeZone argument;
	// an occurrence matches when it overlaps the span.
	After  *string `json:"after"`
	Before *string `json:"before"`
	// StartAfter and StartBefore bound the start of an occurrence.
	StartAfter        *time.Time `json:"startAfter"`
	StartBefore       *time.Time `json:"startBefore"`
	Status            *string    `json:"status"`
	ExpandRecurrences *bool      `json:"expandRecurrences"`
}

type evQueryRequest struct {
	AccountID      jmapID          `json:"accountId"`
	Filter         json.RawMessage `json:"filter"`
	Sort           []comparator    `json:"sort"`
	Position       int             `json:"position"`
	Anchor         *jmapID         `json:"anchor"`
	AnchorOffset   int             `json:"anchorOffset"`
	Limit          *int            `json:"limit"`
	CalculateTotal bool            `json:"calculateTotal"`
	// ExpandRecurrences is accepted here and in the filter.
	ExpandRecurrences bool `json:"expandRecurrences"`
	// TimeZone places after, before and floating events.
	TimeZone *string `json:"timeZone"`
}

type evQueryResponse struct {
	AccountID  jmapID   `json:"accountId"`
	QueryState string   `json:"queryState"`
	CanCalcCh  bool     `json:"canCalculateChanges"`
	Position   int      `json:"position"`
	IDs        []jmapID `json:"ids"`
	Total      *int     `json:"total,omitempty"`
	Limit      *int     `json:"limit,omitempty"`
}

type evQueryHandler struct{ h *handlerSet }

func (h *evQueryHandler) Method() string { return "CalendarEvent/query" }

func (h *evQueryHandler) Execute(ctx context.Context, args json.RawMessage) (any, *protojmap.MethodError) {
	pid, merr := requirePrincipal(ctx)
	if merr != nil {
		return nil, merr
	}
	var req evQueryRequest
	if len(args) > 0 {
		if err := json.Unmarshal(args, &req); err != nil {
			return nil, protojmap.NewMethodError("invalidArguments", err.Error())
		}
	}
	if merr := requireAccount(req.AccountID, pid); merr != nil {
		return nil, merr
	}
	for _, c := range req.Sort {
		switch c.Property {
		case "start", "uid", "updated":
		default:
			return nil, protojmap.NewMethodError("unsupportedSort", c.Property)
		}
	}
	q, merr := h.h.parseEventQuery(req)
	if merr != nil {
		return nil, merr
	}
	q.filter.PrincipalID = &pid
	state, err := currentCalendarEventState(ctx, h.h.store.Meta(), pid)
	if err != nil {
		return nil, serverFail(err)
	}
	var hits []eventHit
	err = h.h.eachEvent(ctx, q.filter, func(ev store.CalendarEvent) error {
		hits = append(hits, q.match(ev)...)
		return nil
	})
	if err != nil {
		return nil, serverFail(err)
	}
	sortHits(hits, req.Sort)

	resp := evQueryResponse{
		AccountID:  string(protojmap.AccountIDForPrincipal(pid)),
		QueryState: state,
		IDs:        []jmapID{},
	}
	total := len(hits)
	if req.CalculateTotal {
		resp.Total = &total
	}
	start := min(max(req.Position, 0), total)
	end := total
	if req.Limit != nil && *req.Limit >= 0 {
		end = start + min(*req.Limit, total-start)
		resp.Limit = req.Limit
	}
	resp.Position = start
	for _, hit := range hits[start:end] {
		resp.IDs = append(resp.IDs, hit.id)
	}
	return resp, nil
}

// eachEvent calls fn for every event the filter selects, in order of id.
func (h *handlerSet) eachEvent(
	ctx context.Context,
	filter store.CalendarEventFilter,
	fn func(store.CalendarEvent) error,
) error {
	filter.Limit = eventPage
	for {
		rows, err := h.store.Meta().ListCalendarEvents(ctx, filter)
		if err != nil {
			return fmt.Errorf("calendars: list events: %w", err)
		}
		for _, ev := range rows {
			if err := fn(ev); err != nil {
				return err
			}
			filter.AfterID = ev.ID
		}
		if len(rows) < eventPage {
			return nil
		}
	}
}

// zoneArgument reads a timeZone argument; absent is Etc/UTC.
func zoneArgument(name *string) (*time.Location, *protojmap.MethodError) {
	if name == nil {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(*name)
	if err != nil || *name == "" || *name == "Local" {
		return nil, protojmap.NewMethodError("invalidArguments", "timeZone is not a known IANA time zone")
	}
	return loc, nil
}

// eventQuery is a parsed CalendarEvent/query.
type eventQuery struct {
	filter   store.CalendarEventFilter
	text     string
	status   *string
	expand   bool
	limit    int // occurrences per series
	floating *time.Location
	// Bounds of an occurrence; nil where the filter gives none.
	after, before, startAfter, startBefore *time.Time
}

// eventHit is one entry of the answer: an event, or an occurrence of one.
type eventHit struct {
	id      jmapID
	eventID store.CalendarEventID
	uid     string
	start   time.Time
	updated time.Time
}

func parseFilter(raw json.RawMessage) (evFilterCondition, *protojmap.MethodError) {
	var f evFilterCondition
	if len(raw) == 0 || string(raw) == "null" {
		return f, nil
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return f, protojmap.NewMethodError("invalidArguments", err.Error())
	}
	names := make([]string, 0, len(probe))
	for name := range probe {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !slices.Contains(filterConditions, name) {
			return f, protojmap.NewMethodError("unsupportedFilter", name)
		}
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, protojmap.NewMethodError("invalidArguments", err.Error())
	}
	return f, nil
}

func (h *handlerSet) parseEventQuery(req evQueryRequest) (*eventQuery, *protojmap.MethodError) {
	q := &eventQuery{limit: h.limits.MaxOccurrencesPerExpansion}
	if q.limit <= 0 {
		q.limit = DefaultMaxOccurrencesPerExpansion
	}
	var merr *protojmap.MethodError
	if q.floating, merr = zoneArgument(req.TimeZone); merr != nil {
		return nil, merr
	}
	f, merr := parseFilter(req.Filter)
	if merr != nil {
		return nil, merr
	}
	for _, raw := range []*jmapID{f.CalendarID, f.InCalendar} {
		if raw == nil {
			continue
		}
		calID, ok := calendarIDFromJMAP(*raw)
		if !ok {
			return nil, protojmap.NewMethodError("invalidArguments", "the calendar id is malformed")
		}
		q.filter.CalendarID = &calID
	}
	q.filter.UID = f.UID
	q.status = f.Status
	if f.Text != nil {
		q.text = strings.ToLower(*f.Text)
	}
	q.startAfter, q.startBefore = f.StartAfter, f.StartBefore
	for _, b := range []struct {
		name string
		in   *string
		out  **time.Time
	}{{"after", f.After, &q.after}, {"before", f.Before, &q.before}} {
		if b.in == nil {
			continue
		}
		t, err := time.ParseInLocation(localDateTime, *b.in, q.floating)
		if err != nil {
			return nil, protojmap.NewMethodError("invalidArguments", b.name+" must be a LocalDateTime")
		}
		*b.out = &t
	}
	q.expand = req.ExpandRecurrences || (f.ExpandRecurrences != nil && *f.ExpandRecurrences)
	if lo, hi := q.span(); q.expand && (lo == nil || hi == nil) {
		return nil, protojmap.NewMethodError("invalidArguments",
			"expandRecurrences needs both after and before in the filter")
	}
	if lo, hi := q.span(); q.expand && hi.Sub(*lo) > maxExpandedQueryDays*24*time.Hour {
		e := protojmap.NewMethodError("expandDurationTooLarge", "the span to expand is too long")
		e.MaxDuration = maxExpandedQueryDuration
		return nil, e
	}
	return q, nil
}

// span returns the bounds every matching occurrence overlaps.
func (q *eventQuery) span() (lo, hi *time.Time) {
	lo, hi = q.after, q.before
	if q.startAfter != nil && (lo == nil || q.startAfter.After(*lo)) {
		lo = q.startAfter
	}
	if q.startBefore != nil && (hi == nil || q.startBefore.Before(*hi)) {
		hi = q.startBefore
	}
	return lo, hi
}

// within applies the four time bounds to an occurrence.
func (q *eventQuery) within(o jscalendar.Occurrence) bool {
	switch {
	case q.after != nil && !o.End.After(*q.after) && o.Start.Before(*q.after),
		q.before != nil && !o.Start.Before(*q.before),
		q.startAfter != nil && o.Start.Before(*q.startAfter),
		q.startBefore != nil && !o.Start.Before(*q.startBefore):
		return false
	}
	return true
}

// matches applies the text and status conditions.
func (q *eventQuery) matches(summary, status string) bool {
	if q.text != "" && !strings.Contains(strings.ToLower(summary), q.text) {
		return false
	}
	return q.status == nil || strings.EqualFold(status, *q.status)
}

// match returns the entries a stored event contributes to the answer.
func (q *eventQuery) match(ev store.CalendarEvent) []eventHit {
	lo, hi := q.span()
	// An event that does not repeat lies where the store has it, give or
	// take its zone; skip the ones far outside the span unparsed.
	if !ev.IsRecurring &&
		((lo != nil && ev.End.Before(lo.Add(-zoneSlack))) || (hi != nil && ev.Start.After(hi.Add(zoneSlack)))) {
		return nil
	}
	hit := eventHit{id: jmapIDFromEvent(ev.ID), eventID: ev.ID, uid: ev.UID, start: ev.Start, updated: ev.UpdatedAt}
	// series is the entry that stands for the event as a whole.
	series := func(at jscalendar.Occurrence) []eventHit {
		if !q.matches(ev.Summary, ev.Status) || !q.within(at) {
			return nil
		}
		return []eventHit{hit}
	}
	var jev jscalendar.Event
	if err := jev.UnmarshalJSON(ev.JSCalendarJSON); err != nil || jev.Start.IsZero() {
		return series(jscalendar.Occurrence{Start: ev.Start, End: ev.End})
	}
	first := jev.First(q.floating)
	hit.start = first.Start
	if !jev.IsRecurring() {
		return series(first)
	}
	if !q.expand {
		if !q.matches(ev.Summary, ev.Status) || ((lo != nil || hi != nil) && !q.occursWithin(&jev, first, lo, hi)) {
			return nil
		}
		return []eventHit{hit}
	}
	occs, err := jev.Overlapping(*lo, *hi, q.floating)
	if err != nil {
		// A rule the engine cannot evaluate: the series stands where its
		// first occurrence is.
		return series(first)
	}
	var out []eventHit
	for _, o := range occs {
		if len(out) == q.limit {
			break
		}
		summary, status := ev.Summary, ev.Status
		if o.Override {
			override := jev.RecurrenceOverrides[o.RecurrenceID]
			summary = overrideString(override, "title", summary)
			status = overrideString(override, "status", status)
		}
		if q.within(o) && q.matches(summary, status) {
			hit.id, hit.start = occurrenceID(ev.ID, &jev, o.RecurrenceID), o.Start
			out = append(out, hit)
		}
	}
	return out
}

// occursWithin reports whether an occurrence of a series matches the bounds,
// one of which may be missing. An open end is searched in growing steps.
func (q *eventQuery) occursWithin(
	jev *jscalendar.Event,
	first jscalendar.Occurrence,
	lo, hi *time.Time,
) bool {
	matchIn := func(from, to time.Time) (bool, error) {
		occs, err := jev.Overlapping(from, to, q.floating)
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(occs, q.within), nil
	}
	var found bool
	var err error
	switch {
	case hi == nil:
		for _, years := range []int{1, 10, 100} {
			if found, err = matchIn(*lo, lo.AddDate(years, 0, 0)); found || err != nil {
				break
			}
		}
	case lo == nil:
		from := first.Start
		if hi.Before(from) {
			from = *hi
		}
		found, err = matchIn(from.AddDate(-100, 0, 0), *hi)
	default:
		found, err = matchIn(*lo, *hi)
	}
	if err != nil {
		// A rule the engine cannot evaluate: the series stands where its
		// first occurrence is.
		return q.within(first)
	}
	return found
}

func sortHits(xs []eventHit, comps []comparator) {
	if len(comps) == 0 {
		comps = []comparator{{Property: "start"}}
	}
	sort.SliceStable(xs, func(i, j int) bool {
		a, b := xs[i], xs[j]
		for _, c := range comps {
			var cmp int
			switch c.Property {
			case "start":
				cmp = a.start.Compare(b.start)
			case "updated":
				cmp = a.updated.Compare(b.updated)
			case "uid":
				cmp = strings.Compare(a.uid, b.uid)
			}
			if cmp == 0 {
				continue
			}
			return (cmp < 0) == (c.IsAscending == nil || *c.IsAscending)
		}
		return a.eventID < b.eventID
	})
}
