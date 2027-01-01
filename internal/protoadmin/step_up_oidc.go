package protoadmin

// step_up_oidc.go lets a web session confirm at an external OIDC provider
// that counts as a second factor, in place of a TOTP code (REQ-AUTH-74,
// REQ-AUTH-83):
//
//	POST /api/v1/auth/step-up/oidc/begin     start; returns the provider URL
//	GET  /api/v1/oidc/callback               provider redirect; serves a page
//	POST /api/v1/auth/step-up/oidc/complete  that page finishes the step-up
//
// The session cookies are SameSite=Strict, so a browser withholds them on
// the provider's cross-site redirect to the callback. The callback
// therefore only serves a static page. The page's script posts the state
// and code to the complete endpoint, a same-origin request that carries the
// session cookie and CSRF token. The elevation is granted on that request,
// to the session that presents it, which must be the session that began the
// flow. A flow cookie set at begin additionally binds the flow to the
// browser, so a provider URL handed to somebody else elevates nothing.

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

const (
	stepUpScriptPath = "/api/v1/oidc/step-up.js"
	// stepUpCSP allows the callback page its one same-origin script and
	// that script's request to this origin.
	stepUpCSP = "default-src 'none'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

	stepUpModePopup    = "popup"
	stepUpModeRedirect = "redirect"

	// stepUpBrowserMismatch is the refusal reason for a complete request
	// without the flow cookie of its state.
	stepUpBrowserMismatch = "browser_mismatch"
)

// stepUpProviderDTO names one provider a caller can confirm at.
type stepUpProviderDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// stepUpMethodsDTO tells a dialog how the caller can confirm.
type stepUpMethodsDTO struct {
	// TOTP reports that the account has TOTP enrolled.
	TOTP bool `json:"totp"`
	// Providers are the linked providers that count as a second factor and
	// are available. Empty for Bearer callers, which confirm by TOTP.
	Providers []stepUpProviderDTO `json:"providers"`
}

// secondFactorProviders returns the counting providers pid is linked to.
func (s *Server) secondFactorProviders(ctx context.Context, pid store.PrincipalID) ([]directoryoidc.Provider, error) {
	if s.rp == nil {
		return nil, nil
	}
	return s.rp.SecondFactorProviders(ctx, pid)
}

// hasSecondFactor reports whether p has TOTP enrolled or a link to a
// provider that counts as a second factor.
func (s *Server) hasSecondFactor(ctx context.Context, p store.Principal) (bool, error) {
	if p.Flags.Has(store.PrincipalFlagTOTPEnabled) {
		return true, nil
	}
	providers, err := s.secondFactorProviders(ctx, p.ID)
	return len(providers) > 0, err
}

// stepUpMethods describes how the caller of r, acting as p, can confirm.
func (s *Server) stepUpMethods(r *http.Request, p store.Principal) stepUpMethodsDTO {
	out := stepUpMethodsDTO{
		TOTP:      p.Flags.Has(store.PrincipalFlagTOTPEnabled),
		Providers: []stepUpProviderDTO{},
	}
	if _, bearer := authAPIKeyIDFrom(r.Context()); bearer {
		return out
	}
	providers, err := s.secondFactorProviders(r.Context(), p.ID)
	if err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.auth.stepup_providers_failed",
			"activity", observe.ActivityInternal,
			"principal_id", uint64(p.ID), "err", err)
		return out
	}
	for _, pr := range providers {
		if pr.Available {
			out.Providers = append(out.Providers, stepUpProviderDTO{ID: string(pr.ID), Name: pr.Name})
		}
	}
	return out
}

// validStepUpReturnPath reports whether p is a path of this origin that the
// callback page may navigate to: it starts with a single "/", holds no
// backslash (browsers read one as "/") and consists of visible ASCII.
func validStepUpReturnPath(p string) bool {
	if len(p) > oidcReturnFragmentMax || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x21 || p[i] > 0x7e || p[i] == '\\' {
			return false
		}
	}
	u, err := url.Parse(p)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

func (s *Server) stepUpFlowCookie(value string, maxAge int) *http.Cookie {
	name := "herold_oidc_stepup"
	if s.opts.Session.SecureCookies {
		name = "__Host-herold_oidc_stepup"
	}
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.opts.Session.SecureCookies,
		// Only the same-origin complete request reads it.
		SameSite: http.SameSiteStrictMode,
	}
}

// cookieSession returns the caller and session id of a cookie-authenticated
// request, and refuses Bearer callers.
func (s *Server) cookieSession(w http.ResponseWriter, r *http.Request) (store.Principal, string, bool) {
	p, ok := principalFrom(r.Context())
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "authentication required", "")
		return store.Principal{}, "", false
	}
	if _, bearer := authAPIKeyIDFrom(r.Context()); bearer {
		writeProblem(w, r, http.StatusBadRequest, "unsupported_credential",
			"confirming at a provider requires a web session", "")
		return store.Principal{}, "", false
	}
	sessID := s.sessionIDFromRequest(r)
	if sessID == "" {
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "authentication required", "")
		return store.Principal{}, "", false
	}
	return p, sessID, true
}

type beginStepUpOIDCRequest struct {
	ProviderID string `json:"provider_id"`
	// Mode is "popup" or "redirect".
	Mode string `json:"mode"`
	// ReturnPath is the same-origin path (with query and fragment) the
	// browser returns to in redirect mode.
	ReturnPath string `json:"return_path,omitempty"`
}

type beginStepUpOIDCResponse struct {
	AuthURL string `json:"auth_url"`
	// State identifies the flow in the result message of the callback page.
	State string `json:"state"`
}

// handleBeginStepUpOIDC implements POST /api/v1/auth/step-up/oidc/begin.
func (s *Server) handleBeginStepUpOIDC(w http.ResponseWriter, r *http.Request) {
	p, sessID, ok := s.cookieSession(w, r)
	if !ok {
		return
	}
	if !s.checkRateLimit(w, r, "stepup-ip:"+remoteHost(r.RemoteAddr)) ||
		!s.checkRateLimit(w, r, "stepup-sess:"+sessID) {
		return
	}
	var req beginStepUpOIDCRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.ProviderID == "" || (req.Mode != stepUpModePopup && req.Mode != stepUpModeRedirect) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed",
			`provider_id and mode ("popup" or "redirect") are required`, "")
		return
	}
	popup := req.Mode == stepUpModePopup
	returnPath := ""
	if !popup {
		if !validStepUpReturnPath(req.ReturnPath) {
			writeProblem(w, r, http.StatusBadRequest, "validation_failed",
				"return_path must be a path of this server", "")
			return
		}
		returnPath = req.ReturnPath
	}
	authURL, state, err := s.rp.BeginStepUp(r.Context(), directoryoidc.StepUpStart{
		PrincipalID: p.ID,
		SessionID:   sessID,
		ProviderID:  directoryoidc.ProviderID(req.ProviderID),
		RedirectURL: s.oidcCallbackURL(r),
		Popup:       popup,
		ReturnPath:  returnPath,
	})
	if err != nil {
		if errors.Is(err, directoryoidc.ErrStepUpUnavailable) {
			s.auditStepUp(r, p, req.ProviderID, store.OutcomeFailure, "unavailable", nil)
			writeProblem(w, r, http.StatusForbidden, "step_up_unavailable",
				"this account cannot confirm at that provider", "")
			return
		}
		s.writeOIDCError(w, r, err)
		return
	}
	http.SetCookie(w, s.stepUpFlowCookie(state, int(oidcFlowCookieTTL/time.Second)))
	writeJSON(w, http.StatusOK, beginStepUpOIDCResponse{AuthURL: authURL, State: state})
}

type completeStepUpOIDCRequest struct {
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
	// Error is the provider's error parameter, when it sent one.
	Error string `json:"error,omitempty"`
}

type completeStepUpOIDCResponse struct {
	ElevationExpiresAt string `json:"elevation_expires_at"`
	ProviderID         string `json:"provider_id"`
	ReturnPath         string `json:"return_path,omitempty"`
}

// handleCompleteStepUpOIDC implements
// POST /api/v1/auth/step-up/oidc/complete. Every refusal answers 403
// "step_up_refused" with a reason and is audited.
func (s *Server) handleCompleteStepUpOIDC(w http.ResponseWriter, r *http.Request) {
	p, sessID, ok := s.cookieSession(w, r)
	if !ok {
		return
	}
	if !s.checkRateLimit(w, r, "stepup-ip:"+remoteHost(r.RemoteAddr)) ||
		!s.checkRateLimit(w, r, "stepup-sess:"+sessID) {
		return
	}
	var req completeStepUpOIDCRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !directoryoidc.IsStepUpState(req.State) {
		writeProblem(w, r, http.StatusBadRequest, "validation_failed", "state is required", "")
		return
	}
	refuse := func(flow directoryoidc.StepUpFlow, reason string, cause error) {
		s.loggerFrom(r.Context()).WarnContext(r.Context(), "protoadmin.auth.stepup_refused",
			"activity", observe.ActivityAudit,
			"principal_id", uint64(p.ID),
			"provider", string(flow.ProviderID),
			"reason", reason,
			"err", cause)
		s.auditStepUp(r, p, string(flow.ProviderID), store.OutcomeFailure, reason, nil)
		extras := map[string]any{"reason": reason}
		if flow.ProviderID != "" {
			extras["provider_id"] = string(flow.ProviderID)
		}
		if flow.ReturnPath != "" {
			extras["return_path"] = flow.ReturnPath
		}
		writeProblemWithExtras(w, r, http.StatusForbidden, "step_up_refused",
			"confirmation was not accepted", "", extras)
	}
	// Checked before the state is consumed: a browser without the flow
	// cookie cannot spend the pending flow of another one.
	c, err := r.Cookie(s.stepUpFlowCookie("", 0).Name)
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(req.State)) != 1 {
		refuse(directoryoidc.StepUpFlow{}, stepUpBrowserMismatch, nil)
		return
	}
	http.SetCookie(w, s.stepUpFlowCookie("", -1))
	code := req.Code
	if req.Error != "" {
		code = ""
	}
	generation := s.secondFactorGeneration()
	flow, err := s.rp.CompleteStepUp(r.Context(), req.State, code, p.ID, sessID)
	if err != nil {
		var refusal *directoryoidc.StepUpRefusal
		if errors.As(err, &refusal) {
			refuse(flow, string(refusal.Reason), refusal.Err)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	// The exchange with the provider takes time; the session may have been
	// signed out or revoked meanwhile.
	row, err := s.store.Meta().GetSession(r.Context(), sessID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	if err != nil || row.Tombstoned || row.PrincipalID != p.ID {
		refuse(flow, string(directoryoidc.StepUpSessionMismatch), nil)
		return
	}
	elev, granted, err := s.grantSessionElevation(r.Context(), sessID, p.ID,
		elevationSource{provider: string(flow.ProviderID), generation: generation})
	if err == nil && !granted {
		refuse(flow, string(directoryoidc.StepUpProviderDisabled), nil)
		return
	}
	if err != nil {
		s.loggerFrom(r.Context()).Error("protoadmin.auth.stepup_upsert_failed",
			"activity", observe.ActivityInternal,
			"err", err, "principal_id", uint64(p.ID))
		writeProblem(w, r, http.StatusInternalServerError,
			"internal_error", "failed to create elevation record", "")
		return
	}
	expires := effectiveElevationDeadline(elev).UTC().Format(time.RFC3339)
	s.loggerFrom(r.Context()).InfoContext(r.Context(), "protoadmin.auth.stepup_success",
		"activity", observe.ActivityAudit,
		"principal_id", uint64(p.ID),
		"provider", string(flow.ProviderID),
		"expires_at", expires)
	s.auditStepUp(r, p, string(flow.ProviderID), store.OutcomeSuccess, "",
		map[string]string{"expires_at": expires})
	writeJSON(w, http.StatusOK, completeStepUpOIDCResponse{
		ElevationExpiresAt: expires,
		ProviderID:         string(flow.ProviderID),
		ReturnPath:         flow.ReturnPath,
	})
}

// auditStepUp records an auth.step_up event of a provider confirmation.
func (s *Server) auditStepUp(r *http.Request, p store.Principal, provider string, outcome store.AuditOutcome, message string, extra map[string]string) {
	meta := map[string]string{
		"remote":       remoteHost(r.RemoteAddr),
		"method":       "oidc",
		"principal_id": strconv.FormatUint(uint64(p.ID), 10),
	}
	if provider != "" {
		meta["provider"] = provider
	}
	for k, v := range extra {
		meta[k] = v
	}
	ctx := context.WithValue(r.Context(), ctxKeyPrincipal, p)
	s.appendAudit(ctx, "auth.step_up", fmt.Sprintf("principal:%s", p.CanonicalEmail), outcome, message, meta)
}

// elevationSource says what confirmed an elevation. The zero value is a
// TOTP code.
type elevationSource struct {
	// provider names the OIDC provider that confirmed.
	provider string
	// generation is the secondFactorGeneration read before the provider's
	// answer was checked.
	generation uint64
}

// grantSessionElevation creates or renews the elevation record of a web
// session (REQ-AUTH-74). granted is false when a provider confirmed and a
// second factor was changed since its answer was checked.
func (s *Server) grantSessionElevation(ctx context.Context, sessID string, pid store.PrincipalID, src elevationSource) (elev store.ElevationRow, granted bool, err error) {
	if src.provider != "" {
		s.secondFactorMu.Lock()
		defer s.secondFactorMu.Unlock()
		if s.secondFactorGen != src.generation {
			return store.ElevationRow{}, false, nil
		}
	}
	now := s.clk.Now()
	idleTTL, absoluteTTL := s.elevationTTLs()
	elev = store.ElevationRow{
		SessionID:        sessID,
		PrincipalID:      pid,
		ElevatedAt:       now,
		IdleDeadline:     now.Add(idleTTL),
		AbsoluteDeadline: now.Add(absoluteTTL),
		Provider:         src.provider,
	}
	if err := s.store.Meta().UpsertElevation(ctx, elev); err != nil {
		return store.ElevationRow{}, false, err
	}
	return elev, true, nil
}

// stepUpPage is the document the provider's redirect lands on. The CSRF
// cookie name is operator configuration, so it is passed to the script.
var stepUpPage = template.Must(template.New("step-up").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Confirmation</title>
</head>
<body data-csrf-cookie="{{.CSRFCookie}}">
<p id="status">Confirming&#8230;</p>
<script src="{{.Script}}"></script>
</body>
</html>
`))

func stepUpHeaders(h http.Header, contentType string) {
	h.Set("Content-Type", contentType)
	h.Set("Content-Security-Policy", stepUpCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
}

// serveStepUpPage answers the callback of a step-up flow. It reads and
// changes nothing; every check happens on the complete request. The
// response carries no Cross-Origin-Opener-Policy, so a popup keeps its
// opener.
func (s *Server) serveStepUpPage(w http.ResponseWriter, r *http.Request) {
	stepUpHeaders(w.Header(), "text/html; charset=utf-8")
	if err := stepUpPage.Execute(w, map[string]string{
		"CSRFCookie": s.sessionConfig().CSRFCookieName,
		"Script":     stepUpScriptPath,
	}); err != nil {
		s.loggerFrom(r.Context()).Warn("protoadmin.auth.stepup_page_failed",
			"activity", observe.ActivityInternal, "err", err)
	}
}

// handleStepUpScript implements GET /api/v1/oidc/step-up.js.
func (s *Server) handleStepUpScript(w http.ResponseWriter, _ *http.Request) {
	stepUpHeaders(w.Header(), "text/javascript; charset=utf-8")
	_, _ = w.Write([]byte(stepUpScript))
}

// stepUpScript finishes a step-up and hands the outcome to the page that
// started it: by postMessage and BroadcastChannel from a popup, which then
// closes, or through sessionStorage before navigating back.
const stepUpScript = `(function () {
  "use strict";
  var CHANNEL = "herold:step-up";
  var params = new URLSearchParams(window.location.search);
  var state = params.get("state") || "";
  var code = params.get("code") || "";
  var providerError = params.get("error") || "";
  // The code leaves the address bar and the history at once.
  window.history.replaceState(null, "", window.location.pathname);
  var redirectMode = state.indexOf("su.r.") === 0;
  var status = document.getElementById("status");

  function csrfToken() {
    var name = document.body.getAttribute("data-csrf-cookie") + "=";
    var parts = document.cookie.split("; ");
    for (var i = 0; i < parts.length; i++) {
      if (parts[i].indexOf(name) === 0) {
        return parts[i].slice(name.length);
      }
    }
    return "";
  }

  function finish(body, ok) {
    var message = { type: CHANNEL, state: state, ok: ok };
    if (body.provider_id) { message.provider_id = body.provider_id; }
    if (ok) {
      message.elevation_expires_at = body.elevation_expires_at;
    } else {
      message.reason = body.reason || "failed";
    }
    if (redirectMode) {
      try { window.sessionStorage.setItem(CHANNEL, JSON.stringify(message)); } catch (e) {}
      window.location.replace(body.return_path || "/");
      return;
    }
    try {
      var channel = new BroadcastChannel(CHANNEL);
      channel.postMessage(message);
      channel.close();
    } catch (e) {}
    if (window.opener) {
      window.opener.postMessage(message, window.location.origin);
    }
    status.textContent = ok
      ? "Confirmed. You can close this window."
      : "Not confirmed. You can close this window.";
    window.close();
  }

  window.fetch("/api/v1/auth/step-up/oidc/complete", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrfToken() },
    body: JSON.stringify({ state: state, code: code, error: providerError })
  }).then(function (res) {
    return res.json().then(function (body) {
      if (res.status === 401) { body.reason = "session_expired"; }
      if (res.status === 429) { body.reason = "rate_limited"; }
      finish(body, res.ok);
    });
  }).catch(function () {
    finish({}, false);
  });
})();
`
