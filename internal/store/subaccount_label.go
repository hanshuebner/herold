package store

// The provenance label of an IMAP import account (REQ-IMAP-IMP-100) is a
// mailbox of the principal that owns the account. SeparateIdentity and
// RemoveSubAccount(keep) move the account and its label together
// (REQ-IMAP-IMP-107), and the import settles the label on the owner's mailbox
// (re #644).

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ProvenanceLabelUnder returns the mailbox of owner that serves as the
// provenance label of acc: the present label when owner owns it, otherwise the
// mailbox of owner with the same name, created on demand. Zero when the account
// has no label or its label mailbox is gone.
func ProvenanceLabelUnder(ctx context.Context, st Store, acc IMAPImportAccount, owner PrincipalID) (MailboxID, error) {
	if acc.ProvenanceMailboxID == 0 {
		return 0, nil
	}
	mb, err := st.Meta().GetMailboxByID(ctx, acc.ProvenanceMailboxID)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if mb.PrincipalID == owner {
		return mb.ID, nil
	}
	target, err := getOrCreateMailboxByName(ctx, st, owner, mb.Name, 0)
	if err != nil {
		return 0, err
	}
	return target.ID, nil
}

// rebindImportAccount moves acc and its provenance label to owner.
func rebindImportAccount(ctx context.Context, st Store, acc IMAPImportAccount, owner PrincipalID) error {
	label, err := ProvenanceLabelUnder(ctx, st, acc, owner)
	if err != nil {
		return fmt.Errorf("store: provenance label of import account %s: %w", acc.ID, err)
	}
	return st.Meta().RebindIMAPImportAccountPrincipal(ctx, acc.ID, owner, label)
}

// ParentLabelMailbox returns the mailbox of the parent that was the provenance
// label of acc before its separation: the parent's mailbox with the name of the
// account's label. Zero when acc belongs to no sub-account or there is no such
// mailbox. INBOX and mailboxes with a special use are never a label.
func ParentLabelMailbox(ctx context.Context, st Store, acc IMAPImportAccount) (MailboxID, error) {
	if acc.ProvenanceMailboxID == 0 {
		return 0, nil
	}
	owner, err := st.Meta().GetPrincipalByID(ctx, acc.PrincipalID)
	if err != nil {
		return 0, err
	}
	if owner.Kind != PrincipalKindSubAccount {
		return 0, nil
	}
	label, err := st.Meta().GetMailboxByID(ctx, acc.ProvenanceMailboxID)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	former, err := st.Meta().GetMailboxByName(ctx, owner.ParentPrincipalID, label.Name)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if former.Attributes&^MailboxAttrSubscribed != 0 || strings.EqualFold(former.Name, "INBOX") {
		return 0, nil
	}
	return former.ID, nil
}
