package imapimport

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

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

func runGap(t *testing.T, user string, dialer func(*testIMAPServer) Dialer, steps func(ts *testIMAPServer, wait func(int))) {
	ts := startTestIMAPServer(t)
	u := ts.addUser(user, "pw")
	if err := u.Create("Zebra", nil); err != nil {
		t.Fatal(err)
	}
	ha, _ := testharness.Start(t, testharness.Options{})
	acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{email: user + "@example.test", username: user, credentialPlaintext: "pw"}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		w := newAccountWorker(accountWorkerOpts{account: acc, store: ha.Store, dataKey: testDataKey(t), cfg: sysconfig.IMAPImportConfig{}, log: newTestLogger(t), clk: ha.Clock, dialer: dialer(ts), categoriser: noopCategoriser{}})
		done <- w.attempt(ctx)
	}()
	defer func() { cancel(); <-done }()
	time.Sleep(700 * time.Millisecond)
	steps(ts, func(want int) {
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
	}, func(*testIMAPServer, func(int)) {
		for end := time.Now().Add(hangGuard); selects.Load() < 4 && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(time.Second)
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
	}, func(ts *testIMAPServer, wait func(int)) { wait(1) })
}

func TestGapFallbackRoundLeavesOtherFolder(t *testing.T) {
	runGap(t, "gapb", func(ts *testIMAPServer) Dialer { return &failSecondDialer{inner: &fakeDialer{ts: ts}} },
		func(ts *testIMAPServer, wait func(int)) {
			msg(t, ts, "gapb", "one")
			wait(1)
			time.Sleep(300 * time.Millisecond)
			msg(t, ts, "gapb", "two")
			wait(2)
		})
}
