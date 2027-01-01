package e2e

// admin_rank_test.go: a domain operator and accounts with more rights
// (re #634), and the gaps around admin accounts and credentials (re #635).

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

func runStepUpCase(t *testing.T, fn func(t *testing.T, e *reachEnv), mutate ...func(*protoadmin.Options)) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		e := &reachEnv{stepUpEnv: newStepUpEnv(t, fixtures.Prepare(t, newStore), mutate...), t: t}
		ctx := context.Background()
		for _, d := range []string{reachOwnDomain, reachForeignDomain} {
			e.must(e.st.Meta().InsertDomain(ctx, store.Domain{Name: d, IsLocal: true}))
		}
		e.operator = e.account(t, "operator@"+reachOwnDomain, store.PrincipalFlagAdmin)
		e.domainGrant(e.operator, reachOwnDomain)
		fn(t, e)
	})
}

// as returns a caller with an admin key of pid.
func (e *reachEnv) as(pid store.PrincipalID) func(method, url string, body any) (int, string) {
	key := e.adminKey(e.t, pid, "admin-"+e.next(), `["admin"]`, false)
	client := e.browser(e.t)
	return func(method, url string, body any) (int, string) {
		res, raw := client.raw(method, url, body, key)
		return res.StatusCode, string(raw)
	}
}

func TestOperatorCannotTakeOverSuperAdmin(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		root := e.account(t, "root@"+reachOwnDomain, store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
		op := e.as(e.operator)
		status, body := op(http.MethodPost, principalPath(root)+"/api-keys",
			map[string]any{"label": "mine", "scope": []string{"admin"}, "allow_admin_scope": true})
		if status != http.StatusForbidden {
			t.Errorf("admin key for the superadmin: %d %s", status, body)
		}
		status, body = op(http.MethodPut, principalPath(root)+"/password",
			map[string]any{"new_password": "a-new-password-for-root-1"})
		if status != http.StatusForbidden {
			t.Errorf("password of the superadmin: %d %s", status, body)
		}
	})
}

func TestOperatorCannotGrantRights(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		user := e.ownTarget()
		e.link(t, user, "user-subject")
		op := e.as(e.operator)
		// Creating operators is the super-admin's (REQ-ADM-307).
		status, body := op(http.MethodPatch, principalPath(user), map[string]any{"flags": []string{"admin"}})
		if status != http.StatusForbidden {
			t.Errorf("admin grant by an operator: %d %s", status, body)
		}
		// A bug-reports key reads the reports of every account.
		for _, pid := range []store.PrincipalID{e.operator, user} {
			status, body = op(http.MethodPost, principalPath(pid)+"/api-keys",
				map[string]any{"label": "reports", "scope": []string{"bug-reports"}})
			if status != http.StatusForbidden {
				t.Errorf("bug-reports key of account %d by an operator: %d %s", pid, status, body)
			}
		}
		if status, body = op(http.MethodGet, "/api/v1/bug-reports", nil); status != http.StatusForbidden {
			t.Errorf("bug reports for an operator: %d %s", status, body)
		}
		// An operator still manages keys and flags of its accounts.
		status, body = op(http.MethodPost, principalPath(user)+"/api-keys", map[string]any{"label": "send"})
		if status != http.StatusCreated {
			t.Errorf("mail.send key: %d %s", status, body)
		}
		status, body = op(http.MethodPatch, principalPath(user), map[string]any{"flags": []string{"disabled"}})
		if status != http.StatusOK {
			t.Errorf("disable: %d %s", status, body)
		}
	})
}

func TestAccountOwnerCannotMintForeignScopes(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		user := e.ownTarget()
		client := e.browser(t)
		// The account's own mail.send key asks for more.
		key := e.adminKey(t, user, "own", `["end-user"]`, false)
		for _, scope := range []string{"bug-reports", "admin"} {
			res, raw := client.raw(http.MethodPost, principalPath(user)+"/api-keys",
				map[string]any{"label": scope, "scope": []string{scope}, "allow_admin_scope": true}, key)
			if res.StatusCode != http.StatusForbidden {
				t.Errorf("%s key for a plain account: %d %s", scope, res.StatusCode, raw)
			}
		}
	})
}

func TestDomainDeletionEndsItsRights(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		e.domainGrant(e.operator, reachForeignDomain)
		e.claimRule(reachForeignDomain)
		e.must(e.st.Meta().UpsertDKIMKey(ctx, store.DKIMKey{
			Domain: reachForeignDomain, Selector: "s1", Algorithm: store.DKIMAlgorithmEd25519SHA256,
			PrivateKeyPEM: "private", PublicKeyB64: "public", Status: store.DKIMKeyStatusActive,
		}))
		boss := e.as(e.pid)
		if status, body := boss(http.MethodDelete, "/api/v1/domains/"+reachForeignDomain, nil); status != http.StatusNoContent {
			t.Fatalf("delete domain: %d %s", status, body)
		}
		grants, err := e.st.Meta().ListGrantsOnResource(ctx, store.GrantResourceDomain, reachForeignDomain)
		e.must(err)
		if len(grants) != 0 {
			t.Errorf("operator rights survive the domain: %+v", grants)
		}
		keys, err := e.st.Meta().ListDKIMKeys(ctx, reachForeignDomain)
		e.must(err)
		if len(keys) != 0 {
			t.Errorf("DKIM keys survive the domain: %d", len(keys))
		}
		rules, err := e.st.Meta().ListClaimMappingRules(ctx, stepUpProvider)
		e.must(err)
		if len(rules) != 0 {
			t.Errorf("claim rules for the domain survive it: %+v", rules)
		}
		kept, err := e.st.Meta().ListGrantsOnResource(ctx, store.GrantResourceDomain, reachOwnDomain)
		e.must(err)
		if len(kept) != 1 {
			t.Errorf("rights on another domain: %+v", kept)
		}
	})
}

// The domains of an account decide who administers it at the time of the
// request.
func TestOperatorReachFollowsAddresses(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		user := e.ownTarget()
		op := e.as(e.operator)
		boss := e.as(e.pid)
		if status, body := op(http.MethodGet, principalPath(user), nil); status != http.StatusOK {
			t.Fatalf("own account: %d %s", status, body)
		}
		abroad := e.alias("extra", reachForeignDomain, user)
		if status, body := op(http.MethodGet, principalPath(user), nil); status != http.StatusForbidden {
			t.Errorf("with an address abroad: %d %s", status, body)
		}
		if status, body := boss(http.MethodDelete, "/api/v1/aliases/"+strconv.FormatUint(uint64(abroad.ID), 10), nil); status != http.StatusNoContent {
			t.Fatalf("delete alias: %d %s", status, body)
		}
		if status, body := op(http.MethodGet, principalPath(user), nil); status != http.StatusOK {
			t.Errorf("address abroad removed: %d %s", status, body)
		}
	})
}

func TestAdminIsCreatedWithoutTheRole(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		boss := e.as(e.pid)
		status, body := boss(http.MethodPost, "/api/v1/principals",
			map[string]any{"email": "second@" + reachOwnDomain, "random_password": true, "flags": []string{"admin", "ignore_download_limits"}})
		if status != http.StatusCreated {
			t.Fatalf("create: %d %s", status, body)
		}
		p, err := e.st.Meta().GetPrincipalByEmail(context.Background(), "second@"+reachOwnDomain)
		e.must(err)
		if p.Flags.Has(store.PrincipalFlagAdmin) {
			t.Errorf("created as admin without a second factor")
		}
		if !p.Flags.Has(store.PrincipalFlagIgnoreDownloadLimits) {
			t.Errorf("the other flags are lost: %v", p.Flags)
		}
		for _, want := range []string{`"totp_enrollment_required":true`, `"flags":["ignore_download_limits"]`} {
			if !strings.Contains(body, want) {
				t.Errorf("response lacks %s: %s", want, body)
			}
		}
	})
}

func TestJobIsTheOwnersAndElevatedAdmins(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		user, other := e.ownTarget(), e.ownTarget()
		foreign := e.account(t, "abroad@"+reachForeignDomain, 0)
		client := e.browser(t)
		ownKey := e.adminKey(t, user, "own", `["end-user"]`, false)
		res, raw := client.raw(http.MethodPost, principalPath(user)+"/recategorise", nil, ownKey)
		if res.StatusCode != http.StatusAccepted {
			t.Fatalf("recategorise: %d %s", res.StatusCode, raw)
		}
		job := "/api/v1/jobs/" + jsonString(t, raw, "jobId")
		for name, c := range map[string]struct {
			key  map[string]string
			want int
		}{
			"owner":          {ownKey, http.StatusOK},
			"another user":   {e.adminKey(t, other, "o", `["end-user"]`, false), http.StatusNotFound},
			"another domain": {e.adminKey(t, foreign, "f", `["end-user"]`, false), http.StatusNotFound},
			"superadmin":     {e.adminKey(t, e.pid, "b", `["admin"]`, false), http.StatusOK},
			"operator":       {e.adminKey(t, e.operator, "p", `["admin"]`, false), http.StatusOK},
			"limited key":    {e.adminKey(t, e.pid, "l", `["end-user"]`, false), http.StatusNotFound},
		} {
			if res, raw := client.raw(http.MethodGet, job, nil, c.key); res.StatusCode != c.want {
				t.Errorf("%s: %d %s, want %d", name, res.StatusCode, raw, c.want)
			}
		}
		session := e.signedIn(t, e.email)
		if status, body := session.call(http.MethodGet, job, nil); status != http.StatusNotFound {
			t.Errorf("unelevated admin session: %d %v", status, body)
		}
		session.elevate()
		if status, body := session.call(http.MethodGet, job, nil); status != http.StatusOK {
			t.Errorf("elevated admin session: %d %v", status, body)
		}
	}, func(o *protoadmin.Options) { o.Categoriser = idleCategoriser{} })
}

type idleCategoriser struct{}

func (idleCategoriser) RecategoriseRecent(context.Context, store.PrincipalID, int, func(int, int)) (int, error) {
	return 0, nil
}

func jsonString(t *testing.T, raw []byte, field string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	v, _ := m[field].(string)
	return v
}

// fixedIMAPStatus reports one worker per account.
type fixedIMAPStatus struct {
	rows *[]protoadmin.IMAPImportWorkerStatus
}

func (f fixedIMAPStatus) Snapshot() []protoadmin.IMAPImportWorkerStatus { return *f.rows }

func TestOperatorSeesItsImportWorkers(t *testing.T) {
	rows := &[]protoadmin.IMAPImportWorkerStatus{}
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		own := strconv.FormatUint(uint64(e.ownTarget()), 10)
		root := strconv.FormatUint(uint64(e.pid), 10)
		*rows = []protoadmin.IMAPImportWorkerStatus{{PrincipalID: own}, {PrincipalID: root}}
		status, body := e.as(e.operator)(http.MethodGet, "/api/v1/imap-imports/status", nil)
		if status != http.StatusOK || !strings.Contains(body, `"principal_id":"`+own+`"`) ||
			strings.Contains(body, `"principal_id":"`+root+`"`) {
			t.Errorf("operator: %d %s", status, body)
		}
		status, body = e.as(e.pid)(http.MethodGet, "/api/v1/imap-imports/status", nil)
		if status != http.StatusOK || !strings.Contains(body, `"principal_id":"`+root+`"`) {
			t.Errorf("superadmin: %d %s", status, body)
		}
	}, func(o *protoadmin.Options) { o.IMAPImportStatus = fixedIMAPStatus{rows} })
}
