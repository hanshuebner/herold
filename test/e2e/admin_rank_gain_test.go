package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/store"
)

const gainNew = "a-password-from-the-super-admin-7"

// createdBy has op create an account with a password, and gives it a second
// factor.
func (e *reachEnv) createdBy(op func(string, string, any) (int, string), email string) store.PrincipalID {
	e.t.Helper()
	st, body := op(http.MethodPost, "/api/v1/principals", map[string]any{"email": email, "password": gainPassword})
	if st != http.StatusCreated {
		e.t.Fatalf("operator creates %s: %d %s", email, st, body)
	}
	ctx := context.Background()
	p, err := e.st.Meta().GetPrincipalByEmail(ctx, email)
	e.must(err)
	p.Flags |= store.PrincipalFlagTOTPEnabled
	e.must(e.st.Meta().UpdatePrincipal(ctx, p))
	return p.ID
}

func (e *reachEnv) mailboxGrants(pid store.PrincipalID) int {
	e.t.Helper()
	ctx := context.Background()
	boxes, err := e.st.Meta().ListMailboxes(ctx, pid)
	e.must(err)
	n := 0
	for _, mb := range boxes {
		acl, err := e.st.Meta().GetMailboxACL(ctx, mb.ID)
		e.must(err)
		n += len(acl)
	}
	return n
}

func (e *reachEnv) signsIn(email, password string) bool {
	_, err := directory.New(e.st.Meta(), nil, e.clk, nil).Authenticate(context.Background(), email, password)
	return err == nil
}

func (e *reachEnv) audited(pid store.PrincipalID, action string) []store.AuditLogEntry {
	rows, err := e.st.Meta().ListAuditLog(context.Background(), store.AuditLogFilter{Action: action, Limit: 100})
	e.must(err)
	var out []store.AuditLogEntry
	for _, r := range rows {
		if r.Subject == "principal:"+strconv.FormatUint(uint64(pid), 10) {
			out = append(out, r)
		}
	}
	return out
}

// What a domain operator set up on an account ends when the account gains
// rights, once the super-admin has seen and confirmed it (re #634).
func TestGainEndsWhatAnOperatorPrepared(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		root := e.as(e.superAdmin())
		op := e.as(e.operator)
		email := "victim@" + reachOwnDomain
		victim := e.createdBy(op, email)
		e.link(t, victim, "operator-own-subject")
		sub, err := e.st.Meta().InsertSubPrincipal(ctx, victim, store.Principal{CanonicalEmail: "sub@" + reachOwnDomain})
		e.must(err)
		for _, pid := range []store.PrincipalID{victim, sub.ID} {
			_, err := e.st.Meta().InsertMailbox(ctx, store.Mailbox{PrincipalID: pid, Name: "Shared"})
			e.must(err)
			for _, grantee := range []string{"operator@" + reachOwnDomain, "anyone"} {
				st, body := op(http.MethodPut, principalPath(pid)+"/mailboxes/Shared/acl/"+grantee, map[string]any{"rights": "lr"})
				if st >= 300 {
					t.Fatalf("operator grants %s: %d %s", grantee, st, body)
				}
			}
		}
		_, err = e.st.Meta().InsertPushSubscription(ctx, store.PushSubscription{
			PrincipalID: victim, DeviceClientID: "d", URL: "https://push.invalid/x",
			P256DH: []byte("k"), Auth: []byte("a"),
		})
		e.must(err)
		e.must(e.st.Meta().SetSieveScript(ctx, victim, `redirect "out@elsewhere.test";`))
		_, err = e.st.Meta().InsertManagedRule(ctx, store.ManagedRule{
			PrincipalID: victim, Name: "f", Enabled: true,
			Actions: []store.RuleAction{{Kind: "forward", Params: map[string]any{"to": "out@elsewhere.test"}}},
		})
		e.must(err)
		hook, err := e.st.Meta().InsertWebhook(ctx, store.Webhook{
			OwnerKind: store.WebhookOwnerPrincipal, OwnerID: principalPath(victim)[len("/api/v1/principals/"):],
			TargetURL: "https://hooks.invalid/x", HMACSecret: []byte("s"),
			DeliveryMode: store.DeliveryModeInline, Active: true,
		})
		e.must(err)

		patch := map[string]any{"super_admin": true}
		st, body := root(http.MethodPatch, principalPath(victim), patch)
		if st != http.StatusConflict || !strings.Contains(body, "access_reset_required") {
			t.Fatalf("promotion without confirmation: %d %s", st, body)
		}
		var problem struct {
			Removes []struct {
				Kind string `json:"kind"`
			} `json:"removes"`
			Keeps []struct {
				Kind string `json:"kind"`
			} `json:"keeps"`
		}
		e.must(json.Unmarshal([]byte(body), &problem))
		if len(problem.Removes) < 5 {
			t.Errorf("removes = %+v", problem.Removes)
		}
		// The second factor stays, and the super-admin is told.
		if len(problem.Keeps) != 1 || problem.Keeps[0].Kind != "second_factor" {
			t.Errorf("keeps = %+v", problem.Keeps)
		}
		if n := len(e.audited(victim, "principal.operator_access")); n != 1 {
			t.Errorf("marking audit records = %d, want 1", n)
		}
		patch["reset_access"] = map[string]any{"new_password": gainNew}
		if st, body = root(http.MethodPatch, principalPath(victim), patch); st != http.StatusOK {
			t.Fatalf("confirmed promotion: %d %s", st, body)
		}

		if e.signsIn(email, gainPassword) || !e.signsIn(email, gainNew) {
			t.Error("the password set by the operator still signs in, or the new one does not")
		}
		links, err := e.st.Meta().ListOIDCLinksByPrincipal(ctx, victim)
		e.must(err)
		if len(links) != 0 {
			t.Errorf("provider links left: %d", len(links))
		}
		if n := e.mailboxGrants(victim) + e.mailboxGrants(sub.ID); n != 0 {
			t.Errorf("mailbox grants left: %d", n)
		}
		pushes, err := e.st.Meta().ListPushSubscriptionsByPrincipal(ctx, victim)
		e.must(err)
		if len(pushes) != 0 {
			t.Errorf("push subscriptions left: %d", len(pushes))
		}
		if script, err := e.st.Meta().GetSieveScript(ctx, victim); err != nil || strings.Contains(script, "redirect") {
			t.Errorf("sieve script left: %q %v", script, err)
		}
		rules, err := e.st.Meta().ListManagedRules(ctx, victim, store.ManagedRuleFilter{})
		e.must(err)
		if len(rules) != 1 || rules[0].Enabled {
			t.Errorf("forwarding rule: %+v", rules)
		}
		if _, err := e.st.Meta().GetWebhook(ctx, hook.ID); err == nil {
			t.Error("account webhook left")
		}
		records := e.audited(victim, "principal.access_reset")
		if len(records) != 1 {
			t.Fatalf("access reset audit records = %d", len(records))
		}
		for _, kind := range []string{"password", "provider_links", "webhooks", "forwarding_script"} {
			if records[0].Metadata[kind] == "" {
				t.Errorf("the audit record does not say that %s went: %v", kind, records[0].Metadata)
			}
		}
		// The confirmation covers what was there; the next gain of an
		// untouched account needs none.
		for _, p := range []map[string]any{{"super_admin": false}, {"super_admin": true}} {
			if st, body := root(http.MethodPatch, principalPath(victim), p); st != http.StatusOK {
				t.Errorf("%v: %d %s", p, st, body)
			}
		}
	})
}

// An account only its owner and super-admins set up gains rights without a
// confirmation and keeps its credentials.
func TestGainOfAnUntouchedAccountNeedsNoConfirmation(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		root := e.as(e.superAdmin())
		email := "own@" + reachOwnDomain
		pid := e.createdBy(root, email)
		e.link(t, pid, "owners-subject")
		// A refused change and a read set nothing up.
		if st, body := e.as(e.operator)(http.MethodPatch, principalPath(pid), map[string]any{"super_admin": true}); st != http.StatusForbidden {
			t.Fatalf("operator grants: %d %s", st, body)
		}
		if st, body := e.as(e.operator)(http.MethodGet, principalPath(pid), nil); st != http.StatusOK {
			t.Fatalf("operator reads: %d %s", st, body)
		}
		if st, body := root(http.MethodPatch, principalPath(pid), map[string]any{"flags": []string{"admin"}}); st != http.StatusOK {
			t.Fatalf("admin grant: %d %s", st, body)
		}
		links, err := e.st.Meta().ListOIDCLinksByPrincipal(ctx, pid)
		e.must(err)
		if len(links) != 1 || !e.signsIn(email, gainPassword) {
			t.Errorf("the owner's credentials changed: %d links", len(links))
		}
	})
}

// A domain given to an admin account is a gain too (re #634).
func TestGainOfADomainTakesConfirmation(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		root := e.as(e.superAdmin())
		pid := e.createdBy(e.as(e.operator), "helper@"+reachOwnDomain)
		confirm := map[string]any{"new_password": gainNew}
		if st, body := root(http.MethodPatch, principalPath(pid), map[string]any{"flags": []string{"admin"}, "reset_access": confirm}); st != http.StatusOK {
			t.Fatalf("admin grant: %d %s", st, body)
		}
		// The operator, who reaches the admin account, sets it up again.
		if st, body := e.as(e.operator)(http.MethodPut, principalPath(pid)+"/password", map[string]any{"new_password": gainPassword}); st >= 300 {
			t.Fatalf("operator sets password: %d %s", st, body)
		}
		grant := map[string]any{"domain": reachForeignDomain}
		st, body := root(http.MethodPost, principalPath(pid)+"/managed-domains", grant)
		if st != http.StatusConflict || !strings.Contains(body, "access_reset_required") {
			t.Fatalf("domain grant without confirmation: %d %s", st, body)
		}
		grant["reset_access"] = confirm
		if st, body = root(http.MethodPost, principalPath(pid)+"/managed-domains", grant); st >= 300 {
			t.Fatalf("confirmed domain grant: %d %s", st, body)
		}
		if e.signsIn("helper@"+reachOwnDomain, gainPassword) {
			t.Error("the operator's password still signs in")
		}
	})
}
