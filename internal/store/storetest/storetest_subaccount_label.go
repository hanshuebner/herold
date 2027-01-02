package storetest

import (
	"context"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// labelOf returns the provenance label mailbox of the account.
func labelOf(t *testing.T, ctx context.Context, s store.Store, accountID string) store.Mailbox {
	t.Helper()
	acc, err := s.Meta().GetIMAPImportAccount(ctx, accountID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	mb, err := s.Meta().GetMailboxByID(ctx, acc.ProvenanceMailboxID)
	if err != nil {
		t.Fatalf("GetMailboxByID(label %d): %v", acc.ProvenanceMailboxID, err)
	}
	return mb
}

// The provenance label follows the account into the sub-account and back
// (re #644, REQ-IMAP-IMP-100, REQ-IMAP-IMP-107).
func testSubAccountMigration_LabelFollowsAccount(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	f := newSeparationFixture(t, s, "labelfollow")
	name := labelOf(t, ctx, s, f.acc.ID).Name

	mig, err := store.SeparateIdentity(ctx, s, f.parent.ID, f.identityID)
	if err != nil {
		t.Fatalf("SeparateIdentity: %v", err)
	}
	if mb := labelOf(t, ctx, s, f.acc.ID); mb.PrincipalID != mig.SubPrincipalID || mb.Name != name {
		t.Fatalf("label after separation = %q of %d; want %q of %d", mb.Name, mb.PrincipalID, name, mig.SubPrincipalID)
	}
	if err := store.RemoveSubAccount(ctx, s, mig.SubPrincipalID, false); err != nil {
		t.Fatalf("RemoveSubAccount: %v", err)
	}
	if mb := labelOf(t, ctx, s, f.acc.ID); mb.PrincipalID != f.parent.ID || mb.ID != f.acc.ProvenanceMailboxID {
		t.Fatalf("label after undoing = mailbox %d of %d; want the parent's %d", mb.ID, mb.PrincipalID, f.acc.ProvenanceMailboxID)
	}
}
