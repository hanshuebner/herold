package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// JSON-RPC method names of the calendar plugin type. A calendar plugin
// writes events into an external calendar service on behalf of a user; the
// server owns the user's grant and passes a fresh access token on every call.
const (
	MethodCalendarUpsertEvent = "calendar.upsert_event"
	MethodCalendarDeleteEvent = "calendar.delete_event"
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

// CalendarErrorData is the data member of a calendar plugin's JSON-RPC error.
type CalendarErrorData struct {
	Kind string `json:"kind"`
}

// CalendarError is a classified calendar plugin failure. It matches
// ErrCalendarUnauthorized, ErrCalendarNotFound or ErrCalendarTransient via
// errors.Is according to Kind.
type CalendarError struct {
	Kind    string
	Message string
	Err     error
}

func (e *CalendarError) Error() string {
	return fmt.Sprintf("calendar plugin: %s: %s", e.Kind, e.Message)
}

func (e *CalendarError) Unwrap() error { return e.Err }

// Is reports whether target is the sentinel for e.Kind.
func (e *CalendarError) Is(target error) bool {
	switch e.Kind {
	case CalendarKindUnauthorized:
		return target == ErrCalendarUnauthorized
	case CalendarKindNotFound:
		return target == ErrCalendarNotFound
	case CalendarKindTransient:
		return target == ErrCalendarTransient
	case CalendarKindInvalid:
		return target == ErrCalendarInvalid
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

func (c *CalendarClient) call(ctx context.Context, method string, params, result any) error {
	p := c.m.Get(c.name)
	if p == nil {
		return &CalendarError{Kind: CalendarKindTransient, Message: fmt.Sprintf("plugin %q not registered", c.name)}
	}
	if st := p.State(); st != StateHealthy {
		return &CalendarError{Kind: CalendarKindTransient, Message: fmt.Sprintf("plugin %q in state %s", c.name, st)}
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
			case CalendarKindUnauthorized, CalendarKindNotFound, CalendarKindTransient, CalendarKindInvalid:
				return &CalendarError{Kind: d.Kind, Message: pe.Message, Err: err}
			}
		}
	}
	return &CalendarError{Kind: CalendarKindTransient, Message: err.Error(), Err: err}
}
