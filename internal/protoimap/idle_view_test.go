// IDLE keeps the client's sequence numbering in step with the store
// (re #652).

package protoimap_test

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

func (r *idleRig) mailbox(t *testing.T, name string) store.MailboxID {
	t.Helper()
	ctx := context.Background()
	mb, err := r.f.ha.Store.Meta().GetMailboxByName(ctx, r.f.pid, name)
	if err != nil {
		mb, err = r.f.ha.Store.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: r.f.pid, Name: name})
		if err != nil {
			t.Fatalf("mailbox %s: %v", name, err)
		}
	}
	return mb.ID
}

func (r *idleRig) move(t *testing.T, id store.MessageID, from, to store.MailboxID) {
	t.Helper()
	if err := r.f.ha.Store.Meta().MoveMessage(context.Background(), id, from, to); err != nil {
		t.Fatalf("move: %v", err)
	}
}

// clientView is the client's sequence-number to UID map, built from the
// untagged responses alone; 0 is a UID it has not been told.
type clientView struct{ uids []int }

func (v *clientView) apply(t *testing.T, line string) {
	t.Helper()
	f := strings.Fields(line)
	if len(f) < 3 || f[0] != "*" {
		return
	}
	n, err := strconv.Atoi(f[1])
	if err != nil {
		return
	}
	switch f[2] {
	case "EXPUNGE":
		v.uids = slices.Delete(v.uids, n-1, n)
	case "EXISTS":
		if n < len(v.uids) {
			t.Fatalf("EXISTS shrinks the mailbox: %q with %v", line, v.uids)
		}
		v.uids = append(v.uids, make([]int, n-len(v.uids))...)
	case "FETCH":
		for i := 3; i+1 < len(f); i++ {
			if strings.TrimLeft(f[i], "(") == "UID" {
				uid, err := strconv.Atoi(strings.TrimRight(f[i+1], ")"))
				if err != nil {
					t.Fatalf("UID in %q: %v", line, err)
				}
				if have := v.uids[n-1]; have != 0 && have != uid {
					t.Fatalf("%q: the client has UID %d at %d", line, have, n)
				}
				v.uids[n-1] = uid
			}
		}
	}
}

// check compares the view with FETCH 1:* (UID).
func (v *clientView) check(t *testing.T, r *idleRig) {
	t.Helper()
	var got []int
	for _, line := range r.c.send("f9", "FETCH 1:* (UID)") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "*" || f[2] != "FETCH" {
			continue
		}
		uid, err := strconv.Atoi(strings.TrimRight(f[4], ")"))
		if err != nil {
			t.Fatalf("UID in %q: %v", line, err)
		}
		got = append(got, uid)
	}
	same := len(got) == len(v.uids)
	for i := 0; same && i < len(got); i++ {
		same = v.uids[i] == 0 || v.uids[i] == got[i]
	}
	if !same {
		t.Fatalf("client numbering %v, server %v", v.uids, got)
	}
}

// read consumes the expected untagged responses into the view.
func (v *clientView) read(t *testing.T, r *idleRig, prefixes ...string) {
	t.Helper()
	for _, want := range prefixes {
		_ = r.c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := r.c.br.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for %q: %v", want, err)
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, want) {
			t.Fatalf("got %q, want prefix %q", line, want)
		}
		v.apply(t, line)
	}
}

// Messages A (UID 1) and B (UID 2) are selected; change then runs before
// or during IDLE and want is what the client hears.
func TestIDLE_Moves(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, r *idleRig, a store.MessageID)
		want   []string
	}{
		{"out and back", func(t *testing.T, r *idleRig, a store.MessageID) {
			other := r.mailbox(t, "Archive")
			r.move(t, a, r.f.inbox.ID, other)
			r.move(t, a, other, r.f.inbox.ID)
		}, []string{"* 1 EXPUNGE", "* 2 EXISTS"}},
		{"out", func(t *testing.T, r *idleRig, a store.MessageID) {
			r.move(t, a, r.f.inbox.ID, r.mailbox(t, "Archive"))
		}, []string{"* 1 EXPUNGE"}},
	}
	for _, tc := range cases {
		for _, during := range []bool{false, true} {
			name := tc.name + " before IDLE"
			if during {
				name = tc.name + " during IDLE"
			}
			t.Run(name, func(t *testing.T) {
				forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
					a := r.deliver(t, "A")
					r.deliver(t, "B")
					r.c.send("s1", "SELECT INBOX")
					v := &clientView{uids: []int{1, 2}}
					v.check(t, r)
					if !during {
						tc.change(t, r, a)
					}
					stop := r.idle(t)
					if during {
						r.deliver(t, "C")
						v.read(t, r, "* 3 EXISTS")
						tc.change(t, r, a)
						want := slices.Clone(tc.want)
						for i := range want {
							want[i] = strings.Replace(want[i], "* 2 EXISTS", "* 3 EXISTS", 1)
						}
						v.read(t, r, want...)
					} else {
						v.read(t, r, tc.want...)
					}
					stop()
					v.check(t, r)
				})
			})
		}
	}
}

func TestIDLE_MoveIntoSelected(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		other := r.mailbox(t, "Archive")
		a := r.deliver(t, "A")
		r.move(t, a, r.f.inbox.ID, other)
		r.c.send("s1", "SELECT INBOX")
		v := &clientView{}
		stop := r.idle(t)
		r.deliver(t, "B")
		v.read(t, r, "* 1 EXISTS")
		r.move(t, a, other, r.f.inbox.ID)
		v.read(t, r, "* 2 EXISTS")
		stop()
		v.check(t, r)
	})
}

// The selected mailbox is not the one GetMessage represents a message of
// two mailboxes with.
func TestIDLE_MessageInSeveralMailboxes(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		ctx := context.Background()
		second := r.mailbox(t, "Second")
		r.deliver(t, "filler")
		a := r.deliver(t, "A")
		if _, _, err := r.f.ha.Store.Meta().AddMessageToMailbox(ctx, a, second); err != nil {
			t.Fatalf("add: %v", err)
		}
		r.c.send("s1", "SELECT Second")
		v := &clientView{uids: []int{1}}
		stop := r.idle(t)
		marker := r.deliver(t, "marker")
		if _, _, err := r.f.ha.Store.Meta().AddMessageToMailbox(ctx, marker, second); err != nil {
			t.Fatalf("add: %v", err)
		}
		v.read(t, r, "* 2 EXISTS")
		if _, err := r.f.ha.Store.Meta().UpdateMessageFlags(ctx, a, second, store.MessageFlagFlagged, 0, nil, nil, 0); err != nil {
			t.Fatalf("flags: %v", err)
		}
		v.read(t, r, "* 1 FETCH (UID 1 FLAGS (\\Flagged))")
		stop()
		v.check(t, r)
		resp := r.c.send("t1", "STORE 1 +FLAGS (\\Seen)")
		if !strings.HasPrefix(resp[0], "* 1 FETCH (FLAGS (") || !strings.Contains(resp[0], "\\Flagged") {
			t.Fatalf("STORE: %q", resp)
		}
		stop = r.idle(t)
		if err := r.f.ha.Store.Meta().RemoveMessageFromMailbox(ctx, a, second); err != nil {
			t.Fatalf("remove: %v", err)
		}
		v.read(t, r, "* 1 EXPUNGE")
		stop()
		v.check(t, r)
	})
}

func TestIDLE_QRESYNC_Vanished(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		ctx := context.Background()
		a := r.deliver(t, "A")
		b := r.deliver(t, "B")
		c := r.deliver(t, "C")
		r.c.send("e1", "ENABLE QRESYNC")
		r.c.send("s1", "SELECT INBOX")
		if err := r.f.ha.Store.Meta().ExpungeMessages(ctx, r.f.inbox.ID, []store.MessageID{a, b}); err != nil {
			t.Fatalf("expunge: %v", err)
		}
		stop := r.idle(t)
		r.expect(t, "* VANISHED 1:2")
		if err := r.f.ha.Store.Meta().ExpungeMessages(ctx, r.f.inbox.ID, []store.MessageID{c}); err != nil {
			t.Fatalf("expunge: %v", err)
		}
		r.expect(t, "* VANISHED 3")
		stop()
	})
}

func TestIDLE_AfterMOVE(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		r.mailbox(t, "Archive")
		r.deliver(t, "A")
		r.deliver(t, "B")
		r.c.send("s1", "SELECT INBOX")
		v := &clientView{uids: []int{1, 2}}
		r.deliver(t, "meanwhile")
		for _, line := range r.c.send("m1", "MOVE 1 Archive") {
			v.apply(t, line)
		}
		stop := r.idle(t)
		v.read(t, r, "* 2 EXISTS")
		stop()
		v.check(t, r)
	})
}

// A deleted selected mailbox is looked up once; IDLE stays open until DONE.
func TestIDLE_SelectedMailboxDeleted(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		id := r.mailbox(t, "Temp")
		r.c.send("s1", "SELECT Temp")
		if err := r.f.ha.Store.Meta().DeleteMailbox(context.Background(), id); err != nil {
			t.Fatalf("delete: %v", err)
		}
		r.probe.mu.Lock()
		r.probe.watch, r.probe.loads = id, 0
		r.probe.mu.Unlock()
		stop := r.idle(t)
		time.Sleep(500 * time.Millisecond)
		stop()
		r.probe.mu.Lock()
		loads := r.probe.loads
		r.probe.mu.Unlock()
		if loads > 1 || r.logs.count() > 1 {
			t.Fatalf("%d mailbox reads and %d warnings for a deleted mailbox", loads, r.logs.count())
		}
	})
}

// A failure that persists over several ticks is logged once.
func TestIDLE_SyncFailureLoggedOnce(t *testing.T) {
	forEachIdleBackendFeed(t, 0, func(t *testing.T, r *idleRig) {
		r.c.send("s1", "SELECT INBOX")
		r.probe.mu.Lock()
		r.probe.failSeqs = 5
		r.probe.mu.Unlock()
		r.deliver(t, "A")
		stop := r.idle(t)
		r.expect(t, "* 1 EXISTS")
		stop()
		if n := r.logs.count(); n != 1 {
			t.Fatalf("%d warnings for one failure", n)
		}
	})
}
