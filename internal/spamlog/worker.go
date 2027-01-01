package spamlog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	// DefaultRetentionDays applies when Options.RetentionDays is zero.
	DefaultRetentionDays = 90

	sweepInterval = time.Hour
	sweepBatch    = 1000
)

// Options configures the retention Worker.
type Options struct {
	Store  store.Store
	Logger *slog.Logger
	Clock  clock.Clock
	// RetentionDays is the age after which records are removed; zero or
	// negative selects DefaultRetentionDays.
	RetentionDays int
}

// Worker removes records past the retention time.
type Worker struct {
	opts Options
}

// NewWorker applies defaults and returns a Worker.
func NewWorker(opts Options) *Worker {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Clock == nil {
		opts.Clock = clock.NewReal()
	}
	if opts.RetentionDays <= 0 {
		opts.RetentionDays = DefaultRetentionDays
	}
	return &Worker{opts: opts}
}

// Tick removes every expired record, in batches so that mail delivery
// gets the writer in between, and returns the number removed.
func (w *Worker) Tick(ctx context.Context) (int, error) {
	cutoff := w.opts.Clock.Now().Add(-time.Duration(w.opts.RetentionDays) * 24 * time.Hour)
	total := 0
	for {
		n, err := w.opts.Store.Meta().DeleteSpamLogBefore(ctx, cutoff, sweepBatch)
		total += n
		if err != nil {
			return total, fmt.Errorf("spamlog: sweep: %w", err)
		}
		if n < sweepBatch {
			return total, nil
		}
	}
}

// Run sweeps at once and then hourly until ctx is cancelled. A failed
// sweep is logged and retried at the next one.
func (w *Worker) Run(ctx context.Context) error {
	for {
		n, err := w.Tick(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil && !errors.Is(err, context.Canceled):
			w.opts.Logger.WarnContext(ctx, "spam log: retention sweep failed",
				slog.String("activity", observe.ActivitySystem),
				slog.String("err", err.Error()))
		case n > 0:
			w.opts.Logger.InfoContext(ctx, "spam log: expired records removed",
				slog.String("activity", observe.ActivitySystem),
				slog.Int("deleted", n))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-w.opts.Clock.After(sweepInterval):
		}
	}
}
