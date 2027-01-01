package e2e

// admin_elevation_routes_test.go holds every route of the admin API to a
// decision about the elevation requirement, and checks it over HTTP on
// SQLite and Postgres (re #632, REQ-AUTH-74). A route added without an
// entry here fails the test.

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

type routeDecision int

const (
	// adminRoute is an admin operation: a cookie session needs an
	// elevation.
	adminRoute routeDecision = iota
	// accountRoute names an account or a credential of one. Acting on
	// another account's needs an elevation.
	accountRoute
	// ownerRoute acts for the account's owner alone: on another account it
	// asks for the elevation first and refuses even then.
	ownerRoute
	// ownRoute acts on the caller's own data only, whatever the request
	// names.
	ownRoute
	// openRoute takes no session: it is public or an authentication
	// boundary.
	openRoute
)

var routeDecisions = map[string]routeDecision{
	// openRoute
	"GET /api/v1/healthz/live":                       openRoute,
	"GET /api/v1/healthz/ready":                      openRoute,
	"POST /api/v1/bootstrap":                         openRoute,
	"POST /api/v1/auth/login":                        openRoute,
	"POST /api/v1/auth/device-token":                 openRoute,
	"/oauth2/authorize":                              openRoute,
	"POST /oauth2/token":                             openRoute,
	"POST /oauth2/authorize/federated":               openRoute,
	"GET /oauth2/authorize/federated/callback":       openRoute,
	"GET /api/v1/oidc/step-up.js":                    openRoute,
	"GET /api/v1/oidc/callback":                      openRoute,
	"GET /api/v1/auth/oidc/providers":                openRoute,
	"POST /api/v1/auth/oidc/begin":                   openRoute,
	"GET /api/v1/calendar-grants/google/callback":    openRoute,
	"GET /api/v1/oauth/external-submission/callback": openRoute,
	"GET /api/v1/oauth/imap-import/callback":         openRoute,
	"GET /verify-identity":                           openRoute,
	"OPTIONS /api/v1/clientlog":                      openRoute,
	"POST /api/v1/clientlog/public":                  openRoute,
	"OPTIONS /api/v1/clientlog/public":               openRoute,
	// ownRoute
	"POST /api/v1/auth/step-up":                                            ownRoute,
	"POST /api/v1/auth/step-up/oidc/begin":                                 ownRoute,
	"POST /api/v1/auth/step-up/oidc/complete":                              ownRoute,
	"POST /api/v1/auth/logout":                                             ownRoute,
	"GET /api/v1/auth/whoami":                                              ownRoute,
	"GET /api/v1/auth/me":                                                  ownRoute,
	"GET /api/v1/auth/sessions":                                            ownRoute,
	"DELETE /api/v1/auth/sessions/{session_id}":                            ownRoute,
	"GET /api/v1/auth/credentials":                                         ownRoute,
	"DELETE /api/v1/auth/credentials/{kind}/{id}":                          ownRoute,
	"GET /api/v1/api-keys":                                                 ownRoute,
	"GET /api/v1/jobs/{id}":                                                ownRoute,
	"GET /api/v1/identities/{id}/submission":                               ownRoute,
	"PUT /api/v1/identities/{id}/submission":                               ownRoute,
	"DELETE /api/v1/identities/{id}/submission":                            ownRoute,
	"POST /api/v1/identities/{id}/submission/test":                         ownRoute,
	"POST /api/v1/identities/{id}/submission/oauth/start":                  ownRoute,
	"POST /api/v1/identities/{id}/verify":                                  ownRoute,
	"POST /api/v1/identities/{id}/verify-request":                          ownRoute,
	"GET /api/v1/identities/detect-provider":                               ownRoute,
	"PUT /api/v1/me/clientlog/telemetry_enabled":                           ownRoute,
	"GET /api/v1/me/clientlog":                                             ownRoute,
	"GET /api/v1/me/external-accounts":                                     ownRoute,
	"POST /api/v1/me/imap-imports/{id}/oauth/start":                        ownRoute,
	"POST /api/v1/tagged-address-dismissals":                               ownRoute,
	"GET /api/v1/tagged-address-dismissals":                                ownRoute,
	"DELETE /api/v1/tagged-address-dismissals/{base_identity_id}/{suffix}": ownRoute,
	"POST /api/v1/tagged-address-filters/{id}/convert-to-sieve":            ownRoute,
	"GET /api/v1/me/imap-imports/status":                                   ownRoute,
	"POST /api/v1/spam-feedback":                                           ownRoute,
	"POST /api/v1/translate":                                               ownRoute,
	"GET /api/v1/android/update":                                           ownRoute,
	"GET /api/v1/android/update/apk":                                       ownRoute,
	"POST /api/v1/clientlog":                                               ownRoute,
	"POST /api/v1/bug-reports":                                             ownRoute,
	"GET /api/v1/bug-reports":                                              ownRoute,
	"GET /api/v1/bug-reports/{id}":                                         ownRoute,
	"DELETE /api/v1/bug-reports/{id}":                                      ownRoute,
	// accountRoute
	"GET /api/v1/principals/{pid}":                               accountRoute,
	"PATCH /api/v1/principals/{pid}":                             accountRoute,
	"PUT /api/v1/principals/{pid}/password":                      accountRoute,
	"POST /api/v1/principals/{pid}/totp/enroll":                  accountRoute,
	"POST /api/v1/principals/{pid}/totp/confirm":                 accountRoute,
	"DELETE /api/v1/principals/{pid}/totp":                       accountRoute,
	"POST /api/v1/principals/{pid}/api-keys":                     accountRoute,
	"GET /api/v1/principals/{pid}/oidc-links":                    accountRoute,
	"DELETE /api/v1/principals/{pid}/oidc-links/{provider_id}":   accountRoute,
	"GET /api/v1/principals/{pid}/calendar-grants":               accountRoute,
	"DELETE /api/v1/principals/{pid}/calendar-grants/{provider}": accountRoute,
	"DELETE /api/v1/api-keys/{id}":                               accountRoute,
	"POST /api/v1/principals/{pid}/recategorise":                 accountRoute,
	// ownerRoute
	"POST /api/v1/principals/{pid}/oidc-links/begin":                                    ownerRoute,
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/begin":                    ownerRoute,
	"PATCH /api/v1/principals/{pid}/calendar-grants/{provider}/calendars/{calendar_id}": ownerRoute,
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/events":                   ownerRoute,
	// adminRoute
	"GET /api/v1/admin/principals/{pid}/sessions":                       adminRoute,
	"DELETE /api/v1/admin/principals/{pid}/sessions/{session_id}":       adminRoute,
	"GET /api/v1/principals":                                            adminRoute,
	"POST /api/v1/principals":                                           adminRoute,
	"DELETE /api/v1/principals/{pid}":                                   adminRoute,
	"GET /api/v1/principals/{pid}/api-keys":                             adminRoute,
	"GET /api/v1/domains":                                               adminRoute,
	"POST /api/v1/domains":                                              adminRoute,
	"DELETE /api/v1/domains/{name}":                                     adminRoute,
	"GET /api/v1/admin/operators":                                       adminRoute,
	"GET /api/v1/principals/{pid}/managed-domains":                      adminRoute,
	"POST /api/v1/principals/{pid}/managed-domains":                     adminRoute,
	"DELETE /api/v1/principals/{pid}/managed-domains/{domain}":          adminRoute,
	"POST /api/v1/domains/{name}/dkim":                                  adminRoute,
	"GET /api/v1/domains/{name}/dkim":                                   adminRoute,
	"DELETE /api/v1/domains/{name}/dkim/{selector}":                     adminRoute,
	"GET /api/v1/aliases":                                               adminRoute,
	"POST /api/v1/aliases":                                              adminRoute,
	"PATCH /api/v1/aliases/{id}":                                        adminRoute,
	"DELETE /api/v1/aliases/{id}":                                       adminRoute,
	"GET /api/v1/oidc/providers":                                        adminRoute,
	"POST /api/v1/oidc/providers":                                       adminRoute,
	"DELETE /api/v1/oidc/providers/{id}":                                adminRoute,
	"GET /api/v1/calendar/oauth-clients":                                adminRoute,
	"POST /api/v1/calendar/oauth-clients":                               adminRoute,
	"GET /api/v1/calendar/oauth-clients/{provider}":                     adminRoute,
	"DELETE /api/v1/calendar/oauth-clients/{provider}":                  adminRoute,
	"GET /api/v1/server/status":                                         adminRoute,
	"GET /api/v1/server/config-check":                                   adminRoute,
	"GET /api/v1/audit":                                                 adminRoute,
	"GET /api/v1/admin/system-events":                                   adminRoute,
	"GET /api/v1/admin/message-research":                                adminRoute,
	"GET /api/v1/admin/spam-log":                                        adminRoute,
	"GET /api/v1/admin/spam-log/stats":                                  adminRoute,
	"GET /api/v1/queue":                                                 adminRoute,
	"GET /api/v1/queue/stats":                                           adminRoute,
	"POST /api/v1/queue/flush":                                          adminRoute,
	"GET /api/v1/queue/{id}":                                            adminRoute,
	"POST /api/v1/queue/{id}/retry":                                     adminRoute,
	"POST /api/v1/queue/{id}/hold":                                      adminRoute,
	"POST /api/v1/queue/{id}/release":                                   adminRoute,
	"DELETE /api/v1/queue/{id}":                                         adminRoute,
	"GET /api/v1/certs":                                                 adminRoute,
	"GET /api/v1/certs/{hostname}":                                      adminRoute,
	"POST /api/v1/certs/{hostname}/renew":                               adminRoute,
	"GET /api/v1/spam/policy":                                           adminRoute,
	"PUT /api/v1/spam/policy":                                           adminRoute,
	"GET /api/v1/spam/status":                                           adminRoute,
	"GET /api/v1/principals/{pid}/categorisation":                       adminRoute,
	"PUT /api/v1/principals/{pid}/categorisation":                       adminRoute,
	"GET /api/v1/webhooks":                                              adminRoute,
	"POST /api/v1/webhooks":                                             adminRoute,
	"GET /api/v1/webhooks/{id}":                                         adminRoute,
	"PATCH /api/v1/webhooks/{id}":                                       adminRoute,
	"DELETE /api/v1/webhooks/{id}":                                      adminRoute,
	"GET /api/v1/apps":                                                  adminRoute,
	"POST /api/v1/apps":                                                 adminRoute,
	"GET /api/v1/apps/{id}":                                             adminRoute,
	"PATCH /api/v1/apps/{id}":                                           adminRoute,
	"DELETE /api/v1/apps/{id}":                                          adminRoute,
	"POST /api/v1/apps/{id}/approve":                                    adminRoute,
	"POST /api/v1/apps/{id}/refresh":                                    adminRoute,
	"POST /api/v1/apps/{id}/rotate-secret":                              adminRoute,
	"POST /api/v1/apps/{id}/disable":                                    adminRoute,
	"POST /api/v1/apps/{id}/enable":                                     adminRoute,
	"GET /api/v1/oidc/providers/{id}":                                   adminRoute,
	"PATCH /api/v1/oidc/providers/{id}":                                 adminRoute,
	"GET /api/v1/oauth2/clients":                                        adminRoute,
	"POST /api/v1/oauth2/clients":                                       adminRoute,
	"GET /api/v1/oauth2/clients/{id}":                                   adminRoute,
	"PATCH /api/v1/oauth2/clients/{id}":                                 adminRoute,
	"DELETE /api/v1/oauth2/clients/{id}":                                adminRoute,
	"PUT /api/v1/oidc/providers/{id}/authz-trusted":                     adminRoute,
	"GET /api/v1/oidc/providers/{id}/claim-allowlist":                   adminRoute,
	"POST /api/v1/oidc/providers/{id}/claim-allowlist":                  adminRoute,
	"DELETE /api/v1/oidc/providers/{id}/claim-allowlist/{claim}":        adminRoute,
	"GET /api/v1/oidc/providers/{id}/claim-mapping-rules":               adminRoute,
	"POST /api/v1/oidc/providers/{id}/claim-mapping-rules":              adminRoute,
	"DELETE /api/v1/oidc/providers/{id}/claim-mapping-rules/{rule_id}":  adminRoute,
	"GET /api/v1/diag/dns-check/{domain}":                               adminRoute,
	"GET /api/v1/lists":                                                 adminRoute,
	"POST /api/v1/lists":                                                adminRoute,
	"GET /api/v1/lists/{id}":                                            adminRoute,
	"PATCH /api/v1/lists/{id}":                                          adminRoute,
	"DELETE /api/v1/lists/{id}":                                         adminRoute,
	"GET /api/v1/lists/{id}/members":                                    adminRoute,
	"POST /api/v1/lists/{id}/members":                                   adminRoute,
	"PATCH /api/v1/lists/{id}/members/{mid}":                            adminRoute,
	"DELETE /api/v1/lists/{id}/members/{mid}":                           adminRoute,
	"POST /api/v1/lists/{id}/members/import":                            adminRoute,
	"GET /api/v1/lists/{id}/members/export":                             adminRoute,
	"GET /api/v1/lists/{id}/members/summary":                            adminRoute,
	"GET /api/v1/lists/{id}/held":                                       adminRoute,
	"GET /api/v1/lists/{id}/held/{hid}":                                 adminRoute,
	"GET /api/v1/lists/{id}/held/{hid}/raw":                             adminRoute,
	"POST /api/v1/lists/{id}/held/{hid}/approve":                        adminRoute,
	"POST /api/v1/lists/{id}/held/{hid}/reject":                         adminRoute,
	"POST /api/v1/lists/{id}/held/{hid}/discard":                        adminRoute,
	"GET /api/v1/lists/{id}/moderators":                                 adminRoute,
	"POST /api/v1/lists/{id}/moderators":                                adminRoute,
	"DELETE /api/v1/lists/{id}/moderators/{moderator_id}":               adminRoute,
	"GET /api/v1/principals/{pid}/imap-imports":                         adminRoute,
	"POST /api/v1/principals/{pid}/imap-imports":                        adminRoute,
	"PATCH /api/v1/principals/{pid}/imap-imports/{aid}":                 adminRoute,
	"DELETE /api/v1/principals/{pid}/imap-imports/{aid}":                adminRoute,
	"GET /api/v1/imap-imports/status":                                   adminRoute,
	"GET /api/v1/principals/{pid}/mailboxes":                            adminRoute,
	"GET /api/v1/principals/{pid}/mailboxes/{mailbox}/acl":              adminRoute,
	"PUT /api/v1/principals/{pid}/mailboxes/{mailbox}/acl/{grantee}":    adminRoute,
	"DELETE /api/v1/principals/{pid}/mailboxes/{mailbox}/acl/{grantee}": adminRoute,
	"GET /api/v1/mailboxes/{addr}/attachment-policy":                    adminRoute,
	"PUT /api/v1/mailboxes/{addr}/attachment-policy":                    adminRoute,
	"GET /api/v1/domains/{name}/attachment-policy":                      adminRoute,
	"PUT /api/v1/domains/{name}/attachment-policy":                      adminRoute,
	"GET /api/v1/admin/clientlog":                                       adminRoute,
	"GET /api/v1/admin/clientlog/timeline":                              adminRoute,
	"POST /api/v1/admin/clientlog/livetail":                             adminRoute,
	"DELETE /api/v1/admin/clientlog/livetail/{user_id}":                 adminRoute,
	"GET /api/v1/admin/clientlog/stats":                                 adminRoute,
}

func TestAdminRouteElevation(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		testAdminRouteElevation(t, newStepUpEnv(t, fixtures.Prepare(t, newStore)))
	})
}

func testAdminRouteElevation(t *testing.T, e *stepUpEnv) {
	patterns := e.srv.RoutePatterns()
	for _, p := range patterns {
		if _, ok := routeDecisions[p]; !ok {
			t.Errorf("route %q has no elevation decision in routeDecisions", p)
		}
	}
	for p, d := range routeDecisions {
		if !slices.Contains(patterns, p) {
			t.Errorf("routeDecisions names %q, which is not a route", p)
		}
		if strings.Contains(p, "{pid}") && (d == ownRoute || d == openRoute) {
			t.Errorf("route %q names an account and is decided as own or open", p)
		}
	}
	if t.Failed() {
		return
	}

	unelevated := e.signedIn(t, e.email)
	elevated := e.signedIn(t, e.email)
	elevated.elevate()
	scopedKey := e.adminKey(t, e.pid, "limited", `["end-user"]`, false)
	adminKey := e.adminKey(t, e.pid, "full", `["admin"]`, false)
	anonymous := e.browser(t)

	n := 0
	for _, pattern := range patterns {
		decision := routeDecisions[pattern]
		if decision == ownRoute || decision == openRoute {
			continue
		}
		method, path, _ := strings.Cut(pattern, " ")
		// target fills the path with another admin's account and, for the
		// flat key route, with a key of that account.
		target := func() string {
			n++
			pid := e.account(t, "target"+strconv.Itoa(n)+"@stepup.example.test", store.PrincipalFlagAdmin)
			out := strings.ReplaceAll(path, "{pid}", strconv.FormatUint(uint64(pid), 10))
			if pattern == "DELETE /api/v1/api-keys/{id}" {
				out = "/api/v1/api-keys/" + strconv.FormatUint(uint64(e.keyOf(t, pid)), 10)
			}
			for strings.Contains(out, "{") {
				i, j := strings.Index(out, "{"), strings.Index(out, "}")
				out = out[:i] + "999999" + out[j+1:]
			}
			return out
		}

		url := target()
		status, body := unelevated.call(method, url, nil)
		if status != http.StatusForbidden || body["step_up_required"] != true {
			t.Errorf("%s unelevated: %d %v, want 403 step_up_required", pattern, status, body)
			continue
		}
		status, body = elevated.call(method, target(), nil)
		if body["step_up_required"] == true || status == http.StatusUnauthorized {
			t.Errorf("%s elevated: %d %v", pattern, status, body)
		}
		if decision == ownerRoute && status != http.StatusForbidden {
			t.Errorf("%s elevated on another account: %d %v, want 403", pattern, status, body)
		}
		if decision == accountRoute && status == http.StatusForbidden {
			t.Errorf("%s elevated: %d %v", pattern, status, body)
		}

		res, raw := anonymous.raw(method, target(), nil, scopedKey)
		if res.StatusCode != http.StatusForbidden {
			t.Errorf("%s with a key without admin scope: %d %s", pattern, res.StatusCode, raw)
		}
		res, raw = anonymous.raw(method, target(), nil, adminKey)
		if strings.Contains(string(raw), "step_up_required") || res.StatusCode == http.StatusUnauthorized ||
			(decision != ownerRoute && strings.Contains(string(raw), "insufficient_scope")) {
			t.Errorf("%s with an admin key: %d %s", pattern, res.StatusCode, raw)
		}
	}

	// The caller's own admin fields are an admin operation too.
	own := principalPath(e.pid)
	for _, patch := range []map[string]any{
		{"quota_bytes": 1 << 30},
		{"flags": []string{"admin", "ignore_download_limits"}},
	} {
		if status, body := unelevated.call(http.MethodPatch, own, patch); status != http.StatusForbidden || body["step_up_required"] != true {
			t.Errorf("PATCH own %v unelevated: %d %v", patch, status, body)
		}
	}
	if status, body := unelevated.call(http.MethodPatch, own, map[string]any{"display_name": "Boss"}); status != http.StatusOK {
		t.Errorf("PATCH own display name: %d %v", status, body)
	}
}

// keyOf inserts a key of pid and returns its id.
func (e *stepUpEnv) keyOf(t *testing.T, pid store.PrincipalID) store.APIKeyID {
	t.Helper()
	k, err := e.st.Meta().InsertAPIKey(context.Background(), store.APIKey{
		PrincipalID: pid, Hash: protoadmin.HashAPIKey("hk_target_" + strconv.Itoa(int(pid))), Name: "k",
	})
	if err != nil {
		t.Fatalf("InsertAPIKey: %v", err)
	}
	return k.ID
}
