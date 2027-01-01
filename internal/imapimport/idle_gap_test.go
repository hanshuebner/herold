package imapimport

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// These tests cover mail that reaches the upstream INBOX while the primary
// connection is outside IDLE on INBOX (re #640).

type gapDialer struct {
	inner Dialer
	wrap  func(Conn) Conn
	once  sync.Once
}

func (d *gapDialer) Dial(ctx context.Context, p dialParams) (Conn, error) {
	c, err := d.inner.Dial(ctx, p)
	if err == nil {
		d.once.Do(func() { c = d.wrap(c) })
	}
	return c, err
}

type gapConn struct {
	Conn
	n    int
	hook func()
}

func (c *gapConn) Select(ctx context.Context, name string) (selectInfo, error) {
	if name == "INBOX" {
		if c.n++; c.n == 2 {
			c.hook()
		}
	}
	return c.Conn.Select(ctx, name)
}

// idleClock reports every registration of the recheck timer. The IDLE loop
// registers it after the server has accepted IDLE, so a signal says that the
// worker is in IDLE and an Advance fires the timer.
type idleClock struct {
	clock.Clock
	armed chan struct{}
}

func newIdleClock(c clock.Clock) *idleClock {
	return &idleClock{Clock: c, armed: make(chan struct{}, 64)}
}

func (c *idleClock) After(d time.Duration) <-chan time.Time {
	ch := c.Clock.After(d)
	if d == stateRecheckInterval {
		select {
		case c.armed <- struct{}{}:
		default:
		}
	}
	return ch
}

func (c *idleClock) waitIdle(t *testing.T) {
	t.Helper()
	select {
	case <-c.armed:
	case <-time.After(hangGuard):
		t.Fatal("worker did not reach IDLE")
	}
}

// drain forgets the IDLEs entered so far.
func (c *idleClock) drain() {
	for len(c.armed) > 0 {
		<-c.armed
	}
}

// fire lets the recheck timer of the current IDLE expire.
func (c *idleClock) fire() {
	c.Clock.(*clock.FakeClock).Advance(stateRecheckInterval)
}

func runGap(t *testing.T, user string, dialer func(*testIMAPServer) Dialer, steps func(ts *testIMAPServer, clk *idleClock, wait func(int))) {
	ts := startTestIMAPServer(t)
	u := ts.addUser(user, "pw")
	if err := u.Create("Zebra", nil); err != nil {
		t.Fatal(err)
	}
	ha, _ := testharness.Start(t, testharness.Options{})
	acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{email: user + "@example.test", username: user, credentialPlaintext: "pw"}, nil)
	clk := newIdleClock(ha.Clock)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		w := newAccountWorker(accountWorkerOpts{account: acc, store: ha.Store, dataKey: testDataKey(t), cfg: sysconfig.IMAPImportConfig{}, log: newTestLogger(t), clk: clk, dialer: dialer(ts), categoriser: noopCategoriser{}})
		done <- w.attempt(ctx)
	}()
	defer func() { cancel(); <-done }()
	steps(ts, clk, func(want int) {
		t.Helper()
		for end := time.Now().Add(hangGuard); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if countMailboxMessages(t, ha.Store, acc.PrincipalID, "INBOX") == want {
				return
			}
		}
		t.Errorf("INBOX did not reach %d", want)
	})
}

// aheadConn reports a larger INBOX UIDNEXT on every SELECT.
type aheadConn struct {
	Conn
	selects *atomic.Int32
}

func (c *aheadConn) Select(ctx context.Context, name string) (selectInfo, error) {
	si, err := c.Conn.Select(ctx, name)
	if name == "INBOX" {
		si.UIDNext += imap.UID(c.selects.Add(1)) * 100
	}
	return si, err
}

// TestGapAlwaysNewInboxStillIdles: a server whose SELECT always shows INBOX
// ahead gets one extra round and then IDLE. The rounds run on the primary, so
// INBOX is selected by the first sync, the check before IDLE, the extra round
// and the check after it.
func TestGapAlwaysNewInboxStillIdles(t *testing.T) {
	var selects atomic.Int32
	runGap(t, "gapc", func(ts *testIMAPServer) Dialer {
		return &gapDialer{inner: &failSecondDialer{inner: &fakeDialer{ts: ts}}, wrap: func(c Conn) Conn {
			return &aheadConn{Conn: c, selects: &selects}
		}}
	}, func(_ *testIMAPServer, clk *idleClock, _ func(int)) {
		clk.waitIdle(t)
		if got := selects.Load(); got != 4 {
			t.Errorf("INBOX selects = %d, want 4", got)
		}
	})
}

func msg(t *testing.T, ts *testIMAPServer, user, id string) {
	d := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	appendToServer(t, ts, user, "pw", "INBOX", buildRFC822(id+"@test", id, d), nil, d)
}

func TestGapBetweenSyncAndIdle(t *testing.T) {
	runGap(t, "gapa", func(ts *testIMAPServer) Dialer {
		return &gapDialer{inner: &fakeDialer{ts: ts}, wrap: func(c Conn) Conn {
			return &gapConn{Conn: c, hook: func() { msg(t, ts, "gapa", "early") }}
		}}
	}, func(_ *testIMAPServer, _ *idleClock, wait func(int)) { wait(1) })
}

func TestGapFallbackRoundLeavesOtherFolder(t *testing.T) {
	runGap(t, "gapb", func(ts *testIMAPServer) Dialer { return &failSecondDialer{inner: &fakeDialer{ts: ts}} },
		func(ts *testIMAPServer, clk *idleClock, wait func(int)) {
			clk.waitIdle(t)
			clk.drain()
			msg(t, ts, "gapb", "one")
			wait(1)
			// IDLE after the round that ran on the primary.
			clk.waitIdle(t)
			msg(t, ts, "gapb", "two")
			wait(2)
		})
}

// closeEventConn delivers a message while the first IDLE is being closed, and
// sends DONE only once Wait has consumed the event.
type closeEventConn struct {
	Conn
	deliver func()
	once    sync.Once
}

func (c *closeEventConn) Idle(ctx context.Context) (idleHandle, error) {
	h, err := c.Conn.Idle(ctx)
	if err != nil {
		return nil, err
	}
	eh := h
	c.once.Do(func() { eh = &closeEventHandle{idleHandle: h, deliver: c.deliver, waited: make(chan struct{})} })
	return eh, nil
}

type closeEventHandle struct {
	idleHandle
	deliver func()
	waited  chan struct{}
}

func (h *closeEventHandle) Wait() (bool, error) {
	defer close(h.waited)
	return h.idleHandle.Wait()
}

func (h *closeEventHandle) Close() error {
	h.deliver()
	select {
	case <-h.waited:
	case <-time.After(hangGuard):
	}
	return h.idleHandle.Close()
}

// TestGapEventWhileTimerClosesIdle: an update that arrives while the recheck
// timer closes IDLE is synced.
func TestGapEventWhileTimerClosesIdle(t *testing.T) {
	runGap(t, "gapd", func(ts *testIMAPServer) Dialer {
		return &gapDialer{inner: &fakeDialer{ts: ts}, wrap: func(c Conn) Conn {
			return &closeEventConn{Conn: c, deliver: func() { msg(t, ts, "gapd", "late") }}
		}}
	}, func(_ *testIMAPServer, clk *idleClock, wait func(int)) {
		clk.waitIdle(t)
		clk.fire()
		wait(1)
	})
}
