package imapimport

// Mail imported for a separated account belongs to the sub-account alone, and
// after the separation is undone to the parent alone (re #644,
// REQ-IMAP-IMP-100, REQ-IMAP-IMP-107).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/storesqlite"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// labelBackends returns the backends the separation tests run on: SQLite, and
// Postgres when HEROLD_PG_DSN is set.
func labelBackends() []string {
	if os.Getenv("HEROLD_PG_DSN") == "" {
		return []string{"sqlite"}
	}
	return []string{"sqlite", "postgres"}
}

// labelEnv is a parent principal with a verified external identity, mirrored
// from the upstream INBOX by an import account named "Upstream".
type labelEnv struct {
	t      *testing.T
	ts     *testIMAPServer
	ha     *testharness.Server
	meta   store.Metadata
	parent store.PrincipalID
	acc    store.IMAPImportAccount
	uid    imap.UID
}

const (
	labelUser     = "label644"
	labelIdentity = "label644-identity"
)

func newLabelEnv(t *testing.T, backend string) *labelEnv {
	t.Helper()
	ctx := context.Background()
	e := &labelEnv{t: t, ts: startTestIMAPServer(t)}
	e.ts.addUser(labelUser, "pw")
	// The sessions and the test's own writes share one store handle, as the
	// import workers and the protocol handlers of a server do: a handle
	// serialises its writers.
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC))
	var main store.Store
	var err error
	if backend == "postgres" {
		main, err = storepg.Open(ctx, os.Getenv("HEROLD_PG_DSN"), filepath.Join(dir, "blobs"), nil, clk)
	} else {
		main, err = storesqlite.Open(ctx, filepath.Join(dir, "herold.db"), newTestLogger(t), clk)
	}
	if err != nil {
		t.Fatalf("open %s: %v", backend, err)
	}
	if tr, ok := main.(interface{ TruncateAll(context.Context) error }); ok {
		if err := tr.TruncateAll(ctx); err != nil {
			t.Fatalf("TruncateAll: %v", err)
		}
	}
	e.ha, _ = testharness.Start(t, testharness.Options{Store: main, Clock: clk})
	e.meta = e.ha.Store.Meta()

	parent, err := e.meta.InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: "label644@example.test", QuotaBytes: 1 << 30,
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	e.parent = parent.ID
	if err := e.meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: labelIdentity, PrincipalID: parent.ID, Email: "label644@external.test",
		Name: "External", VerifiedAtUs: 1, MayDelete: true,
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	host, port := parseAddr(e.ts.ImplicitAddr)
	e.acc, err = e.meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		IdentityID: labelIdentity, PrincipalID: parent.ID, AccountName: "Upstream",
		Host: host, Port: port, TLSMode: store.IMAPImportTLSModeImplicit,
		Username: labelUser, AuthMethod: store.IMAPImportAuthMethodPassword,
		CredentialCT: sealCred(t, "pw"), State: store.IMAPImportAccountStateEnabled,
		DeletePropagates: true,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	return e
}

func (e *labelEnv) account() store.IMAPImportAccount {
	e.t.Helper()
	row, err := e.meta.GetIMAPImportAccount(context.Background(), e.acc.ID)
	if err != nil {
		e.t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	return row
}

func (e *labelEnv) worker(st store.Store) *accountWorker {
	return newAccountWorker(accountWorkerOpts{
		account: e.account(), store: st, dataKey: testDataKey(e.t), cfg: sysconfig.IMAPImportConfig{},
		log: newTestLogger(e.t), clk: e.ha.Clock, dialer: &fakeDialer{ts: e.ts}, categoriser: noopCategoriser{},
	})
}

// start runs a worker session from the stored account row, as the pool does;
// the returned function ends it.
func (e *labelEnv) start() func() {
	w := e.worker(e.ha.Store)
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.attempt(runCtx) }()
	return sync.OnceFunc(func() { cancel(); <-done })
}

// separate splits the identity off into a sub-account and moves its mail.
func (e *labelEnv) separate() store.PrincipalID {
	e.t.Helper()
	ctx := context.Background()
	mig, err := store.SeparateIdentity(ctx, e.ha.Store, e.parent, labelIdentity)
	if err != nil {
		e.t.Fatalf("SeparateIdentity: %v", err)
	}
	if _, err := store.RunSubAccountMigration(ctx, e.ha.Store, mig.ID); err != nil {
		e.t.Fatalf("RunSubAccountMigration: %v", err)
	}
	return mig.SubPrincipalID
}

func (e *labelEnv) append(id string) imap.UID {
	e.t.Helper()
	d := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	appendToServer(e.t, e.ts, labelUser, "pw", "INBOX", buildRFC822(id, id, d), nil, d)
	e.uid++
	return e.uid
}

// covered waits until the folder cursor covers uid.
func (e *labelEnv) covered(uid imap.UID) {
	e.t.Helper()
	waitFor(e.t, "the folder cursor", func() bool {
		c, found, err := e.meta.GetIMAPImportFolderCursor(context.Background(), e.acc.ID, "INBOX")
		return err == nil && found && c.UIDNext > uint64(uid)
	})
}

// deliver appends a message upstream and waits for its import under one of
// the principals.
func (e *labelEnv) deliver(id string, principals ...store.PrincipalID) (store.Message, imap.UID) {
	e.t.Helper()
	uid := e.append(id)
	var msg store.Message
	// The label is the last membership the import adds.
	waitFor(e.t, "import of "+id, func() bool {
		for _, pid := range principals {
			m, err := e.meta.GetMessageByMessageIDHeader(context.Background(), pid, id)
			if err == nil && len(m.Mailboxes) == 2 {
				msg = m
				return true
			}
		}
		return false
	})
	e.covered(uid)
	return msg, uid
}

// memberships returns "name@owner" for every membership of the message.
func (e *labelEnv) memberships(id store.MessageID) []string {
	e.t.Helper()
	msg, err := e.meta.GetMessage(context.Background(), id)
	if err != nil {
		e.t.Fatalf("GetMessage: %v", err)
	}
	var out []string
	for _, mm := range msg.Mailboxes {
		mb, err := e.meta.GetMailboxByID(context.Background(), mm.MailboxID)
		if err != nil {
			e.t.Fatalf("GetMailboxByID: %v", err)
		}
		out = append(out, fmt.Sprintf("%s@%d", mb.Name, mb.PrincipalID))
	}
	slices.Sort(out)
	return out
}

// checkOwner asserts that msg is in the INBOX and the provenance label of owner
// and nowhere else, and that reading it reaches the upstream.
func (e *labelEnv) checkOwner(msg store.Message, uid imap.UID, owner store.PrincipalID) {
	e.t.Helper()
	want := []string{fmt.Sprintf("INBOX@%d", owner), fmt.Sprintf("Upstream@%d", owner)}
	if got := e.memberships(msg.ID); !slices.Equal(got, want) {
		e.t.Errorf("memberships = %v, want %v", got, want)
	}
	// A keyword of a message is set on every membership its reader holds.
	for _, mm := range msg.Mailboxes {
		mb, err := e.meta.GetMailboxByID(context.Background(), mm.MailboxID)
		if err != nil {
			e.t.Fatalf("GetMailboxByID: %v", err)
		}
		if mb.PrincipalID != owner {
			continue
		}
		if _, err := e.meta.UpdateMessageFlags(context.Background(), msg.ID, mb.ID, store.MessageFlagSeen, 0, nil, nil, 0); err != nil {
			e.t.Fatalf("UpdateMessageFlags: %v", err)
		}
	}
	waitFor(e.t, "\\Seen upstream", func() bool {
		return slices.Contains(getUpstreamFlags(e.t, e.ts, labelUser, "pw", "INBOX", uid), imap.FlagSeen)
	})
}

func TestSeparationProvenanceLabel(t *testing.T) {
	for _, backend := range labelBackends() {
		for _, running := range []bool{true, false} {
			name := backend + "/while_stopped"
			if running {
				name = backend + "/while_running"
			}
			t.Run(name, func(t *testing.T) { testSeparationProvenanceLabel(t, backend, running) })
		}
	}
}

func testSeparationProvenanceLabel(t *testing.T, backend string, running bool) {
	e := newLabelEnv(t, backend)
	stop := e.start()
	defer func() { stop() }()
	pumpFakeClock(t, e.ha)

	// change applies a separation or its undoing, with the session running
	// or stopped.
	change := func(f func()) {
		if running {
			f()
			return
		}
		stop()
		f()
		stop = e.start()
	}

	before, beforeUID := e.deliver("before644@test", e.parent)
	e.checkOwner(before, beforeUID, e.parent)

	var sub store.PrincipalID
	change(func() { sub = e.separate() })
	after, afterUID := e.deliver("after644@test", sub, e.parent)
	e.checkOwner(after, afterUID, sub)

	change(func() {
		if err := store.RemoveSubAccount(context.Background(), e.ha.Store, sub, false); err != nil {
			t.Fatalf("RemoveSubAccount: %v", err)
		}
	})
	undone, undoneUID := e.deliver("undone644@test", e.parent, sub)
	e.checkOwner(undone, undoneUID, e.parent)
}

// An account separated while its row kept naming the parent's label mailbox
// labels new mail into the sub-account, and the memberships of the messages it
// holds already stay as they are (re #644).
func TestSeparatedAccountWithParentLabel(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) { testSeparatedAccountWithParentLabel(t, backend) })
	}
}

func testSeparatedAccountWithParentLabel(t *testing.T, backend string) {
	ctx := context.Background()
	e := newLabelEnv(t, backend)
	stop := e.start()
	defer func() { stop() }()
	pumpFakeClock(t, e.ha)
	held, _ := e.deliver("held644@test", e.parent)
	gone, _ := e.deliver("gone644@test", e.parent)
	stop()
	stop = func() {}
	parentLabel := e.account().ProvenanceMailboxID
	sub := e.separate()

	// The stored state of such an account: its row names the parent's label,
	// and its messages are labelled there.
	subLabel, err := e.meta.GetMailboxByName(ctx, sub, "Upstream")
	if err != nil {
		t.Fatalf("GetMailboxByName: %v", err)
	}
	if err := e.meta.SetIMAPImportProvenanceMailbox(ctx, e.acc.ID, parentLabel); err != nil {
		t.Fatalf("SetIMAPImportProvenanceMailbox: %v", err)
	}
	for _, m := range []store.Message{held, gone} {
		if _, _, err := e.meta.AddMessageToMailbox(ctx, m.ID, parentLabel); err != nil {
			t.Fatalf("AddMessageToMailbox: %v", err)
		}
		if err := e.meta.RemoveMessageFromMailbox(ctx, m.ID, subLabel.ID); err != nil {
			t.Fatalf("RemoveMessageFromMailbox: %v", err)
		}
	}
	heldBefore := e.memberships(held.ID)

	stop = e.start()
	after, afterUID := e.deliver("after644@test", sub, e.parent)
	e.checkOwner(after, afterUID, sub)
	if got := e.account().ProvenanceMailboxID; got != subLabel.ID {
		t.Errorf("account label = mailbox %d, want the sub-account's %d", got, subLabel.ID)
	}

	// The upstream holds a second copy of a message imported earlier.
	e.covered(e.append("held644@test"))
	if got := e.memberships(held.ID); !slices.Equal(got, heldBefore) {
		t.Errorf("memberships after a second copy = %v, want %v", got, heldBefore)
	}
	stop()
	stop = func() {}

	// The upstream deletes a message that is in the INBOX and the parent's
	// label only: it goes away.
	inbox, err := e.meta.GetMailboxByName(ctx, sub, "INBOX")
	if err != nil {
		t.Fatalf("GetMailboxByName: %v", err)
	}
	e.worker(e.ha.Store).removeMessageStateMembership(ctx, store.IMAPImportMessageState{
		AccountID: e.acc.ID, UpstreamFolder: "INBOX", UpstreamUID: 2,
		HeroldMessageID: gone.ID, HeroldMailboxID: inbox.ID, MappedMailboxID: inbox.ID,
	})
	if m, err := e.meta.GetMessage(ctx, gone.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("message deleted upstream = %v, %v; want not found", m.Mailboxes, err)
	}
}

// Removing a separated account together with its imported mail destroys the
// moved mail it alone claims and takes the parent's label off a message that
// stays (re #644, REQ-IMAP-IMP-103).
func TestRemoveSeparatedAccountWithParentLabel(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			e := newLabelEnv(t, backend)
			stop := e.start()
			pumpFakeClock(t, e.ha)
			held, _ := e.deliver("held644@test", e.parent)
			own, _ := e.deliver("own644@test", e.parent)
			stop()
			parentLabel := e.account().ProvenanceMailboxID
			sub := e.separate()
			subLabel, err := e.meta.GetMailboxByName(ctx, sub, "Upstream")
			if err != nil {
				t.Fatalf("GetMailboxByName: %v", err)
			}
			if err := e.meta.SetIMAPImportProvenanceMailbox(ctx, e.acc.ID, parentLabel); err != nil {
				t.Fatalf("SetIMAPImportProvenanceMailbox: %v", err)
			}
			if _, _, err := e.meta.AddMessageToMailbox(ctx, held.ID, parentLabel); err != nil {
				t.Fatalf("AddMessageToMailbox: %v", err)
			}
			if err := e.meta.RemoveMessageFromMailbox(ctx, held.ID, subLabel.ID); err != nil {
				t.Fatalf("RemoveMessageFromMailbox: %v", err)
			}
			// The user files one of the two in a further mailbox.
			proj, err := e.meta.InsertMailbox(ctx, store.Mailbox{PrincipalID: sub, Name: "Projects"})
			if err != nil {
				t.Fatalf("InsertMailbox: %v", err)
			}
			if _, _, err := e.meta.AddMessageToMailbox(ctx, held.ID, proj.ID); err != nil {
				t.Fatalf("AddMessageToMailbox: %v", err)
			}
			stop = e.start()
			e.deliver("after644@test", sub, e.parent)
			stop()

			if _, err := store.RemoveIMAPImportAccount(ctx, e.ha.Store, sub, e.acc.ID, true); err != nil {
				t.Fatalf("RemoveIMAPImportAccount: %v", err)
			}
			if _, err := e.meta.GetMessage(ctx, own.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("message the account alone claims = %v, want not found", err)
			}
			want := []string{fmt.Sprintf("INBOX@%d", sub), fmt.Sprintf("Projects@%d", sub)}
			if got := e.memberships(held.ID); !slices.Equal(got, want) {
				t.Errorf("memberships = %v, want %v", got, want)
			}
		})
	}
}

// An upstream deletion leaves the parent's original of a copied message as it
// is, whatever mailbox it is in (re #644).
func TestUpstreamDeleteLeavesParentOriginal(t *testing.T) {
	for _, backend := range labelBackends() {
		for _, where := range []string{"Trash", "Projects", "INBOX"} {
			t.Run(backend+"/"+where, func(t *testing.T) {
				ctx := context.Background()
				e := newLabelEnv(t, backend)
				stop := e.start()
				pumpFakeClock(t, e.ha)
				held, _ := e.deliver("held644@test", e.parent)
				stop()
				proj, err := e.meta.InsertMailbox(ctx, store.Mailbox{PrincipalID: e.parent, Name: "Projects"})
				if err != nil {
					t.Fatalf("InsertMailbox: %v", err)
				}
				if _, _, err := e.meta.AddMessageToMailbox(ctx, held.ID, proj.ID); err != nil {
					t.Fatalf("AddMessageToMailbox: %v", err)
				}
				e.separate()

				target := proj.ID
				switch where {
				case "Trash":
					tr, err := e.meta.InsertMailbox(ctx, store.Mailbox{PrincipalID: e.parent, Name: "Trash", Attributes: store.MailboxAttrTrash})
					if err != nil {
						t.Fatalf("InsertMailbox: %v", err)
					}
					target = tr.ID
					if _, _, err := e.meta.AddMessageToMailbox(ctx, held.ID, target); err != nil {
						t.Fatalf("AddMessageToMailbox: %v", err)
					}
				case "INBOX":
					inbox, err := e.meta.GetMailboxByName(ctx, e.parent, "INBOX")
					if err != nil {
						t.Fatalf("GetMailboxByName: %v", err)
					}
					target = inbox.ID
				}
				m, err := e.meta.GetMessage(ctx, held.ID)
				if err != nil {
					t.Fatalf("GetMessage: %v", err)
				}
				for _, mm := range m.Mailboxes {
					if mm.MailboxID != target {
						if err := e.meta.RemoveMessageFromMailbox(ctx, held.ID, mm.MailboxID); err != nil {
							t.Fatalf("RemoveMessageFromMailbox: %v", err)
						}
					}
				}
				before := e.memberships(held.ID)
				ms, found, err := e.meta.GetIMAPImportMessageStateByMessage(ctx, e.acc.ID, held.ID)
				if err != nil || !found {
					t.Fatalf("state row of the parent's original: found=%v err=%v", found, err)
				}
				e.worker(e.ha.Store).removeMessageStateMembership(ctx, ms)
				if got := e.memberships(held.ID); !slices.Equal(got, before) {
					t.Errorf("parent's original = %v, want %v", got, before)
				}
			})
		}
	}
}

// unreadableAccount is a store whose import account rows cannot be read while
// fail is set.
type unreadableAccount struct {
	store.Store
	fail *bool
}

func (s unreadableAccount) Meta() store.Metadata {
	return unreadableMeta{s.Store.Meta(), s.fail}
}

type unreadableMeta struct {
	store.Metadata
	fail *bool
}

func (m unreadableMeta) GetIMAPImportAccount(ctx context.Context, id string) (store.IMAPImportAccount, error) {
	if *m.fail {
		return store.IMAPImportAccount{}, errors.New("unreadable")
	}
	return m.Metadata.GetIMAPImportAccount(ctx, id)
}

// failOnFetch makes the account unreadable once message bodies are fetched.
type failOnFetch struct {
	*fakeLabelsConn
	fail *bool
	once *bool
}

func (c failOnFetch) UIDFetchWithLabels(ctx context.Context, uids []imap.UID) ([]fetchedMessageWithLabels, error) {
	if !*c.once {
		*c.once, *c.fail = true, true
	}
	return c.fakeLabelsConn.UIDFetchWithLabels(ctx, uids)
}

// A Gmail message whose import cannot establish the account's owner is fetched
// again by the next pass (re #644).
func TestGmailLabelIngestRetriedAfterBindingFailure(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			e := newLabelEnv(t, backend)
			d := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
			fail, once := false, false
			conn := failOnFetch{&fakeLabelsConn{uidNext: 2, msgs: []labeledMsg{
				{uid: 1, raw: buildRFC822("gm644@test", "gm", d), labels: []string{`\Inbox`}},
			}}, &fail, &once}
			w := e.worker(unreadableAccount{e.ha.Store, &fail})
			folders := []folderInfo{{Name: gmailAllMail}}
			if err := w.syncAllFoldersGmailLabels(ctx, conn, folders); !errors.Is(err, errRefreshBinding) {
				t.Fatalf("first pass = %v, want errRefreshBinding", err)
			}
			fail = false
			if err := w.syncAllFoldersGmailLabels(ctx, conn, folders); err != nil {
				t.Fatalf("second pass: %v", err)
			}
			if _, err := e.meta.GetMessageByMessageIDHeader(ctx, e.parent, "gm644@test"); err != nil {
				t.Fatalf("message after the second pass: %v", err)
			}
		})
	}
}

// expunged runs the upstream-expunge reconcile of a session for an INBOX that
// holds no message.
func (e *labelEnv) expunged() {
	e.t.Helper()
	if err := e.worker(e.ha.Store).reconcileExpungedMessages(context.Background(), "INBOX", nil); err != nil {
		e.t.Fatalf("reconcileExpungedMessages: %v", err)
	}
}

// imported returns a message imported for the parent, with the session ended.
func (e *labelEnv) imported(id string) store.Message {
	e.t.Helper()
	stop := e.start()
	pumpFakeClock(e.t, e.ha)
	msg, _ := e.deliver(id, e.parent)
	stop()
	return msg
}

// An upstream deletion that a pass sees after a separation and before the
// message has moved is applied once the message is in the sub-account (re #644).
func TestUpstreamDeleteBeforeMessageMoved(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			e := newLabelEnv(t, backend)
			held := e.imported("held644@test")
			mig, err := store.SeparateIdentity(ctx, e.ha.Store, e.parent, labelIdentity)
			if err != nil {
				t.Fatalf("SeparateIdentity: %v", err)
			}
			e.expunged()
			if _, err := store.RunSubAccountMigration(ctx, e.ha.Store, mig.ID); err != nil {
				t.Fatalf("RunSubAccountMigration: %v", err)
			}
			e.expunged()
			if m, err := e.meta.GetMessage(ctx, held.ID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("message deleted upstream: memberships %v, err %v; want not found", e.memberships(m.ID), err)
			}
		})
	}
}

// interruptedRebind is a store that fails to move an import account to another
// principal.
type interruptedRebind struct{ store.Store }

func (s interruptedRebind) Meta() store.Metadata { return interruptedRebindMeta{s.Store.Meta()} }

type interruptedRebindMeta struct{ store.Metadata }

func (interruptedRebindMeta) RebindIMAPImportAccountPrincipal(context.Context, string, store.PrincipalID, store.MailboxID) error {
	return errors.New("interrupted")
}

// An upstream deletion that a pass sees while a separation is being undone,
// with the message back at the parent and the account still at the
// sub-account, is applied once the undoing completes (re #644).
func TestUpstreamDeleteWhileSeparationUndone(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			e := newLabelEnv(t, backend)
			held := e.imported("held644@test")
			sub := e.separate()
			if err := store.RemoveSubAccount(ctx, interruptedRebind{e.ha.Store}, sub, false); err == nil {
				t.Fatal("RemoveSubAccount = nil, want the interruption")
			}
			e.expunged()
			if err := store.RemoveSubAccount(ctx, e.ha.Store, sub, false); err != nil {
				t.Fatalf("RemoveSubAccount: %v", err)
			}
			e.expunged()
			// The deletion takes the message out of the folder that mirrors the
			// upstream INBOX; the label folder of the undoing keeps it.
			want := []string{fmt.Sprintf("label644@external.test/Upstream@%d", e.parent)}
			if got := e.memberships(held.ID); !slices.Equal(got, want) {
				t.Errorf("memberships = %v, want %v", got, want)
			}
		})
	}
}

// unreadableLabel is a store that cannot look up a mailbox of pid by name while
// fail is set.
type unreadableLabel struct {
	store.Store
	pid  store.PrincipalID
	fail *bool
}

func (s unreadableLabel) Meta() store.Metadata {
	return unreadableLabelMeta{s.Store.Meta(), s.pid, s.fail}
}

type unreadableLabelMeta struct {
	store.Metadata
	pid  store.PrincipalID
	fail *bool
}

func (m unreadableLabelMeta) GetMailboxByName(ctx context.Context, pid store.PrincipalID, name string) (store.Mailbox, error) {
	if *m.fail && pid == m.pid {
		return store.Mailbox{}, errors.New("unreadable")
	}
	return m.Metadata.GetMailboxByName(ctx, pid, name)
}

// A message whose import cannot look up the parent's label is fetched again and
// gets the account's label (re #644).
func TestIngestRetriedAfterLabelLookupFailure(t *testing.T) {
	for _, backend := range labelBackends() {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			e := newLabelEnv(t, backend)
			e.imported("held644@test")
			sub := e.separate()
			d := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
			conn := &fakeLabelsConn{uidNext: 2, msgs: []labeledMsg{
				{uid: 1, raw: buildRFC822("gm644@test", "gm", d), labels: []string{`\Inbox`}},
			}}
			fail := true
			w := e.worker(unreadableLabel{e.ha.Store, e.parent, &fail})
			folders := []folderInfo{{Name: gmailAllMail}}
			first := w.syncAllFoldersGmailLabels(ctx, conn, folders)
			fail = false
			if err := w.syncAllFoldersGmailLabels(ctx, conn, folders); err != nil {
				t.Fatalf("second pass: %v", err)
			}
			msg, err := e.meta.GetMessageByMessageIDHeader(ctx, sub, "gm644@test")
			if err != nil {
				t.Fatalf("message after the second pass: %v", err)
			}
			want := []string{fmt.Sprintf("INBOX@%d", sub), fmt.Sprintf("Upstream@%d", sub)}
			if got := e.memberships(msg.ID); !slices.Equal(got, want) {
				t.Errorf("memberships = %v, want %v", got, want)
			}
			if !errors.Is(first, errRefreshBinding) {
				t.Errorf("first pass = %v, want errRefreshBinding", first)
			}
		})
	}
}

// condStore is the upstream of a server with CONDSTORE (RFC 7162), which the
// in-process server lacks: a flag change gets a new mod-sequence, noticed at
// SELECT, and CHANGEDSINCE reports it once the caller's mod-sequence is older.
type condStore struct {
	highest uint64
	flags   map[imap.UID]string
	modseq  map[imap.UID]uint64
}

type condStoreConn struct {
	Conn
	srv *condStore
}

func (c condStoreConn) Caps() imap.CapSet {
	caps := imap.CapSet{imap.CapCondStore: {}}
	for k := range c.Conn.Caps() {
		caps[k] = struct{}{}
	}
	return caps
}

func (c condStoreConn) Select(ctx context.Context, mailbox string) (selectInfo, error) {
	si, err := c.Conn.Select(ctx, mailbox)
	if err != nil {
		return si, err
	}
	uids, err := c.Conn.UIDSearchSince(ctx, time.Time{})
	if err != nil {
		return si, err
	}
	all, err := c.Conn.UIDFetchFlagsMulti(ctx, uids)
	if err != nil {
		return si, err
	}
	for _, f := range all {
		flags := slices.Clone(f.Flags)
		slices.Sort(flags)
		if now := fmt.Sprint(flags); now != c.srv.flags[f.UID] {
			c.srv.highest++
			c.srv.flags[f.UID], c.srv.modseq[f.UID] = now, c.srv.highest
		}
	}
	si.HighestModSeq = c.srv.highest
	return si, nil
}

func (c condStoreConn) UIDFetchFlagsChangedSince(ctx context.Context, since uint64) ([]uidFlags, error) {
	var uids []imap.UID
	for uid, m := range c.srv.modseq {
		if m > since {
			uids = append(uids, uid)
		}
	}
	if len(uids) == 0 {
		return nil, nil
	}
	return c.Conn.UIDFetchFlagsMulti(ctx, uids)
}

// pass runs one sync round over a fresh connection to a CONDSTORE upstream.
func (e *labelEnv) pass(srv *condStore) {
	e.t.Helper()
	ctx := context.Background()
	conn := e.dial()
	defer conn.Close()
	w := e.worker(e.ha.Store)
	// A session creates the label before its first round.
	if err := w.ensureProvenanceMailbox(ctx); err != nil {
		e.t.Fatalf("ensureProvenanceMailbox: %v", err)
	}
	if err := w.syncAllFolders(ctx, condStoreConn{conn, srv}); err != nil {
		e.t.Fatalf("syncAllFolders: %v", err)
	}
}

func (e *labelEnv) dial() Conn {
	e.t.Helper()
	host, port := parseAddr(e.ts.ImplicitAddr)
	conn, err := (&fakeDialer{ts: e.ts}).Dial(context.Background(), dialParams{
		Host: host, Port: port, TLSMode: "implicit",
		Username: labelUser, AuthMethod: "password", CredentialPlaintext: "pw",
	})
	if err != nil {
		e.t.Fatalf("Dial: %v", err)
	}
	return conn
}

// flagDeleted flags the upstream message \Deleted and leaves it unexpunged.
func (e *labelEnv) flagDeleted(uid imap.UID) {
	e.t.Helper()
	ctx := context.Background()
	conn := e.dial()
	defer conn.Close()
	if _, err := conn.SelectReadWrite(ctx, "INBOX"); err != nil {
		e.t.Fatalf("SelectReadWrite: %v", err)
	}
	if err := conn.UIDStoreFlags(ctx, uid, imap.StoreFlagsAdd, []imap.Flag{imap.FlagDeleted}); err != nil {
		e.t.Fatalf("UIDStoreFlags: %v", err)
	}
}

// A \Deleted flag that a CONDSTORE upstream reports while the message awaits
// its move is applied after the move (re #644). "unrecorded" is the moment of a
// separation between the account's move and the migration row.
func TestDeletedFlagWhileMessageAwaitsMove(t *testing.T) {
	for _, backend := range labelBackends() {
		for _, when := range []string{"separating", "unrecorded", "undoing"} {
			t.Run(backend+"/"+when, func(t *testing.T) { testDeletedFlagWhileMessageAwaitsMove(t, backend, when) })
		}
	}
}

// unrecorded is a store that has no migration row yet.
type unrecorded struct{ store.Store }

func (s unrecorded) Meta() store.Metadata { return unrecordedMeta{s.Store.Meta()} }

type unrecordedMeta struct{ store.Metadata }

func (unrecordedMeta) GetSubAccountMigrationByIdentity(context.Context, string) (store.SubAccountMigration, error) {
	return store.SubAccountMigration{}, store.ErrNotFound
}

func testDeletedFlagWhileMessageAwaitsMove(t *testing.T, backend, when string) {
	ctx := context.Background()
	e := newLabelEnv(t, backend)
	srv := &condStore{flags: map[imap.UID]string{}, modseq: map[imap.UID]uint64{}}
	uid := e.append("held644@test")
	e.pass(srv)
	held, err := e.meta.GetMessageByMessageIDHeader(ctx, e.parent, "held644@test")
	if err != nil {
		t.Fatalf("message after the first pass: %v", err)
	}

	var finish func()
	if when == "undoing" {
		sub := e.separate()
		if err := store.RemoveSubAccount(ctx, interruptedRebind{e.ha.Store}, sub, false); err == nil {
			t.Fatal("RemoveSubAccount = nil, want the interruption")
		}
		finish = func() {
			if err := store.RemoveSubAccount(ctx, e.ha.Store, sub, false); err != nil {
				t.Fatalf("RemoveSubAccount: %v", err)
			}
		}
	} else {
		mig, err := store.SeparateIdentity(ctx, e.ha.Store, e.parent, labelIdentity)
		if err != nil {
			t.Fatalf("SeparateIdentity: %v", err)
		}
		finish = func() {
			if _, err := store.RunSubAccountMigration(ctx, e.ha.Store, mig.ID); err != nil {
				t.Fatalf("RunSubAccountMigration: %v", err)
			}
		}
	}

	e.flagDeleted(uid)
	if when == "unrecorded" {
		real := e.ha.Store
		e.ha.Store = unrecorded{real}
		e.pass(srv)
		e.ha.Store = real
	} else {
		e.pass(srv)
	}
	finish()
	e.pass(srv)

	if when == "undoing" {
		want := []string{fmt.Sprintf("label644@external.test/Upstream@%d", e.parent)}
		if got := e.memberships(held.ID); !slices.Equal(got, want) {
			t.Errorf("memberships = %v, want %v", got, want)
		}
		return
	}
	if _, err := e.meta.GetMessage(ctx, held.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("message deleted upstream: memberships %v, err %v; want not found", e.memberships(held.ID), err)
	}
}
