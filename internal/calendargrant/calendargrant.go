// Package calendargrant owns the server side of a principal's grant to an
// external calendar provider (issue #574): it exchanges authorization codes,
// seals refresh tokens with internal/secrets, mints short-lived access tokens
// from the stored refresh token and revokes grants at the provider.
//
// The provider's OAuth client (client id, sealed secret, token and revoke
// URLs) is an admin-configured store.CalendarOAuthClient row; the per-principal
// refresh token lives in store.CalendarGrant. Service satisfies
// imip.CalendarTokenSource so the iMIP worker and the admin events endpoint
// share one token path.
package calendargrant

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/imip"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
)

// ErrNoGrant is wrapped by AccessToken when the principal has no active grant
// for the provider (never connected, or awaiting re-consent). It is the same
// sentinel the iMIP worker matches.
var ErrNoGrant = imip.ErrNoCalendarGrant

// ScopeCalendarList is the OAuth scope that lets a grant list the account's
// calendars.
const ScopeCalendarList = "https://www.googleapis.com/auth/calendar.calendarlist.readonly"

// EffectiveStatus is the status a grant is reported and used with. A grant
// without an account address (which events.import needs) or without
// ScopeCalendarList is store.CalendarGrantStatusNeedsConsent; otherwise it is
// the stored status.
func EffectiveStatus(g store.CalendarGrant) string {
	if g.AccountEmail == "" || !slices.Contains(strings.Fields(g.Scope), ScopeCalendarList) {
		return store.CalendarGrantStatusNeedsConsent
	}
	return g.Status
}

// ErrNotConfigured is returned when the provider has no OAuth client row.
var ErrNotConfigured = errors.New("calendargrant: oauth client not configured")

// ErrClientSecret and ErrRefreshToken mark a sealed credential that does not
// open with the data key.
var (
	ErrClientSecret = errors.New("calendargrant: open client secret")
	ErrRefreshToken = errors.New("calendargrant: open refresh token")
)

// expiryMargin is how long before its stated expiry a cached access token is
// treated as stale.
const expiryMargin = time.Minute

// TokenResponse is the subset of an OAuth 2.0 token response the service uses.
type TokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	ExpiresIn    int    `json:"expires_in,omitempty"`
	Scope        string `json:"scope,omitempty"`
	// IDToken is the OpenID Connect ID token (a JWT) issued when the scope
	// includes openid.
	IDToken string `json:"id_token,omitempty"`
}

// ErrNoAccountEmail is returned by EmailFromIDToken when the token response
// carries no usable account address.
var ErrNoAccountEmail = errors.New("calendargrant: no usable account email in the id_token")

// EmailFromIDToken returns the account address claimed by an ID token. Only
// the claims segment is read: the token came straight from the token endpoint
// over TLS, so its signature carries no further information. An empty token,
// a malformed token, a missing or empty email claim and an email_verified
// claim that is false all yield ErrNoAccountEmail.
func EmailFromIDToken(idToken string) (string, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("%w: not a JWT", ErrNoAccountEmail)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", fmt.Errorf("%w: claims are not base64url", ErrNoAccountEmail)
	}
	var claims struct {
		Email         string          `json:"email"`
		EmailVerified json.RawMessage `json:"email_verified"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", fmt.Errorf("%w: claims are not JSON", ErrNoAccountEmail)
	}
	email := strings.TrimSpace(claims.Email)
	if email == "" || !strings.Contains(email, "@") {
		return "", fmt.Errorf("%w: no email claim", ErrNoAccountEmail)
	}
	if v := strings.Trim(string(claims.EmailVerified), `" `); v == "false" {
		return "", fmt.Errorf("%w: email not verified", ErrNoAccountEmail)
	}
	return email, nil
}

// Service mints access tokens and manages grants. The zero value is not
// usable; set Store and DataKey.
type Service struct {
	Store   store.Store
	DataKey []byte
	// HTTP is the client used for token and revoke calls; nil uses a client
	// with a 30 s timeout.
	HTTP  *http.Client
	Clock clock.Clock

	mu    sync.Mutex
	cache map[string]cachedToken
}

type cachedToken struct {
	token   string
	expires time.Time
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func cacheKey(pid store.PrincipalID, provider string) string {
	return fmt.Sprintf("%d/%s", pid, provider)
}

// Forget drops any cached access token of (pid, provider).
func (s *Service) Forget(pid store.PrincipalID, provider string) {
	s.mu.Lock()
	delete(s.cache, cacheKey(pid, provider))
	s.mu.Unlock()
}

// ClientSecret opens the sealed client secret of c.
func (s *Service) ClientSecret(c store.CalendarOAuthClient) (string, error) {
	pt, err := secrets.Open(s.DataKey, c.ClientSecretSealed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrClientSecret, err)
	}
	return string(pt), nil
}

// SealSecret seals a client secret or refresh token for storage.
func (s *Service) SealSecret(plain string) ([]byte, error) {
	return secrets.Seal(s.DataKey, []byte(plain))
}

// ExchangeCode redeems an authorization code (with its PKCE verifier) at the
// client's token endpoint.
func (s *Service) ExchangeCode(ctx context.Context, c store.CalendarOAuthClient, code, verifier, redirectURI string) (TokenResponse, error) {
	secret, err := s.ClientSecret(c)
	if err != nil {
		return TokenResponse{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", secret)
	form.Set("code_verifier", verifier)
	form.Set("redirect_uri", redirectURI)
	tr, _, err := s.postToken(ctx, c.TokenURL, form)
	return tr, err
}

// tokenRejected marks a provider refusal of the request (the refresh token is
// no longer valid), as opposed to a transient failure.
type tokenRejected struct{ detail string }

func (e *tokenRejected) Error() string { return "calendargrant: token request refused: " + e.detail }

func (s *Service) postToken(ctx context.Context, tokenURL string, form url.Values) (TokenResponse, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, false, fmt.Errorf("calendargrant: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return TokenResponse{}, false, fmt.Errorf("calendargrant: token request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return TokenResponse{}, false, fmt.Errorf("calendargrant: read token response: %w", err)
	}
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		// invalid_grant is the provider's answer to a revoked or expired
		// authorisation (RFC 6749 section 5.2). Other codes concern the
		// client registration or the request and leave the grant as it is.
		if e.Error == "invalid_grant" {
			return TokenResponse{}, true, &tokenRejected{detail: fmt.Sprintf("%d %s", resp.StatusCode, e.Error)}
		}
		return TokenResponse{}, false, fmt.Errorf("calendargrant: token endpoint returned %d %s", resp.StatusCode, e.Error)
	}
	if resp.StatusCode != http.StatusOK {
		return TokenResponse{}, false, fmt.Errorf("calendargrant: token endpoint returned %d", resp.StatusCode)
	}
	var tr TokenResponse
	if err := json.Unmarshal(raw, &tr); err != nil {
		return TokenResponse{}, false, fmt.Errorf("calendargrant: decode token response: %w", err)
	}
	if tr.AccessToken == "" {
		return TokenResponse{}, false, errors.New("calendargrant: token endpoint returned no access_token")
	}
	return tr, false, nil
}

// AccessToken implements imip.CalendarTokenSource. It returns a cached token
// while it is fresh, otherwise redeems the stored refresh token. The error
// wraps ErrNoGrant when the principal has no active grant or the provider
// rejects the refresh token (the grant is then marked needs-consent); any
// other error is a temporary failure.
func (s *Service) AccessToken(ctx context.Context, pid store.PrincipalID, provider string) (string, error) {
	key := cacheKey(pid, provider)
	s.mu.Lock()
	if ct, ok := s.cache[key]; ok && s.now().Add(expiryMargin).Before(ct.expires) {
		s.mu.Unlock()
		return ct.token, nil
	}
	s.mu.Unlock()

	g, err := s.Store.Meta().GetCalendarGrant(ctx, pid, provider)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("%w: not connected", ErrNoGrant)
		}
		return "", err
	}
	if st := EffectiveStatus(g); st != store.CalendarGrantStatusActive {
		return "", fmt.Errorf("%w: status %s", ErrNoGrant, st)
	}
	client, err := s.Store.Meta().GetCalendarOAuthClient(ctx, provider)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", ErrNotConfigured
		}
		return "", err
	}
	secret, err := s.ClientSecret(client)
	if err != nil {
		return "", err
	}
	rt, err := secrets.Open(s.DataKey, g.RefreshTokenSealed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRefreshToken, err)
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", string(rt))
	form.Set("client_id", client.ClientID)
	form.Set("client_secret", secret)
	tr, rejected, err := s.postToken(ctx, client.TokenURL, form)
	if err != nil {
		if rejected {
			if merr := s.MarkNeedsConsent(ctx, pid, provider); merr != nil {
				return "", merr
			}
			return "", fmt.Errorf("%w: %v", ErrNoGrant, err)
		}
		return "", err
	}
	if tr.ExpiresIn > 0 {
		s.mu.Lock()
		if s.cache == nil {
			s.cache = map[string]cachedToken{}
		}
		s.cache[key] = cachedToken{token: tr.AccessToken, expires: s.now().Add(time.Duration(tr.ExpiresIn) * time.Second)}
		s.mu.Unlock()
	}
	return tr.AccessToken, nil
}

// MarkNeedsConsent implements imip.CalendarTokenSource.
func (s *Service) MarkNeedsConsent(ctx context.Context, pid store.PrincipalID, provider string) error {
	s.Forget(pid, provider)
	err := s.Store.Meta().SetCalendarGrantStatus(ctx, pid, provider, store.CalendarGrantStatusNeedsConsent)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	_, err = s.Store.Meta().SetExternalAccountRefused(ctx, grantRef(pid, provider), true)
	return err
}

func grantRef(pid store.PrincipalID, provider string) store.ExternalAccountRef {
	return store.ExternalAccountRef{Kind: store.ExternalAccountCalendar, PrincipalID: pid, ID: provider}
}

// SyncRefusal makes the grant's refused condition follow EffectiveStatus. It
// is called after a consent stored a grant: a usable one recovers, one that
// still needs consent is refused (re #607).
func (s *Service) SyncRefusal(ctx context.Context, pid store.PrincipalID, provider string) error {
	g, err := s.Store.Meta().GetCalendarGrant(ctx, pid, provider)
	if err != nil {
		return err
	}
	_, err = s.Store.Meta().SetExternalAccountRefused(ctx, grantRef(pid, provider),
		EffectiveStatus(g) != store.CalendarGrantStatusActive)
	return err
}

// Revoke asks the provider to revoke the grant's refresh token. A provider
// refusal (for example an already revoked token) is not an error; a transport
// failure is returned so the caller can report it.
func (s *Service) Revoke(ctx context.Context, g store.CalendarGrant, c store.CalendarOAuthClient) error {
	s.Forget(g.PrincipalID, g.Provider)
	if c.RevokeURL == "" {
		return nil
	}
	rt, err := secrets.Open(s.DataKey, g.RefreshTokenSealed)
	if err != nil {
		return fmt.Errorf("calendargrant: open refresh token: %w", err)
	}
	form := url.Values{}
	form.Set("token", string(rt))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.RevokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("calendargrant: build revoke request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("calendargrant: revoke request: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil
}

var _ imip.CalendarTokenSource = (*Service)(nil)
