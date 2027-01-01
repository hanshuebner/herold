package e2e

// admin_reach_routes_test.go holds every admin route to a decision about
// what a domain operator reaches through it, and checks it over HTTP on
// SQLite and Postgres (re #634, REQ-ADM-307). A route added without an
// entry here fails the test.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

type reachDecision int

const (
	// reachServer is server-wide administration: a super-admin alone.
	reachServer reachDecision = iota
	// reachAccount names an account: the operator acts on accounts whose
	// addresses are all in its domains and that hold no right it lacks.
	reachAccount
	// reachObject names an object of a domain.
	reachObject
	// reachOwner changes a right that takes domain ownership: an operator
	// is refused on its own domain too.
	reachOwner
	// reachFiltered lists objects: the operator sees those of its domains.
	reachFiltered
	// reachAnyAdmin reads server facts that belong to no domain.
	reachAnyAdmin
)

var reachDecisions = map[string]reachDecision{
	// reachAccount
	"GET /api/v1/principals/{pid}":                                                      reachAccount,
	"PATCH /api/v1/principals/{pid}":                                                    reachAccount,
	"DELETE /api/v1/principals/{pid}":                                                   reachAccount,
	"PUT /api/v1/principals/{pid}/password":                                             reachAccount,
	"POST /api/v1/principals/{pid}/totp/enroll":                                         reachAccount,
	"POST /api/v1/principals/{pid}/totp/confirm":                                        reachAccount,
	"DELETE /api/v1/principals/{pid}/totp":                                              reachAccount,
	"GET /api/v1/principals/{pid}/api-keys":                                             reachAccount,
	"POST /api/v1/principals/{pid}/api-keys":                                            reachAccount,
	"DELETE /api/v1/api-keys/{id}":                                                      reachAccount,
	"GET /api/v1/principals/{pid}/oidc-links":                                           reachAccount,
	"POST /api/v1/principals/{pid}/oidc-links/begin":                                    reachAccount,
	"DELETE /api/v1/principals/{pid}/oidc-links/{provider_id}":                          reachAccount,
	"GET /api/v1/principals/{pid}/calendar-grants":                                      reachAccount,
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/begin":                    reachAccount,
	"DELETE /api/v1/principals/{pid}/calendar-grants/{provider}":                        reachAccount,
	"PATCH /api/v1/principals/{pid}/calendar-grants/{provider}/calendars/{calendar_id}": reachAccount,
	"POST /api/v1/principals/{pid}/calendar-grants/{provider}/events":                   reachAccount,
	"GET /api/v1/admin/principals/{pid}/sessions":                                       reachAccount,
	"DELETE /api/v1/admin/principals/{pid}/sessions/{session_id}":                       reachAccount,
	"POST /api/v1/principals/{pid}/recategorise":                                        reachAccount,
	"GET /api/v1/principals/{pid}/categorisation":                                       reachAccount,
	"PUT /api/v1/principals/{pid}/categorisation":                                       reachAccount,
	"GET /api/v1/principals/{pid}/imap-imports":                                         reachAccount,
	"POST /api/v1/principals/{pid}/imap-imports":                                        reachAccount,
	"PATCH /api/v1/principals/{pid}/imap-imports/{aid}":                                 reachAccount,
	"DELETE /api/v1/principals/{pid}/imap-imports/{aid}":                                reachAccount,
	"GET /api/v1/principals/{pid}/mailboxes":                                            reachAccount,
	"GET /api/v1/principals/{pid}/mailboxes/{mailbox}/acl":                              reachAccount,
	"PUT /api/v1/principals/{pid}/mailboxes/{mailbox}/acl/{grantee}":                    reachAccount,
	"DELETE /api/v1/principals/{pid}/mailboxes/{mailbox}/acl/{grantee}":                 reachAccount,

	// reachObject
	"POST /api/v1/principals":                                          reachObject,
	"GET /api/v1/domains/{name}/dkim":                                  reachObject,
	"GET /api/v1/diag/dns-check/{domain}":                              reachObject,
	"GET /api/v1/domains/{name}/attachment-policy":                     reachObject,
	"PUT /api/v1/domains/{name}/attachment-policy":                     reachObject,
	"GET /api/v1/mailboxes/{addr}/attachment-policy":                   reachObject,
	"PUT /api/v1/mailboxes/{addr}/attachment-policy":                   reachObject,
	"POST /api/v1/aliases":                                             reachObject,
	"PATCH /api/v1/aliases/{id}":                                       reachObject,
	"DELETE /api/v1/aliases/{id}":                                      reachObject,
	"POST /api/v1/webhooks":                                            reachObject,
	"GET /api/v1/webhooks/{id}":                                        reachObject,
	"PATCH /api/v1/webhooks/{id}":                                      reachObject,
	"DELETE /api/v1/webhooks/{id}":                                     reachObject,
	"GET /api/v1/queue/{id}":                                           reachObject,
	"POST /api/v1/queue/{id}/retry":                                    reachObject,
	"POST /api/v1/queue/{id}/hold":                                     reachObject,
	"POST /api/v1/queue/{id}/release":                                  reachObject,
	"DELETE /api/v1/queue/{id}":                                        reachObject,
	"POST /api/v1/lists":                                               reachObject,
	"GET /api/v1/lists/{id}":                                           reachObject,
	"PATCH /api/v1/lists/{id}":                                         reachObject,
	"DELETE /api/v1/lists/{id}":                                        reachObject,
	"GET /api/v1/lists/{id}/members":                                   reachObject,
	"POST /api/v1/lists/{id}/members":                                  reachObject,
	"PATCH /api/v1/lists/{id}/members/{mid}":                           reachObject,
	"DELETE /api/v1/lists/{id}/members/{mid}":                          reachObject,
	"POST /api/v1/lists/{id}/members/import":                           reachObject,
	"GET /api/v1/lists/{id}/members/export":                            reachObject,
	"GET /api/v1/lists/{id}/members/summary":                           reachObject,
	"GET /api/v1/lists/{id}/held":                                      reachObject,
	"GET /api/v1/lists/{id}/held/{hid}":                                reachObject,
	"GET /api/v1/lists/{id}/held/{hid}/raw":                            reachObject,
	"POST /api/v1/lists/{id}/held/{hid}/approve":                       reachObject,
	"POST /api/v1/lists/{id}/held/{hid}/reject":                        reachObject,
	"POST /api/v1/lists/{id}/held/{hid}/discard":                       reachObject,
	"GET /api/v1/lists/{id}/moderators":                                reachObject,
	"POST /api/v1/lists/{id}/moderators":                               reachObject,
	"DELETE /api/v1/lists/{id}/moderators/{moderator_id}":              reachObject,
	"DELETE /api/v1/oidc/providers/{id}/claim-mapping-rules/{rule_id}": reachOwner,
	"POST /api/v1/oidc/providers/{id}/claim-mapping-rules":             reachOwner,

	// reachFiltered
	"GET /api/v1/principals":                              reachFiltered,
	"GET /api/v1/domains":                                 reachFiltered,
	"GET /api/v1/aliases":                                 reachFiltered,
	"GET /api/v1/webhooks":                                reachFiltered,
	"GET /api/v1/queue":                                   reachFiltered,
	"GET /api/v1/queue/stats":                             reachFiltered,
	"POST /api/v1/queue/flush":                            reachFiltered,
	"GET /api/v1/lists":                                   reachFiltered,
	"GET /api/v1/imap-imports/status":                     reachFiltered,
	"GET /api/v1/audit":                                   reachFiltered,
	"GET /api/v1/admin/system-events":                     reachFiltered,
	"GET /api/v1/admin/message-research":                  reachFiltered,
	"GET /api/v1/admin/spam-log":                          reachFiltered,
	"GET /api/v1/admin/spam-log/stats":                    reachFiltered,
	"GET /api/v1/oidc/providers/{id}/claim-mapping-rules": reachFiltered,

	// reachAnyAdmin
	"GET /api/v1/server/status":                       reachAnyAdmin,
	"GET /api/v1/spam/status":                         reachAnyAdmin,
	"GET /api/v1/admin/clientlog/stats":               reachAnyAdmin,
	"GET /api/v1/oidc/providers":                      reachAnyAdmin,
	"GET /api/v1/oidc/providers/{id}":                 reachAnyAdmin,
	"GET /api/v1/oidc/providers/{id}/claim-allowlist": reachAnyAdmin,

	// reachServer
	"POST /api/v1/domains":                                       reachServer,
	"DELETE /api/v1/domains/{name}":                              reachServer,
	"POST /api/v1/domains/{name}/dkim":                           reachServer,
	"DELETE /api/v1/domains/{name}/dkim/{selector}":              reachServer,
	"GET /api/v1/admin/operators":                                reachServer,
	"GET /api/v1/principals/{pid}/managed-domains":               reachServer,
	"POST /api/v1/principals/{pid}/managed-domains":              reachServer,
	"DELETE /api/v1/principals/{pid}/managed-domains/{domain}":   reachServer,
	"POST /api/v1/oidc/providers":                                reachServer,
	"PATCH /api/v1/oidc/providers/{id}":                          reachServer,
	"DELETE /api/v1/oidc/providers/{id}":                         reachServer,
	"PUT /api/v1/oidc/providers/{id}/authz-trusted":              reachServer,
	"POST /api/v1/oidc/providers/{id}/claim-allowlist":           reachServer,
	"DELETE /api/v1/oidc/providers/{id}/claim-allowlist/{claim}": reachServer,
	"GET /api/v1/calendar/oauth-clients":                         reachServer,
	"POST /api/v1/calendar/oauth-clients":                        reachServer,
	"GET /api/v1/calendar/oauth-clients/{provider}":              reachServer,
	"DELETE /api/v1/calendar/oauth-clients/{provider}":           reachServer,
	"GET /api/v1/server/config-check":                            reachServer,
	"GET /api/v1/certs":                                          reachServer,
	"GET /api/v1/certs/{hostname}":                               reachServer,
	"POST /api/v1/certs/{hostname}/renew":                        reachServer,
	"GET /api/v1/spam/policy":                                    reachServer,
	"PUT /api/v1/spam/policy":                                    reachServer,
	"GET /api/v1/apps":                                           reachServer,
	"POST /api/v1/apps":                                          reachServer,
	"GET /api/v1/apps/{id}":                                      reachServer,
	"PATCH /api/v1/apps/{id}":                                    reachServer,
	"DELETE /api/v1/apps/{id}":                                   reachServer,
	"POST /api/v1/apps/{id}/approve":                             reachServer,
	"POST /api/v1/apps/{id}/refresh":                             reachServer,
	"POST /api/v1/apps/{id}/rotate-secret":                       reachServer,
	"POST /api/v1/apps/{id}/disable":                             reachServer,
	"POST /api/v1/apps/{id}/enable":                              reachServer,
	"GET /api/v1/oauth2/clients":                                 reachServer,
	"POST /api/v1/oauth2/clients":                                reachServer,
	"GET /api/v1/oauth2/clients/{id}":                            reachServer,
	"PATCH /api/v1/oauth2/clients/{id}":                          reachServer,
	"DELETE /api/v1/oauth2/clients/{id}":                         reachServer,
	"GET /api/v1/admin/clientlog":                                reachServer,
	"GET /api/v1/admin/clientlog/timeline":                       reachServer,
	"POST /api/v1/admin/clientlog/livetail":                      reachServer,
	"DELETE /api/v1/admin/clientlog/livetail/{user_id}":          reachServer,
}

const (
	reachOwnDomain     = "own.example.test"
	reachForeignDomain = "foreign.example.test"
)

func TestAdminRouteReach(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		testAdminRouteReach(t, newStepUpEnv(t, fixtures.Prepare(t, newStore)))
	})
}

type reachEnv struct {
	*stepUpEnv
	t        *testing.T
	operator store.PrincipalID
	n        int
}

func (e *reachEnv) next() string {
	e.n++
	return strconv.Itoa(e.n)
}

func (e *reachEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *reachEnv) domainGrant(pid store.PrincipalID, domain string) {
	_, err := e.st.Meta().InsertGrant(context.Background(), store.Grant{
		SubjectKind: store.GrantSubjectPrincipal, SubjectID: uint64(pid),
		ResourceKind: store.GrantResourceDomain, ResourceID: domain,
		Level: store.GrantLevelOperator, Provenance: store.GrantProvenanceLocal,
	})
	e.must(err)
}

func (e *reachEnv) alias(local, domain string, target store.PrincipalID) store.Alias {
	a := store.Alias{LocalPart: local, Domain: domain, TargetPrincipal: target}
	if target == 0 {
		a.TargetAddress = "out@elsewhere.test"
	}
	got, err := e.st.Meta().InsertAlias(context.Background(), a)
	e.must(err)
	return got
}

// targets returns accounts the operator must not act on, by what keeps
// them out of reach.
func (e *reachEnv) foreignTargets() map[string]store.PrincipalID {
	n := e.next()
	super := e.account(e.t, "root"+n+"@"+reachOwnDomain, store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	foreign := e.account(e.t, "user"+n+"@"+reachForeignDomain, 0)
	mixed := e.account(e.t, "mixed"+n+"@"+reachOwnDomain, 0)
	e.alias("also"+n, reachForeignDomain, mixed)
	peer := e.account(e.t, "peer"+n+"@"+reachOwnDomain, store.PrincipalFlagAdmin)
	e.domainGrant(peer, reachForeignDomain)
	return map[string]store.PrincipalID{
		"superadmin": super, "foreign domain": foreign,
		"second address abroad": mixed, "operator of another domain": peer,
		"unknown": 999999,
	}
}

func (e *reachEnv) ownTarget() store.PrincipalID {
	return e.account(e.t, "user"+e.next()+"@"+reachOwnDomain, 0)
}

func (e *reachEnv) list(domain string) store.MailingList {
	ctx := context.Background()
	n := e.next()
	group, err := e.st.Meta().InsertPrincipal(ctx, store.Principal{
		Kind: store.PrincipalKindGroup, CanonicalEmail: "list" + n + "@" + domain,
	})
	e.must(err)
	l, err := e.st.Meta().InsertMailingList(ctx, store.MailingList{
		PrincipalID: group.ID, PostingAddress: group.CanonicalEmail, OwnerID: e.pid,
		PostingPolicy: store.MailingListPostingOpen, SubscribePolicy: store.MailingListSubscribeClosed,
	})
	e.must(err)
	return l
}

func (e *reachEnv) webhook(domain string) store.Webhook {
	h, err := e.st.Meta().InsertWebhook(context.Background(), store.Webhook{
		OwnerKind: store.WebhookOwnerDomain, OwnerID: domain,
		TargetURL: "https://hooks.invalid/" + domain, HMACSecret: []byte("secret"),
		DeliveryMode: store.DeliveryModeInline, Active: true,
	})
	e.must(err)
	return h
}

func (e *reachEnv) queueItem(domain string) store.QueueItemID {
	ctx := context.Background()
	n := e.next()
	ref, err := e.st.Blobs().Put(ctx, strings.NewReader("Subject: "+n+"\r\n\r\nx\r\n"))
	e.must(err)
	id, err := e.st.Meta().EnqueueMessage(ctx, store.QueueItem{
		MailFrom: "sender" + n + "@" + domain, RcptTo: "r@elsewhere.test",
		BodyBlobHash: ref.Hash, NextAttemptAt: e.clk.Now().Add(time.Hour),
	})
	e.must(err)
	return id
}

func (e *reachEnv) claimRule(domain string) store.ClaimMappingRule {
	r, err := e.st.Meta().InsertClaimMappingRule(context.Background(), store.ClaimMappingRule{
		ProviderName: stepUpProvider, Claim: "groups", MatchValue: "g" + e.next(),
		ResourceKind: store.GrantResourceDomain, ResourceID: domain,
		Level: store.GrantLevelOperator, CreatedBy: e.pid,
	})
	e.must(err)
	return r
}

// object builds the request for an object of domain.
func (e *reachEnv) object(pattern, domain string) (string, any) {
	_, path, _ := strings.Cut(pattern, " ")
	method, _, _ := strings.Cut(pattern, " ")
	var body any
	id := func(v uint64) { path = strings.Replace(path, "{id}", strconv.FormatUint(v, 10), 1) }
	switch {
	case pattern == "POST /api/v1/principals":
		body = map[string]any{"email": "new" + e.next() + "@" + domain, "random_password": true}
	case pattern == "POST /api/v1/aliases":
		body = map[string]any{"local": "a" + e.next(), "domain": domain, "target_address": "out@elsewhere.test"}
	case strings.HasPrefix(path, "/api/v1/aliases/"):
		id(uint64(e.alias("obj"+e.next(), domain, 0).ID))
		body = map[string]any{"target_address": "other@elsewhere.test"}
	case pattern == "POST /api/v1/webhooks":
		body = map[string]any{"owner_kind": "domain", "owner_id": domain, "target_url": "https://hooks.invalid/x"}
	case strings.HasPrefix(path, "/api/v1/webhooks/"):
		id(uint64(e.webhook(domain).ID))
		body = map[string]any{"active": false}
	case strings.HasPrefix(path, "/api/v1/queue/"):
		id(uint64(e.queueItem(domain)))
	case pattern == "POST /api/v1/lists":
		n := e.next()
		body = map[string]any{"posting_address": "n" + n + "@" + domain, "display_name": "L" + n}
	case strings.HasPrefix(path, "/api/v1/lists/"):
		id(uint64(e.list(domain).ID))
		if method == http.MethodPost && strings.HasSuffix(path, "/moderators") {
			body = map[string]any{"principal_id": uint64(e.ownTarget())}
		}
	case strings.Contains(path, "claim-mapping-rules"):
		path = strings.Replace(path, "{id}", stepUpProvider, 1)
		if method == http.MethodPost {
			body = map[string]any{"claim": "groups", "match_value": "x", "resource_kind": "domain", "resource_id": domain, "level": "operator"}
		} else {
			// The rule of an author who is not the operator.
			path = strings.Replace(path, "{rule_id}", strconv.FormatUint(uint64(e.claimRule(domain).ID), 10), 1)
		}
	case strings.HasSuffix(path, "/attachment-policy") && method == http.MethodPut:
		body = map[string]any{"policy": "accept"}
	}
	path = strings.NewReplacer("{name}", domain, "{domain}", domain, "{addr}", "someone@"+domain,
		"{mid}", "999999", "{hid}", "999999", "{moderator_id}", "999999").Replace(path)
	return path, body
}

// accountURL fills pattern with the account pid.
func (e *reachEnv) accountURL(pattern string, pid store.PrincipalID) string {
	_, path, _ := strings.Cut(pattern, " ")
	if pattern == "DELETE /api/v1/api-keys/{id}" {
		if pid == 999999 {
			return "/api/v1/api-keys/999999"
		}
		return "/api/v1/api-keys/" + strconv.FormatUint(uint64(e.keyOf(e.t, pid)), 10)
	}
	path = strings.ReplaceAll(path, "{pid}", strconv.FormatUint(uint64(pid), 10))
	for strings.Contains(path, "{") {
		i, j := strings.Index(path, "{"), strings.Index(path, "}")
		path = path[:i] + "999999" + path[j+1:]
	}
	return path
}

func testAdminRouteReach(t *testing.T, env *stepUpEnv) {
	e := &reachEnv{stepUpEnv: env, t: t}
	patterns := env.srv.RoutePatterns()
	for _, p := range patterns {
		d, ok := routeDecisions[p]
		if !ok || d == ownRoute || d == openRoute {
			continue
		}
		if _, ok := reachDecisions[p]; !ok {
			t.Errorf("route %q has no reach decision in reachDecisions", p)
		}
	}
	for p := range reachDecisions {
		if d, ok := routeDecisions[p]; !ok || d == ownRoute || d == openRoute {
			t.Errorf("reachDecisions names %q, which is not an admin route", p)
		}
	}
	if t.Failed() {
		return
	}

	ctx := context.Background()
	for _, d := range []string{reachOwnDomain, reachForeignDomain} {
		e.must(env.st.Meta().InsertDomain(ctx, store.Domain{Name: d, IsLocal: true}))
	}
	e.operator = e.account(t, "operator@"+reachOwnDomain, store.PrincipalFlagAdmin)
	e.domainGrant(e.operator, reachOwnDomain)
	key := env.adminKey(t, e.operator, "operator", `["admin"]`, false)
	client := env.browser(t)
	call := func(method, url string, body any) (int, string) {
		res, raw := client.raw(method, url, body, key)
		return res.StatusCode, string(raw)
	}

	// Seed one object of each domain for the lists.
	own, foreign := e.ownTarget(), e.account(t, "abroad@"+reachForeignDomain, 0)
	root := e.account(t, "root@"+reachOwnDomain, store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	for _, d := range []string{reachOwnDomain, reachForeignDomain} {
		e.alias("seed", d, 0)
		e.webhook(d)
		e.queueItem(d)
		e.list(d)
		e.claimRule(d)
	}
	_, _, _ = own, foreign, root

	for _, pattern := range patterns {
		decision, ok := reachDecisions[pattern]
		if !ok {
			continue
		}
		method, path, _ := strings.Cut(pattern, " ")
		switch decision {
		case reachServer:
			url := e.accountURL(pattern, e.ownTarget())
			url = strings.ReplaceAll(url, "999999", reachOwnDomain)
			if status, body := call(method, url, nil); status != http.StatusForbidden {
				t.Errorf("%s: %d %s, want 403", pattern, status, body)
			}
		case reachAccount:
			for why, pid := range e.foreignTargets() {
				if status, body := call(method, e.accountURL(pattern, pid), nil); status != http.StatusForbidden {
					t.Errorf("%s on %s: %d %s, want 403", pattern, why, status, body)
				}
			}
			status, body := call(method, e.accountURL(pattern, e.ownTarget()), nil)
			if owner := routeDecisions[pattern] == ownerRoute; owner != (status == http.StatusForbidden) {
				t.Errorf("%s on an account of its domain: %d %s", pattern, status, body)
			}
		case reachObject, reachOwner:
			url, reqBody := e.object(pattern, reachForeignDomain)
			if status, body := call(method, url, reqBody); status != http.StatusForbidden {
				t.Errorf("%s on another domain: %d %s, want 403", pattern, status, body)
			}
			if decision == reachObject {
				url, reqBody = e.object(pattern, reachOwnDomain)
				if status, body := call(method, url, reqBody); status == http.StatusForbidden {
					t.Errorf("%s on its domain: %d %s", pattern, status, body)
				}
			}
		case reachAnyAdmin:
			url := strings.ReplaceAll(path, "{id}", stepUpProvider)
			if status, body := call(method, url, nil); status == http.StatusForbidden {
				t.Errorf("%s: %d %s", pattern, status, body)
			}
		case reachFiltered:
			// Checked below.
		}
	}

	// Lists show what is of the operator's domains.
	for url, want := range map[string]string{
		"/api/v1/principals?limit=1000": reachOwnDomain,
		"/api/v1/domains":               reachOwnDomain,
		"/api/v1/aliases":               reachOwnDomain,
		"/api/v1/webhooks":              reachOwnDomain,
		"/api/v1/queue":                 reachOwnDomain,
		"/api/v1/lists":                 reachOwnDomain,
		"/api/v1/oidc/providers/" + stepUpProvider + "/claim-mapping-rules": reachOwnDomain,
		"/api/v1/imap-imports/status":                                       "",
		"/api/v1/audit":                                                     "",
		"/api/v1/admin/system-events":                                       "",
		"/api/v1/admin/message-research?sender=x@y.test":                    "",
		"/api/v1/admin/spam-log":                                            "",
		"/api/v1/admin/spam-log/stats":                                      "",
	} {
		status, body := call(http.MethodGet, url, nil)
		if status == http.StatusForbidden {
			t.Errorf("GET %s: %d %s", url, status, body)
		}
		if want != "" && !strings.Contains(body, want) {
			t.Errorf("GET %s: nothing of %s: %d %s", url, want, status, body)
		}
		if strings.Contains(body, reachForeignDomain) {
			t.Errorf("GET %s shows another domain: %s", url, body)
		}
		if url == "/api/v1/principals?limit=1000" && (strings.Contains(body, "root@") || strings.Contains(body, "mixed")) {
			t.Errorf("GET %s shows accounts out of reach: %s", url, body)
		}
	}

	// The queue counts and the flush stay within the operator's domains.
	mine, err := env.st.Meta().ListQueueItems(ctx, store.QueueFilter{SenderDomains: []string{reachOwnDomain}, Limit: 1000})
	e.must(err)
	status, body := client.raw(http.MethodGet, "/api/v1/queue/stats", nil, key)
	total := 0
	for _, q := range mine {
		if q.State == store.QueueStateQueued {
			total++
		}
	}
	if want := `"queued":` + strconv.Itoa(total); status.StatusCode != http.StatusOK || !strings.Contains(string(body), want) {
		t.Errorf("queue stats: %d %s, want %s", status.StatusCode, body, want)
	}
	theirs := e.queueItem(reachForeignDomain)
	e.must(deferQueueItem(ctx, env.st, theirs, env.clk.Now().Add(time.Hour)))
	before, err := env.st.Meta().GetQueueItem(ctx, theirs)
	e.must(err)
	if status, body := call(http.MethodPost, "/api/v1/queue/flush?state=deferred", nil); status != http.StatusOK {
		t.Errorf("flush: %d %s", status, body)
	}
	after, err := env.st.Meta().GetQueueItem(ctx, theirs)
	e.must(err)
	if !after.NextAttemptAt.Equal(before.NextAttemptAt) {
		t.Errorf("flush rescheduled an item of another domain")
	}
}

// deferQueueItem takes a queued row through inflight into deferred.
func deferQueueItem(ctx context.Context, st store.Store, id store.QueueItemID, next time.Time) error {
	q, err := st.Meta().GetQueueItem(ctx, id)
	if err != nil {
		return err
	}
	if _, err := st.Meta().ClaimDueQueueItems(ctx, q.NextAttemptAt, 1000); err != nil {
		return err
	}
	return st.Meta().RescheduleQueueItem(ctx, id, next, "tried")
}
