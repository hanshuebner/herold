package imapimport

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// These tests cover the check before IDLE for a Gmail account, whose sync reads
// [Gmail]/All Mail (re #640). The server is the in-process IMAP server, so
// EXAMINE, STATUS and IDLE run over the wire; gmailConn adds the X-GM-EXT-1
// capability and answers the X-GM-LABELS fetch with the \Inbox label. The
// server refuses a second connection, so rounds run on the primary.

type gmailConn struct {
	Conn
	g *gmailGap
}

func (c *gmailConn) Caps() imap.CapSet {
	caps := imap.CapSet{capGmailExt: {}}
	for k, v := range c.Conn.Caps() {
		caps[k] = v
	}
	return caps
}

func (c *gmailConn) UIDFetchWithLabels(ctx context.Context, uids []imap.UID) ([]fetchedMessageWithLabels, error) {
	msgs, err := c.Conn.UIDFetch(ctx, uids)
	out := make([]fetchedMessageWithLabels, len(msgs))
	for i, m := range msgs {
		out[i] = fetchedMessageWithLabels{fetchedMessage: m, Labels: []string{`\Inbox`}}
	}
	return out, err
}

func (c *gmailConn) Select(ctx context.Context, name string) (selectInfo, error) {
	switch name {
	case "INBOX":
		c.g.once.Do(c.g.beforeInboxSelect)
	case gmailAllMail:
		c.g.allMailSelects.Add(1)
	}
	return c.Conn.Select(ctx, name)
}

func (c *gmailConn) Idle(ctx context.Context) (idleHandle, error) {
	h, err := c.Conn.Idle(ctx)
	select {
	case c.g.idling <- struct{}{}:
	default:
	}
	return h, err
}

type gmailGap struct {
	inner Dialer
	// beforeInboxSelect runs once, between the first sync of All Mail and the
	// first SELECT of INBOX.
	beforeInboxSelect func()
	once              sync.Once
	// wrap adds to the connections of one test.
	wrap           func(Conn) Conn
	allMailSelects atomic.Int32
	idling         chan struct{}
}

func (g *gmailGap) Dial(ctx context.Context, p dialParams) (Conn, error) {
	c, err := g.inner.Dial(ctx, p)
	if err != nil {
		return nil, err
	}
	var conn Conn = &gmailConn{Conn: c, g: g}
	if g.wrap != nil {
		conn = g.wrap(conn)
	}
	return conn, nil
}

type gmailRig struct {
	ts     *testIMAPServer
	gap    *gmailGap
	st     store.Store
	acc    store.IMAPImportAccount
	worker *accountWorker
	user   *imapmemserver.User
}

// newGmailRig prepares a Gmail account on a server with INBOX and All Mail; the
// caller sets the scene and then starts the worker.
func newGmailRig(t *testing.T, user string) *gmailRig {
	ts := startTestIMAPServer(t)
	u := ts.addUser(user, "pw")
	if err := u.Create(gmailAllMail, nil); err != nil {
		t.Fatal(err)
	}
	ha, _ := testharness.Start(t, testharness.Options{})
	acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{email: user + "@example.test", username: user, credentialPlaintext: "pw"}, nil)
	gap := &gmailGap{inner: &failSecondDialer{inner: &fakeDialer{ts: ts}}, beforeInboxSelect: func() {}, idling: make(chan struct{}, 1)}
	w := newAccountWorker(accountWorkerOpts{account: acc, store: ha.Store, dataKey: testDataKey(t), cfg: sysconfig.IMAPImportConfig{}, log: newTestLogger(t), clk: ha.Clock, dialer: gap, categoriser: noopCategoriser{}})
	return &gmailRig{ts: ts, gap: gap, st: ha.Store, acc: acc, worker: w, user: u}
}

func (r *gmailRig) start(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.worker.attempt(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

// arrive delivers a message as Gmail does: it is in All Mail and in INBOX.
func (r *gmailRig) arrive(t *testing.T, user, id string) {
	d := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	raw := buildRFC822(id+"@test", id, d)
	appendToServer(t, r.ts, user, "pw", gmailAllMail, raw, nil, d)
	appendToServer(t, r.ts, user, "pw", "INBOX", raw, nil, d)
}

func (r *gmailRig) waitInbox(t *testing.T, want int) {
	t.Helper()
	for end := time.Now().Add(hangGuard); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if countMailboxMessages(t, r.st, r.acc.PrincipalID, "INBOX") == want {
			return
		}
	}
	t.Fatalf("INBOX did not reach %d", want)
}

func (r *gmailRig) waitIdle(t *testing.T) {
	t.Helper()
	select {
	case <-r.gap.idling:
	case <-time.After(hangGuard):
		t.Fatal("worker did not reach IDLE")
	}
}

func TestGapGmailBetweenSyncAndIdle(t *testing.T) {
	r := newGmailRig(t, "gmaila")
	r.gap.beforeInboxSelect = func() { r.arrive(t, "gmaila", "early") }
	r.start(t)
	r.waitInbox(t, 1)
}

// TestGapGmailUIDValidityChange: All Mail is recreated with the same UIDNEXT,
// so only UIDVALIDITY tells that it holds other mail than the sync saw.
func TestGapGmailUIDValidityChange(t *testing.T) {
	r := newGmailRig(t, "gmailb")
	r.arrive(t, "gmailb", "before")
	u := r.user
	r.gap.beforeInboxSelect = func() {
		if err := u.Delete(gmailAllMail); err != nil {
			t.Error(err)
		}
		if err := u.Create(gmailAllMail, nil); err != nil {
			t.Error(err)
		}
		r.arrive(t, "gmailb", "after")
	}
	r.start(t)
	r.waitInbox(t, 2)
}

// TestGapGmailStaleInboxCursor: an account that was synced folder by folder
// keeps an INBOX cursor that the All Mail sync does not advance. The check
// before IDLE goes by All Mail, so the worker idles without another round.
func TestGapGmailStaleInboxCursor(t *testing.T) {
	r := newGmailRig(t, "gmailc")
	r.arrive(t, "gmailc", "old")
	if err := r.st.Meta().UpsertIMAPImportFolderCursor(context.Background(), store.IMAPImportFolderCursor{
		AccountID: r.acc.ID, UpstreamFolder: "INBOX", UIDValidity: 1, UIDNext: 1,
	}); err != nil {
		t.Fatal(err)
	}
	r.start(t)
	r.waitIdle(t)
	if got := r.gap.allMailSelects.Load(); got != 1 {
		t.Errorf("All Mail syncs before IDLE = %d, want 1", got)
	}
}

// aheadStatusConn reports a larger UIDNEXT on every STATUS.
type aheadStatusConn struct {
	Conn
	statuses *atomic.Int32
}

func (c *aheadStatusConn) Status(ctx context.Context, name string) (selectInfo, error) {
	si, err := c.Conn.Status(ctx, name)
	si.UIDNext += imap.UID(c.statuses.Add(1)) * 100
	return si, err
}

// TestGapGmailAlwaysNewAllMailStillIdles: a server whose STATUS always shows
// All Mail ahead gets one extra round and then IDLE.
func TestGapGmailAlwaysNewAllMailStillIdles(t *testing.T) {
	r := newGmailRig(t, "gmaild")
	var statuses atomic.Int32
	r.gap.wrap = func(c Conn) Conn { return &aheadStatusConn{Conn: c, statuses: &statuses} }
	r.start(t)
	r.waitIdle(t)
	if got := r.gap.allMailSelects.Load(); got != 2 {
		t.Errorf("All Mail syncs before IDLE = %d, want 2", got)
	}
	// One check that starts the extra round and one after it.
	if got := statuses.Load(); got != 2 {
		t.Errorf("All Mail STATUS before IDLE = %d, want 2", got)
	}
}
