package directoryoidc

// secondfactor.go implements the "counts as second factor" side of the
// relying party (REQ-AUTH-44, REQ-AUTH-74): the per-provider setting, the
// ID-token checks that let a sign-in start elevated, and the step-up flow
// that confirms an existing session at the provider.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// DefaultSecondFactorAMR is the `amr` value that counts when a provider
// is marked as a second factor without naming values: "phr", a
// phishing-resistant authentication such as a passkey.
const DefaultSecondFactorAMR = "phr"

const (
	// signInElevationMaxAge is the oldest auth_time with which a sign-in
	// starts elevated.
	signInElevationMaxAge = 5 * time.Minute
	// authTimeSkew is the clock difference between provider and server
	// that an auth_time comparison tolerates. It also covers the
	// truncation of auth_time to whole seconds.
	authTimeSkew = 30 * time.Second
	// stepUpStatePrefix marks the state of a step-up flow, so the shared
	// callback recognises it even after the pending entry has expired.
	// Random tokens are base64url and contain no '.'.
	stepUpStatePrefix = "su."
	// The second part of the prefix records the hand-back mode, which the
	// callback page needs even when the flow can no longer be looked up.
	stepUpPopupPrefix    = stepUpStatePrefix + "p."
	stepUpRedirectPrefix = stepUpStatePrefix + "r."

	maxSecondFactorAMRValues = 16
	maxSecondFactorAMRLen    = 64
)

// ErrInvalidAMR is returned for a malformed list of accepted amr values.
var ErrInvalidAMR = errors.New("directoryoidc: invalid amr values")

// ErrStepUpUnavailable is returned by BeginStepUp when the account cannot
// confirm at the named provider: the provider does not count as a second
// factor, or the account has no link to it.
var ErrStepUpUnavailable = errors.New("directoryoidc: step-up not available at this provider")

// StepUpReason is the closed set of causes for refusing a step-up.
type StepUpReason string

const (
	// StepUpExpired means the state is unknown, used or older than its
	// lifetime.
	StepUpExpired StepUpReason = "expired"
	// StepUpSessionMismatch means the state belongs to another session.
	StepUpSessionMismatch StepUpReason = "session_mismatch"
	// StepUpCancelled means the provider returned an error or no code.
	StepUpCancelled StepUpReason = "cancelled"
	// StepUpProviderDisabled means the provider no longer counts as a
	// second factor.
	StepUpProviderDisabled StepUpReason = "provider_disabled"
	// StepUpProviderError means the code exchange or the ID token
	// verification failed.
	StepUpProviderError StepUpReason = "provider_error"
	// StepUpWrongAccount means the confirmed subject is not linked to the
	// account of the session.
	StepUpWrongAccount StepUpReason = "wrong_account"
	// StepUpNotFresh means auth_time is missing or predates the request.
	StepUpNotFresh StepUpReason = "not_fresh"
	// StepUpWeakMethod means amr is missing or holds no accepted value.
	StepUpWeakMethod StepUpReason = "weak_method"
)

// StepUpRefusal is the error of a refused step-up.
type StepUpRefusal struct {
	Reason StepUpReason
	Err    error
}

// Error implements error.
func (e *StepUpRefusal) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("directoryoidc: step-up refused: %s: %v", e.Reason, e.Err)
	}
	return "directoryoidc: step-up refused: " + string(e.Reason)
}

// Unwrap returns the underlying cause.
func (e *StepUpRefusal) Unwrap() error { return e.Err }

// IsStepUpState reports whether state was minted by BeginStepUp.
func IsStepUpState(state string) bool { return strings.HasPrefix(state, stepUpStatePrefix) }

// NormalizeSecondFactorAMR trims and de-duplicates a list of accepted amr
// values. An empty list yields DefaultSecondFactorAMR.
func NormalizeSecondFactorAMR(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > maxSecondFactorAMRLen || strings.ContainsAny(v, ", \t\r\n") {
			return nil, fmt.Errorf("%w: each value is a non-empty token without commas or spaces", ErrInvalidAMR)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) > maxSecondFactorAMRValues {
		return nil, fmt.Errorf("%w: at most %d values", ErrInvalidAMR, maxSecondFactorAMRValues)
	}
	if len(out) == 0 {
		out = []string{DefaultSecondFactorAMR}
	}
	return out, nil
}

// SetSecondFactor sets whether sign-ins and step-ups at providerID count
// as a second factor, and with which amr values. It returns the stored
// values. Callers gate this on server:superadmin.
func (r *RP) SetSecondFactor(ctx context.Context, providerID ProviderID, enabled bool, amr []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	norm, err := NormalizeSecondFactorAMR(amr)
	if err != nil {
		return nil, err
	}
	if err := r.meta.SetOIDCProviderSecondFactor(ctx, string(providerID), enabled, norm); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: provider %s", ErrNotFound, providerID)
		}
		return nil, fmt.Errorf("directoryoidc: set second factor: %w", err)
	}
	r.logger.LogAttrs(ctx, slog.LevelInfo, "directoryoidc.provider.set_second_factor",
		slog.String("activity", observe.ActivityAudit),
		slog.String("provider", string(providerID)),
		slog.Bool("enabled", enabled),
		slog.String("amr", strings.Join(norm, ",")))
	return norm, nil
}

// SecondFactorProviders returns the providers that count as a second
// factor and that pid is linked to, ordered by name. A provider that is
// currently unavailable is included with Available false: the account
// still has that second factor.
func (r *RP) SecondFactorProviders(ctx context.Context, pid PrincipalID) ([]Provider, error) {
	links, err := r.meta.ListOIDCLinksByPrincipal(ctx, pid)
	if err != nil {
		return nil, fmt.Errorf("directoryoidc: list links: %w", err)
	}
	if len(links) == 0 {
		return nil, nil
	}
	linked := make(map[string]bool, len(links))
	for _, l := range links {
		linked[l.ProviderName] = true
	}
	all, err := r.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	var out []Provider
	for _, p := range all {
		if p.SecondFactor && linked[p.Name] {
			out = append(out, p)
		}
	}
	return out, nil
}

// amrAccepted reports whether the amr claim is an array holding at least
// one accepted value.
func amrAccepted(claims map[string]any, accepted []string) bool {
	values, ok := claims["amr"].([]any)
	if !ok {
		return false
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			continue
		}
		for _, a := range accepted {
			if s == a {
				return true
			}
		}
	}
	return false
}

// authTimeClaim returns the auth_time claim, a positive number of seconds
// since the epoch.
func authTimeClaim(claims map[string]any) (time.Time, bool) {
	f, ok := claims["auth_time"].(float64)
	if !ok || f <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// signInElevates reports whether a verified sign-in at provider starts the
// session elevated.
func signInElevates(provider store.OIDCProvider, claims map[string]any, now time.Time) bool {
	if !provider.SecondFactor || !amrAccepted(claims, provider.SecondFactorAMR) {
		return false
	}
	at, ok := authTimeClaim(claims)
	return ok && !at.Before(now.Add(-signInElevationMaxAge)) && !at.After(now.Add(authTimeSkew))
}

// StepUpStart describes the session that asks to confirm at a provider.
type StepUpStart struct {
	PrincipalID PrincipalID
	SessionID   string
	ProviderID  ProviderID
	// RedirectURL is the redirect_uri of this flow.
	RedirectURL string
	// Popup selects the hand-back mode recorded in the state. ReturnPath is
	// handed back by CompleteStepUp; the caller validates it.
	Popup      bool
	ReturnPath string
}

// StepUpFlow is what the pending entry of a step-up holds for the caller.
// It is filled only when the entry belongs to the calling session.
type StepUpFlow struct {
	ProviderID ProviderID
	ReturnPath string
}

// BeginStepUp starts a confirmation of an existing session at a provider.
// The authorization request asks for a new authentication (prompt=login,
// max_age=0) and carries its own state, nonce and PKCE verifier. The
// state is bound to the session and account that asked.
func (r *RP) BeginStepUp(ctx context.Context, s StepUpStart) (authURL, state string, err error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if s.PrincipalID == 0 || s.SessionID == "" || s.RedirectURL == "" {
		return "", "", fmt.Errorf("%w: account, session and redirect URL required", ErrInvalidState)
	}
	providers, err := r.SecondFactorProviders(ctx, s.PrincipalID)
	if err != nil {
		return "", "", err
	}
	offered := false
	for _, p := range providers {
		if p.ID == s.ProviderID {
			offered = true
		}
	}
	if !offered {
		return "", "", ErrStepUpUnavailable
	}
	prov, cfg, secret, err := r.lookupProvider(ctx, s.ProviderID)
	if err != nil {
		return "", "", err
	}
	cfg.RedirectURL = s.RedirectURL
	st, nonce, err := r.newStateAndNonce()
	if err != nil {
		return "", "", err
	}
	if s.Popup {
		st = stepUpPopupPrefix + st
	} else {
		st = stepUpRedirectPrefix + st
	}
	verifier := oauth2.GenerateVerifier()
	r.mu.Lock()
	r.gcExpiredLocked()
	r.pending[st] = pendingAuth{
		kind:             FlowKindStepUp,
		providerID:       s.ProviderID,
		principalID:      s.PrincipalID,
		sessionID:        s.SessionID,
		returnPath:       s.ReturnPath,
		nonce:            nonce,
		createdAt:        r.clk.Now(),
		redirectOverride: s.RedirectURL,
		pkceVerifier:     verifier,
	}
	r.mu.Unlock()
	authURL = oauth2Config(prov, cfg, secret).AuthCodeURL(st,
		oidc.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "login"),
		oauth2.SetAuthURLParam("max_age", "0"),
	)
	r.logger.LogAttrs(ctx, slog.LevelInfo, "directoryoidc.redirect",
		slog.String("activity", observe.ActivityAudit),
		slog.String("flow", "step-up"),
		slog.String("issuer", cfg.IssuerURL),
		slog.Uint64("principal_id", uint64(s.PrincipalID)),
	)
	return authURL, st, nil
}

// CompleteStepUp consumes the state of a step-up and reports whether the
// provider confirmed the account of the calling session. A nil error means
// that all of the following hold: the state was issued to this session and
// account and is used for the first time, the provider counts as a second
// factor, the ID token verifies, its subject is linked to the account,
// auth_time does not predate the request, and amr holds an accepted value.
// Every other outcome is a *StepUpRefusal. An empty code refuses with
// StepUpCancelled.
//
// CompleteStepUp creates no session, link or account.
func (r *RP) CompleteStepUp(ctx context.Context, state, code string, pid PrincipalID, sessionID string) (StepUpFlow, error) {
	refuse := func(reason StepUpReason, cause error) error {
		return &StepUpRefusal{Reason: reason, Err: cause}
	}
	if err := ctx.Err(); err != nil {
		return StepUpFlow{}, err
	}
	pending, err := r.takePending(state)
	if err != nil {
		return StepUpFlow{}, refuse(StepUpExpired, err)
	}
	if pending.kind != FlowKindStepUp {
		return StepUpFlow{}, refuse(StepUpExpired, ErrInvalidState)
	}
	if pid == 0 || sessionID == "" || pending.principalID != pid || pending.sessionID != sessionID {
		return StepUpFlow{ProviderID: pending.providerID}, refuse(StepUpSessionMismatch, nil)
	}
	flow := StepUpFlow{ProviderID: pending.providerID, ReturnPath: pending.returnPath}
	if code == "" {
		return flow, refuse(StepUpCancelled, nil)
	}
	sub, claims, err := r.exchangeAndVerify(ctx, pending, code)
	if err != nil {
		return flow, refuse(StepUpProviderError, err)
	}
	// Read the setting after the exchange, so that switching it off takes
	// effect on flows already under way.
	provider, err := r.meta.GetOIDCProvider(ctx, string(pending.providerID))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return flow, refuse(StepUpProviderDisabled, nil)
		}
		return flow, fmt.Errorf("directoryoidc: load provider: %w", err)
	}
	if !provider.SecondFactor {
		return flow, refuse(StepUpProviderDisabled, nil)
	}
	link, err := r.meta.LookupOIDCLink(ctx, string(pending.providerID), sub)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return flow, refuse(StepUpWrongAccount, nil)
		}
		return flow, fmt.Errorf("directoryoidc: lookup link: %w", err)
	}
	if link.PrincipalID != pid {
		return flow, refuse(StepUpWrongAccount, nil)
	}
	now := r.clk.Now()
	at, ok := authTimeClaim(claims)
	if !ok || at.Before(pending.createdAt.Add(-authTimeSkew)) || at.After(now.Add(authTimeSkew)) {
		return flow, refuse(StepUpNotFresh, nil)
	}
	if !amrAccepted(claims, provider.SecondFactorAMR) {
		return flow, refuse(StepUpWeakMethod, nil)
	}
	return flow, nil
}
