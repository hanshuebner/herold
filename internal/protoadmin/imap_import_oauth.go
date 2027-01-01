package protoadmin

// imap_import_oauth.go implements the OAuth consent flow that repairs or sets
// up the XOAUTH2 sign-in of an IMAP import (re #602,
// REQ-IMAP-IMP-75..77).
//
//  1. POST /api/v1/me/imap-imports/{id}/oauth/start {"return_url": ...}
//     answers {"auth_url"} (or 302 without Accept: application/json).
//  2. The provider redirects to GET /api/v1/oauth/imap-import/callback. The
//     opaque state token (CSPRNG, single use, 10-minute TTL, in memory) binds
//     the redirect to the import and its owner, so the callback needs no
//     session cookie; the flow cookie of oauth_binding.go binds it to the
//     browser that started the flow.
//  3. The callback redeems the code, signs in to the upstream with the new
//     access token, stores the sealed refresh token on the existing row and
//     redirects to return_url with imap_oauth=<outcome>.
//
// The state store is per process, like that of the sibling OAuth flows.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
)

const (
	imapOAuthCallbackPath = "/api/v1/oauth/imap-import/callback"
	// imapOAuthLanding is the Suite route the callback redirects to when the
	// start request carried no return_url.
	imapOAuthLanding  = "/#/settings"
	imapOAuthStateTTL = 10 * time.Minute
	// imapOAuthUnavailable is the problem type of an import whose provider
	// has no consent client.
	imapOAuthUnavailable = "imap_oauth_consent_unavailable"
)

type imapOAuthState struct {
	// pid owns the import; starter, the owner or its parent, started the flow.
	pid       store.PrincipalID
	starter   store.PrincipalID
	accountID string
	provider  string
	verifier  string
	// binding is the secret of the starting browser's flow cookie.
	binding   string
	returnURL string
	expires   time.Time
	// stillValid is the check of flowStarter.
	stillValid func(context.Context) bool
}

// imapOAuthStates holds the pending consent flows, shared by every Server in
// the process so the callback finds a flow begun on the other listener's mux.
var imapOAuthStates struct {
	mu sync.Mutex
	m  map[string]imapOAuthState
}

func putIMAPOAuthState(tok string, st imapOAuthState, now time.Time) {
	imapOAuthStates.mu.Lock()
	defer imapOAuthStates.mu.Unlock()
	if imapOAuthStates.m == nil {
		imapOAuthStates.m = map[string]imapOAuthState{}
	}
	for k, v := range imapOAuthStates.m {
		if now.After(v.expires) {
			delete(imapOAuthStates.m, k)
		}
	}
	imapOAuthStates.m[tok] = st
}

// takeIMAPOAuthState consumes the flow of tok when it is current and bound
// reports that the caller is the browser that started it. A caller that is not
// leaves the flow in place.
func takeIMAPOAuthState(tok string, now time.Time, bound func(secret string) bool) (imapOAuthState, bool) {
	imapOAuthStates.mu.Lock()
	defer imapOAuthStates.mu.Unlock()
	st, ok := imapOAuthStates.m[tok]
	if !ok || now.After(st.expires) || !bound(st.binding) {
		return imapOAuthState{}, false
	}
	delete(imapOAuthStates.m, tok)
	return st, true
}

type imapOAuthStartRequest struct {
	ReturnURL string `json:"return_url,omitempty"`
}

// handleIMAPImportOAuthStart implements
// POST /api/v1/me/imap-imports/{id}/oauth/start.
func (s *Server) handleIMAPImportOAuthStart(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	id := r.PathValue("id")
	account, err := s.store.Meta().GetIMAPImportAccount(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProblem(w, r, http.StatusNotFound, "not_found", "imap import account not found", id)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if !s.requireOwnerOrParent(w, r, caller, account.PrincipalID) {
		return
	}
	var req imapOAuthStartRequest
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}
	if req.ReturnURL != "" && !safeReturnURL(req.ReturnURL) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "return_url must be a same-origin path", "")
		return
	}
	name, prov, ok := s.imapConsentProvider(account)
	if !ok {
		writeProblem(w, r, http.StatusConflict, imapOAuthUnavailable,
			"no OAuth consent client is configured for this import", "")
		return
	}
	if len(s.opts.IMAPImportDataKey) == 0 {
		writeProblem(w, r, http.StatusServiceUnavailable, "not_configured",
			"IMAP import credential sealing not configured on this server; set [server.secrets].data_key_ref", "")
		return
	}
	if secret, serr := sysconfig.ResolveSecret(prov.ClientSecretRef); serr != nil || secret == "" {
		writeProblem(w, r, http.StatusConflict, imapOAuthUnavailable,
			fmt.Sprintf("the client secret of [imap_import.oauth.%s] is not available", name), "")
		return
	}
	authURL, err := url.Parse(prov.AuthURL)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "configured auth_url is invalid", "")
		return
	}
	verifier, challenge, err := generatePKCE()
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to generate PKCE", "")
		return
	}
	stateTok, err := newOAuthStateToken()
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to generate state token", "")
		return
	}
	binding, err := s.setOAuthBindingCookie(w, stateTok, imapOAuthCallbackPath, imapOAuthStateTTL)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to generate state token", "")
		return
	}
	now := s.clk.Now()
	putIMAPOAuthState(stateTok, imapOAuthState{
		pid: account.PrincipalID, starter: caller.ID, accountID: account.ID, provider: name,
		verifier: verifier, binding: binding, returnURL: req.ReturnURL, expires: now.Add(imapOAuthStateTTL),
		stillValid: s.flowStarter(r),
	}, now)

	q := authURL.Query()
	q.Set("client_id", prov.ClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", s.ownOrigin(r)+imapOAuthCallbackPath)
	q.Set("scope", strings.Join(prov.Scopes, " "))
	q.Set("state", stateTok)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	for k, v := range providerDefaultAuthParams(name) {
		q.Set(k, v)
	}
	for k, v := range prov.ExtraAuthParams {
		q.Set(k, v)
	}
	authURL.RawQuery = q.Encode()

	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(struct {
			AuthURL string `json:"auth_url"`
		}{AuthURL: authURL.String()})
		return
	}
	http.Redirect(w, r, authURL.String(), http.StatusFound)
}

func (s *Server) imapConsentProvider(a store.IMAPImportAccount) (string, sysconfig.IMAPImportOAuthProvider, bool) {
	name, ok := s.opts.IMAPImport.ConsentProviderFor(a.OAuthProvider, a.Host,
		a.AuthMethod == store.IMAPImportAuthMethodXOAuth2)
	if !ok {
		return "", sysconfig.IMAPImportOAuthProvider{}, false
	}
	return name, s.opts.IMAPImport.OAuth[name], true
}

// handleIMAPImportOAuthCallback is the provider's redirect target. It is
// unauthenticated: the state token alone binds the flow to the import and the
// principal that started it.
func (s *Server) handleIMAPImportOAuthCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	st, ok := takeIMAPOAuthState(state, s.clk.Now(), func(secret string) bool {
		return s.oauthBindingMatches(r, state, secret)
	})
	if !ok {
		http.Redirect(w, r, withOutcome(imapOAuthLanding, "imap_oauth", "expired"), http.StatusFound)
		return
	}
	s.clearOAuthBindingCookie(w, state, imapOAuthCallbackPath)
	returnURL := st.returnURL
	if returnURL == "" {
		returnURL = imapOAuthLanding
	}
	redirect := func(outcome string) {
		http.Redirect(w, r, withOutcome(returnURL, "imap_oauth", outcome), http.StatusFound)
	}
	subject := "imap_import:" + st.accountID
	auditCtx := withAuditActor(r.Context(), st.starter)
	fail := func(outcome, reason string) {
		s.appendAudit(auditCtx, "imap_import.oauth", subject, store.OutcomeFailure, reason,
			map[string]string{"provider": st.provider, "principal_id": fmt.Sprint(uint64(st.pid))})
		redirect(outcome)
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			fail("cancelled", "consent declined")
		} else {
			fail("failed", "provider reported an authorisation error")
		}
		return
	}
	code := q.Get("code")
	if code == "" {
		fail("cancelled", "callback carried no code")
		return
	}
	account, err := s.store.Meta().GetIMAPImportAccount(r.Context(), st.accountID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && account.PrincipalID != st.pid) {
		fail("removed", "import no longer exists")
		return
	}
	if err != nil {
		fail("failed", "reading the import failed")
		return
	}
	prov, ok := s.opts.IMAPImport.OAuth[st.provider]
	if !ok || !prov.ConsentAvailable() || len(s.opts.IMAPImportDataKey) == 0 || s.opts.IMAPImportOAuthProbe == nil {
		fail("failed", "provider is no longer configured")
		return
	}
	clientSecret, err := sysconfig.ResolveSecret(prov.ClientSecretRef)
	if err != nil {
		fail("failed", "client secret is not available")
		return
	}
	httpClient := &http.Client{Timeout: 30 * time.Second}
	tr, err := exchangeCode(r.Context(), httpClient, prov.TokenEndpoint,
		prov.ClientID, clientSecret, code, st.verifier, s.ownOrigin(r)+imapOAuthCallbackPath)
	if err != nil {
		// The provider's answer body stays out of the log.
		status := 0
		var te *tokenEndpointError
		if errors.As(err, &te) {
			status = te.status
		}
		s.loggerFrom(r.Context()).Warn("protoadmin.imap_oauth.exchange_failed",
			"activity", observe.ActivityAudit, "provider", st.provider,
			"account_id", st.accountID, "status", status)
		fail("failed", "token exchange failed")
		return
	}
	if tr.RefreshToken == "" {
		fail("no_refresh_token", "provider returned no refresh token")
		return
	}
	if refused, err := s.opts.IMAPImportOAuthProbe(r.Context(), account, tr.AccessToken); err != nil {
		if refused {
			fail("signin_refused", "upstream refused the consented account for the import's user name")
		} else {
			s.loggerFrom(r.Context()).Warn("protoadmin.imap_oauth.probe_failed",
				"activity", observe.ActivityAudit, "account_id", st.accountID,
				"host", account.Host)
			fail("server_unreachable", "probe sign-in failed")
		}
		return
	}
	sealed, err := secrets.Seal(s.opts.IMAPImportDataKey, []byte(tr.RefreshToken))
	if err != nil {
		fail("failed", "sealing the refresh token failed")
		return
	}
	if !st.stillValid(r.Context()) {
		fail("expired", flowEndedReason)
		return
	}
	if err := s.store.Meta().SetIMAPImportOAuthCredential(r.Context(), st.pid, st.accountID, st.provider, sealed); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail("removed", "import no longer exists")
			return
		}
		s.loggerFrom(r.Context()).Error("protoadmin.imap_oauth.persist_failed",
			"activity", observe.ActivityInternal, "account_id", st.accountID, "err", err)
		fail("failed", "storing the credential failed")
		return
	}
	if _, err := s.store.Meta().IncrementJMAPState(r.Context(), st.pid, store.JMAPStateKindIMAPImport); err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.imap_oauth.state_bump_failed",
			"activity", observe.ActivityInternal, "account_id", st.accountID, "err", err)
	}
	s.appendAudit(auditCtx, "imap_import.oauth", subject, store.OutcomeSuccess, "",
		map[string]string{"provider": st.provider, "principal_id": fmt.Sprint(uint64(st.pid))})
	redirect("connected")
}
