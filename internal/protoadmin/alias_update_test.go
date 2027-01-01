package protoadmin_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

type aliasAnswer struct {
	ID                uint64  `json:"id"`
	Local             string  `json:"local"`
	Domain            string  `json:"domain"`
	TargetPrincipalID uint64  `json:"target_principal_id"`
	TargetAddress     string  `json:"target_address"`
	TargetEmail       string  `json:"target_email"`
	ExpiresAt         *string `json:"expires_at"`
}

func decodeAlias(t *testing.T, buf []byte) aliasAnswer {
	t.Helper()
	var a aliasAnswer
	if err := json.Unmarshal(buf, &a); err != nil {
		t.Fatalf("decode alias: %v: %s", err, buf)
	}
	return a
}

func TestAliasUpdate_RetargetExpiryAndAudit(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			e := newMlistTestEnv(t, be, "sa-alias@example.test")
			e.insertLocalDomain(t, "lists.example")
			bob := e.h.createPrincipal(e.adminKey, "bob@lists.example")
			ctx := context.Background()

			res, buf := e.h.doRequest("POST", "/api/v1/aliases", e.adminKey, map[string]any{
				"local": "team", "domain": "lists.example", "target_principal_id": bob,
			})
			if res.StatusCode != http.StatusCreated {
				t.Fatalf("create: %d: %s", res.StatusCode, buf)
			}
			created := decodeAlias(t, buf)
			if created.TargetEmail != "bob@lists.example" {
				t.Fatalf("create target_email = %q: %s", created.TargetEmail, buf)
			}
			path := fmt.Sprintf("/api/v1/aliases/%d", created.ID)
			patch := func(body map[string]any) aliasAnswer {
				t.Helper()
				res, buf := e.h.doRequest("PATCH", path, e.adminKey, body)
				if res.StatusCode != http.StatusOK {
					t.Fatalf("PATCH %v: %d: %s", body, res.StatusCode, buf)
				}
				a := decodeAlias(t, buf)
				if a.ID != created.ID || a.Local != "team" || a.Domain != "lists.example" {
					t.Fatalf("PATCH %v changed identity: %s", body, buf)
				}
				return a
			}

			a := patch(map[string]any{"target_address": "Team@External.Example", "expires_at": "2100-01-02T03:04:05Z"})
			if a.TargetAddress != "team@external.example" || a.TargetPrincipalID != 0 || a.TargetEmail != "" || a.ExpiresAt == nil {
				t.Fatalf("to external: %+v", a)
			}
			if got, err := e.h.dir.ResolveExternalAlias(ctx, "team", "lists.example"); err != nil || got != "team@external.example" {
				t.Fatalf("ResolveExternalAlias = (%q, %v)", got, err)
			}

			// An absent field stays as it is; null clears the expiry.
			a = patch(map[string]any{"target_address": "other@external.example"})
			if a.ExpiresAt == nil || *a.ExpiresAt != "2100-01-02T03:04:05Z" {
				t.Fatalf("absent expires_at changed: %+v", a)
			}
			a = patch(map[string]any{"expires_at": nil})
			if a.ExpiresAt != nil || a.TargetAddress != "other@external.example" {
				t.Fatalf("clear expiry: %+v", a)
			}

			a = patch(map[string]any{"target_principal_id": bob})
			if a.TargetPrincipalID != bob || a.TargetAddress != "" || a.TargetEmail != "bob@lists.example" {
				t.Fatalf("to account: %+v", a)
			}
			if got, err := e.h.dir.ResolveAddress(ctx, "team", "lists.example"); err != nil || uint64(got) != bob {
				t.Fatalf("ResolveAddress = (%d, %v), want %d", got, err, bob)
			}

			res, buf = e.h.doRequest("GET", "/api/v1/aliases?domain=lists.example", e.adminKey, nil)
			var page struct {
				Items []aliasAnswer `json:"items"`
			}
			if err := json.Unmarshal(buf, &page); err != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("list: %d: %s", res.StatusCode, buf)
			}
			if len(page.Items) != 1 || page.Items[0].TargetEmail != "bob@lists.example" {
				t.Fatalf("list: %s", buf)
			}

			entries, err := e.h.Store().ListAuditLog(ctx, store.AuditLogFilter{Action: "alias.update", Limit: 100})
			if err != nil || len(entries) != 4 {
				t.Fatalf("audit entries = (%d, %v), want 4", len(entries), err)
			}
			var found bool
			for _, en := range entries {
				m := en.Metadata
				if en.Domain != "lists.example" || m["address"] != "team@lists.example" {
					t.Fatalf("audit entry: %+v", en)
				}
				if m["before_target_id"] == fmt.Sprint(bob) {
					found = m["before_expires_at"] == "" &&
						m["after_target_address"] == "team@external.example" &&
						m["after_expires_at"] == "2100-01-02T03:04:05Z"
				}
			}
			if !found {
				t.Fatalf("audit lacks before/after of the first change: %+v", entries)
			}
		})
	}
}

func TestAliasUpdate_Refusals(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			e := newMlistTestEnv(t, be, "sa-refuse@example.test")
			e.insertLocalDomain(t, "lists.example")
			bob := e.h.createPrincipal(e.adminKey, "bob@lists.example")
			res, buf := e.h.doRequest("POST", "/api/v1/aliases", e.adminKey, map[string]any{
				"local": "team", "domain": "lists.example", "target_principal_id": bob,
			})
			if res.StatusCode != http.StatusCreated {
				t.Fatalf("create: %d: %s", res.StatusCode, buf)
			}
			path := fmt.Sprintf("/api/v1/aliases/%d", decodeAlias(t, buf).ID)

			refused := func(method, path string, body any, status int, typeSlug string) {
				t.Helper()
				res, buf := e.h.doRequest(method, path, e.adminKey, body)
				if res.StatusCode != status || !strings.Contains(string(buf), "/problems/"+typeSlug) {
					t.Fatalf("%s %s %v: %d: %s, want %d %s", method, path, body, res.StatusCode, buf, status, typeSlug)
				}
				assertAccountWording(t, strings.ReplaceAll(shownProblem(t, buf), "target_principal_id", ""))
			}
			for _, body := range []map[string]any{
				{},
				{"target_principal_id": bob, "target_address": "x@external.example"},
				{"local": "other"},
				{"domain": "other.example", "target_principal_id": bob},
				{"target_principal_id": 999999},
				{"target_principal_id": 0},
				{"target_principal_id": nil},
				{"target_address": ""},
				{"target_address": nil},
				{"target_address": "not-an-email"},
				{"target_address": "x@lists.example"},
				{"expires_at": "tomorrow"},
			} {
				refused("PATCH", path, body, http.StatusBadRequest, "validation_failed")
			}
			refused("PATCH", "/api/v1/aliases/999999", map[string]any{"expires_at": nil}, http.StatusNotFound, "not_found")
			refused("POST", "/api/v1/aliases", map[string]any{
				"local": "ghost", "domain": "lists.example", "target_principal_id": 999999,
			}, http.StatusBadRequest, "validation_failed")

			// A body of zero bytes.
			req, err := http.NewRequest("PATCH", e.h.baseURL+path, strings.NewReader(""))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+e.adminKey)
			res, err = e.h.client.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			buf, _ = io.ReadAll(res.Body)
			_ = res.Body.Close()
			if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(buf), "validation_failed") {
				t.Fatalf("empty body: %d: %s", res.StatusCode, buf)
			}

			entries, err := e.h.Store().ListAuditLog(context.Background(), store.AuditLogFilter{Action: "alias.update", Limit: 10})
			if err != nil || len(entries) != 0 {
				t.Fatalf("refused requests audited: (%d, %v)", len(entries), err)
			}
		})
	}
}

// A domain-limited operator creates and changes the aliases of its domains
// alone, and the audit entry carries the alias's domain.
// An account that is no admin is refused.
func TestAliasUpdate_Authorisation(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			e := newMlistTestEnv(t, be, "sa-authz@example.test")
			e.insertLocalDomain(t, "alpha.example")
			e.insertLocalDomain(t, "beta.example")
			bob := e.h.createPrincipal(e.adminKey, "bob@alpha.example")
			_, opKey := e.createOperator(t, "op@alpha.example", "alpha.example")
			_, userKey := e.h.createAPIKey(e.adminKey, bob)

			for _, d := range []string{"alpha.example", "beta.example"} {
				creator, own := opKey, d == "alpha.example"
				if !own {
					res, buf := e.h.doRequest("POST", "/api/v1/aliases", opKey, map[string]any{
						"local": "team", "domain": d, "target_principal_id": bob,
					})
					if res.StatusCode != http.StatusForbidden {
						t.Fatalf("operator create on %s: %d: %s", d, res.StatusCode, buf)
					}
					creator = e.adminKey
				}
				res, buf := e.h.doRequest("POST", "/api/v1/aliases", creator, map[string]any{
					"local": "team", "domain": d, "target_principal_id": bob,
				})
				if res.StatusCode != http.StatusCreated {
					t.Fatalf("operator create on %s: %d: %s", d, res.StatusCode, buf)
				}
				path := fmt.Sprintf("/api/v1/aliases/%d", decodeAlias(t, buf).ID)
				body := map[string]any{"target_address": "team@external.example"}
				if res, buf = e.h.doRequest("PATCH", path, userKey, body); res.StatusCode != http.StatusForbidden {
					t.Fatalf("non-admin PATCH: %d: %s", res.StatusCode, buf)
				}
				want := http.StatusOK
				if !own {
					want = http.StatusForbidden
				}
				if res, buf = e.h.doRequest("PATCH", path, opKey, body); res.StatusCode != want {
					t.Fatalf("operator PATCH on %s: %d: %s", d, res.StatusCode, buf)
				}
			}
		})
	}
}
