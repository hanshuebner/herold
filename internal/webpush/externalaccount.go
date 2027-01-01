package webpush

// externalaccount.go builds the push that tells a principal that an external
// account's sign-in is refused (REQ-PUSH-110, re #604).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// externalAccountPayload is the wire shape of the refusal notice. It carries
// no credential and no provider error; the client composes the notification
// text in its own language.
type externalAccountPayload struct {
	stateChangeBase
	// Kind and Type are the client's dispatch keys, both "external-account".
	Kind string `json:"kind"`
	Type string `json:"type"`
	// AccountKind is "calendar", "smtp" or "imap", and AccountID the calendar
	// provider, identity id or IMAP import id, as GET
	// /api/v1/me/external-accounts reports them.
	AccountKind store.ExternalAccountKind `json:"accountKind"`
	AccountID   string                    `json:"accountId"`
	// Account is the address or user name to show.
	Account string `json:"account"`
	// URL is the Suite route that repairs the account.
	URL string `json:"url"`
	// SubAccountID and SubAccount are the JMAP accountId and canonical address
	// of the sub-account that owns the account, absent for the recipient's own.
	SubAccountID string `json:"subAccountId,omitempty"`
	SubAccount   string `json:"subAccount,omitempty"`
}

// refusedAccount is one account of a principal whose sign-in is refused.
type refusedAccount struct {
	ref     store.ExternalAccountRef
	account string
	since   time.Time
	// subID and subName are set for an account of a sub-account.
	subID   string
	subName string
}

// buildExternalAccountPayload builds the notice for the change-feed row that
// records an account's transition to refused (see
// store.ExternalAccountRef.ChangeEntityID). The account is read as stored now:
// a row whose account has since been repaired, removed, moved or refused anew
// yields errUnsupportedKind, as does every other ExternalAccount row.
func buildExternalAccountPayload(ctx context.Context, st store.Store, ev store.StateChange) (buildPayloadResult, error) {
	if ev.Op != store.ChangeOpCreated {
		return buildPayloadResult{}, errUnsupportedKind
	}
	refused, err := refusedAccounts(ctx, st, ev.PrincipalID)
	if err != nil {
		return buildPayloadResult{}, err
	}
	for _, a := range refused {
		if a.ref.ChangeEntityID() != ev.EntityID || a.since.UnixMicro() != ev.ProducedAt.UnixMicro() {
			continue
		}
		js, err := json.Marshal(externalAccountPayload{
			stateChangeBase: newStateChangeBase(ev.PrincipalID, "ExternalAccount", stateValueForKind(ev)),
			Kind:            "external-account",
			Type:            "external-account",
			AccountKind:     a.ref.Kind,
			AccountID:       a.ref.ID,
			Account:         a.account,
			URL: "/#/settings/external-accounts/" +
				url.PathEscape(string(a.ref.Kind)) + "/" + url.PathEscape(a.ref.ID),
			SubAccountID: a.subID,
			SubAccount:   a.subName,
		})
		if err != nil {
			return buildPayloadResult{}, fmt.Errorf("webpush: marshal external account payload: %w", err)
		}
		tag := fmt.Sprintf("external-account/%s/%s", a.ref.Kind, a.ref.ID)
		return buildPayloadResult{JSON: js, CoalesceTag: tag}, nil
	}
	return buildPayloadResult{}, errUnsupportedKind
}

// refusedAccounts lists the refused accounts of pid and of its sub-accounts,
// whose change rows are recorded on pid. The account names follow GET
// /api/v1/me/external-accounts.
func refusedAccounts(ctx context.Context, st store.Store, pid store.PrincipalID) ([]refusedAccount, error) {
	out, err := ownRefusedAccounts(ctx, st, pid)
	if err != nil {
		return nil, err
	}
	subs, err := st.Meta().ListSubPrincipals(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("webpush: list sub-accounts: %w", err)
	}
	for _, sp := range subs {
		own, err := ownRefusedAccounts(ctx, st, sp.ID)
		if err != nil {
			return nil, err
		}
		for _, a := range own {
			a.subID = string(protojmap.AccountIDForPrincipal(sp.ID))
			a.subName = sp.CanonicalEmail
			out = append(out, a)
		}
	}
	return out, nil
}

// ownRefusedAccounts lists pid's calendar grants, external SMTP submissions and
// IMAP imports that carry a refused sign-in.
func ownRefusedAccounts(ctx context.Context, st store.Store, pid store.PrincipalID) ([]refusedAccount, error) {
	meta := st.Meta()
	var out []refusedAccount

	grants, err := meta.ListCalendarGrants(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("webpush: list calendar grants: %w", err)
	}
	for _, g := range grants {
		if !g.RefusedSince.IsZero() {
			out = append(out, refusedAccount{
				ref:     store.ExternalAccountRef{Kind: store.ExternalAccountCalendar, PrincipalID: pid, ID: g.Provider},
				account: g.AccountEmail,
				since:   g.RefusedSince,
			})
		}
	}

	identities, err := meta.ListJMAPIdentities(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("webpush: list identities: %w", err)
	}
	for _, id := range identities {
		sub, err := meta.GetIdentitySubmission(ctx, id.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("webpush: get submission: %w", err)
		}
		if sub.RefusedSince.IsZero() {
			continue
		}
		name := sub.SubmitUsername
		if name == "" || sub.SubmitAuthMethod == "oauth2" {
			name = id.Email
		}
		out = append(out, refusedAccount{
			ref:     store.ExternalAccountRef{Kind: store.ExternalAccountSMTP, ID: id.ID},
			account: name,
			since:   sub.RefusedSince,
		})
	}

	imports, err := meta.ListIMAPImportAccountsByPrincipal(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("webpush: list imap imports: %w", err)
	}
	for _, imp := range imports {
		if !imp.RefusedSince.IsZero() {
			out = append(out, refusedAccount{
				ref:     store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: imp.ID},
				account: imp.Username,
				since:   imp.RefusedSince,
			})
		}
	}
	return out, nil
}
