package e2e

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

func idPath(base string, id uint64) string { return base + "/" + strconv.FormatUint(id, 10) }

// An operator names an account in an alias, as a list owner or as a
// moderator only when the account is in reach, so that it cannot take an
// account away from that account's operator (re #634).
func TestNamingAnAccountTakesReach(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		op := e.as(e.operator)
		other := e.account(t, "other@"+reachForeignDomain, 0)
		own := e.ownTarget()
		aliasPath := idPath("/api/v1/aliases", uint64(e.alias("mine", reachOwnDomain, own).ID))
		l := e.list(reachOwnDomain)
		listPath := idPath("/api/v1/lists", uint64(l.ID))
		for name, c := range map[string]struct {
			method, url string
			body        any
		}{
			"alias for": {"POST", "/api/v1/aliases",
				map[string]any{"local": "grab", "domain": reachOwnDomain, "target_principal_id": other}},
			"alias repointed to": {"PATCH", aliasPath, map[string]any{"target_principal_id": other}},
			"list owner": {"POST", "/api/v1/lists",
				map[string]any{"posting_address": "l" + e.next() + "@" + reachOwnDomain, "display_name": "L", "owner_principal_id": other, "arc_seal": false}},
			"list handed to": {"PATCH", listPath, map[string]any{"owner_principal_id": other}},
			"moderator":      {"POST", listPath + "/moderators", map[string]any{"principal_id": other}},
		} {
			if status, body := op(c.method, c.url, c.body); status != http.StatusForbidden {
				t.Errorf("%s an account of another domain: %d %s", name, status, body)
			}
		}
	})
}

// Redirecting or creating an address that delivers to an account out of
// reach takes reach over that account.
func TestAddressOfAnAccountOutOfReachStays(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		op := e.as(e.operator)
		root := e.account(t, "root@"+reachOwnDomain, store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
		a := e.alias("postmaster", reachOwnDomain, root)
		path := idPath("/api/v1/aliases", uint64(a.ID))
		own := e.ownTarget()
		if status, body := op(http.MethodPatch, path, map[string]any{"target_principal_id": own}); status != http.StatusForbidden {
			t.Errorf("repoint the superadmin's alias: %d %s", status, body)
		}
		if status, body := op(http.MethodDelete, path, nil); status != http.StatusForbidden {
			t.Errorf("delete the superadmin's alias: %d %s", status, body)
		}
		// An account takes the mail of its address from an alias of it.
		status, body := op(http.MethodPost, "/api/v1/principals",
			map[string]any{"email": "postmaster@" + reachOwnDomain, "random_password": true})
		if status != http.StatusForbidden {
			t.Errorf("account at the superadmin's alias address: %d %s", status, body)
		}
		status, body = op(http.MethodPost, "/api/v1/webhooks", map[string]any{
			"target_kind": "address", "target_value": "root@" + reachOwnDomain, "target_url": "https://hooks.invalid/x"})
		if status != http.StatusForbidden {
			t.Errorf("webhook on the superadmin's address: %d %s", status, body)
		}
	})
}

// The sub-accounts of an account count as the account: their addresses,
// aliases and rights decide its reach with its own.
func TestSubAccountsCountForTheParent(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		op := e.as(e.operator)
		sub := func(parent store.PrincipalID, email string) store.PrincipalID {
			p, err := e.st.Meta().InsertSubPrincipal(ctx, parent, store.Principal{
				Kind: store.PrincipalKindSubAccount, CanonicalEmail: email,
			})
			e.must(err)
			return p.ID
		}
		want := func(name string, pid store.PrincipalID, status int) {
			t.Helper()
			if got, body := op(http.MethodGet, principalPath(pid), nil); got != status {
				t.Errorf("%s: %d %s, want %d", name, got, body, status)
			}
		}
		p := e.ownTarget()
		sub(p, "side"+e.next()+"@"+reachForeignDomain)
		want("sub-account on another hosted domain", p, http.StatusForbidden)

		p = e.ownTarget()
		s := sub(p, "me"+e.next()+"@mail.elsewhere.test")
		want("sub-account hosted elsewhere", p, http.StatusOK)
		want("the sub-account itself", s, http.StatusOK)
		e.alias("sub"+e.next(), reachForeignDomain, s)
		want("alias of the sub-account on another domain", p, http.StatusForbidden)

		p = e.ownTarget()
		s = sub(p, "x"+e.next()+"@"+reachOwnDomain)
		e.domainGrant(s, reachForeignDomain)
		want("right of the sub-account", p, http.StatusForbidden)

		foreign := e.account(t, "far@"+reachForeignDomain, 0)
		want("sub-account of a foreign account", sub(foreign, "near"+e.next()+"@"+reachOwnDomain), http.StatusForbidden)
	})
}

// An account with a right on the server, or on a list of another domain,
// is out of an operator's reach.
func TestRightsBeyondTheOperatorKeepAnAccountOutOfReach(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		op := e.as(e.operator)
		grant := func(pid store.PrincipalID, kind store.GrantResourceKind, id string, level store.GrantLevel) {
			_, err := e.st.Meta().InsertGrant(ctx, store.Grant{
				SubjectKind: store.GrantSubjectPrincipal, SubjectID: uint64(pid),
				ResourceKind: kind, ResourceID: id, Level: level, Provenance: store.GrantProvenanceLocal,
			})
			e.must(err)
		}
		server, lister := e.ownTarget(), e.ownTarget()
		grant(server, store.GrantResourceServer, "", store.GrantLevelSuperadmin)
		grant(lister, store.GrantResourceList, strconv.FormatUint(uint64(e.list(reachForeignDomain).ID), 10), store.GrantLevelModerator)
		for name, pid := range map[string]store.PrincipalID{"server grant": server, "list of another domain": lister} {
			if status, body := op(http.MethodGet, principalPath(pid), nil); status != http.StatusForbidden {
				t.Errorf("%s: %d %s", name, status, body)
			}
		}
	})
}

// A webhook is the domain operator's who last set it up; a super-admin's
// new target makes it the super-admin's.
func TestWebhookRecordsTheOperatorWhoSetItUp(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		op, boss := e.as(e.operator), e.as(e.pid)
		status, body := boss(http.MethodPost, "/api/v1/webhooks", map[string]any{
			"owner_kind": "domain", "owner_id": reachOwnDomain, "target_url": "https://hooks.invalid/a"})
		if status != http.StatusCreated {
			t.Fatalf("create: %d %s", status, body)
		}
		hooks, err := e.st.Meta().ListWebhooks(ctx, store.WebhookOwnerDomain, reachOwnDomain)
		e.must(err)
		path := idPath("/api/v1/webhooks", uint64(hooks[0].ID))
		maker := func(name string, want store.PrincipalID) {
			t.Helper()
			h, err := e.st.Meta().GetWebhook(ctx, hooks[0].ID)
			e.must(err)
			if h.CreatedBy != want {
				t.Errorf("%s: maker = %d, want %d", name, h.CreatedBy, want)
			}
		}
		maker("created by the super-admin", 0)
		for _, c := range []struct {
			name string
			as   func(string, string, any) (int, string)
			body map[string]any
			want store.PrincipalID
		}{
			{"retargeted by the operator", op, map[string]any{"target_url": "https://hooks.invalid/b"}, e.operator},
			{"paused by the super-admin", boss, map[string]any{"active": false}, e.operator},
			{"retargeted by the super-admin", boss, map[string]any{"target_url": "https://hooks.invalid/c"}, 0},
		} {
			if status, body := c.as(http.MethodPatch, path, c.body); status != http.StatusOK {
				t.Fatalf("%s: %d %s", c.name, status, body)
			}
			maker(c.name, c.want)
		}
	})
}

// The last super-admin stays: nobody removes the role, disables or deletes
// the account, the account itself included. A super-admin makes another
// one, for an account with a second factor, and then either can go.
func TestLastSuperAdminStays(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		boss := e.as(e.pid)
		self := principalPath(e.pid)
		refused := func(name, method string, body any) {
			t.Helper()
			if status, got := boss(method, self, body); status != http.StatusConflict || !strings.Contains(got, "last_super_admin") {
				t.Errorf("%s: %d %s, want 409 last_super_admin", name, status, got)
			}
		}
		refused("remove the admin flag", http.MethodPatch, map[string]any{"flags": []string{}})
		refused("remove the super-admin right", http.MethodPatch, map[string]any{"super_admin": false})
		refused("disable", http.MethodPatch, map[string]any{"flags": []string{"admin", "disabled"}})
		refused("delete", http.MethodDelete, nil)

		next := e.ownTarget()
		if status, body := e.as(e.operator)(http.MethodPatch, principalPath(next), map[string]any{"super_admin": true}); status != http.StatusForbidden {
			t.Errorf("grant by an operator: %d %s", status, body)
		}
		if status, body := boss(http.MethodPatch, principalPath(next), map[string]any{"super_admin": true}); status != http.StatusConflict || !strings.Contains(body, "totp_enrollment_required") {
			t.Errorf("grant without a second factor: %d %s", status, body)
		}
		e.link(t, next, "next-subject")
		status, body := boss(http.MethodPatch, principalPath(next), map[string]any{"super_admin": true})
		if status != http.StatusOK {
			t.Fatalf("grant: %d %s", status, body)
		}
		p, err := e.st.Meta().GetPrincipalByID(ctx, next)
		e.must(err)
		if !p.Flags.Has(store.PrincipalFlagAdmin | store.PrincipalFlagSuperAdmin) {
			t.Fatalf("flags = %v", p.Flags)
		}
		// Removing the admin role removes the super-admin right with it.
		status, body = boss(http.MethodPatch, principalPath(next), map[string]any{"flags": []string{}})
		if status != http.StatusOK || strings.Contains(body, "super_admin") {
			t.Errorf("revoke of the second: %d %s", status, body)
		}
		if status, body = boss(http.MethodPatch, principalPath(next), map[string]any{"super_admin": true}); status != http.StatusOK {
			t.Fatalf("grant again: %d %s", status, body)
		}
		if status, body = boss(http.MethodPatch, self, map[string]any{"super_admin": false}); status != http.StatusOK {
			t.Errorf("stepping down with another super-admin: %d %s", status, body)
		}
	})
}

// A key an operator made for an account signs in while that operator
// reaches the account; it ends when the account gains a right the operator
// lacks, or the operator loses theirs. A key the account made itself is not
// affected.
func TestOperatorMadeKeyEndsWhenTheAccountOutranksItsMaker(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		client := e.browser(t)
		op := e.as(e.operator)
		made := func(pid store.PrincipalID) string {
			status, body := op(http.MethodPost, principalPath(pid)+"/api-keys",
				map[string]any{"label": "for-you", "scope": []string{"end-user"}})
			if status != http.StatusCreated {
				t.Fatalf("create: %d %s", status, body)
			}
			return jsonString(t, []byte(body), "key")
		}
		signsIn := func(pid store.PrincipalID, key map[string]string) int {
			res, _ := client.raw(http.MethodGet, principalPath(pid), nil, key)
			return res.StatusCode
		}
		bearer := func(plain string) map[string]string {
			return map[string]string{"Authorization": "Bearer " + plain}
		}
		user := e.ownTarget()
		theirs := bearer(made(user))
		own := e.adminKey(t, user, "own", `["end-user"]`, false)
		if got := signsIn(user, theirs); got != http.StatusOK {
			t.Fatalf("operator-made key: %d", got)
		}
		e.domainGrant(user, reachForeignDomain)
		if got := signsIn(user, theirs); got != http.StatusUnauthorized {
			t.Errorf("after the account gained a right elsewhere: %d, want 401", got)
		}
		if got := signsIn(user, own); got != http.StatusOK {
			t.Errorf("the account's own key: %d", got)
		}

		other := e.ownTarget()
		key := bearer(made(other))
		p, err := e.st.Meta().GetPrincipalByID(context.Background(), e.operator)
		e.must(err)
		p.Flags &^= store.PrincipalFlagAdmin
		e.must(e.st.Meta().UpdatePrincipal(context.Background(), p))
		if got := signsIn(other, key); got != http.StatusUnauthorized {
			t.Errorf("after the maker lost the role: %d, want 401", got)
		}
	})
}

// An account that gains the admin role starts without the sign-ins made for
// it before: its keys, tokens and sessions end.
func TestGainingTheAdminRoleEndsSignIns(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		user := e.ownTarget()
		e.link(t, user, "gains-subject")
		own := e.adminKey(t, user, "own", `["end-user"]`, false)
		e.must(e.st.Meta().UpsertSession(ctx, store.SessionRow{
			SessionID: "session-of-user", PrincipalID: user, CreatedAt: e.clk.Now(),
			ExpiresAt: e.clk.Now().Add(time.Hour),
		}))
		_, err := e.st.Meta().InsertOAuthRefreshToken(ctx, store.OAuthRefreshToken{
			Hash: "refresh-hash", ClientID: "c", PrincipalID: user, FamilyID: "fam",
			ScopeJSON: `["end-user"]`, ExpiresAt: e.clk.Now().Add(time.Hour),
		})
		e.must(err)
		status, body := e.as(e.pid)(http.MethodPatch, principalPath(user), map[string]any{"flags": []string{"admin"}})
		if status != http.StatusOK {
			t.Fatalf("grant: %d %s", status, body)
		}
		if res, _ := e.browser(t).raw(http.MethodGet, principalPath(user), nil, own); res.StatusCode != http.StatusUnauthorized {
			t.Errorf("key from before the grant: %d", res.StatusCode)
		}
		sessions, err := e.st.Meta().ListSessionsByPrincipal(ctx, user, e.clk.Now().UnixMicro())
		e.must(err)
		if len(sessions) != 0 {
			t.Errorf("sessions left: %d", len(sessions))
		}
		tokens, err := e.st.Meta().ListOAuthRefreshTokensByPrincipal(ctx, user)
		e.must(err)
		if len(tokens) != 0 {
			t.Errorf("refresh tokens left: %d", len(tokens))
		}
	})
}
