package imapimport

// A rebind of the account while write-back handles a change (re #643): the
// change is handled for the principal of its feed and stays ahead of that
// principal's cursor.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// rebindConn runs hook once, after the first call of the command named by on.
type rebindConn struct {
	Conn
	on   string
	once sync.Once
	hook func()
}

func (c *rebindConn) UIDFetchFlags(ctx context.Context, uid imap.UID) ([]imap.Flag, error) {
	fl, err := c.Conn.UIDFetchFlags(ctx, uid)
	if c.on == "flags" {
		c.once.Do(c.hook)
	}
	return fl, err
}

func (c *rebindConn) UIDFetchEnvelope(ctx context.Context, uids []imap.UID) ([]envelopeFetchResult, error) {
	envs, err := c.Conn.UIDFetchEnvelope(ctx, uids)
	if c.on == "envelope" {
		c.once.Do(c.hook)
	}
	return envs, err
}

type rebindRig struct {
	w    *accountWorker
	conn *rebindConn
	sub  store.PrincipalID
}

// newRebindRig gives a worker for acc whose account is rebound to a new
// sub-principal in the middle of the first command named by on, as a refresh of
// the sync loop does.
func newRebindRig(t *testing.T, ha *testharness.Server, ts *testIMAPServer, acc store.IMAPImportAccount, on string) *rebindRig {
	t.Helper()
	ctx := context.Background()
	sub, err := ha.Store.Meta().InsertSubPrincipal(ctx, acc.PrincipalID, store.Principal{CanonicalEmail: "sub-" + acc.Username + "@example.test"})
	if err != nil {
		t.Fatalf("InsertSubPrincipal: %v", err)
	}
	w := newAccountWorker(accountWorkerOpts{
		account: acc, store: ha.Store, dataKey: testDataKey(t), cfg: sysconfig.IMAPImportConfig{},
		log: newTestLogger(t), clk: ha.Clock, dialer: &fakeDialer{ts: ts}, categoriser: noopCategoriser{},
	})
	conn, err := w.openSecondaryConn(ctx)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	r := &rebindRig{w: w, sub: sub.ID}
	r.conn = &rebindConn{Conn: conn, on: on, hook: func() {
		w.updateAccount(func(a *store.IMAPImportAccount) { a.PrincipalID = sub.ID })
	}}
	return r
}

// drain hands write-back one change of the former principal and asserts that
// the cursor stays ahead of it.
func (r *rebindRig) drain(t *testing.T, parent store.PrincipalID, msgID store.MessageID, op store.ChangeOp) {
	t.Helper()
	ch := store.StateChange{Seq: 1000, PrincipalID: parent, Kind: store.EntityKindEmail, EntityID: uint64(msgID), Op: op}
	if got := r.w.drainWriteBack(context.Background(), r.conn, parent, 999, []store.StateChange{ch}, 100); got != 999 {
		t.Errorf("cursor = %d after a change handled across a rebind, want 999", got)
	}
	if r.w.account().PrincipalID != r.sub {
		t.Fatal("the rebind did not happen during the change")
	}
}

func TestWriteBackRebindKeepsPrincipalOfFlags(t *testing.T) {
	ctx := context.Background()
	ts := startTestIMAPServer(t)
	ts.addUser("rebf", "pw")
	ha, _ := testharness.Start(t, testharness.Options{})
	meta := ha.Store.Meta()
	acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{email: "rebf@example.test", username: "rebf", credentialPlaintext: "pw"}, nil)

	// A message from the parent's own address.
	d := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := []byte("Message-ID: <rebf@test>\r\nSubject: own\r\nFrom: rebf@example.test\r\nTo: other@example.test\r\n\r\nbody\r\n")
	uid := appendToServer(t, ts, "rebf", "pw", "INBOX", raw, nil, d)
	if err := runSyncOnce(t, ha, ts, acc, nil); err != nil {
		t.Fatalf("sync: %v", err)
	}
	ms, found, err := meta.GetIMAPImportMessageState(ctx, acc.ID, "INBOX", uint32(uid))
	if err != nil || !found {
		t.Fatalf("state: %v %v", found, err)
	}
	if _, err := meta.UpdateMessageFlags(ctx, ms.HeroldMessageID, ms.HeroldMailboxID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
		t.Fatalf("seen: %v", err)
	}
	r := newRebindRig(t, ha, ts, acc, "flags")
	if _, err := r.conn.SelectReadWrite(ctx, "INBOX"); err != nil {
		t.Fatalf("select: %v", err)
	}
	if err := r.conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsAdd, []imap.Flag{imap.FlagFlagged}); err != nil {
		t.Fatalf("flag upstream: %v", err)
	}

	r.drain(t, acc.PrincipalID, ms.HeroldMessageID, store.ChangeOpUpdated)

	m, err := meta.GetMessage(ctx, ms.HeroldMessageID)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	for _, mm := range m.Mailboxes {
		if mm.MailboxID == ms.HeroldMailboxID {
			if mm.Flags&store.MessageFlagSeen == 0 || mm.Flags&store.MessageFlagFlagged == 0 {
				t.Errorf("flags = %v, want the own message to stay seen and to be flagged", mm.Flags)
			}
		}
	}
}

func TestWriteBackRebindKeepsMove(t *testing.T) {
	be := ownSentDedupBackends(t)[0]
	f := newMoveFixture(t, be, "rebm", false)
	ctx := context.Background()
	f.dragToInbox(t)
	r := newRebindRig(t, f.ha, f.ts, f.acc, "flags")

	r.drain(t, f.acc.PrincipalID, f.msgID, store.ChangeOpUpdated)

	rows, err := f.ha.Store.Meta().ListIMAPImportMessageStatesByMessage(ctx, f.msgID)
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	// A completed UID MOVE drops the row of the source folder.
	if len(rows) != 0 {
		t.Errorf("rows = %+v, want the message moved upstream", rows)
	}
}

// TestWriteBackRebindDestroyGuard: a destroyed message with two upstream
// copies and a live herold message of the same Message-ID, under the principal
// of the feed or under the account's new one. Neither copy is expunged.
func TestWriteBackRebindDestroyGuard(t *testing.T) {
	for _, liveUnder := range []string{"parent", "sub"} {
		t.Run(liveUnder, func(t *testing.T) {
			ctx := context.Background()
			ts := startTestIMAPServer(t)
			u := ts.addUser("rebd", "pw")
			if err := u.Create("Other", nil); err != nil {
				t.Fatal(err)
			}
			ha, _ := testharness.Start(t, testharness.Options{})
			meta := ha.Store.Meta()
			acc := makeAccountWithFloor(t, ha.Store, ts, accountCfg{email: "rebd@example.test", username: "rebd", credentialPlaintext: "pw"}, nil)
			_, first := setupSyncedMessage(t, ha, ts, acc, "INBOX", "rebd@test", nil)
			_, second := setupSyncedMessage(t, ha, ts, acc, "Other", "rebd@test", nil)
			if first.HeroldMessageID != second.HeroldMessageID {
				t.Fatal("the two copies were not deduplicated")
			}
			m, err := meta.GetMessage(ctx, first.HeroldMessageID)
			if err != nil {
				t.Fatalf("GetMessage: %v", err)
			}
			for _, mm := range m.Mailboxes {
				if err := meta.ExpungeMessages(ctx, mm.MailboxID, []store.MessageID{m.ID}); err != nil {
					t.Fatalf("ExpungeMessages: %v", err)
				}
			}

			insertLive := func(pid store.PrincipalID) {
				mb, err := meta.InsertMailbox(ctx, store.Mailbox{PrincipalID: pid, Name: "Live"})
				if err != nil {
					t.Errorf("InsertMailbox: %v", err)
					return
				}
				ref, err := ha.Store.Blobs().Put(ctx, strings.NewReader("Message-ID: <rebd@test>\r\n\r\nlive\r\n"))
				if err != nil {
					t.Errorf("Put: %v", err)
					return
				}
				if _, _, err := meta.InsertMessage(ctx, store.Message{
					PrincipalID: pid, Blob: ref, Size: ref.Size,
					Envelope: store.Envelope{MessageID: "rebd@test"},
				}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
					t.Errorf("InsertMessage: %v", err)
				}
			}
			r := newRebindRig(t, ha, ts, acc, "envelope")
			if liveUnder == "parent" {
				insertLive(acc.PrincipalID)
			} else {
				rebind := r.conn.hook
				r.conn.hook = func() { insertLive(r.sub); rebind() }
			}

			r.drain(t, acc.PrincipalID, first.HeroldMessageID, store.ChangeOpDestroyed)

			for _, ms := range []store.IMAPImportMessageState{first, second} {
				if _, err := r.conn.SelectReadWrite(ctx, ms.UpstreamFolder); err != nil {
					t.Fatalf("select: %v", err)
				}
				envs, err := r.conn.Conn.UIDFetchEnvelope(ctx, []imap.UID{imap.UID(ms.UpstreamUID)})
				if err != nil {
					t.Fatalf("envelope: %v", err)
				}
				if !slices.ContainsFunc(envs, func(e envelopeFetchResult) bool { return e.UID == imap.UID(ms.UpstreamUID) }) {
					t.Errorf("the upstream copy in %s was expunged", ms.UpstreamFolder)
				}
			}
		})
	}
}

// cursorFaults fails the first write of one cursor key and records where the
// change feed is read from.
type cursorFaults struct {
	store.Store
	failKey string
	failed  atomic.Bool
	mu      sync.Mutex
	reads   []store.ChangeSeq
	read    chan struct{}
}

func (s *cursorFaults) Meta() store.Metadata { return cursorFaultsMeta{Metadata: s.Store.Meta(), s: s} }

type cursorFaultsMeta struct {
	store.Metadata
	s *cursorFaults
}

func (m cursorFaultsMeta) SetFTSCursor(ctx context.Context, key string, seq uint64) error {
	if key == m.s.failKey && m.s.failed.CompareAndSwap(false, true) {
		return errors.New("injected")
	}
	return m.Metadata.SetFTSCursor(ctx, key, seq)
}

func (m cursorFaultsMeta) ReadChangeFeedAll(ctx context.Context, pid store.PrincipalID, from store.ChangeSeq, limit int) ([]store.StateChange, error) {
	m.s.mu.Lock()
	m.s.reads = append(m.s.reads, from)
	if len(m.s.reads) == 1 {
		close(m.s.read)
	}
	m.s.mu.Unlock()
	return m.Metadata.ReadChangeFeedAll(ctx, pid, from, limit)
}

// TestWriteBackCursorTakeoverIsRetried: a store error during the takeover of a
// cursor is retried; the feed is read from the taken-over position only.
func TestWriteBackCursorTakeoverIsRetried(t *testing.T) {
	const account, principal, position = "takeover643", store.PrincipalID(1), 40
	for name, failKey := range map[string]string{
		"copy":  writeBackCursorKey(account, principal),
		"clear": writeBackUnboundCursorKey(account),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			ha, _ := testharness.Start(t, testharness.Options{})
			meta := ha.Store.Meta()
			if err := meta.SetFTSCursor(ctx, writeBackUnboundCursorKey(account), position); err != nil {
				t.Fatalf("SetFTSCursor: %v", err)
			}
			st := &cursorFaults{Store: ha.Store, failKey: failKey, read: make(chan struct{})}
			w := newAccountWorker(accountWorkerOpts{
				account: store.IMAPImportAccount{ID: account, PrincipalID: principal},
				store:   st, log: newTestLogger(t), clk: ha.Clock,
			})
			done := make(chan struct{})
			go func() { defer close(done); w.runWriteBack(ctx) }()
			defer func() { cancel(); <-done }()
			pumpFakeClock(t, ha)

			select {
			case <-st.read:
			case <-time.After(hangGuard):
				t.Fatal("write-back did not read the feed")
			}
			st.mu.Lock()
			first := st.reads[0]
			st.mu.Unlock()
			if first != position {
				t.Errorf("first read from %d, want %d", first, position)
			}
			for key, want := range map[string]uint64{writeBackCursorKey(account, principal): position, writeBackUnboundCursorKey(account): 0} {
				if got, err := meta.GetFTSCursor(ctx, key); err != nil || got != want {
					t.Errorf("cursor %s = %d, %v; want %d", key, got, err, want)
				}
			}
		})
	}
}
