package e2e

// key_scope_routes_test.go holds every route that acts on the caller's or a
// named account to a decision about keys without the end-user or admin
// scope, and checks it over HTTP on SQLite and Postgres (re #641). A route
// added without an entry here fails the test.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/auth"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// narrowKeyRoutes names, per route, the one narrow scope whose key may call
// it; "" means no narrow key does.
var narrowKeyRoutes = map[string]auth.Scope{
	"POST /api/v1/auth/step-up":                                                         "",
	"POST /api/v1/auth/step-up/oidc/begin":                                              "",
	"POST /api/v1/auth/step-up/oidc/complete":                                           "",
	"POST /api/v1/auth/logout":                                                          "",
	"GET /api/v1/auth/whoami":                                                           "",
	"GET /api/v1/auth/me":                                                               "",
	"GET /api/v1/auth/sessions":                                                         "",
	"DELETE /api/v1/auth/sessions/{session_id}":                                         "",
	"GET /api/v1/auth/credentials":                                                      "",
	"DELETE /api/v1/auth/credentials/{kind}/{id}":                                       "",
	"GET /api/v1/api-keys":                                                              "",
	"GET /api/v1/jobs/{id}":                                                             "",
	"GET /api/v1/identities/{id}/submission":                                            "",
	"PUT /api/v1/identities/{id}/submission":                                            "",
	"DELETE /api/v1/identities/{id}/submission":                                         "",
	"POST /api/v1/identities/{id}/submission/test":                                      "",
	"POST /api/v1/identities/{id}/submission/oauth/start":                               "",
	"POST /api/v1/identities/{id}/verify":                                               "",
	"POST /api/v1/identities/{id}/verify-request":                                       "",
	"GET /api/v1/identities/detect-provider":                                            "",
	"PUT /api/v1/me/clientlog/telemetry_enabled":                                        "",
	"GET /api/v1/me/clientlog":                                                          "",
	"GET /api/v1/me/external-accounts":                                                  "",
	"POST /api/v1/me/imap-imports/{id}/oauth/start":                                     "",
	"POST /api/v1/tagged-address-dismissals":                                            "",
	"GET /api/v1/tagged-address-dismissals":                                             "",
	"DELETE /api/v1/tagged-address-dismissals/{base_identity_id}/{suffix}":              "",
	"POST /api/v1/tagged-address-filters/{id}/convert-to-sieve":                         "",
	"GET /api/v1/me/imap-imports/status":                                                "",
	"POST /api/v1/spam-feedback":                                                        "",
	"POST /api/v1/translate":                                                            "",
	"GET /api/v1/android/update":                                                        "",
	"GET /api/v1/android/update/apk":                                                    "",
	"POST /api/v1/clientlog":                                                            "",
	"POST /api/v1/bug-reports":                                                          "",
	"GET /api/v1/bug-reports":                                                           auth.ScopeBugReports,
	"GET /api/v1/bug-reports/{id}":                                                      auth.ScopeBugReports,
	"DELETE /api/v1/bug-reports/{id}":                                                   auth.ScopeBugReports,
	"GET /api/v1/principals/{pid}":                                                      "",
	"PATCH /api/v1/principals/{pid}":                                                    "",
	"PUT /api/v1/principals/{pid}/password":                                             "",
	"POST /api/v1/principals/{pid}/totp/enroll":                                         "",
	"POST /api/v1/principals/{pid}/totp/confirm":                                        "",
	"DELETE /api/v1/principals/{pid}/totp":                                              "",
	"POST /api/v1/principals/{pid}/api-keys":                                            "",
	"GET /api/v1/principals/{pid}/oidc-links":                                           "",
	"DELETE /api/v1/principals/{pid}/oidc-links/{provider_id}":                          "",
	"GET /api/v1/principals/{pid}/calendar-grants":                                      "",
	"DELETE /api/v1/principals/{pid}/calendar-grants/{provider}":                        "",
	"DELETE /api/v1/api-keys/{id}":                                                      "",
	"POST /api/v1/principals/{pid}/recategorise":                                        "",
	"POST /api/v1/principals/{pid}/oidc-links/begin":                                    "",
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/begin":                    "",
	"PATCH /api/v1/principals/{pid}/calendar-grants/{provider}/calendars/{calendar_id}": "",
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/events":                   "",
}

// forNarrowKeys tells a refusal of the key's scope from every other 403.
const forNarrowKeys = "insufficient_scope"

func TestNarrowKeyRoutes(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		testNarrowKeyRoutes(t, newStepUpEnv(t, fixtures.Prepare(t, newStore)))
	})
}

func testNarrowKeyRoutes(t *testing.T, e *stepUpEnv) {
	patterns := e.srv.RoutePatterns()
	for p, d := range routeDecisions {
		if _, ok := narrowKeyRoutes[p]; !ok && (d == ownRoute || d == accountRoute || d == ownerRoute) {
			t.Errorf("route %q has no entry in narrowKeyRoutes", p)
		}
	}
	for p := range narrowKeyRoutes {
		if !slices.Contains(patterns, p) {
			t.Errorf("narrowKeyRoutes names %q, which is not a route", p)
		}
	}
	if t.Failed() {
		return
	}

	// An account without a second factor, which is all a key holder would
	// need to sign in fully.
	pid := e.account(t, "plain@stepup.example.test", 0)
	client := e.browser(t)
	var narrow []auth.Scope
	for _, sc := range auth.AllScopes {
		if sc != auth.ScopeEndUser && sc != auth.ScopeAdmin {
			narrow = append(narrow, sc)
		}
	}
	keys := map[auth.Scope]map[string]string{}
	for _, sc := range narrow {
		keys[sc] = e.adminKey(t, pid, "narrow-"+string(sc), `["`+string(sc)+`"]`, false)
	}
	kept := e.keyOf(t, store.PrincipalID(pid))
	for _, pattern := range patterns {
		if routeDecisions[pattern] == openRoute {
			continue
		}
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.ReplaceAll(path, "{pid}", strconv.FormatUint(uint64(pid), 10))
		if pattern == "DELETE /api/v1/api-keys/{id}" {
			path = "/api/v1/api-keys/" + strconv.FormatUint(uint64(kept), 10)
		}
		for strings.Contains(path, "{") {
			i, j := strings.Index(path, "{"), strings.Index(path, "}")
			path = path[:i] + "999999" + path[j+1:]
		}
		for _, sc := range narrow {
			res, raw := client.raw(method, path, nil, keys[sc])
			refused := res.StatusCode == http.StatusForbidden && strings.Contains(string(raw), forNarrowKeys)
			if allowed := narrowKeyRoutes[pattern] == sc; allowed == refused || (!allowed && res.StatusCode != http.StatusForbidden) {
				t.Errorf("%s with a %s key: %d %.120s", pattern, sc, res.StatusCode, raw)
			}
		}
	}
	if _, err := e.st.Meta().GetAPIKeyByID(t.Context(), kept); err != nil {
		t.Errorf("a narrow key removed another key: %v", err)
	}
}
