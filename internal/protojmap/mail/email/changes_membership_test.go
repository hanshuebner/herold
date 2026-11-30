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
	if !contains(c.Destroyed, goneID) || contains(c.Updated, goneID) {
		t.Errorf("deleted message %s: updated=%v destroyed=%v; want destroyed only", goneID, c.Updated, c.Destroyed)
	}
}
