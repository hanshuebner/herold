package protoadmin

// oauth_binding.go binds an OAuth consent flow to the browser that started it.
// The callback of such a flow carries no session (the provider's redirect is a
// cross-site navigation), so the start response sets a cookie holding a secret
// of its own, which the callback compares with the one kept in the flow state.
// Without it an authorisation URL handed to another person would attach that
// person's grant to the starter's account.
//
// The cookie name is derived from the state token, so flows running in
// parallel in one browser each keep their cookie. The IMAP import flow uses
// this; the helpers take the callback path and lifetime of any flow.

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"time"
)

func (s *Server) oauthBindingCookieName(state string) string {
	sum := sha256.Sum256([]byte(state))
	name := "herold_oauth_flow_" + hex.EncodeToString(sum[:8])
	if s.opts.Session.SecureCookies {
		// __Secure- admits a Path other than "/".
		name = "__Secure-" + name
	}
	return name
}

func (s *Server) oauthBindingCookie(state, path, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     s.oauthBindingCookieName(state),
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.opts.Session.SecureCookies,
		// Lax: the cookie rides along on the provider's top-level GET
		// redirect back to the callback.
		SameSite: http.SameSiteLaxMode,
	}
}

// setOAuthBindingCookie sets the cookie of the flow named by state, sent back
// only to callbackPath, and returns the secret to keep in the flow state.
func (s *Server) setOAuthBindingCookie(w http.ResponseWriter, state, callbackPath string, ttl time.Duration) (string, error) {
	secret, err := newOAuthStateToken()
	if err != nil {
		return "", err
	}
	http.SetCookie(w, s.oauthBindingCookie(state, callbackPath, secret, int(ttl/time.Second)))
	return secret, nil
}

// oauthBindingMatches reports whether r carries the flow's secret.
func (s *Server) oauthBindingMatches(r *http.Request, state, secret string) bool {
	c, err := r.Cookie(s.oauthBindingCookieName(state))
	return err == nil && secret != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(secret)) == 1
}

func (s *Server) clearOAuthBindingCookie(w http.ResponseWriter, state, callbackPath string) {
	http.SetCookie(w, s.oauthBindingCookie(state, callbackPath, "", -1))
}
