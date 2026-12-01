package imip

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

// ErrNoCalendarGrant is returned (wrapped) by a CalendarTokenSource when the
// principal has no active grant for the provider: the user never connected
// the provider, or the grant is awaiting re-consent. The worker skips the
// principal silently.
var ErrNoCalendarGrant = errors.New("imip: no active calendar grant")

// DefaultGoogleCalendarID is the remote calendar the worker writes to when
// GoogleSync.CalendarID is empty.
const DefaultGoogleCalendarID = "primary"

// CalendarTokenSource hands the worker a fresh access token for a principal's
// grant at an external calendar provider.
type CalendarTokenSource interface {
	// AccessToken returns a valid access token for (pid, provider). It
	// returns an error wrapping ErrNoCalendarGrant when the principal has no
	// active grant; any other error is treated as a temporary failure and
	// the sync is retried.
	AccessToken(ctx context.Context, pid store.PrincipalID, provider string) (string, error)
	// MarkNeedsConsent records that the provider refused the principal's
	// token, so the grant must be re-consented.
	MarkNeedsConsent(ctx context.Context, pid store.PrincipalID, provider string) error
}

// GoogleSync configures the worker's Google Calendar auto-sync. A REQUEST
// with a higher SEQUENCE than the stored link updates the linked Google
// event; a CANCEL deletes it and removes the link. Only events the user has
// added to Google (a store.CalendarEventLink exists) are synced.
type GoogleSync struct {
	// Tokens supplies access tokens. Required.
	Tokens CalendarTokenSource
	// Calendar is the typed client of the running calendar plugin. Required.
	Calendar *plugin.CalendarClient
	// Provider is the link / grant provider key; defaults to
	// store.CalendarProviderGoogle.
	Provider string
	// CalendarID is the remote calendar; defaults to DefaultGoogleCalendarID.
	CalendarID string
}

// WithGoogleSync returns a copy of o with Google auto-sync enabled. A GoogleSync
// without Tokens or Calendar leaves the feature off.
func WithGoogleSync(o Options, g GoogleSync) Options {
	if g.Tokens == nil || g.Calendar == nil {
		return o
	}
	o.GoogleSync = &g
	return o
}

// gsyncRetryKeySuffix names the cursors row that holds the retry marker.
const gsyncRetryKeySuffix = "-gsync-retry"

// calEvent is one scheduling object found in a message.
type calEvent struct {
	method string
	jev    jscalendar.Event
	// ics is the full VCALENDAR text the object came from.
	ics string
}

// loadCalendarEvents returns the distinct scheduling objects carried by the
// message the change refers to. A message that cannot be read or has no
// calendar parts yields nil.
func (i *Intake) loadCalendarEvents(ctx context.Context, c store.FTSChange) []calEvent {
	msgID := store.MessageID(c.EntityID)
	msg, err := i.store.Meta().GetMessage(ctx, msgID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			i.logger.WarnContext(ctx, "imip: get message",
				slog.Uint64("message_id", uint64(msgID)),
				slog.Any("err", err))
		}
		return nil
	}
	body, err := i.readBody(ctx, msg.Blob.Hash)
	if err != nil {
		i.logger.WarnContext(ctx, "imip: read body",
			slog.Uint64("message_id", uint64(msgID)),
			slog.String("blob_hash", msg.Blob.Hash),
			slog.Any("err", err))
		return nil
	}
	parts, err := extractCalendarParts(body)
	if err != nil {
		i.logger.WarnContext(ctx, "imip: extract calendar parts",
			slog.Uint64("message_id", uint64(msgID)),
			slog.Any("err", err))
		return nil
	}
	// Some senders emit the same invitation twice (an unnamed
	// text/calendar part plus invite.ics); each distinct scheduling
	// object is returned once per message.
	var out []calEvent
	seen := map[string]bool{}
	for _, p := range parts {
		cal, perr := jscalendar.ParseICS(bytes.NewReader(p))
		if perr != nil {
			i.logger.WarnContext(ctx, "imip: parse ics",
				slog.Uint64("message_id", uint64(msgID)),
				slog.Any("err", perr))
			continue
		}
		method := strings.ToUpper(cal.Method)
		for _, vev := range cal.Events {
			jev, jerr := vev.ToJSCalendarEvent(method)
			if jerr != nil {
				i.logger.WarnContext(ctx, "imip: bridge ics->jscalendar",
					slog.Uint64("message_id", uint64(msgID)),
					slog.Any("err", jerr))
				continue
			}
			key := fmt.Sprintf("%s|%s|%d|%d", method, jev.UID, jev.Sequence, jev.Start.UnixNano())
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, calEvent{method: method, jev: jev, ics: string(p)})
		}
	}
	return out
}

func (g *GoogleSync) provider() string {
	if g.Provider != "" {
		return g.Provider
	}
	return store.CalendarProviderGoogle
}

func (g *GoogleSync) calendarID() string {
	if g.CalendarID != "" {
		return g.CalendarID
	}
	return DefaultGoogleCalendarID
}

// syncGoogle propagates one applied REQUEST or CANCEL to Google when the
// principal linked the event there. It returns true when the sync failed
// temporarily and must be retried. The operation is idempotent: it compares
// against the link's SEQUENCE, so a replay after a partial failure is a no-op
// for work already done.
func (i *Intake) syncGoogle(ctx context.Context, pid store.PrincipalID, ev calEvent) (retry bool) {
	g := i.opts.GoogleSync
	if g == nil || ev.jev.UID == "" || (ev.method != "REQUEST" && ev.method != "CANCEL") {
		return false
	}
	provider := g.provider()
	uid := ev.jev.UID
	link, err := i.store.Meta().GetCalendarEventLink(ctx, pid, provider, uid)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			i.logger.WarnContext(ctx, "imip: get calendar link",
				slog.String("uid", uid), slog.Any("err", err))
			return true
		}
		return false
	}
	if ev.method == "REQUEST" && ev.jev.Sequence <= link.Sequence {
		return false
	}
	token, err := g.Tokens.AccessToken(ctx, pid, provider)
	if err != nil {
		if errors.Is(err, ErrNoCalendarGrant) {
			return false
		}
		i.logger.WarnContext(ctx, "imip: calendar access token",
			slog.String("uid", uid), slog.Any("err", err))
		return true
	}
	if ev.method == "CANCEL" {
		return i.googleDelete(ctx, g, pid, link, token)
	}
	// The grant's account address names the calendar owner on the imported
	// event; a grant without one awaits re-consent.
	grant, err := i.store.Meta().GetCalendarGrant(ctx, pid, provider)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false
		}
		i.logger.WarnContext(ctx, "imip: get calendar grant",
			slog.String("uid", uid), slog.Any("err", err))
		return true
	}
	if grant.AccountEmail == "" {
		return false
	}
	return i.googleUpsert(ctx, g, pid, link, ev, token, grant.AccountEmail)
}

func (i *Intake) googleDelete(ctx context.Context, g *GoogleSync, pid store.PrincipalID, link store.CalendarEventLink, token string) bool {
	err := g.Calendar.DeleteEvent(ctx, plugin.CalendarDeleteEventParams{
		AccessToken:   token,
		CalendarID:    g.calendarID(),
		RemoteEventID: link.RemoteEventID,
	})
	if err != nil {
		return i.googleFailure(ctx, g, pid, link.ICalUID, err)
	}
	if err := i.store.Meta().DeleteCalendarEventLink(ctx, pid, link.Provider, link.ICalUID); err != nil &&
		!errors.Is(err, store.ErrNotFound) {
		i.logger.WarnContext(ctx, "imip: delete calendar link",
			slog.String("uid", link.ICalUID), slog.Any("err", err))
		return true
	}
	return false
}

func (i *Intake) googleUpsert(ctx context.Context, g *GoogleSync, pid store.PrincipalID, link store.CalendarEventLink, ev calEvent, token, ownerEmail string) bool {
	params := plugin.CalendarUpsertEventParams{
		AccessToken:    token,
		CalendarID:     g.calendarID(),
		ICalUID:        link.ICalUID,
		Sequence:       ev.jev.Sequence,
		ICS:            ev.ics,
		OwnerEmail:     ownerEmail,
		ResponseStatus: link.ResponseStatus,
		RemoteEventID:  link.RemoteEventID,
	}
	res, err := g.Calendar.UpsertEvent(ctx, params)
	if errors.Is(err, plugin.ErrCalendarNotFound) {
		// The remote event is gone; create it again.
		params.RemoteEventID = ""
		res, err = g.Calendar.UpsertEvent(ctx, params)
	}
	if err != nil {
		return i.googleFailure(ctx, g, pid, link.ICalUID, err)
	}
	link.RemoteEventID = res.RemoteEventID
	link.Sequence = ev.jev.Sequence
	if err := i.store.Meta().UpsertCalendarEventLink(ctx, link); err != nil {
		i.logger.WarnContext(ctx, "imip: update calendar link",
			slog.String("uid", link.ICalUID), slog.Any("err", err))
		return true
	}
	return false
}

// googleFailure classifies a plugin error: unauthorized marks the grant as
// needing consent (the link stays), transient asks for a retry, anything
// else is logged and dropped because repeating the request cannot succeed.
// Refusals are logged with the calendar service's status, reason and message
// (carried in err) and audited with the grant's account email.
func (i *Intake) googleFailure(ctx context.Context, g *GoogleSync, pid store.PrincipalID, uid string, err error) bool {
	email := ""
	if grant, gerr := i.store.Meta().GetCalendarGrant(ctx, pid, g.provider()); gerr == nil {
		email = grant.AccountEmail
	}
	switch {
	case errors.Is(err, plugin.ErrCalendarUnauthorized):
		i.logger.WarnContext(ctx, "imip: google sync refused the access token, grant needs consent",
			slog.Uint64("principal_id", uint64(pid)), slog.String("email", email),
			slog.String("uid", uid), slog.Any("err", err))
		i.googleAudit(ctx, pid, "calendar.grant.needs_consent", "provider refused the access token of "+email, email, err)
		if merr := g.Tokens.MarkNeedsConsent(ctx, pid, g.provider()); merr != nil {
			i.logger.WarnContext(ctx, "imip: mark calendar grant needs-consent",
				slog.Any("err", merr))
		}
		return false
	case errors.Is(err, plugin.ErrCalendarTransient):
		i.logger.WarnContext(ctx, "imip: google sync transient failure, will retry",
			slog.String("uid", uid), slog.Any("err", err))
		return true
	default:
		i.logger.WarnContext(ctx, "imip: google sync failed",
			slog.Uint64("principal_id", uint64(pid)), slog.String("email", email),
			slog.String("uid", uid), slog.Any("err", err))
		i.googleAudit(ctx, pid, "calendar.event.refused", "the calendar service refused the event for "+email, email, err)
		return false
	}
}

// googleAudit appends an audit entry for a refused Google sync. The metadata
// names the account email and carries the service's error text.
func (i *Intake) googleAudit(ctx context.Context, pid store.PrincipalID, action, message, email string, err error) {
	aerr := i.store.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
		At:        i.clock.Now(),
		ActorKind: store.ActorSystem,
		ActorID:   "system",
		Action:    action,
		Subject:   fmt.Sprintf("principal:%d", pid),
		Outcome:   store.OutcomeFailure,
		Message:   message,
		Metadata:  map[string]string{"provider": store.CalendarProviderGoogle, "email": email, "detail": err.Error(), "source": "imip"},
	})
	if aerr != nil {
		i.logger.WarnContext(ctx, "imip: append audit log", slog.Any("err", aerr))
	}
}

// markGoogleRetry records that the change at seq needs its Google sync
// repeated. The marker is the lowest such change seq, persisted in the
// cursors table so a restart resumes the retry.
func (i *Intake) markGoogleRetry(ctx context.Context, seq uint64) {
	i.gsNextRetry = i.clock.Now().Add(i.opts.PollInterval)
	if cur := i.gsRetry.Load(); cur != 0 && cur <= seq {
		return
	}
	i.gsRetry.Store(seq)
	i.persistGoogleRetry(ctx, seq)
}

func (i *Intake) persistGoogleRetry(ctx context.Context, seq uint64) {
	if err := i.store.Meta().SetFTSCursor(ctx, i.opts.CursorKey+gsyncRetryKeySuffix, seq); err != nil &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		i.logger.WarnContext(ctx, "imip: persist google retry marker", slog.Any("err", err))
	}
}

// retryGoogleSync re-runs the Google sync (never the herold-side apply) for
// every calendar message from the retry marker up to the worker's cursor.
// The sync is idempotent, so messages whose sync already succeeded are
// no-ops. A transient failure moves the marker to the failing change and
// ends the pass until the next poll interval.
func (i *Intake) retryGoogleSync(ctx context.Context) {
	from := i.gsRetry.Load()
	if i.opts.GoogleSync == nil || from == 0 || i.clock.Now().Before(i.gsNextRetry) {
		return
	}
	limit := i.cursor.Load()
	after := from - 1
	for {
		changes, err := i.store.FTS().ReadChangeFeedForFTS(ctx, after, i.opts.BatchSize)
		if err != nil {
			return
		}
		if len(changes) == 0 {
			break
		}
		for _, c := range changes {
			if ctx.Err() != nil {
				return
			}
			if c.Seq > limit {
				i.clearGoogleRetry(ctx)
				return
			}
			after = c.Seq
			if c.Kind != store.EntityKindEmail || c.Op != store.ChangeOpCreated {
				continue
			}
			for _, ev := range i.loadCalendarEvents(ctx, c) {
				if i.syncGoogle(ctx, c.PrincipalID, ev) {
					i.gsRetry.Store(c.Seq)
					i.persistGoogleRetry(ctx, c.Seq)
					i.gsNextRetry = i.clock.Now().Add(i.opts.PollInterval)
					return
				}
			}
		}
	}
	if ctx.Err() == nil {
		i.clearGoogleRetry(ctx)
	}
}

func (i *Intake) clearGoogleRetry(ctx context.Context) {
	i.gsRetry.Store(0)
	i.persistGoogleRetry(ctx, 0)
}
