package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// JSON-RPC method names of the calendar plugin type. A calendar plugin
// reads and writes an external calendar service on behalf of a user; the
// server owns the user's grant and passes a fresh access token on every call.
const (
	MethodCalendarUpsertEvent   = "calendar.upsert_event"
	MethodCalendarDeleteEvent   = "calendar.delete_event"
	MethodCalendarListCalendars = "calendar.list_calendars"
	MethodCalendarListChanges   = "calendar.list_changes"
)

// Error kinds a calendar plugin reports in the JSON-RPC error's data.kind.
const (
	// CalendarKindUnauthorized means the access token was refused; the
	// user's grant needs re-consent.
	CalendarKindUnauthorized = "unauthorized"
	// CalendarKindNotFound means the remote calendar or event does not exist.
	CalendarKindNotFound = "not_found"
	// CalendarKindTransient means the failure is temporary; retry later.
	CalendarKindTransient = "transient"
	// CalendarKindInvalid means the request itself was refused as malformed
	// (an unparseable invitation, a 400 from the service); retrying the same
	// request cannot succeed.
	CalendarKindInvalid = "invalid"
	// CalendarKindSyncTokenExpired means the service no longer accepts the
	// sync token of calendar.list_changes; a full read (empty token) restarts
	// the sync.
	CalendarKindSyncTokenExpired = "sync-token-expired"
)

// Owner attendee response statuses of calendar.upsert_event, the values of
// CalendarUpsertEventParams.ResponseStatus.
const (
	CalendarResponseAccepted    = "accepted"
	CalendarResponseTentative   = "tentative"
	CalendarResponseNeedsAction = "needsAction"
)

// Sentinels matched with errors.Is against errors returned by CalendarClient.
var (
	ErrCalendarUnauthorized = errors.New("calendar plugin: unauthorized")
	ErrCalendarNotFound     = errors.New("calendar plugin: not found")
	ErrCalendarTransient    = errors.New("calendar plugin: transient failure")
	ErrCalendarInvalid      = errors.New("calendar plugin: invalid request")
	// ErrCalendarSyncTokenExpired asks the caller for a full read.
	ErrCalendarSyncTokenExpired = errors.New("calendar plugin: sync token expired")
)

// CalendarUpsertEventParams is the payload of calendar.upsert_event. ICS is
// the full VCALENDAR text of the event. A non-empty RemoteEventID asks for an
// update of that remote event; empty asks for a create keyed by ICalUID.
// OwnerEmail is the address of the account that owns the remote calendar; the
// plugin adds it to the event as an attendee when the event names it neither
// as organizer nor as attendee. ResponseStatus is the owner attendee's
// answer (CalendarResponse*); empty means needsAction.
type CalendarUpsertEventParams struct {
	AccessToken string `json:"access_token"`
	CalendarID  string `json:"calendar_id"`
	ICalUID     string `json:"ical_uid"`
	Sequence    int    `json:"sequence"`
	ICS         string `json:"ics"`
	OwnerEmail  string `json:"owner_email,omitempty"`
	// ResponseStatus is the Google responseStatus the owner attendee
	// carries: CalendarResponseAccepted, CalendarResponseTentative or
	// CalendarResponseNeedsAction (also the meaning of empty).
	ResponseStatus string `json:"response_status,omitempty"`
	RemoteEventID  string `json:"remote_event_id,omitempty"`
}

// CalendarUpsertEventResult is the result of calendar.upsert_event.
type CalendarUpsertEventResult struct {
	RemoteEventID string `json:"remote_event_id"`
}

// CalendarDeleteEventParams is the payload of calendar.delete_event.
type CalendarDeleteEventParams struct {
	AccessToken   string `json:"access_token"`
	CalendarID    string `json:"calendar_id"`
	RemoteEventID string `json:"remote_event_id"`
}

// CalendarListCalendarsParams is the payload of calendar.list_calendars.
type CalendarListCalendarsParams struct {
	AccessToken string `json:"access_token"`
}

// CalendarInfo describes one calendar of the account.
type CalendarInfo struct {
	ID string `json:"id"`
	// Summary is the calendar's title as the account sees it.
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	TimeZone    string `json:"time_zone,omitempty"`
	// Color is the calendar's background colour as "#rrggbb".
	Color string `json:"color,omitempty"`
	// AccessRole is the account's role: "owner", "writer", "reader" or
	// "freeBusyReader".
	AccessRole string `json:"access_role,omitempty"`
	Primary    bool   `json:"primary,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
}

// CalendarListCalendarsResult is the result of calendar.list_calendars.
type CalendarListCalendarsResult struct {
	Calendars []CalendarInfo `json:"calendars"`
}

// CalendarListChangesParams is the payload of calendar.list_changes. An empty
// SyncToken asks for a full read. One call answers one page of the listing:
// PageToken is empty for the first page and otherwise the NextPageToken of the
// previous result, sent with the same CalendarID and SyncToken.
type CalendarListChangesParams struct {
	AccessToken string `json:"access_token"`
	CalendarID  string `json:"calendar_id"`
	SyncToken   string `json:"sync_token,omitempty"`
	PageToken   string `json:"page_token,omitempty"`
}

// CalendarEventTime is a point in an event's schedule: Date ("2006-01-02") for
// an all-day event, otherwise DateTime (RFC 3339) with its IANA TimeZone when
// the service names one.
type CalendarEventTime struct {
	Date     string `json:"date,omitempty"`
	DateTime string `json:"date_time,omitempty"`
	TimeZone string `json:"time_zone,omitempty"`
}

// CalendarEventStatusCancelled is the CalendarChange.Status of a removed
// event or a removed occurrence of a recurring event.
const CalendarEventStatusCancelled = "cancelled"

// CalendarChange is one changed event. A recurring event is one change
// carrying its rule; each modified or removed occurrence is a further change
// with RecurringEventID and OriginalStart set.
//
// A removed event carries RemoteEventID and Status only as far as the service
// guarantees: ICalUID may be empty, so callers identify events by
// RemoteEventID.
type CalendarChange struct {
	RemoteEventID string `json:"remote_event_id"`
	ICalUID       string `json:"ical_uid,omitempty"`
	// Status is "confirmed", "tentative" or "cancelled".
	Status string `json:"status"`
	// ICS is a VCALENDAR holding the event as one VEVENT (with RECURRENCE-ID
	// for an occurrence). It is empty for a cancelled event and for an event
	// the service returns without a usable start.
	ICS string `json:"ics,omitempty"`
	// RecurringEventID is the RemoteEventID of the series an occurrence
	// belongs to.
	RecurringEventID string `json:"recurring_event_id,omitempty"`
	// OriginalStart is the occurrence's start as the series rule places it.
	OriginalStart *CalendarEventTime `json:"original_start,omitempty"`
}

// CalendarListChangesResult is the result of calendar.list_changes. Exactly
// one of NextPageToken (more pages follow) and NextSyncToken (the listing is
// complete) is set.
type CalendarListChangesResult struct {
	Events        []CalendarChange `json:"events"`
	NextPageToken string           `json:"next_page_token,omitempty"`
	NextSyncToken string           `json:"next_sync_token,omitempty"`
}

// CalendarErrorData is the data member of a calendar plugin's JSON-RPC error.
type CalendarErrorData struct {
	Kind string `json:"kind"`
}

// CalendarError is a classified calendar plugin failure. It matches
// the sentinel of its Kind via errors.Is.
type CalendarError struct {
	Kind    string
	Message string
	Err     error
	// NotReady marks a call that reached no plugin because it is not
	// registered or not healthy. Such an error matches ErrCalendarNotReady
	// besides the sentinel of its Kind.
	NotReady bool
}

// ErrCalendarNotReady matches the failure of a call made while the calendar
// plugin cannot take calls: the request never left the server.
var ErrCalendarNotReady = errors.New("calendar plugin: not ready")

func (e *CalendarError) Error() string {
	return fmt.Sprintf("calendar plugin: %s: %s", e.Kind, e.Message)
}

func (e *CalendarError) Unwrap() error { return e.Err }

// Is reports whether target is the sentinel for e.Kind.
func (e *CalendarError) Is(target error) bool {
	if target == ErrCalendarNotReady {
		return e.NotReady
	}
	switch e.Kind {
	case CalendarKindUnauthorized:
		return target == ErrCalendarUnauthorized
	case CalendarKindNotFound:
		return target == ErrCalendarNotFound
	case CalendarKindTransient:
		return target == ErrCalendarTransient
	case CalendarKindInvalid:
		return target == ErrCalendarInvalid
	case CalendarKindSyncTokenExpired:
		return target == ErrCalendarSyncTokenExpired
	}
	return false
}

// CalendarDefaultTimeout bounds one calendar call when the caller's context
// carries no deadline.
const CalendarDefaultTimeout = 30 * time.Second

// CalendarClient is the typed server-side handle for one calendar plugin.
type CalendarClient struct {
	m    *Manager
	name string
}

// CalendarClient returns a typed client for the named calendar plugin. The
// plugin is resolved on every call, so the handle survives plugin restarts.
func (m *Manager) CalendarClient(name string) *CalendarClient {
	return &CalendarClient{m: m, name: name}
}

// UpsertEvent creates (RemoteEventID empty) or updates an event in the
// user's remote calendar. Failures wrap ErrCalendarUnauthorized,
// ErrCalendarNotFound or ErrCalendarTransient; a plugin that is not
// registered or not healthy yields ErrCalendarTransient.
func (c *CalendarClient) UpsertEvent(ctx context.Context, in CalendarUpsertEventParams) (CalendarUpsertEventResult, error) {
	var out CalendarUpsertEventResult
	if err := c.call(ctx, MethodCalendarUpsertEvent, in, &out); err != nil {
		return CalendarUpsertEventResult{}, err
	}
	return out, nil
}

// DeleteEvent removes an event from the user's remote calendar. An event that
// is already gone is success.
func (c *CalendarClient) DeleteEvent(ctx context.Context, in CalendarDeleteEventParams) error {
	err := c.call(ctx, MethodCalendarDeleteEvent, in, nil)
	if errors.Is(err, ErrCalendarNotFound) {
		return nil
	}
	return err
}

// ListCalendars returns every calendar of the account.
func (c *CalendarClient) ListCalendars(ctx context.Context, in CalendarListCalendarsParams) ([]CalendarInfo, error) {
	var out CalendarListCalendarsResult
	if err := c.call(ctx, MethodCalendarListCalendars, in, &out); err != nil {
		return nil, err
	}
	return out.Calendars, nil
}

// calendarMaxChangePages bounds one ListChanges listing, so a service that
// keeps returning page tokens ends in an error.
const calendarMaxChangePages = 10000

// ListChanges returns the events of one calendar changed since in.SyncToken
// (every event when it is empty), following all pages, together with the
// token for the next call. The result's NextPageToken is empty.
// ErrCalendarSyncTokenExpired asks for a full read. Each page is one plugin
// call with its own deadline when ctx carries none.
func (c *CalendarClient) ListChanges(ctx context.Context, in CalendarListChangesParams) (CalendarListChangesResult, error) {
	var all CalendarListChangesResult
	for range calendarMaxChangePages {
		var page CalendarListChangesResult
		if err := c.call(ctx, MethodCalendarListChanges, in, &page); err != nil {
			return CalendarListChangesResult{}, err
		}
		all.Events = append(all.Events, page.Events...)
		if page.NextPageToken == "" {
			all.NextSyncToken = page.NextSyncToken
			return all, nil
		}
		in.PageToken = page.NextPageToken
	}
	return CalendarListChangesResult{}, &CalendarError{Kind: CalendarKindTransient, Message: "event listing does not end"}
}

func (c *CalendarClient) call(ctx context.Context, method string, params, result any) error {
	p := c.m.Get(c.name)
	if p == nil {
		return &CalendarError{Kind: CalendarKindTransient, Message: fmt.Sprintf("plugin %q not registered", c.name), NotReady: true}
	}
	if st := p.State(); st != StateHealthy {
		return &CalendarError{Kind: CalendarKindTransient, Message: fmt.Sprintf("plugin %q in state %s", c.name, st), NotReady: true}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, CalendarDefaultTimeout)
		defer cancel()
	}
	err := p.Call(ctx, method, params, result)
	if err == nil {
		return nil
	}
	return classifyCalendarErr(err)
}

// classifyCalendarErr maps a Call failure to a *CalendarError. An error that
// carries no recognised data.kind is transient: the plugin or its transport
// failed, which is a retryable condition for the caller.
func classifyCalendarErr(err error) error {
	var pe *Error
	if errors.As(err, &pe) && len(pe.Data) > 0 {
		var d CalendarErrorData
		if json.Unmarshal(pe.Data, &d) == nil {
			switch d.Kind {
			case CalendarKindUnauthorized, CalendarKindNotFound, CalendarKindTransient, CalendarKindInvalid,
				CalendarKindSyncTokenExpired:
				return &CalendarError{Kind: d.Kind, Message: pe.Message, Err: err}
			}
		}
	}
	return &CalendarError{Kind: CalendarKindTransient, Message: err.Error(), Err: err}
}
