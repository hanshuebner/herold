package email_test

// changes_membership_test.go -- Email/changes must not report a message
// as destroyed when only one of its mailbox memberships was removed
// (re #576). Removing the Inbox membership of a message that also sits
// in Archive journals a destroy row; the message itself survives, so a
// client that deleted its local row on "destroyed" lost mail it still
// has.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

func TestEmailChanges_MembershipRemovalReportsUpdated(t *testing.T) {
	testEmailChangesMembershipRemoval(t, setupFixture(t))
}

func TestEmailChanges_MembershipRemovalReportsUpdated_Postgres(t *testing.T) {
	testEmailChangesMembershipRemoval(t, setupFixturePostgres(t))
}

func testEmailChangesMembershipRemoval(t *testing.T, f *fixture) {
	ctx := context.Background()
	arch, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid, Name: "Archive", Attributes: store.MailboxAttrArchive,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Archive: %v", err)
	}
	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: s\r\n\r\nbody"
	kept := f.insertMessage(t, body, "kept", "a@example.test", "b@example.test", nil, "")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, kept.ID, arch.ID); err != nil {
		t.Fatalf("AddMessageToMailbox: %v", err)
	}
	// More survivors so the ordering assertion has something to sort,
	// including ids that sort differently as strings and as numbers.
	var wantUpdated []string
	wantUpdated = append(wantUpdated, fmt.Sprintf("%d", kept.ID))
	extra := map[string]any{}
	for i := 0; i < 10; i++ {
		m := f.insertMessage(t, body, fmt.Sprintf("kept%d", i), "a@example.test", "b@example.test", nil, "")
		if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, m.ID, arch.ID); err != nil {
			t.Fatalf("AddMessageToMailbox: %v", err)
		}
		id := fmt.Sprintf("%d", m.ID)
		wantUpdated = append(wantUpdated, id)
		extra[id] = map[string]any{fmt.Sprintf("mailboxIds/%d", f.inbox.ID): nil}
	}
	gone := f.insertMessage(t, body, "gone", "a@example.test", "b@example.test", nil, "")
	keptID := fmt.Sprintf("%d", kept.ID)
	goneID := fmt.Sprintf("%d", gone.ID)
	acct := protojmap.AccountIDForPrincipal(f.pid)
	inboxKey := fmt.Sprintf("mailboxIds/%d", f.inbox.ID)

	type changes struct {
		NewState  string   `json:"newState"`
		Updated   []string `json:"updated"`
		Destroyed []string `json:"destroyed"`
	}
	getChanges := func(since string) changes {
		_, raw := f.invoke(t, "Email/changes", map[string]any{"accountId": acct, "sinceState": since})
		var c changes
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatalf("unmarshal changes: %v: %s", err, raw)
		}
		return c
	}
	base := getChanges("0").NewState

	// Remove only the Inbox membership of `kept` (it survives in
	// Archive) and destroy `gone` (the row is deleted).
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": acct,
		"update": map[string]any{
			keptID: map[string]any{inboxKey: nil},
		},
		"destroy": []string{goneID},
	})
	_, raw2 := f.invoke(t, "Email/set", map[string]any{"accountId": acct, "update": extra})
	if !strings.Contains(string(raw2), `"notUpdated":{}`) {
		t.Fatalf("Email/set extras: %s", raw2)
	}
	var set struct {
		NotUpdated   map[string]any `json:"notUpdated"`
		NotDestroyed map[string]any `json:"notDestroyed"`
	}
	if err := json.Unmarshal(raw, &set); err != nil || len(set.NotUpdated)+len(set.NotDestroyed) != 0 {
		t.Fatalf("Email/set: err=%v raw=%s", err, raw)
	}

	c := getChanges(base)
	contains := func(ids []string, id string) bool {
		for _, v := range ids {
			if v == id {
				return true
			}
		}
		return false
	}
	if contains(c.Destroyed, keptID) || !contains(c.Updated, keptID) {
		t.Errorf("surviving message %s: updated=%v destroyed=%v; want updated only", keptID, c.Updated, c.Destroyed)
	}
	// Ascending numeric order, repeatably.
	if !sort.SliceIsSorted(c.Updated, func(i, j int) bool { return atoi(t, c.Updated[i]) < atoi(t, c.Updated[j]) }) {
		t.Errorf("updated not in ascending id order: %v", c.Updated)
	}
	if len(c.Updated) != len(wantUpdated) {
		t.Errorf("updated = %v, want %d ids", c.Updated, len(wantUpdated))
	}
	if again := getChanges(base); fmt.Sprint(again.Updated) != fmt.Sprint(c.Updated) {
		t.Errorf("updated differs between calls: %v vs %v", again.Updated, c.Updated)
	}
	if !contains(c.Destroyed, goneID) || contains(c.Updated, goneID) {
		t.Errorf("deleted message %s: updated=%v destroyed=%v; want destroyed only", goneID, c.Updated, c.Destroyed)
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("atoi %q: %v", s, err)
	}
	return n
}

func TestEmailChanges_CreatedInWindowThenMembershipRemoved(t *testing.T) {
	testEmailChangesCreatedInWindow(t, setupFixture(t))
}

func TestEmailChanges_CreatedInWindowThenMembershipRemoved_Postgres(t *testing.T) {
	testEmailChangesCreatedInWindow(t, setupFixturePostgres(t))
}

// A message created, copied to Archive and stripped of its Inbox
// membership inside one window survives in Archive, so it is reported
// as created; one destroyed inside the window is reported in no list.
func testEmailChangesCreatedInWindow(t *testing.T, f *fixture) {
	ctx := context.Background()
	arch, err := f.srv.Store.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: f.pid, Name: "Archive", Attributes: store.MailboxAttrArchive,
	})
	if err != nil {
		t.Fatalf("InsertMailbox Archive: %v", err)
	}
	acct := protojmap.AccountIDForPrincipal(f.pid)
	type changes struct {
		NewState  string   `json:"newState"`
		Created   []string `json:"created"`
		Updated   []string `json:"updated"`
		Destroyed []string `json:"destroyed"`
	}
	getChanges := func(since string) changes {
		_, raw := f.invoke(t, "Email/changes", map[string]any{"accountId": acct, "sinceState": since})
		var c changes
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatalf("unmarshal changes: %v: %s", err, raw)
		}
		return c
	}
	base := getChanges("0").NewState

	body := "From: a@example.test\r\nTo: b@example.test\r\nSubject: s\r\n\r\nbody"
	survivor := f.insertMessage(t, body, "survivor", "a@example.test", "b@example.test", nil, "")
	doomed := f.insertMessage(t, body, "doomed", "a@example.test", "b@example.test", nil, "")
	if _, _, err := f.srv.Store.Meta().AddMessageToMailbox(ctx, survivor.ID, arch.ID); err != nil {
		t.Fatalf("AddMessageToMailbox: %v", err)
	}
	survivorID := fmt.Sprintf("%d", survivor.ID)
	doomedID := fmt.Sprintf("%d", doomed.ID)
	_, raw := f.invoke(t, "Email/set", map[string]any{
		"accountId": acct,
		"update": map[string]any{
			survivorID: map[string]any{fmt.Sprintf("mailboxIds/%d", f.inbox.ID): nil},
		},
		"destroy": []string{doomedID},
	})
	if !strings.Contains(string(raw), `"notUpdated":{}`) || !strings.Contains(string(raw), `"notDestroyed":{}`) {
		t.Fatalf("Email/set: %s", raw)
	}

	c := getChanges(base)
	if fmt.Sprint(c.Created) != fmt.Sprint([]string{survivorID}) {
		t.Errorf("created = %v, want [%s]", c.Created, survivorID)
	}
	if len(c.Updated) != 0 || len(c.Destroyed) != 0 {
		t.Errorf("updated=%v destroyed=%v, want both empty (doomed %s was created and destroyed in the window)",
			c.Updated, c.Destroyed, doomedID)
	}
}
