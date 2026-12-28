package calendars

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

// BackfillRecurrenceUntil rewrites the stored invitations whose
// recurrenceRules.until is the clock reading of UTC to the clock of their time
// zone, so they expand over the same occurrences. A converted event is marked,
// so running it again changes nothing.
func BackfillRecurrenceUntil(ctx context.Context, st store.Store, logger *slog.Logger) error {
	h := &handlerSet{store: st}
	converted := 0
	err := h.eachEvent(ctx, store.CalendarEventFilter{}, func(ev store.CalendarEvent) error {
		if !ev.IsRecurring {
			return nil
		}
		body, rules, changed, err := jscalendar.RebaseStoredUntil(ev.JSCalendarJSON)
		if err != nil {
			logger.WarnContext(ctx, "calendars: stored event unreadable",
				slog.Uint64("event_id", uint64(ev.ID)), slog.Any("err", err))
			return nil
		}
		if !changed {
			return nil
		}
		ev.JSCalendarJSON, ev.RRuleJSON = body, rules
		if err := st.Meta().UpdateCalendarEvent(ctx, ev); err != nil {
			return fmt.Errorf("calendars: rewrite until of event %d: %w", ev.ID, err)
		}
		if _, err := st.Meta().IncrementJMAPState(ctx, ev.PrincipalID, store.JMAPStateKindCalendarEvent); err != nil {
			return fmt.Errorf("calendars: bump event state: %w", err)
		}
		converted++
		return nil
	})
	if converted > 0 {
		logger.InfoContext(ctx, "calendars: recurrence until converted to the event's clock",
			slog.Int("events", converted))
	}
	return err
}
