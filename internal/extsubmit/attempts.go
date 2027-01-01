package extsubmit

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// recordTimeout is the time Shutdown gives cancelled attempts to store their
// results.
const recordTimeout = 5 * time.Second

// Record is the result of an attempt that the store refused, as the arguments
// of UpdateEmailSubmissionHeld.
type Record struct {
	Held       bool
	UndoStatus string
	Properties []byte
}

// Attempts tracks the sending attempts running in this process. The relay
// paths and the Retryer share one: a row that carries the mark of an attempt
// is interrupted only when no attempt for it is running here, and shutdown
// waits for the running ones. The zero value is ready to use, and a nil
// receiver tracks nothing.
type Attempts struct {
	mu      sync.Mutex
	running map[string]bool
	kept    map[string]Record
	closing bool
	wg      sync.WaitGroup
	// stop is closed when Shutdown gives up waiting.
	stop chan struct{}
}

func (a *Attempts) stopLocked() chan struct{} {
	if a.stop == nil {
		a.stop = make(chan struct{})
	}
	return a.stop
}

// Begin registers an attempt for the submission id; the caller does so before
// the row carries the mark and calls done after the result is stored. The
// returned context keeps the values of ctx and is cancelled only when Shutdown
// runs out of time. ok is false once Shutdown has begun: nothing is then to be
// sent.
func (a *Attempts) Begin(ctx context.Context, id string) (attempt context.Context, done func(), ok bool) {
	if a == nil {
		return ctx, func() {}, true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closing {
		return nil, nil, false
	}
	if a.running == nil {
		a.running = map[string]bool{}
	}
	a.running[id] = true
	a.wg.Add(1)
	stop := a.stopLocked()
	attempt, cancel := context.WithCancel(context.WithoutCancel(ctx))
	finished := make(chan struct{})
	go func() {
		select {
		case <-stop:
			cancel()
		case <-finished:
		}
	}()
	return attempt, func() {
		a.mu.Lock()
		delete(a.running, id)
		a.mu.Unlock()
		close(finished)
		cancel()
		a.wg.Done()
	}, true
}

// Running reports whether an attempt for id is running.
func (a *Attempts) Running(id string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.running[id]
}

// Keep holds a result that the store refused, for a later pass to write.
func (a *Attempts) Keep(id string, r Record) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.kept == nil {
		a.kept = map[string]Record{}
	}
	a.kept[id] = r
}

// Kept returns the result held for id.
func (a *Attempts) Kept(id string) (Record, bool) {
	if a == nil {
		return Record{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.kept[id]
	return r, ok
}

// Forget drops the result held for id.
func (a *Attempts) Forget(id string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.kept, id)
}

// Shutdown refuses further attempts and waits for the running ones. When ctx
// ends first, their contexts are cancelled, which closes their connections,
// and they get a few seconds to store their results.
func (a *Attempts) Shutdown(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	first := !a.closing
	a.closing = true
	stop := a.stopLocked()
	a.mu.Unlock()
	idle := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(idle)
	}()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
	}
	if first {
		close(stop)
	}
	select {
	case <-idle:
		return fmt.Errorf("extsubmit: sending attempts cancelled: %w", ctx.Err())
	case <-time.After(recordTimeout):
		return fmt.Errorf("extsubmit: sending attempts still running: %w", ctx.Err())
	}
}
