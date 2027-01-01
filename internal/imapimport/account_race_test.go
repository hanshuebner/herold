package imapimport

// The account record changes while write-back runs (re #643): the sync loop
// refreshes the principal, the debug flag and the learned addresses, and
// write-back acts on the current values.

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// flagGate blocks the first UIDFetchFlags of the armed UID until released,
// which holds write-back in the middle of a change.
type flagGate struct {
	mu      sync.Mutex
	uid     imap.UID
	reached chan struct{}
	release chan struct{}
}

func (g *flagGate) arm(uid imap.UID) (reached, release chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.uid, g.reached, g.release = uid, make(chan struct{}), make(chan struct{})
	return g.reached, g.release
}

func (g *flagGate) pass(ctx context.Context, uid imap.UID) {
	g.mu.Lock()
	if g.uid != uid {
		g.mu.Unlock()
		return
	}
	reached, release := g.reached, g.release
	g.uid = 0
	g.mu.Unlock()
	close(reached)
	select {
	case <-release:
	case <-ctx.Done():
	}
}

type gateDialer struct {
	inner Dialer
	gate  *flagGate
	noops atomic.Int64
}

func (d *gateDialer) Dial(ctx context.Context, p dialParams) (Conn, error) {
	c, err := d.inner.Dial(ctx, p)
	if err != nil {
		return nil, err
	}
	return &gateConn{Conn: c, d: d}, nil
}

type gateConn struct {
	Conn
	d *gateDialer
}

func (c *gateConn) Noop(ctx context.Context) error {
	c.d.noops.Add(1)
	return c.Conn.Noop(ctx)
}

func (c *gateConn) UIDFetchFlags(ctx context.Context, uid imap.UID) ([]imap.Flag, error) {
	fl, err := c.Conn.UIDFetchFlags(ctx, uid)
	c.d.gate.pass(ctx, uid)
	return fl, err
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(hangGuard); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestAccountChangeWhileWriteBackRuns(t *testing.T) {
	ctx := context.Background()
	ts := startTestIMAPServer(t)
	ts.addUser("race643", "pw")
	ha, _ := testharness.Start(t, testharness.Options{})
	meta := ha.Store.Meta()
	d := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

	// Upstream UIDs 1, 2, 3.
	ids := []string{"race643-a@test", "race643-b@test", "race643-x@test"}
	for _, id := range ids {
		appendToServer(t, ts, "race643", "pw", "INBOX", buildRFC822(id, id, d), nil, d)
	}
	acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{
		email: "race643@example.test", username: "race643", credentialPlaintext: "pw",
	}, nil)
	parent := acc.PrincipalID

	gate := &flagGate{}
	dialer := &gateDialer{inner: &noIDLEDialer{inner: &fakeDialer{ts: ts}}, gate: gate}
	w := newAccountWorker(accountWorkerOpts{
		account: acc, store: ha.Store, dataKey: testDataKey(t),
		cfg: sysconfig.IMAPImportConfig{PollInterval: sysconfig.Duration(100 * time.Millisecond)},
		log: newTestLogger(t), clk: ha.Clock, dialer: dialer, categoriser: noopCategoriser{},
	})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- w.attempt(runCtx) }()
	defer func() { cancel(); <-done }()
	pumpFakeClock(t, ha)

	find := func(pid store.PrincipalID, id string) (store.Message, bool) {
		m, err := meta.GetMessageByMessageIDHeader(ctx, pid, id)
		return m, err == nil
	}
	markSeen := func(pid store.PrincipalID, id string) {
		t.Helper()
		m, ok := find(pid, id)
		if !ok {
			t.Fatalf("message %s missing", id)
		}
		// The change lands in the feed of the mailbox's owner, so take a
		// membership of pid.
		for _, mm := range m.Mailboxes {
			mb, err := meta.GetMailboxByID(ctx, mm.MailboxID)
			if err != nil || mb.PrincipalID != pid || mb.Name != "INBOX" {
				continue
			}
			if _, err := meta.UpdateMessageFlags(ctx, m.ID, mm.MailboxID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
				t.Fatalf("UpdateMessageFlags: %v", err)
			}
			return
		}
		t.Fatalf("message %s has no INBOX membership of principal %d", id, pid)
	}
	upstreamSeen := func(uid imap.UID) bool {
		return slices.Contains(getUpstreamFlags(t, ts, "race643", "pw", "INBOX", uid), imap.FlagSeen)
	}
	for _, id := range ids {
		waitFor(t, "initial import of "+id, func() bool { _, ok := find(parent, id); return ok })
	}

	// Write-back skips a row its folder cursor does not cover yet.
	cursorCovers := func(uid uint64) {
		t.Helper()
		waitFor(t, "the folder cursor", func() bool {
			c, found, err := meta.GetIMAPImportFolderCursor(ctx, acc.ID, "INBOX")
			return err == nil && found && c.UIDNext > uid
		})
	}
	cursorCovers(3)

	// Hold write-back on X, queue A and B as one batch behind it, then hold
	// it again on A.
	reached, release := gate.arm(3)
	markSeen(parent, ids[2])
	<-waitClosed(t, "write-back of X", reached)
	markSeen(parent, ids[0])
	markSeen(parent, ids[1])
	reachedA, releaseA := gate.arm(1)
	close(release)
	<-waitClosed(t, "write-back of A", reachedA)

	// Rebind the account and enable debug logging while write-back is busy.
	sub, err := meta.InsertSubPrincipal(ctx, parent, store.Principal{CanonicalEmail: "race643-sub@example.test"})
	if err != nil {
		t.Fatalf("InsertSubPrincipal: %v", err)
	}
	if err := meta.RebindIMAPImportAccountPrincipal(ctx, acc.ID, sub.ID); err != nil {
		t.Fatalf("RebindIMAPImportAccountPrincipal: %v", err)
	}
	cur, err := meta.GetIMAPImportAccount(ctx, acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	on := true
	if _, err := meta.UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID: cur.ID, PrincipalID: cur.PrincipalID, AccountName: cur.AccountName,
		Host: cur.Host, Port: cur.Port, TLSMode: cur.TLSMode, Username: cur.Username,
		AuthMethod: cur.AuthMethod, State: cur.State, DeletePropagates: cur.DeletePropagates,
		DebugLog: &on,
	}); err != nil {
		t.Fatalf("UpdateIMAPImportAccount: %v", err)
	}
	waitFor(t, "debug flag refresh", func() bool { return w.status.snapshot().DebugLog })
	// The next NOOP follows the whole refresh.
	n := dialer.noops.Load()
	waitFor(t, "next poll", func() bool { return dialer.noops.Load() > n })

	// A Delivered-To address makes the sync round update the learned set.
	const s = "race643-s@test"
	raw := append([]byte("Delivered-To: alias643@example.test\r\n"), buildRFC822(s, s, d)...)
	appendToServer(t, ts, "race643", "pw", "INBOX", raw, nil, d)
	waitFor(t, "import under the sub-principal", func() bool { _, ok := find(sub.ID, s); return ok })
	cursorCovers(4)
	// The provenance label created for the former principal stays on the
	// account; drop that membership so that the change below reaches the
	// sub-principal's feed and no other.
	m, _ := find(sub.ID, s)
	for _, mm := range m.Mailboxes {
		mb, err := meta.GetMailboxByID(ctx, mm.MailboxID)
		if err != nil {
			t.Fatalf("GetMailboxByID: %v", err)
		}
		if mb.PrincipalID == parent {
			if err := meta.RemoveMessageFromMailbox(ctx, m.ID, mm.MailboxID); err != nil {
				t.Fatalf("RemoveMessageFromMailbox: %v", err)
			}
		}
	}
	close(releaseA)

	markSeen(sub.ID, s)
	waitFor(t, "\\Seen of the sub-principal's message upstream", func() bool { return upstreamSeen(4) })
	if upstreamSeen(2) {
		t.Error("write-back pushed a change of the former principal after the rebind")
	}
}

// waitClosed returns ch once it is closed.
func waitClosed(t *testing.T, what string, ch chan struct{}) chan struct{} {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(hangGuard):
		t.Fatalf("timed out waiting for %s", what)
	}
	return ch
}

// A cursor stored without a principal is taken over by the principal the
// account has at the first read; another principal starts at the beginning of
// its own feed.
func TestWriteBackCursorIsPerPrincipal(t *testing.T) {
	ctx := context.Background()
	ha, _ := testharness.Start(t, testharness.Options{})
	meta := ha.Store.Meta()
	w := newAccountWorker(accountWorkerOpts{
		account: store.IMAPImportAccount{ID: "cursor643", PrincipalID: 1},
		store:   ha.Store, log: newTestLogger(t), clk: ha.Clock,
	})
	if err := meta.SetFTSCursor(ctx, writeBackUnboundCursorKey("cursor643"), 40); err != nil {
		t.Fatalf("SetFTSCursor: %v", err)
	}
	for _, c := range []struct {
		principal store.PrincipalID
		want      uint64
	}{{1, 40}, {2, 0}, {1, 40}} {
		got, err := w.loadWriteBackCursor(ctx, c.principal)
		if err != nil || got != c.want {
			t.Errorf("loadWriteBackCursor(%d) = %d, %v; want %d", c.principal, got, err, c.want)
		}
	}
}
