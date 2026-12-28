package calendars

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

// untilConversion names the conversion of stored until values in the store.
const untilConversion = "calendar-recurrence-until"

// BackfillRecurrenceUntil rewrites the stored events whose
// recurrenceRules.until is the clock reading of UTC to the clock of their time
// zone, so they expand over the same occurrences. A converted event is marked,
// which lets an interrupted run resume; a completed run is recorded in the
// store and later calls read no events.
func BackfillRecurrenceUntil(ctx context.Context, st store.Store, logger *slog.Logger) error {
	done, err := st.Meta().DataConversionDone(ctx, untilConversion)
	if err != nil {
		return fmt.Errorf("calendars: read conversion record: %w", err)
	}
	if done {
		return nil
	}
	h := &handlerSet{store: st}
	converted := 0
	err = h.eachEvent(ctx, store.CalendarEventFilter{}, func(ev store.CalendarEvent) error {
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
		// The state is bumped before the row is marked: a run interrupted
		// in between converts, and bumps, again.
		if _, err := st.Meta().IncrementJMAPState(ctx, ev.PrincipalID, store.JMAPStateKindCalendarEvent); err != nil {
			return fmt.Errorf("calendars: bump event state: %w", err)
		}
		if err := st.Meta().UpdateCalendarEvent(ctx, ev); err != nil {
			return fmt.Errorf("calendars: rewrite until of event %d: %w", ev.ID, err)
		}
		converted++
		return nil
	})
	if converted > 0 {
		logger.InfoContext(ctx, "calendars: recurrence until converted to the event's clock",
			slog.Int("events", converted))
	}
	if err != nil {
		return err
	}
	if err := st.Meta().MarkDataConversionDone(ctx, untilConversion); err != nil {
		return fmt.Errorf("calendars: record conversion: %w", err)
	}
	return nil
}
