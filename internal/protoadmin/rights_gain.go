package protoadmin

// rights_gain.go is the confirmation a gain in rights takes when a domain
// operator had access to the account (re #634). The operator may know its
// password and have set up ways in that outlast the gain, and the account
// does not tell them apart from what its owner set up. The super-admin is
// shown what the reset removes and confirms it with a new password.

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/store"
)

// resetAccessRequest confirms an access reset.
type resetAccessRequest struct {
	NewPassword string `json:"new_password"`
}

// removedAccess is one kind of thing an access reset removes.
type removedAccess struct {
	Kind  string   `json:"kind"`
	Count int      `json:"count"`
	Names []string `json:"names,omitempty"`
}

type problemFunc = func(http.ResponseWriter, *http.Request)

// prepareAccessReset turns p into the account as the confirmed reset leaves
// it and what it removes, for the audit record. Without a confirmation it
// returns the refusal that lists what the reset removes and keeps. An admin
// account needs a second factor afterwards: provider links do not survive
// the reset, so the TOTP enrolment stays and the super-admin is told.
func (s *Server) prepareAccessReset(ctx context.Context, p *store.Principal, confirm *resetAccessRequest) ([]removedAccess, problemFunc, error) {
	if !p.Flags.Has(store.PrincipalFlagTOTPEnabled) {
		target := p.ID
		return nil, func(w http.ResponseWriter, r *http.Request) {
			writeAdminGrantProblemTOTPEnrollmentRequired(w, r, target)
		}, nil
	}
	removes, err := accessInventory(ctx, s.store.Meta(), *p)
	if err != nil {
		return nil, nil, err
	}
	if confirm == nil {
		return nil, func(w http.ResponseWriter, r *http.Request) {
			writeProblemWithExtras(w, r, http.StatusConflict, "access_reset_required",
				"a domain operator had access to this account",
				"Repeat the request with reset_access.new_password to remove what the operator may have set up; the account then signs in with that password. "+
					"The second factor (TOTP) stays, and whoever enrolled it holds its secret: if that may be the operator, set a password, remove TOTP with it and have the person enrol their own first.",
				map[string]any{"removes": removes, "keeps": []removedAccess{{Kind: "second_factor", Count: 1}}})
		}, nil
	}
	if len(confirm.NewPassword) < directory.MinPasswordLength {
		return nil, func(w http.ResponseWriter, r *http.Request) {
			writeProblem(w, r, http.StatusBadRequest, "validation_failed",
				"reset_access.new_password is too short", "")
		}, nil
	}
	hash, err := directory.HashPassword(rand.Reader, confirm.NewPassword)
	if err != nil {
		return nil, nil, fmt.Errorf("hash password: %w", err)
	}
	p.PasswordHash = hash
	p.Flags &^= store.PrincipalFlagOperatorAccess
	return removes, nil, nil
}

// auditAccessReset records what a gain in rights of pid removed.
func (s *Server) auditAccessReset(ctx context.Context, pid store.PrincipalID, removed []removedAccess) {
	s.appendAudit(ctx, "principal.access_reset", fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", removedMetadata(removed))
}

// removedMetadata is removed as audit metadata: per kind the count and the
// names.
func removedMetadata(removed []removedAccess) map[string]string {
	meta := make(map[string]string, len(removed))
	for _, item := range removed {
		v := strconv.Itoa(item.Count)
		if len(item.Names) > 0 {
			v += ": " + strings.Join(item.Names, ", ")
		}
		meta[item.Kind] = v
	}
	return meta
}

// AccessResetRecord is the audit metadata of an access reset of p, taken
// before the reset, for a reset made outside the server.
func AccessResetRecord(ctx context.Context, meta store.Metadata, p store.Principal) (map[string]string, error) {
	removed, err := accessInventory(ctx, meta, p)
	if err != nil {
		return nil, err
	}
	return removedMetadata(removed), nil
}

// accessInventory lists what Metadata.GainRights removes with ResetAccess
// from the account p and its sub-accounts.
func accessInventory(ctx context.Context, meta store.Metadata, p store.Principal) ([]removedAccess, error) {
	subs, err := meta.ListSubPrincipals(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	accounts := append([]store.Principal{p}, subs...)
	own := make(map[store.PrincipalID]bool, len(accounts))
	for _, a := range accounts {
		own[a.ID] = true
	}
	found := map[string]*removedAccess{}
	var order []string
	add := func(kind string, n int, names ...string) {
		if n == 0 {
			return
		}
		item, ok := found[kind]
		if !ok {
			item = &removedAccess{Kind: kind}
			found[kind] = item
			order = append(order, kind)
		}
		item.Count += n
		item.Names = append(item.Names, names...)
	}
	if p.PasswordHash != "" {
		add("password", 1)
	}
	keys, err := meta.ListAPIKeysByPrincipal(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		add("api_keys", 1, k.Name)
	}
	for _, a := range accounts {
		links, err := meta.ListOIDCLinksByPrincipal(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, l := range links {
			add("provider_links", 1, strings.TrimSpace(l.ProviderName+" "+l.EmailAtProvider))
		}
		boxes, err := meta.ListMailboxes(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, mb := range boxes {
			grants, err := meta.ListGrantsOnResource(ctx, store.GrantResourceMailbox, strconv.FormatUint(uint64(mb.ID), 10))
			if err != nil {
				return nil, err
			}
			for _, g := range grants {
				if g.SubjectKind != store.GrantSubjectPrincipal || !own[store.PrincipalID(g.SubjectID)] {
					add("mailbox_shares", 1, mb.Name)
				}
			}
		}
		pushes, err := meta.ListPushSubscriptionsByPrincipal(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		add("push_subscriptions", len(pushes))
		identities, err := meta.ListJMAPIdentities(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, id := range identities {
			if len(id.BccJSON)+len(id.ReplyToJSON) > 0 {
				add("identity_copies", 1, id.Email)
			}
			sub, err := meta.GetIdentitySubmission(ctx, id.ID)
			if err == nil {
				add("external_submission", 1, sub.SubmitHost)
			}
		}
		imports, err := meta.ListIMAPImportAccountsByPrincipal(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, im := range imports {
			if im.State != store.IMAPImportAccountStateDisabled && im.State != store.IMAPImportAccountStateMigrated {
				add("imap_imports", 1, im.Host)
			}
		}
		calendars, err := meta.ListCalendarGrants(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range calendars {
			add("calendar_connections", 1, c.Provider)
		}
		shares, err := meta.ListFileSharesByPrincipal(ctx, a.ID, store.FileShareListFilter{})
		if err != nil {
			return nil, err
		}
		for _, sh := range shares {
			if sh.State != store.FileShareStateRevoked {
				add("file_shares", 1, sh.Filename)
			}
		}
		for _, owner := range []string{strconv.FormatUint(uint64(a.ID), 10), a.CanonicalEmail} {
			hooks, err := meta.ListWebhooks(ctx, store.WebhookOwnerPrincipal, owner)
			if err != nil {
				return nil, err
			}
			for _, h := range hooks {
				add("webhooks", 1, h.TargetURL)
			}
		}
		rules, err := meta.ListManagedRules(ctx, a.ID, store.ManagedRuleFilter{})
		if err != nil {
			return nil, err
		}
		for _, rule := range rules {
			for _, action := range rule.Actions {
				if action.Kind == "forward" && rule.Enabled {
					add("forwarding_rules", 1, rule.Name)
					break
				}
			}
		}
		script, err := meta.GetSieveScript(ctx, a.ID)
		if err != nil {
			return nil, err
		}
		if lower := strings.ToLower(script); strings.Contains(lower, "redirect") || strings.Contains(lower, "notify") {
			add("forwarding_script", 1)
		}
	}
	out := make([]removedAccess, 0, len(order))
	for _, kind := range order {
		out = append(out, *found[kind])
	}
	return out, nil
}
