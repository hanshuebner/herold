// Package signin holds an open connection or a started flow to the account
// it was authenticated for (re #642). Every protocol takes a Mark before it
// checks a credential, holds the account after, and asks Valid before each
// command.
package signin

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
)

// recheck is how long Valid trusts the account row it last read. It bounds
// how late a change made by another process (the offline CLI) takes effect.
const recheck = 10 * time.Second

// Mark is the point from which ends of sign-ins count.
func Mark(meta store.Metadata) uint64 { return meta.SignIns().Mark() }

// Hold is one sign-in or flow held to its account. A nil Hold is valid,
// for sessions that carry no account.
type Hold struct {
	meta store.Metadata
	clk  clock.Clock
	pid  store.PrincipalID
	mark uint64
	stop func()

	mu        sync.Mutex
	account   store.Principal
	known     bool // account holds the row as it was read first
	checkedAt time.Time
	over      bool
}

// New holds pid from mark. onEnd, when not nil, runs as soon as this
// process ends the account's sign-ins; a connection closes itself there, so
// that a command that pushes data does not go on. When the account row cannot
// be read here, as after a login that used up its deadline, the next check
// reads it.
func New(ctx context.Context, meta store.Metadata, clk clock.Clock, pid store.PrincipalID, mark uint64, onEnd func()) *Hold {
	h := &Hold{meta: meta, clk: clk, pid: pid, mark: mark, stop: func() {}}
	h.read(ctx)
	if onEnd != nil {
		h.stop = meta.SignIns().OnEnd(pid, mark, onEnd)
	}
	return h
}

// Valid reports whether the account's sign-ins are still the ones the hold
// was taken under.
func (h *Hold) Valid(ctx context.Context) bool {
	if h == nil {
		return true
	}
	return h.valid(ctx, recheck)
}

// ValidNow is Valid against the account row as it is, for the step that
// completes a flow.
func (h *Hold) ValidNow(ctx context.Context) bool {
	if h == nil {
		return true
	}
	return h.valid(ctx, 0)
}

func (h *Hold) valid(ctx context.Context, maxAge time.Duration) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.over || h.meta.SignIns().EndedSince(h.pid, h.mark) {
		h.over = true
		return false
	}
	if h.known && h.clk.Now().Sub(h.checkedAt) < maxAge {
		return true
	}
	if err := h.read(ctx); err != nil {
		// A failed read decides nothing; the next command reads again.
		return !h.over && maxAge > 0
	}
	return !h.over
}

// read compares the account row with the one read first.
func (h *Hold) read(ctx context.Context) error {
	now := h.clk.Now()
	p, err := h.meta.GetPrincipalByID(ctx, h.pid)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.over = true
	case err != nil:
	case !h.known:
		h.account, h.known, h.checkedAt = p, true, now
		h.over = p.Flags.Has(store.PrincipalFlagDisabled)
	default:
		h.over = store.EndsSignIns(h.account, p)
		h.checkedAt = now
	}
	return err
}

// Release drops the watch of a connection that closes.
func (h *Hold) Release() {
	if h != nil {
		h.stop()
	}
}
