package gimport

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/store"
)

// The LastError texts of a grant and of its calendars. They are shown to the
// user, so each is a fixed sentence; the cause goes to the log.
const (
	msgNotConfigured = "Google Calendar is not set up on this server; ask your administrator"
	msgClientSecret  = "the server's Google Calendar credentials cannot be read; ask your administrator"
	msgRefreshToken  = "the stored access to the Google account cannot be read; disconnect and connect it again"
	msgTokenRenewal  = "access to the Google account could not be renewed; the server retries"
	msgListFailed    = "the list of calendars could not be read from Google Calendar; the server retries"
	msgListStore     = "the list of calendars could not be saved on this server; the server retries"
	msgConnectorDown = "the calendar connector on this server is not running; the server retries"
	msgNoConnector   = "this server has no calendar connector for Google; ask your administrator"

	msgCalendarMissing = "this calendar was not found in the Google account"
	msgCalendarRefused = "Google Calendar refused the request for this calendar"
	msgCalendarRemote  = "this calendar could not be read from Google Calendar; the server retries"
	msgImportFailed    = "the calendar import failed on this server; the server retries"
)

// errNoConnector is the failure of a Supervisor without a calendar plugin.
var errNoConnector = errors.New("gimport: no calendar plugin is configured")

// grantError is a failure that concerns the grant as a whole; message is the
// LastError stored for it.
type grantError struct {
	message string
	err     error
}

func (e *grantError) Error() string { return e.err.Error() }

func (e *grantError) Unwrap() error { return e.err }

// failGrant stores message on the grant and returns err carrying it. A plugin
// not ready leaves the grant as it is; runWorker reports a lasting outage.
func (s *Supervisor) failGrant(ctx context.Context, pid store.PrincipalID, message string, err error) error {
	if !errors.Is(err, plugin.ErrCalendarNotReady) {
		s.setGrantError(ctx, pid, message)
	}
	return &grantError{message: message, err: err}
}

// calendarErrorMessage is a calendar's LastError for a failed cycle.
func calendarErrorMessage(err error) string {
	var whole *grantError
	var remote *plugin.CalendarError
	switch {
	case stopsWorker(err):
		return reconnectMessage
	case errors.As(err, &whole):
		return whole.message
	case errors.Is(err, plugin.ErrCalendarNotFound):
		return msgCalendarMissing
	case errors.Is(err, plugin.ErrCalendarInvalid):
		return msgCalendarRefused
	case errors.As(err, &remote):
		return msgCalendarRemote
	}
	return msgImportFailed
}

// tokenErrorMessage is the grant's LastError for a failure to obtain an access
// token. A refused grant has none: its needs-consent status tells the user.
func tokenErrorMessage(err error) string {
	switch {
	case stopsWorker(err):
		return ""
	case errors.Is(err, calendargrant.ErrNotConfigured):
		return msgNotConfigured
	case errors.Is(err, calendargrant.ErrClientSecret):
		return msgClientSecret
	case errors.Is(err, calendargrant.ErrRefreshToken):
		return msgRefreshToken
	}
	return msgTokenRenewal
}

// listErrorMessage is the grant's LastError for a failure to mirror the
// calendar list.
func listErrorMessage(err error) string {
	var remote *plugin.CalendarError
	switch {
	case stopsWorker(err) || errors.Is(err, plugin.ErrCalendarUnauthorized):
		return ""
	case errors.As(err, &remote):
		return msgListFailed
	}
	return msgListStore
}

// setGrantError stores msg as the grant's LastError when it differs from the
// stored one. A cancelled cycle leaves the grant as it is.
func (s *Supervisor) setGrantError(ctx context.Context, pid store.PrincipalID, msg string) {
	if ctx.Err() != nil {
		return
	}
	g, err := s.opts.Store.Meta().GetCalendarGrant(ctx, pid, s.opts.Provider)
	if err == nil && g.LastError != msg {
		err = s.opts.Store.Meta().SetCalendarGrantError(ctx, pid, s.opts.Provider, msg)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.opts.Logger.WarnContext(ctx, "gimport: record grant error", slog.Any("err", err))
	}
}
