package protoadmin

// calendar_grants.go implements the per-principal Google Calendar grant
// (issue #574): the admin-configured OAuth client row, the consent flow
// (authorization code + PKCE, offline access), grant listing and revocation,
// and the endpoint that adds an invitation to the user's Google calendar
// through the calendar plugin.
//
// Consent flow:
//  1. POST /api/v1/principals/{pid}/calendar-grants/google/begin returns
//     {redirect_url}; the Suite navigates the browser there.
//  2. Google redirects to GET /api/v1/calendar-grants/google/callback. The
//     opaque state token (CSPRNG, single use, 10-minute TTL, in memory) binds
//     the redirect to the principal that started the flow, so the callback
//     needs no session cookie (SameSite cookies are absent on that
//     cross-site navigation).
//  3. The callback redeems the code, seals the refresh token with
//     internal/secrets and redirects back into the Suite with the outcome in
//     the calendar_grant parameter.
//
// The state store is per process; a multi-instance deployment needs sticky
// routing for the callback, the same limitation as the external-submission
// OAuth flow.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/jscalendar"
	"github.com/hanshuebner/herold/internal/store"
)

// CalendarPlugin is the typed handle of the running calendar plugin. The
// concrete implementation is *plugin.CalendarClient.
type CalendarPlugin interface {
	UpsertEvent(ctx context.Context, in plugin.CalendarUpsertEventParams) (plugin.CalendarUpsertEventResult, error)
	DeleteEvent(ctx context.Context, in plugin.CalendarDeleteEventParams) error
}

// CalendarGrantOptions wires the Google Calendar grant endpoints. A nil
// Service answers them with 503 calendar_not_configured.
type CalendarGrantOptions struct {
	// Service seals secrets and mints access tokens; its DataKey is the
	// deployment AEAD key.
	Service *calendargrant.Service
	// Plugin is the calendar plugin. Nil leaves the events endpoint at 503.
	Plugin CalendarPlugin
	// CalendarID is the remote calendar events are written to; empty means
	// "primary".
	CalendarID string
	// Changed, when set, is called after a grant or the enabled flag of an
	// imported calendar changed, so the import worker runs at once.
	Changed func(pid store.PrincipalID)
}

const (
	// calendarGrantCallbackPath is the fixed redirect_uri registered at the
	// provider.
	calendarGrantCallbackPath = "/api/v1/calendar-grants/google/callback"
	// calendarGrantStateTTL bounds a pending consent flow.
	calendarGrantStateTTL = 10 * time.Minute
	// calendarGrantLanding is where the callback sends the browser when the
	// begin request carried no return_url.
	calendarGrantLanding = "/#/settings"
	// defaultGoogleCalendarScope is the scope stored when the admin omits one.
	defaultGoogleCalendarScope = "openid email https://www.googleapis.com/auth/calendar.events " +
		calendargrant.ScopeCalendarList
)

// consentScope returns the scope string of the authorize request: the client
// row's stored scopes plus "openid", "email" and the calendar list scope,
// deduplicated, in first-seen order. The ID token the first two yield carries
// the account address the grant stores; the third lets the grant list the
// account's calendars.
func consentScope(stored string) string {
	seen := map[string]bool{}
	var out []string
	for _, sc := range append(strings.Fields(stored), "openid", "email", calendargrant.ScopeCalendarList) {
		if !seen[sc] {
			seen[sc] = true
			out = append(out, sc)
		}
	}
	return strings.Join(out, " ")
}

type calendarGrantState struct {
	pid       store.PrincipalID
	verifier  string
	returnURL string
	expires   time.Time
	// stillValid is the check of flowStarter.
	stillValid func(context.Context) bool
}

// calendarStates holds the pending consent flows. Protected by mu.
type calendarStates struct {
	mu sync.Mutex
	m  map[string]calendarGrantState
}

func (c *calendarStates) put(tok string, st calendarGrantState, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]calendarGrantState{}
	}
	for k, v := range c.m {
		if now.After(v.expires) {
			delete(c.m, k)
		}
	}
	c.m[tok] = st
}

func (c *calendarStates) take(tok string, now time.Time) (calendarGrantState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.m[tok]
	delete(c.m, tok)
	if !ok || now.After(st.expires) {
		return calendarGrantState{}, false
	}
	return st, true
}

// calendarStatesRegistry is shared by every Server in the process, so the
// callback finds a flow begun on the other listener's mux.
var calendarStatesRegistry calendarStates

func (s *Server) calendarService(w http.ResponseWriter, r *http.Request) *calendargrant.Service {
	svc := s.opts.CalendarGrants.Service
	if svc == nil || len(svc.DataKey) == 0 {
		writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
			"calendar grants are not configured on this server", "")
		return nil
	}
	return svc
}

// requireCalendarConfigured writes 503 calendar_not_configured and returns
// false unless the grant service, the calendar plugin and the Google OAuth
// client row are all present.
func (s *Server) requireCalendarConfigured(w http.ResponseWriter, r *http.Request) bool {
	if s.calendarService(w, r) == nil {
		return false
	}
	if s.opts.CalendarGrants.Plugin == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
			"no calendar plugin is configured", "")
		return false
	}
	if _, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), store.CalendarProviderGoogle); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
				"no Google Calendar OAuth client is configured", "")
			return false
		}
		s.writeStoreError(w, r, err)
		return false
	}
	return true
}

// ---- admin: OAuth client row ----

type calendarOAuthClientDTO struct {
	Provider  string    `json:"provider"`
	ClientID  string    `json:"client_id"`
	AuthURL   string    `json:"auth_url"`
	TokenURL  string    `json:"token_url"`
	RevokeURL string    `json:"revoke_url,omitempty"`
	Scope     string    `json:"scope"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func toCalendarOAuthClientDTO(c store.CalendarOAuthClient) calendarOAuthClientDTO {
	return calendarOAuthClientDTO{
		Provider: c.Provider, ClientID: c.ClientID, AuthURL: c.AuthURL,
		TokenURL: c.TokenURL, RevokeURL: c.RevokeURL, Scope: c.Scope,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

type putCalendarOAuthClientRequest struct {
	Provider     string `json:"provider,omitempty"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AuthURL      string `json:"auth_url"`
	TokenURL     string `json:"token_url"`
	RevokeURL    string `json:"revoke_url,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// handleListCalendarOAuthClients lists the configured provider rows. Secret
// material is never serialised.
func (s *Server) handleListCalendarOAuthClients(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	items := []calendarOAuthClientDTO{}
	c, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), store.CalendarProviderGoogle)
	switch {
	case err == nil:
		items = append(items, toCalendarOAuthClientDTO(c))
	case errors.Is(err, store.ErrNotFound):
	default:
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pageDTO[calendarOAuthClientDTO]{Items: items, Next: nil})
}

func (s *Server) handleGetCalendarOAuthClient(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireAdmin(w, r, caller) {
		return
	}
	provider := r.PathValue("provider")
	c, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), provider)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toCalendarOAuthClientDTO(c))
}

// handleCreateCalendarOAuthClient stores (or replaces) the provider's OAuth
// client. The client secret is sealed before it reaches the store. The row is
// deployment-wide, so it requires server:superadmin like an OIDC provider.
func (s *Server) handleCreateCalendarOAuthClient(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireSuperAdmin(w, r, caller) {
		return
	}
	svc := s.calendarService(w, r)
	if svc == nil {
		return
	}
	var req putCalendarOAuthClientRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Provider == "" {
		req.Provider = store.CalendarProviderGoogle
	}
	if req.Provider != store.CalendarProviderGoogle {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"provider must be \"google\"", "")
		return
	}
	if req.ClientID == "" || req.ClientSecret == "" || !validHTTPURL(req.AuthURL) || !validHTTPURL(req.TokenURL) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"client_id, client_secret, auth_url and token_url are required (URLs must be http or https)", "")
		return
	}
	if req.RevokeURL != "" && !validHTTPURL(req.RevokeURL) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "revoke_url must be an http or https URL", "")
		return
	}
	if req.Scope == "" {
		req.Scope = defaultGoogleCalendarScope
	}
	sealed, err := svc.SealSecret(req.ClientSecret)
	if err != nil {
		s.loggerFrom(r.Context()).Error("protoadmin.calendar_client.seal_failed",
			"activity", observe.ActivityInternal, "err", err)
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to seal client secret", "")
		return
	}
	_, getErr := s.store.Meta().GetCalendarOAuthClient(r.Context(), req.Provider)
	existed := getErr == nil
	if err := s.store.Meta().UpsertCalendarOAuthClient(r.Context(), store.CalendarOAuthClient{
		Provider: req.Provider, ClientID: req.ClientID, ClientSecretSealed: sealed,
		AuthURL: req.AuthURL, TokenURL: req.TokenURL, RevokeURL: req.RevokeURL, Scope: req.Scope,
	}); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	got, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), req.Provider)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.oauth_client.put",
		"calendar_oauth_client:"+req.Provider, store.OutcomeSuccess, "", nil)
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	} else {
		w.Header().Set("Location", "/api/v1/calendar/oauth-clients/"+req.Provider)
	}
	writeJSON(w, status, toCalendarOAuthClientDTO(got))
}

func (s *Server) handleDeleteCalendarOAuthClient(w http.ResponseWriter, r *http.Request) {
	caller, _ := principalFrom(r.Context())
	if !requireSuperAdmin(w, r, caller) {
		return
	}
	provider := r.PathValue("provider")
	if err := s.store.Meta().DeleteCalendarOAuthClient(r.Context(), provider); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.oauth_client.delete",
		"calendar_oauth_client:"+provider, store.OutcomeSuccess, "", nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- per-principal grants ----

type calendarGrantDTO struct {
	Provider string `json:"provider"`
	Status   string `json:"status"`
	// AccountEmail is the address of the connected provider account.
	AccountEmail string    `json:"account_email,omitempty"`
	ConnectedAt  time.Time `json:"connected_at"`
	// LastError is the last import failure that concerns the grant as a
	// whole.
	LastError string `json:"last_error,omitempty"`
	// Calendars are the grant's imported calendars, enabled and disabled.
	Calendars []importedCalendarDTO `json:"calendars"`
}

// importedCalendarDTO is one calendar imported through a grant.
type importedCalendarDTO struct {
	// ID is the JMAP Calendar id.
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Color *string `json:"color,omitempty"`
	// Enabled reports whether the import of this calendar is switched on.
	Enabled    bool       `json:"enabled"`
	LastSyncAt *time.Time `json:"last_sync_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
}

// toImportedCalendarDTO renders c, whose Import is non-nil.
func toImportedCalendarDTO(c store.Calendar) importedCalendarDTO {
	dto := importedCalendarDTO{
		ID: strconv.FormatUint(uint64(c.ID), 10), Name: c.Name, Color: c.Color,
		Enabled: c.Import.Enabled, LastError: c.Import.LastError,
	}
	if !c.Import.LastSyncAt.IsZero() {
		at := c.Import.LastSyncAt
		dto.LastSyncAt = &at
	}
	return dto
}

func (s *Server) handleListCalendarGrants(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	rows, err := s.store.Meta().ListCalendarGrants(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// Without a grant the list doubles as the Suite's capability probe: it
	// answers 503 calendar_not_configured until the server can run the
	// consent flow and add events. A grant is always listed, so its
	// last_error reaches the user and it can be disconnected.
	if len(rows) == 0 && !s.requireCalendarConfigured(w, r) {
		return
	}
	out := make([]calendarGrantDTO, 0, len(rows))
	for _, g := range rows {
		imported, err := s.store.Meta().ListImportedCalendars(r.Context(), pid, g.Provider)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		calendars := make([]importedCalendarDTO, 0, len(imported))
		for _, c := range imported {
			calendars = append(calendars, toImportedCalendarDTO(c))
		}
		out = append(out, calendarGrantDTO{
			Provider: g.Provider, Status: calendargrant.EffectiveStatus(g),
			AccountEmail: g.AccountEmail, ConnectedAt: g.ConnectedAt, LastError: g.LastError, Calendars: calendars,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type beginCalendarGrantRequest struct {
	// ReturnURL is a same-origin path (for example "/#/settings") the
	// callback redirects to; absent means calendarGrantLanding.
	ReturnURL string `json:"return_url,omitempty"`
}

type beginCalendarGrantResponse struct {
	RedirectURL string `json:"redirect_url"`
}

// safeReturnURL accepts only a same-origin absolute path.
func safeReturnURL(raw string) bool {
	return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.Contains(raw, "\\") &&
		strings.IndexFunc(raw, unicode.IsControl) < 0
}

func (s *Server) handleBeginCalendarGrant(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	// The grant attaches the Google account that signs in to pid, so only
	// the principal itself may start the flow.
	if !requireSelfOnly(w, r, caller, pid) {
		return
	}
	if !s.requireNotSubPrincipal(w, r, pid) {
		return
	}
	if r.PathValue("provider") != store.CalendarProviderGoogle {
		writeProblem(w, r, http.StatusNotFound, "not_found", "unknown calendar provider", "")
		return
	}
	if s.calendarService(w, r) == nil {
		return
	}
	var req beginCalendarGrantRequest
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}
	if req.ReturnURL != "" && !safeReturnURL(req.ReturnURL) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "return_url must be a same-origin path", "")
		return
	}
	client, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), store.CalendarProviderGoogle)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
				"no Google Calendar OAuth client is configured", "")
			return
		}
		s.writeStoreError(w, r, err)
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
	now := s.clk.Now()
	calendarStatesRegistry.put(stateTok, calendarGrantState{
		pid: pid, verifier: verifier, returnURL: req.ReturnURL, expires: now.Add(calendarGrantStateTTL),
		stillValid: s.flowStarter(r),
	}, now)

	authURL, err := url.Parse(client.AuthURL)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "configured auth_url is invalid", "")
		return
	}
	q := authURL.Query()
	q.Set("client_id", client.ClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", s.ownOrigin(r)+calendarGrantCallbackPath)
	q.Set("scope", consentScope(client.Scope))
	q.Set("state", stateTok)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	authURL.RawQuery = q.Encode()
	writeJSON(w, http.StatusOK, beginCalendarGrantResponse{RedirectURL: authURL.String()})
}

// calendarLanding builds the Suite redirect carrying the outcome.
func calendarLanding(returnURL, outcome string) string {
	if returnURL == "" {
		returnURL = calendarGrantLanding
	}
	return withOutcome(returnURL, "calendar_grant", outcome)
}

// withOutcome appends param=outcome to the query of returnURL, or to the query
// inside its fragment for a hash route.
func withOutcome(returnURL, param, outcome string) string {
	sep := "?"
	if hash := strings.IndexByte(returnURL, '#'); hash >= 0 {
		if strings.Contains(returnURL[hash:], "?") {
			sep = "&"
		}
	} else if strings.Contains(returnURL, "?") {
		sep = "&"
	}
	return returnURL + sep + param + "=" + url.QueryEscape(outcome)
}

// handleCalendarGrantCallback is the provider's redirect target. It is
// unauthenticated: the state token alone binds the flow to the principal that
// began it.
func (s *Server) handleCalendarGrantCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	st, ok := calendarStatesRegistry.take(q.Get("state"), s.clk.Now())
	if !ok {
		http.Redirect(w, r, calendarLanding("", "expired"), http.StatusFound)
		return
	}
	redirect := func(outcome string) {
		http.Redirect(w, r, calendarLanding(st.returnURL, outcome), http.StatusFound)
	}
	subject := fmt.Sprintf("principal:%d", st.pid)
	svc := s.opts.CalendarGrants.Service
	if svc == nil || len(svc.DataKey) == 0 {
		redirect("failed")
		return
	}
	code := q.Get("code")
	if code == "" {
		redirect("cancelled")
		return
	}
	client, err := s.store.Meta().GetCalendarOAuthClient(r.Context(), store.CalendarProviderGoogle)
	if err != nil {
		redirect("failed")
		return
	}
	tr, err := svc.ExchangeCode(r.Context(), client, code, st.verifier, s.ownOrigin(r)+calendarGrantCallbackPath)
	if err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_grant.exchange_failed",
			"activity", observe.ActivityAudit, "principal_id", uint64(st.pid), "err", err)
		s.appendAudit(r.Context(), "calendar.grant.create", subject, store.OutcomeFailure, "token exchange failed", nil)
		redirect("failed")
		return
	}
	if tr.RefreshToken == "" {
		s.appendAudit(r.Context(), "calendar.grant.create", subject, store.OutcomeFailure, "provider returned no refresh token", nil)
		redirect("no_refresh_token")
		return
	}
	email, err := calendargrant.EmailFromIDToken(tr.IDToken)
	if err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_grant.no_account_email",
			"activity", observe.ActivityAudit, "principal_id", uint64(st.pid), "err", err)
		s.appendAudit(r.Context(), "calendar.grant.create", subject, store.OutcomeFailure, "token response carries no account email", nil)
		redirect("no_account_email")
		return
	}
	sealed, err := svc.SealSecret(tr.RefreshToken)
	if err != nil {
		redirect("failed")
		return
	}
	// An omitted scope in the token response means the requested one was
	// granted (RFC 6749 section 5.1).
	scope := tr.Scope
	if scope == "" {
		scope = consentScope(client.Scope)
	}
	previous, previousErr := s.store.Meta().GetCalendarGrant(r.Context(), st.pid, store.CalendarProviderGoogle)
	if previousErr != nil && !errors.Is(previousErr, store.ErrNotFound) {
		s.loggerFrom(r.Context()).Error("protoadmin.calendar_grant.read_failed",
			"activity", observe.ActivityInternal, "principal_id", uint64(st.pid), "err", previousErr)
		redirect("failed")
		return
	}
	if !st.stillValid(r.Context()) {
		s.appendAudit(r.Context(), "calendar.grant.create", subject, store.OutcomeFailure, flowEndedReason, nil)
		redirect("expired")
		return
	}
	if err := s.store.Meta().UpsertCalendarGrant(r.Context(), store.CalendarGrant{
		PrincipalID: st.pid, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: sealed, Status: store.CalendarGrantStatusActive, Scope: scope,
		AccountEmail: email,
	}); err != nil {
		s.loggerFrom(r.Context()).Error("protoadmin.calendar_grant.persist_failed",
			"activity", observe.ActivityInternal, "principal_id", uint64(st.pid), "err", err)
		redirect("failed")
		return
	}
	svc.Forget(st.pid, store.CalendarProviderGoogle)
	if err := svc.SyncRefusal(r.Context(), st.pid, store.CalendarProviderGoogle); err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_grant.sync_refusal_failed",
			"activity", observe.ActivityInternal, "principal_id", uint64(st.pid), "err", err)
	}
	if previousErr == nil && previous.AccountEmail != email {
		if err := s.announceImportedCalendars(r.Context(), st.pid, store.CalendarProviderGoogle); err != nil {
			s.loggerFrom(r.Context()).Warn("protoadmin.calendar_grant.announce_failed",
				"activity", observe.ActivityInternal, "principal_id", uint64(st.pid), "err", err)
		}
	}
	s.appendAudit(r.Context(), "calendar.grant.create", subject, store.OutcomeSuccess, "", nil)
	s.calendarChanged(st.pid)
	redirect("connected")
}

// announceImportedCalendars records a change of each imported calendar of the
// grant: the account in its JMAP source property is another one.
func (s *Server) announceImportedCalendars(ctx context.Context, pid store.PrincipalID, provider string) error {
	cals, err := s.store.Meta().ListImportedCalendars(ctx, pid, provider)
	if err != nil {
		return fmt.Errorf("list imported calendars: %w", err)
	}
	for _, c := range cals {
		if err := s.store.Meta().UpdateCalendar(ctx, c); err != nil {
			return fmt.Errorf("update calendar: %w", err)
		}
		if _, err := s.store.Meta().IncrementJMAPState(ctx, pid, store.JMAPStateKindCalendar); err != nil {
			return fmt.Errorf("bump calendar state: %w", err)
		}
	}
	return nil
}

// handleDeleteCalendarGrant revokes the grant at the provider (best effort)
// and deletes the row together with its event links.
func (s *Server) handleDeleteCalendarGrant(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOrAdmin(w, r, caller, pid) {
		return
	}
	provider := r.PathValue("provider")
	if provider != store.CalendarProviderGoogle {
		writeProblem(w, r, http.StatusNotFound, "not_found", "unknown calendar provider", "")
		return
	}
	g, err := s.store.Meta().GetCalendarGrant(r.Context(), pid, provider)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if svc := s.opts.CalendarGrants.Service; svc != nil && len(svc.DataKey) > 0 {
		if client, cerr := s.store.Meta().GetCalendarOAuthClient(r.Context(), provider); cerr == nil {
			if rerr := svc.Revoke(r.Context(), g, client); rerr != nil {
				s.loggerFrom(r.Context()).Warn("protoadmin.calendar_grant.revoke_failed",
					"activity", observe.ActivityInternal, "principal_id", uint64(pid), "err", rerr)
			}
		}
	}
	if err := s.store.Meta().DeleteCalendarGrant(r.Context(), pid, provider); err != nil && !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.grant.delete", fmt.Sprintf("principal:%d", pid), store.OutcomeSuccess, "", nil)
	s.calendarChanged(pid)
	w.WriteHeader(http.StatusNoContent)
}

// calendarChanged reports a change of pid's grant to the import worker.
func (s *Server) calendarChanged(pid store.PrincipalID) {
	if f := s.opts.CalendarGrants.Changed; f != nil {
		f(pid)
	}
}

// ---- imported calendars ----

type patchImportedCalendarRequest struct {
	Enabled *bool `json:"enabled"`
}

// handlePatchImportedCalendar switches the import of one calendar on or off
// and answers with the calendar. Only the owning principal may do so; a
// calendar id that is not an imported calendar of that principal and provider
// answers 404.
func (s *Server) handlePatchImportedCalendar(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	if !requireSelfOnly(w, r, caller, pid) {
		return
	}
	provider := r.PathValue("provider")
	if provider != store.CalendarProviderGoogle {
		writeProblem(w, r, http.StatusNotFound, "not_found", "unknown calendar provider", "")
		return
	}
	var req patchImportedCalendarRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "enabled is required", "")
		return
	}
	notFound := func() {
		writeProblem(w, r, http.StatusNotFound, "not_found", "imported calendar not found", "")
	}
	raw, err := strconv.ParseUint(r.PathValue("calendar_id"), 10, 64)
	if err != nil || raw == 0 {
		notFound()
		return
	}
	id := store.CalendarID(raw)
	cal, err := s.store.Meta().GetCalendar(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			notFound()
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if cal.PrincipalID != pid || cal.Import == nil || cal.Import.Provider != provider {
		notFound()
		return
	}
	if err := s.store.Meta().SetImportedCalendarEnabled(r.Context(), id, *req.Enabled); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.import.set_enabled", fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", map[string]string{
			"provider": provider, "calendar_id": strconv.FormatUint(raw, 10),
			"enabled": strconv.FormatBool(*req.Enabled),
		})
	s.calendarChanged(pid)
	cal.Import.Enabled = *req.Enabled
	writeJSON(w, http.StatusOK, toImportedCalendarDTO(cal))
}

// ---- add event ----

type addCalendarEventRequest struct {
	EmailID string `json:"email_id"`
	PartID  string `json:"part_id"`
	// ResponseStatus is the user's answer to the invitation: "accepted" and
	// "tentative" write the event with that status on the account's attendee
	// entry, "declined" removes the linked copy. Omitted adds the event
	// with the link's stored status (needsAction for a new copy).
	ResponseStatus string `json:"response_status,omitempty"`
}

// Values of addCalendarEventRequest.ResponseStatus.
const (
	calendarRSVPAccepted  = "accepted"
	calendarRSVPTentative = "tentative"
	calendarRSVPDeclined  = "declined"
)

type addCalendarEventResponse struct {
	RemoteEventID string `json:"remote_event_id"`
}

func (s *Server) needsConsent(w http.ResponseWriter, r *http.Request, detail string) {
	writeProblem(w, r, http.StatusConflict, "needs_consent", "Google Calendar access needs consent", detail)
}

// handleAddCalendarEvent adds the invitation carried by (email_id, part_id) to
// the principal's Google calendar, records the UID link used by the iMIP
// worker's auto-sync and returns the remote event id. With response_status
// the account's attendee entry carries the answer and the link stores it;
// "declined" deletes the linked copy and the link instead, and answers {}
// (also when no link exists, without calling the plugin).
func (s *Server) handleAddCalendarEvent(w http.ResponseWriter, r *http.Request) {
	pid, ok := parsePID(w, r)
	if !ok {
		return
	}
	caller, _ := principalFrom(r.Context())
	// The endpoint reads the principal's mail and writes to the principal's
	// own Google account, so admins get no impersonation path.
	if !requireSelfOnly(w, r, caller, pid) {
		return
	}
	provider := r.PathValue("provider")
	if provider != store.CalendarProviderGoogle {
		writeProblem(w, r, http.StatusNotFound, "not_found", "unknown calendar provider", "")
		return
	}
	svc := s.calendarService(w, r)
	if svc == nil {
		return
	}
	cal := s.opts.CalendarGrants.Plugin
	if cal == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
			"no calendar plugin is configured", "")
		return
	}
	var req addCalendarEventRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	switch req.ResponseStatus {
	case "", calendarRSVPAccepted, calendarRSVPTentative, calendarRSVPDeclined:
	default:
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			"response_status must be accepted, tentative or declined", "")
		return
	}
	msgID, err := strconv.ParseUint(req.EmailID, 10, 64)
	partIdx, perr := strconv.Atoi(req.PartID)
	if req.EmailID == "" || err != nil || msgID == 0 || perr != nil || partIdx <= 0 {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "email_id and part_id are required", "")
		return
	}
	declining := req.ResponseStatus == calendarRSVPDeclined
	var grant store.CalendarGrant
	if !declining {
		var gok bool
		if grant, gok = s.calendarGrantWithEmail(w, r, pid, provider); !gok {
			return
		}
	}
	ics, ok := s.loadInvitationPart(w, r, pid, store.MessageID(msgID), partIdx)
	if !ok {
		return
	}
	parsed, err := jscalendar.ParseICS(strings.NewReader(ics))
	if err != nil || len(parsed.Events) == 0 || parsed.Events[0].UID == "" {
		writeProblem(w, r, http.StatusUnprocessableEntity, "invalid_invitation",
			"the part does not hold a calendar event", "")
		return
	}
	ev := parsed.Events[0]

	link, lerr := s.store.Meta().GetCalendarEventLink(r.Context(), pid, provider, ev.UID)
	if lerr != nil && !errors.Is(lerr, store.ErrNotFound) {
		s.writeStoreError(w, r, lerr)
		return
	}
	if declining {
		if lerr != nil {
			// Nothing was added to Google, so there is nothing to remove.
			writeJSON(w, http.StatusOK, struct{}{})
			return
		}
		var gok bool
		if grant, gok = s.calendarGrantWithEmail(w, r, pid, provider); !gok {
			return
		}
	}

	token, err := svc.AccessToken(r.Context(), pid, provider)
	if err != nil {
		switch {
		case errors.Is(err, imip.ErrNoCalendarGrant):
			s.needsConsent(w, r, "")
		case errors.Is(err, calendargrant.ErrNotConfigured):
			writeProblem(w, r, http.StatusServiceUnavailable, "calendar_not_configured",
				"no Google Calendar OAuth client is configured", "")
		default:
			s.loggerFrom(r.Context()).Warn("protoadmin.calendar_event.token_failed",
				"activity", observe.ActivityInternal, "principal_id", uint64(pid), "err", err)
			writeProblem(w, r, http.StatusBadGateway, "calendar_unavailable",
				"could not obtain a Google access token", "")
		}
		return
	}

	calendarID := s.opts.CalendarGrants.CalendarID
	if calendarID == "" {
		calendarID = imip.DefaultGoogleCalendarID
	}
	if declining {
		s.declineCalendarEvent(w, r, pid, provider, calendarID, token, grant.AccountEmail, link, cal, svc)
		return
	}
	status := req.ResponseStatus
	if status == "" {
		status = link.ResponseStatus
	}
	params := plugin.CalendarUpsertEventParams{
		AccessToken: token, CalendarID: calendarID, ICalUID: ev.UID,
		Sequence: ev.Sequence, ICS: ics, OwnerEmail: grant.AccountEmail,
		ResponseStatus: status, RemoteEventID: link.RemoteEventID,
	}
	res, err := cal.UpsertEvent(r.Context(), params)
	if errors.Is(err, plugin.ErrCalendarNotFound) && params.RemoteEventID != "" {
		params.RemoteEventID = ""
		res, err = cal.UpsertEvent(r.Context(), params)
	}
	if err != nil {
		s.writeCalendarPluginError(w, r, pid, provider, grant.AccountEmail, svc, err)
		return
	}
	if err := s.store.Meta().UpsertCalendarEventLink(r.Context(), store.CalendarEventLink{
		PrincipalID: pid, Provider: provider, ICalUID: ev.UID,
		RemoteEventID: res.RemoteEventID, Sequence: ev.Sequence, ResponseStatus: status,
	}); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.event.add", fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", map[string]string{"provider": provider, "email_id": req.EmailID, "email": grant.AccountEmail})
	writeJSON(w, http.StatusOK, addCalendarEventResponse{RemoteEventID: res.RemoteEventID})
}

// calendarGrantWithEmail returns the principal's grant for provider. Its
// account address names the calendar owner on the written event; a missing
// grant, or one calendargrant.EffectiveStatus reports as needs-consent for a
// missing address or scope, awaits (re-)consent. It has written the response
// when ok is false.
func (s *Server) calendarGrantWithEmail(w http.ResponseWriter, r *http.Request, pid store.PrincipalID, provider string) (store.CalendarGrant, bool) {
	grant, err := s.store.Meta().GetCalendarGrant(r.Context(), pid, provider)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.needsConsent(w, r, "")
			return store.CalendarGrant{}, false
		}
		s.writeStoreError(w, r, err)
		return store.CalendarGrant{}, false
	}
	if calendargrant.EffectiveStatus(grant) != store.CalendarGrantStatusActive {
		s.needsConsent(w, r, "")
		return store.CalendarGrant{}, false
	}
	return grant, true
}

// declineCalendarEvent deletes the linked Google copy of an invitation the
// user declined and removes the link. An event Google no longer has counts as
// deleted.
func (s *Server) declineCalendarEvent(w http.ResponseWriter, r *http.Request, pid store.PrincipalID, provider, calendarID, token, email string, link store.CalendarEventLink, cal CalendarPlugin, svc *calendargrant.Service) {
	err := cal.DeleteEvent(r.Context(), plugin.CalendarDeleteEventParams{
		AccessToken: token, CalendarID: calendarID, RemoteEventID: link.RemoteEventID,
	})
	if err != nil {
		s.writeCalendarPluginError(w, r, pid, provider, email, svc, err)
		return
	}
	if err := s.store.Meta().DeleteCalendarEventLink(r.Context(), pid, provider, link.ICalUID); err != nil &&
		!errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	s.appendAudit(r.Context(), "calendar.event.remove", fmt.Sprintf("principal:%d", pid),
		store.OutcomeSuccess, "", map[string]string{"provider": provider, "email": email})
	writeJSON(w, http.StatusOK, struct{}{})
}

func (s *Server) writeCalendarPluginError(w http.ResponseWriter, r *http.Request, pid store.PrincipalID, provider, email string, svc *calendargrant.Service, err error) {
	switch {
	case errors.Is(err, plugin.ErrCalendarUnauthorized):
		// err carries Google's status, reason and message.
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_event.unauthorized",
			"activity", observe.ActivityInternal, "principal_id", uint64(pid),
			"email", email, "err", err)
		if merr := svc.MarkNeedsConsent(r.Context(), pid, provider); merr != nil {
			s.loggerFrom(r.Context()).Warn("protoadmin.calendar_event.mark_needs_consent_failed",
				"activity", observe.ActivityInternal, "principal_id", uint64(pid), "err", merr)
		}
		s.appendAudit(r.Context(), "calendar.grant.needs_consent", fmt.Sprintf("principal:%d", pid),
			store.OutcomeFailure, "provider refused the access token of "+email,
			map[string]string{"provider": provider, "email": email, "detail": err.Error()})
		s.needsConsent(w, r, "")
	case errors.Is(err, plugin.ErrCalendarInvalid), errors.Is(err, plugin.ErrCalendarNotFound):
		// The plugin's error carries the calendar service's own status and
		// message; the log keeps it for the operator and the detail shows it
		// on the invitation card.
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_event.refused",
			"activity", observe.ActivityInternal, "principal_id", uint64(pid),
			"email", email, "err", err)
		s.appendAudit(r.Context(), "calendar.event.refused", fmt.Sprintf("principal:%d", pid),
			store.OutcomeFailure, "the calendar service refused the event for "+email,
			map[string]string{"provider": provider, "email": email, "detail": err.Error()})
		writeProblem(w, r, http.StatusUnprocessableEntity, "invalid_invitation",
			"the calendar service refused the event", err.Error())
	default:
		s.loggerFrom(r.Context()).Warn("protoadmin.calendar_event.plugin_failed",
			"activity", observe.ActivityInternal, "principal_id", uint64(pid), "err", err)
		writeProblem(w, r, http.StatusBadGateway, "calendar_unavailable",
			"the calendar service is temporarily unavailable", "")
	}
}

// loadInvitationPart returns the decoded text of part partIdx of a message the
// principal owns. It has written the response when ok is false.
func (s *Server) loadInvitationPart(w http.ResponseWriter, r *http.Request, pid store.PrincipalID, id store.MessageID, partIdx int) (string, bool) {
	msg, err := s.store.Meta().GetMessage(r.Context(), id)
	if err != nil || msg.PrincipalID != pid {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.writeStoreError(w, r, err)
			return "", false
		}
		writeProblem(w, r, http.StatusNotFound, "not_found", "email not found", "")
		return "", false
	}
	_, data, err := protojmap.ResolvePartBlob(r.Context(), s.store.Meta(), s.store.Blobs(), msg.Blob.Hash, partIdx)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeProblem(w, r, http.StatusNotFound, "not_found", "part not found", "")
			return "", false
		}
		s.writeStoreError(w, r, err)
		return "", false
	}
	return string(data), true
}
