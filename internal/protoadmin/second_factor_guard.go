package protoadmin

// second_factor_guard.go keeps two properties of the second factor
// (REQ-AUTH-44, REQ-AUTH-83):
//
//   - No change leaves an admin who has a second factor without one. Such
//     an account would sign in with its password alone and could then
//     enrol a TOTP of whoever knows that password.
//   - A change that withdraws a provider's standing ends the elevations
//     that came from that provider, and no confirmation that was under way
//     during the change grants a new one.
//
// Every such change, the admin grant and every elevation from a provider
// runs under secondFactorMu, so two changes cannot each rely on what the
// other removes.
//
// secondFactorMu is held around reading, checking and writing the store,
// and never across network or client I/O: a client that does not read its
// response must not stop the sign-ins and changes of others. Responses are
// written after the lock is released.

import (
	"context"
	"net/http"
	"strings"

	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/store"
)

// strandedAccountDTO names an account a refused change would leave without
// a second factor.
type strandedAccountDTO struct {
	ID    uint64 `json:"id"`
	Email string `json:"email"`
}

// secondFactorState is what an admin currently has to confirm with.
type secondFactorState struct {
	totp      bool
	providers []directoryoidc.Provider
}

// onlyProvider reports that a link to id is the account's one second factor.
func (st secondFactorState) onlyProvider(id string) bool {
	return !st.totp && len(st.providers) == 1 && string(st.providers[0].ID) == id
}

// onlyTOTP reports that TOTP is the account's one second factor.
func (st secondFactorState) onlyTOTP() bool { return st.totp && len(st.providers) == 0 }

// strandedBy returns p when p is an admin and loses holds for its state.
func (s *Server) strandedBy(ctx context.Context, p store.Principal, loses func(secondFactorState) bool) ([]store.Principal, error) {
	if !p.Flags.Has(store.PrincipalFlagAdmin) {
		return nil, nil
	}
	providers, err := s.secondFactorProviders(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if !loses(secondFactorState{totp: p.Flags.Has(store.PrincipalFlagTOTPEnabled), providers: providers}) {
		return nil, nil
	}
	return []store.Principal{p}, nil
}

// strandedAccount applies strandedBy to one account. An unknown account
// strands nobody; the change itself reports it.
func (s *Server) strandedAccount(pid store.PrincipalID, loses func(secondFactorState) bool) func(context.Context) ([]store.Principal, error) {
	return func(ctx context.Context) ([]store.Principal, error) {
		p, err := s.store.Meta().GetPrincipalByID(ctx, pid)
		if err != nil {
			return nil, err
		}
		return s.strandedBy(ctx, p, loses)
	}
}

// adminsRelyingOn returns the admins whose one second factor is a link to
// provider id.
func (s *Server) adminsRelyingOn(id string) func(context.Context) ([]store.Principal, error) {
	return func(ctx context.Context) ([]store.Principal, error) {
		const page = 1000
		var out []store.Principal
		after := store.PrincipalID(0)
		for {
			rows, err := s.store.Meta().ListPrincipals(ctx, after, page)
			if err != nil {
				return nil, err
			}
			for _, p := range rows {
				got, err := s.strandedBy(ctx, p, func(st secondFactorState) bool { return st.onlyProvider(id) })
				if err != nil {
					return nil, err
				}
				out = append(out, got...)
			}
			if len(rows) < page {
				return out, nil
			}
			after = rows[len(rows)-1].ID
		}
	}
}

// secondFactorChange is a change that can take a second factor away. Its
// functions run under secondFactorMu and write no response.
type secondFactorChange struct {
	// action and subject name the attempt in the audit log.
	action, subject string
	// stranded reads what the change depends on and lists the admins it
	// would leave without a second factor.
	stranded func(context.Context) ([]store.Principal, error)
	apply    func(context.Context) error
	// writeError renders an error of stranded or apply.
	writeError func(http.ResponseWriter, *http.Request, error)
}

// applySecondFactorChange runs c under secondFactorMu. A non-empty
// stranded means that nothing was changed.
func (s *Server) applySecondFactorChange(ctx context.Context, c secondFactorChange) (stranded []store.Principal, err error) {
	s.secondFactorMu.Lock()
	defer s.secondFactorMu.Unlock()
	stranded, err = c.stranded(ctx)
	if err != nil || len(stranded) > 0 {
		return stranded, err
	}
	// Counted before applying: a partly applied change counts too.
	s.secondFactorGen++
	return nil, c.apply(ctx)
}

// changeSecondFactor refuses c with 409 when it would leave an admin without
// a second factor, and applies it otherwise. It returns false after writing
// an error response.
func (s *Server) changeSecondFactor(w http.ResponseWriter, r *http.Request, c secondFactorChange) bool {
	admins, err := s.applySecondFactorChange(r.Context(), c)
	if err != nil {
		c.writeError(w, r, err)
		return false
	}
	if len(admins) == 0 {
		return true
	}
	accounts := make([]strandedAccountDTO, 0, len(admins))
	emails := make([]string, 0, len(admins))
	for _, p := range admins {
		accounts = append(accounts, strandedAccountDTO{ID: uint64(p.ID), Email: p.CanonicalEmail})
		emails = append(emails, p.CanonicalEmail)
	}
	s.appendAudit(r.Context(), c.action, c.subject, store.OutcomeFailure,
		"would leave an admin without a second factor",
		map[string]string{"accounts": strings.Join(emails, ",")})
	writeProblemWithExtras(w, r, http.StatusConflict, "admin_second_factor_required",
		"an admin would be left without a second factor",
		"Refused: "+strings.Join(emails, ", ")+" would have neither TOTP nor another provider that counts as a second factor. Enrol TOTP for the account or remove its admin role first.",
		map[string]any{"accounts": accounts})
	return false
}

// secondFactorGeneration is read before a confirmation at a provider is
// checked; the elevation is granted only while it is unchanged.
func (s *Server) secondFactorGeneration() uint64 {
	s.secondFactorMu.Lock()
	defer s.secondFactorMu.Unlock()
	return s.secondFactorGen
}
