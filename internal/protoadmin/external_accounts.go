package protoadmin

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// externalAccountDTO is one entry of GET /api/v1/me/external-accounts
// (re #607). It carries no credential and no provider error.
type externalAccountDTO struct {
	Kind     store.ExternalAccountKind `json:"kind"`
	ID       string                    `json:"id"`
	Account  string                    `json:"account"`
	Auth     string                    `json:"auth"` // "oauth" | "password"
	Provider string                    `json:"provider,omitempty"`
	State    string                    `json:"state"` // "ok" | "refused"
	Since    *time.Time                `json:"since,omitempty"`
	// SubAccount names the caller's sub-account that owns the entry, and is
	// absent for the caller's own.
	SubAccount *externalSubAccountDTO `json:"sub_account,omitempty"`
}

// externalSubAccountDTO identifies a sub-account by its JMAP accountId and
// canonical address.
type externalSubAccountDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

const (
	externalAuthOAuth    = "oauth"
	externalAuthPassword = "password"
	externalStateOK      = "ok"
	externalStateRefused = "refused"
)

func (a *externalAccountDTO) refused(since time.Time) {
	a.State = externalStateRefused
	t := since.UTC()
	a.Since = &t
}

// handleListExternalAccounts handles GET /api/v1/me/external-accounts: the
// calendar grants, external SMTP submissions and IMAP imports of the caller and
// of the caller's sub-accounts, each with whether its sign-in is refused.
func (s *Server) handleListExternalAccounts(w http.ResponseWriter, r *http.Request) {
	caller, ok := principalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "authentication required", "")
		return
	}
	items, err := s.externalAccounts(r.Context(), caller.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	subs, err := s.store.Meta().ListSubPrincipals(r.Context(), caller.ID)
	if err != nil {
		s.writeStoreError(w, r, fmt.Errorf("list sub-accounts: %w", err))
		return
	}
	for _, sp := range subs {
		own, err := s.externalAccounts(r.Context(), sp.ID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		ref := &externalSubAccountDTO{
			ID:   string(protojmap.AccountIDForPrincipal(sp.ID)),
			Name: sp.CanonicalEmail,
		}
		for i := range own {
			own[i].SubAccount = ref
		}
		items = append(items, own...)
	}
	writeJSON(w, http.StatusOK, pageDTO[externalAccountDTO]{Items: items})
}

func (s *Server) externalAccounts(ctx context.Context, pid store.PrincipalID) ([]externalAccountDTO, error) {
	meta := s.store.Meta()
	items := make([]externalAccountDTO, 0)

	grants, err := meta.ListCalendarGrants(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("list calendar grants: %w", err)
	}
	for _, g := range grants {
		a := externalAccountDTO{
			Kind: store.ExternalAccountCalendar, ID: g.Provider, Account: g.AccountEmail,
			Auth: externalAuthOAuth, Provider: g.Provider, State: externalStateOK,
		}
		if calendargrant.EffectiveStatus(g) != store.CalendarGrantStatusActive {
			since := g.RefusedSince
			if since.IsZero() {
				since = g.UpdatedAt
			}
			a.refused(since)
		}
		items = append(items, a)
	}

	identities, err := meta.ListJMAPIdentities(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("list identities: %w", err)
	}
	for _, id := range identities {
		sub, err := meta.GetIdentitySubmission(ctx, id.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("get submission: %w", err)
		}
		a := externalAccountDTO{
			Kind: store.ExternalAccountSMTP, ID: id.ID, Account: sub.SubmitUsername,
			Auth: externalAuthPassword, State: externalStateOK,
		}
		if a.Account == "" {
			a.Account = id.Email
		}
		if sub.SubmitAuthMethod == "oauth2" {
			a.Auth = externalAuthOAuth
			a.Account = id.Email
			a.Provider = s.submissionProvider(sub)
		}
		if !sub.RefusedSince.IsZero() {
			a.refused(sub.RefusedSince)
		}
		items = append(items, a)
	}

	imports, err := meta.ListIMAPImportAccountsByPrincipal(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("list imap imports: %w", err)
	}
	for _, imp := range imports {
		a := externalAccountDTO{
			Kind: store.ExternalAccountIMAP, ID: imp.ID, Account: imp.Username,
			Auth: externalAuthPassword, State: externalStateOK,
		}
		if imp.AuthMethod == store.IMAPImportAuthMethodXOAuth2 {
			a.Auth = externalAuthOAuth
			a.Provider = imp.OAuthProvider
			if a.Provider == "" {
				a.Provider = imapHostProvider(imp.Host)
			}
		}
		if !imp.RefusedSince.IsZero() {
			a.refused(imp.RefusedSince)
		}
		items = append(items, a)
	}
	return items, nil
}

// submissionProvider names the configured OAuth provider whose token endpoint
// the submission uses. Among several sharing it, the one whose well-known SMTP
// host the submission dials wins.
func (s *Server) submissionProvider(sub store.IdentitySubmission) string {
	first := ""
	for _, name := range slices.Sorted(maps.Keys(s.opts.OAuthProviders)) {
		if s.opts.OAuthProviders[name].TokenURL != sub.OAuthTokenEndpoint {
			continue
		}
		if providerSMTPHost(name) == sub.SubmitHost {
			return name
		}
		if first == "" {
			first = name
		}
	}
	return first
}

// imapHostProvider names the provider of a well-known IMAP host, with the ids
// of [server.oauth_providers], for an import whose row names no consent
// provider. Other hosts yield "".
func imapHostProvider(host string) string {
	switch strings.ToLower(strings.TrimSuffix(host, ".")) {
	case "imap.gmail.com", "imap.googlemail.com":
		return "gmail"
	case "outlook.office365.com", "imap-mail.outlook.com":
		return "m365"
	}
	return ""
}
