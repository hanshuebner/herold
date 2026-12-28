package gimport

import (
	"context"
	"errors"
	"log/slog"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/store"
)

// The LastError texts of a grant. They are shown to the user, so each is a
// fixed sentence; the cause goes to the log.
const (
	msgNotConfigured = "Google Calendar is not set up on this server; ask your administrator"
	msgClientSecret  = "the server's Google Calendar credentials cannot be read; ask your administrator"
	msgRefreshToken  = "the stored access to the Google account cannot be read; disconnect and connect it again"
	msgTokenRenewal  = "access to the Google account could not be renewed; the server retries"
	msgListFailed    = "the list of calendars could not be read from Google Calendar; the server retries"
	msgListStore     = "the list of calendars could not be saved on this server; the server retries"
)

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
