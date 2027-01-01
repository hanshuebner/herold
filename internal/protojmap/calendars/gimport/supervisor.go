package gimport

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/store"
)

// Defaults of the Options timings.
const (
	// DefaultPollInterval is the pause between two cycles of a grant.
	DefaultPollInterval = time.Minute
	// DefaultReconcileInterval is how often the set of active grants is read.
	DefaultReconcileInterval = 30 * time.Second
	// DefaultMaxBackoff caps the pause after consecutive failures.
	DefaultMaxBackoff = 30 * time.Minute
)

// notReadyPause is the first pause after a cycle that met a calendar plugin
// not ready to take calls.
const notReadyPause = time.Second

// notReadyGrace is how long a plugin may be not ready before the grant and its
// calendars say so: the plugin supervisor's budget for one start attempt.
const notReadyGrace = plugin.HandshakeTimeout + plugin.ConfigureTimeout

// Calendar is the read side of the calendar plugin;
// *plugin.CalendarClient implements it.
type Calendar interface {
	ListCalendars(ctx context.Context, in plugin.CalendarListCalendarsParams) ([]plugin.CalendarInfo, error)
	ListChanges(ctx context.Context, in plugin.CalendarListChangesParams) (plugin.CalendarListChangesResult, error)
}

// Options configures a Supervisor. Store and Tokens are required. A nil
// Calendar means no calendar plugin is configured, which every cycle records
// on the grant.
type Options struct {
	Store    store.Store
	Tokens   imip.CalendarTokenSource
	Calendar Calendar
	// Clock times the waits; defaults to the real clock.
	Clock  clock.Clock
	Logger *slog.Logger
	// Provider is the grant provider; defaults to
	// store.CalendarProviderGoogle.
	Provider          string
	PollInterval      time.Duration
	ReconcileInterval time.Duration
	MaxBackoff        time.Duration
}

// Supervisor runs one import worker per active calendar grant.
type Supervisor struct {
	opts Options

	mu sync.Mutex
	// checked holds, per principal, the CalendarEvent state at the last
	// duplicate check.
	checked map[store.PrincipalID]int64
	// givenBack holds, per principal, the Calendar and CalendarEvent states
	// at the last look for duplicates that have gone.
	givenBack map[store.PrincipalID][2]int64
	// read marks the calendars this Supervisor has read in full.
	read map[store.CalendarID]bool
	// skipped holds, per calendar and provider event id, the events left out
	// as duplicates.
	skipped map[store.CalendarID]map[string]duplicateKey
	// wake holds, per running worker, the channel that ends its pause.
	wake map[store.PrincipalID]chan struct{}
	// reconcile ends the pause between two reads of the active grants.
	reconcile chan struct{}
}

// New returns a Supervisor.
func New(opts Options) *Supervisor {
	if opts.Clock == nil {
		opts.Clock = clock.NewReal()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Provider == "" {
		opts.Provider = store.CalendarProviderGoogle
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.ReconcileInterval <= 0 {
		opts.ReconcileInterval = DefaultReconcileInterval
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultMaxBackoff
	}
	return &Supervisor{
		opts:      opts,
		checked:   map[store.PrincipalID]int64{},
		givenBack: map[store.PrincipalID][2]int64{},
		read:      map[store.CalendarID]bool{},
		skipped:   map[store.CalendarID]map[string]duplicateKey{},
		wake:      map[store.PrincipalID]chan struct{}{},
		reconcile: make(chan struct{}, 1),
	}
}

// Nudge makes the import act on a change of pid's grant at once: the set of
// active grants is read again and a running worker starts its next cycle.
// It does not block.
func (s *Supervisor) Nudge(pid store.PrincipalID) {
	select {
	case s.wakeChan(pid) <- struct{}{}:
	default:
	}
	select {
	case s.reconcile <- struct{}{}:
	default:
	}
}

func (s *Supervisor) wakeChan(pid store.PrincipalID) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.wake[pid]
	if !ok {
		ch = make(chan struct{}, 1)
		s.wake[pid] = ch
	}
	return ch
}

type runningWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// Run starts and stops workers as grants appear and disappear, until ctx is
// cancelled.
func (s *Supervisor) Run(ctx context.Context) error {
	workers := map[store.PrincipalID]runningWorker{}
	defer func() {
		for _, w := range workers {
			w.cancel()
			<-w.done
		}
	}()
	for {
		grants, err := s.opts.Store.Meta().ListActiveCalendarGrants(ctx, s.opts.Provider)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.opts.Logger.WarnContext(ctx, "gimport: list grants", slog.Any("err", err))
		} else {
			active := map[store.PrincipalID]bool{}
			for _, g := range grants {
				active[g.PrincipalID] = true
			}
			for pid, w := range workers {
				select {
				case <-w.done:
					w.cancel()
					delete(workers, pid)
					continue
				default:
				}
				if !active[pid] {
					w.cancel()
					<-w.done
					delete(workers, pid)
				}
			}
			for pid := range active {
				if _, ok := workers[pid]; ok {
					continue
				}
				wctx, cancel := context.WithCancel(ctx)
				w := runningWorker{cancel: cancel, done: make(chan struct{})}
				workers[pid] = w
				go func() {
					defer close(w.done)
					s.runWorker(wctx, pid)
				}()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.reconcile:
		case <-s.opts.Clock.After(s.opts.ReconcileInterval):
		}
	}
}

// runWorker imports one grant until ctx ends or the grant needs the user.
// Consecutive failures double the pause up to MaxBackoff.
//
// A cycle that met a plugin not ready is repeated after notReadyPause, which
// doubles up to PollInterval: a plugin that stays down is asked no more often
// than a healthy one. These cycles leave the failure backoff as it is, and
// record msgConnectorDown once they have lasted notReadyGrace.
func (s *Supervisor) runWorker(ctx context.Context, pid store.PrincipalID) {
	wait := s.opts.PollInterval
	wake := s.wakeChan(pid)
	var notReady time.Duration
	var notReadySince time.Time
	for {
		err := s.SyncOnce(ctx, pid)
		var pause time.Duration
		switch {
		case ctx.Err() != nil:
			return
		case err == nil:
			wait, notReady, notReadySince = s.opts.PollInterval, 0, time.Time{}
			pause = wait
		case stopsWorker(err):
			s.opts.Logger.InfoContext(ctx, "gimport: import stopped, grant needs consent",
				slog.Uint64("principal_id", uint64(pid)), slog.Any("err", err))
			return
		case errors.Is(err, plugin.ErrCalendarNotReady):
			notReady = min(max(2*notReady, notReadyPause), s.opts.PollInterval)
			pause = notReady
			now := s.opts.Clock.Now()
			if notReadySince.IsZero() {
				notReadySince = now
			}
			if now.Sub(notReadySince) >= notReadyGrace {
				s.setGrantError(ctx, pid, msgConnectorDown)
				s.recordError(ctx, pid, msgConnectorDown)
			}
			s.opts.Logger.InfoContext(ctx, "gimport: calendar plugin not ready",
				slog.Uint64("principal_id", uint64(pid)),
				slog.Duration("retry_in", pause), slog.Any("err", err))
		default:
			notReady, notReadySince = 0, time.Time{}
			wait = min(2*wait, s.opts.MaxBackoff)
			pause = wait
			s.opts.Logger.WarnContext(ctx, "gimport: import failed, backing off",
				slog.Uint64("principal_id", uint64(pid)),
				slog.Duration("retry_in", wait), slog.Any("err", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-s.opts.Clock.After(pause):
		}
	}
}
