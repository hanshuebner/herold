// IDLE on a principal with a long change feed (re #652).

package protoimap_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// idleFeedEntries exceeds 10,000 by several poll batches.
const idleFeedEntries = 15500

// feedProbe records where change-feed reads start and can fail the
// sequence read.
type feedProbe struct {
	store.Store
	mu       sync.Mutex
	froms    []store.ChangeSeq
	failSeqs int
	// watch is the mailbox whose loads are counted in loads.
	watch store.MailboxID
	loads int
}

func (p *feedProbe) countLoad(id store.MailboxID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == p.watch {
		p.loads++
	}
}

func (m probeMeta) GetMailboxByID(ctx context.Context, id store.MailboxID) (store.Mailbox, error) {
	m.p.countLoad(id)
	return m.Metadata.GetMailboxByID(ctx, id)
}

func (m probeMeta) ListMessages(ctx context.Context, id store.MailboxID, f store.MessageFilter) ([]store.Message, error) {
	m.p.countLoad(id)
	return m.Metadata.ListMessages(ctx, id, f)
}

func (p *feedProbe) Meta() store.Metadata { return probeMeta{p.Store.Meta(), p} }

type probeMeta struct {
	store.Metadata
	p *feedProbe
}

func (m probeMeta) ReadChangeFeedAll(ctx context.Context, pid store.PrincipalID, from store.ChangeSeq, max int) ([]store.StateChange, error) {
	m.p.mu.Lock()
	m.p.froms = append(m.p.froms, from)
	m.p.mu.Unlock()
	return m.Metadata.ReadChangeFeedAll(ctx, pid, from, max)
}

func (m probeMeta) GetMaxChangeSeqForPrincipal(ctx context.Context, pid store.PrincipalID) (store.ChangeSeq, error) {
	m.p.mu.Lock()
	fail := m.p.failSeqs > 0
	if fail {
		m.p.failSeqs--
	}
	m.p.mu.Unlock()
	if fail {
		return 0, errors.New("injected sequence read failure")
	}
	return m.Metadata.GetMaxChangeSeqForPrincipal(ctx, pid)
}

type idleRig struct {
	f     *fixture
	probe *feedProbe
	c     *client
	// base is the newest feed sequence after seeding.
	base store.ChangeSeq
	logs *logRecorder
}

// logRecorder collects the messages of the server's warnings.
type logRecorder struct {
	slog.Handler
	mu    sync.Mutex
	warns []string
}

func (l *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (l *logRecorder) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *logRecorder) WithGroup(string) slog.Handler            { return l }
func (l *logRecorder) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn && strings.Contains(r.Message, "IDLE") {
		l.mu.Lock()
		l.warns = append(l.warns, r.Message)
		l.mu.Unlock()
	}
	return nil
}

func (l *logRecorder) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.warns)
}

// forEachIdleBackend runs fn on sqlite and, with HEROLD_PG_DSN set, on
// postgres, each with a feed of more than idleFeedEntries entries.
func forEachIdleBackend(t *testing.T, fn func(t *testing.T, r *idleRig)) {
	forEachIdleBackendFeed(t, idleFeedEntries, fn)
}

// forEachIdleBackendFeed is forEachIdleBackend with feed extra entries.
func forEachIdleBackendFeed(t *testing.T, feed int, fn func(t *testing.T, r *idleRig)) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			var st store.Store
			var err error
			var dbPath, dsn string
			if backend == "sqlite" {
				dbPath = filepath.Join(t.TempDir(), "meta.db")
				st, err = storesqlite.Open(ctx, dbPath, nil, clk)
			} else {
				dsn = os.Getenv("HEROLD_PG_DSN")
				if dsn == "" {
					t.Skip("HEROLD_PG_DSN not set")
				}
				st, err = storepg.Open(ctx, dsn, t.TempDir(), nil, clk)
			}
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			if tr, ok := st.(interface{ TruncateAll(context.Context) error }); ok {
				if err := tr.TruncateAll(ctx); err != nil {
					t.Fatalf("TruncateAll: %v", err)
				}
			}
			t.Cleanup(func() { _ = st.Close() })
			probe := &feedProbe{Store: st}
			logs := &logRecorder{}
			f := newFixture(t, fxOpts{implicitTLS: true, store: probe, clk: clk, logger: slog.New(logs)})
			if feed > 0 {
				seedFeed(t, f, dbPath, dsn, feed)
			}
			base, err := st.Meta().GetMaxChangeSeqForPrincipal(ctx, f.pid)
			if err != nil {
				t.Fatalf("max seq: %v", err)
			}
			c := loggedInClient(t, f)
			t.Cleanup(c.close)
			fn(t, &idleRig{f: f, probe: probe, c: c, base: base, logs: logs})
		})
	}
}

// seedFeed appends n "email created in INBOX" entries to the principal's
// feed with one statement.
func seedFeed(t *testing.T, f *fixture, dbPath, dsn string, n int) {
	t.Helper()
	ctx := context.Background()
	last, err := f.ha.Store.Meta().GetMaxChangeSeqForPrincipal(ctx, f.pid)
	if err != nil {
		t.Fatalf("max seq: %v", err)
	}
	q := fmt.Sprintf(`WITH RECURSIVE g(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM g WHERE i < %d)
		INSERT INTO state_changes
		(principal_id, seq, produced_at_us, entity_kind, entity_id, parent_entity_id, op)
		SELECT %d, %d + i, 0, '%s', 1000000 + i, %d, %d FROM g`,
		n, f.pid, last, store.EntityKindEmail, f.inbox.ID, store.ChangeOpCreated)
	if dsn != "" {
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() { _ = conn.Close(ctx) }()
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("seed: %v", err)
		}
		return
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, q); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func (r *idleRig) deliver(t *testing.T, subject string) store.MessageID {
	t.Helper()
	ctx := context.Background()
	body := buildMessage(subject, "body")
	blob, err := r.f.ha.Store.Blobs().Put(ctx, strings.NewReader(body))
	if err != nil {
		t.Fatalf("blob: %v", err)
	}
	if _, _, err := r.f.ha.Store.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: r.f.pid, Size: int64(len(body)), Blob: blob, Envelope: parseStoreEnvelope(body),
	}, []store.MessageMailbox{{MailboxID: r.f.inbox.ID}}); err != nil {
		t.Fatalf("insert: %v", err)
	}
	msgs, err := r.f.ha.Store.Meta().ListMessages(ctx, r.f.inbox.ID, store.MessageFilter{})
	if err != nil || len(msgs) == 0 {
		t.Fatalf("list: %d, %v", len(msgs), err)
	}
	return msgs[len(msgs)-1].ID
}

func (r *idleRig) setFlag(t *testing.T, id store.MessageID, flag store.MessageFlags) {
	t.Helper()
	if _, err := r.f.ha.Store.Meta().UpdateMessageFlags(context.Background(), id, r.f.inbox.ID, flag, 0, nil, nil, 0); err != nil {
		t.Fatalf("flags: %v", err)
	}
}

// idle enters IDLE and drives the fake clock until the returned stop
// function runs, which ends IDLE.
func (r *idleRig) idle(t *testing.T) (stop func()) {
	t.Helper()
	r.c.write("i1 IDLE\r\n")
	if line := r.c.readLine(); !strings.HasPrefix(line, "+") {
		t.Fatalf("expected continuation, got %q", line)
	}
	quit := make(chan struct{})
	done := make(chan struct{})
	fc := r.f.ha.Clock.(*clock.FakeClock)
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			case <-time.After(20 * time.Millisecond):
				fc.Advance(250 * time.Millisecond)
			}
		}
	}()
	var once sync.Once
	halt := func() { once.Do(func() { close(quit); <-done }) }
	t.Cleanup(halt)
	return func() {
		t.Helper()
		halt()
		r.c.write("DONE\r\n")
		if resp := r.c.readUntilTag("i1"); len(resp) != 1 || !strings.Contains(resp[0], "OK") {
			t.Fatalf("unexpected output before IDLE completion: %q", resp)
		}
	}
}

func (r *idleRig) expect(t *testing.T, prefixes ...string) {
	t.Helper()
	for _, want := range prefixes {
		_ = r.c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := r.c.br.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for %q: %v", want, err)
		}
		if line = strings.TrimRight(line, "\r\n"); !strings.HasPrefix(line, want) {
			t.Fatalf("got %q, want prefix %q", line, want)
		}
	}
}

func (r *idleRig) checkNoReplay(t *testing.T) {
	t.Helper()
	r.probe.mu.Lock()
	defer r.probe.mu.Unlock()
	for _, from := range r.probe.froms {
		if from < r.base {
			t.Fatalf("change feed read from %d, below the sequence %d at IDLE entry", from, r.base)
		}
	}
}

func TestIDLE_LongFeed_ReportsNewDelivery(t *testing.T) {
	forEachIdleBackend(t, func(t *testing.T, r *idleRig) {
		r.c.send("s1", "SELECT INBOX")
		stop := r.idle(t)
		r.deliver(t, "new")
		r.expect(t, "* 1 EXISTS")
		r.deliver(t, "newer")
		r.expect(t, "* 2 EXISTS")
		stop()
		r.checkNoReplay(t)
	})
}

func TestIDLE_LongFeed_ReportsChangesBeforeIDLE(t *testing.T) {
	forEachIdleBackend(t, func(t *testing.T, r *idleRig) {
		gone := r.deliver(t, "gone")
		kept := r.deliver(t, "kept")
		r.c.send("s1", "SELECT INBOX")
		if err := r.f.ha.Store.Meta().ExpungeMessages(context.Background(), r.f.inbox.ID, []store.MessageID{gone}); err != nil {
			t.Fatalf("expunge: %v", err)
		}
		r.setFlag(t, kept, store.MessageFlagFlagged)
		r.deliver(t, "just-before")
		stop := r.idle(t)
		r.expect(t, "* 1 EXPUNGE", "* 1 FETCH (UID 2 FLAGS (\\Flagged))", "* 2 EXISTS")
		// The following delivery is the next thing on the wire.
		r.deliver(t, "after")
		r.expect(t, "* 3 EXISTS")
		stop()
	})
}

// A background rewrite (cause = 'background') is reported both from the
// gap before IDLE and from the feed during IDLE.
func TestIDLE_LongFeed_ReportsBackgroundChange(t *testing.T) {
	forEachIdleBackend(t, func(t *testing.T, r *idleRig) {
		ctx := context.Background()
		id := r.deliver(t, "rewritten")
		r.c.send("s1", "SELECT INBOX")
		rewrite := func(subject string) {
			body := buildMessage(subject, "body")
			blob, err := r.f.ha.Store.Blobs().Put(ctx, strings.NewReader(body))
			if err != nil {
				t.Fatalf("blob: %v", err)
			}
			if err := r.f.ha.Store.Meta().ReplaceMessageBody(ctx, id, blob, int64(len(body)), parseStoreEnvelope(body)); err != nil {
				t.Fatalf("replace: %v", err)
			}
		}
		rewrite("before")
		stop := r.idle(t)
		r.expect(t, "* 1 FETCH (UID 1 FLAGS ")
		rewrite("during")
		r.expect(t, "* 1 FETCH (UID 1 FLAGS ")
		stop()
	})
}

// A delivery that the reload of EXPUNGE picks up is announced by the
// following IDLE.
func TestIDLE_ReportsDeliveryAbsorbedByExpunge(t *testing.T) {
	// A short feed: the EXISTS can only come from the record of what the
	// client was told.
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		doomed := r.deliver(t, "doomed")
		r.setFlag(t, doomed, store.MessageFlagDeleted)
		r.c.send("s1", "SELECT INBOX")
		r.deliver(t, "meanwhile")
		r.c.send("x1", "EXPUNGE")
		stop := r.idle(t)
		r.expect(t, "* 1 EXISTS")
		stop()
	})
}

func TestIDLE_LongFeed_SequenceReadFails(t *testing.T) {
	forEachIdleBackend(t, func(t *testing.T, r *idleRig) {
		r.c.send("s1", "SELECT INBOX")
		r.probe.mu.Lock()
		r.probe.failSeqs = 3
		r.probe.mu.Unlock()
		r.deliver(t, "during-failure")
		stop := r.idle(t)
		r.expect(t, "* 1 EXISTS")
		r.deliver(t, "after")
		r.expect(t, "* 2 EXISTS")
		stop()
		r.checkNoReplay(t)
	})
}
