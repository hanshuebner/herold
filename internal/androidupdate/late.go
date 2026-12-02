package androidupdate

import (
	"context"
	"sync"
)

// LateAnnouncer is an Announcer whose target is attached after the
// Poller is built, for wiring where the push sender comes into existence
// later than the poller. Announcements made before Set are dropped.
type LateAnnouncer struct {
	mu sync.RWMutex
	a  Announcer
}

// Set attaches the target Announcer.
func (l *LateAnnouncer) Set(a Announcer) {
	l.mu.Lock()
	l.a = a
	l.mu.Unlock()
}

// Announce forwards to the attached Announcer, if any.
func (l *LateAnnouncer) Announce(ctx context.Context, rel Release) error {
	l.mu.RLock()
	a := l.a
	l.mu.RUnlock()
	if a == nil {
		return nil
	}
	return a.Announce(ctx, rel)
}
