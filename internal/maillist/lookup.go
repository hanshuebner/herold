package maillist

// lookup.go says which hosted list an address or an account stands for
// (REQ-MLIST-10).

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hanshuebner/herold/internal/store"
)

// ListOfPrincipal returns the list whose group principal pid is. Mail
// that resolves to that account, through an alias, a catch-all or a
// sub-address, is a post to the list. ok is false for every other
// account.
func ListOfPrincipal(ctx context.Context, meta store.Metadata, pid store.PrincipalID) (store.MailingList, bool, error) {
	p, err := meta.GetPrincipalByID(ctx, pid)
	if errors.Is(err, store.ErrNotFound) {
		return store.MailingList{}, false, nil
	}
	if err != nil {
		return store.MailingList{}, false, fmt.Errorf("maillist: account of list: %w", err)
	}
	if p.Kind != store.PrincipalKindGroup {
		return store.MailingList{}, false, nil
	}
	ml, err := meta.GetMailingListByPostingAddress(ctx, p.CanonicalEmail)
	if errors.Is(err, store.ErrNotFound) {
		return store.MailingList{}, false, nil
	}
	if err != nil {
		return store.MailingList{}, false, fmt.Errorf("maillist: list of account: %w", err)
	}
	return ml, ml.PrincipalID == pid, nil
}

// ListForAddress returns the list that mail to address is a post to: the
// list with that posting address, or the one whose group principal an
// alias or catch-all of the address targets. ok is false otherwise.
func ListForAddress(ctx context.Context, meta store.Metadata, address string) (store.MailingList, bool, error) {
	ml, err := meta.GetMailingListByPostingAddress(ctx, address)
	if err == nil {
		return ml, true, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return store.MailingList{}, false, fmt.Errorf("maillist: list lookup: %w", err)
	}
	local, domain, found := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	if !found {
		return store.MailingList{}, false, nil
	}
	for _, l := range []string{local, "*"} {
		pid, err := meta.ResolveAlias(ctx, l, domain)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return store.MailingList{}, false, fmt.Errorf("maillist: alias lookup: %w", err)
		}
		return ListOfPrincipal(ctx, meta, pid)
	}
	return store.MailingList{}, false, nil
}
