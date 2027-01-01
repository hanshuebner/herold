package protowebhook_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// TestOperatorWebhookSeesMailInReachOnly: a domain operator's webhook
// receives the mail of the accounts the operator reaches at the time of
// delivery (re #634).
func TestOperatorWebhookSeesMailInReachOnly(t *testing.T) {
	h := newDispatcherHarness(t, dispatcherHarnessOptions{concurrency: 1})
	const domain = "own.example.com"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(h.store.Meta().InsertDomain(h.ctx, store.Domain{Name: domain, IsLocal: true}))
	operator, _ := h.seedPrincipalDomain(t, "operator@"+domain)
	operator.Flags = store.PrincipalFlagAdmin
	must(h.store.Meta().UpdatePrincipal(h.ctx, operator))
	grant := store.Grant{
		SubjectKind: store.GrantSubjectPrincipal, SubjectID: uint64(operator.ID),
		ResourceKind: store.GrantResourceDomain, ResourceID: domain,
		Level: store.GrantLevelOperator, Provenance: store.GrantProvenanceLocal,
	}
	_, err := h.store.Meta().InsertGrant(h.ctx, grant)
	must(err)
	root, rootBox := h.seedPrincipalDomain(t, "root@"+domain)
	root.Flags = store.PrincipalFlagAdmin | store.PrincipalFlagSuperAdmin
	must(h.store.Meta().UpdatePrincipal(h.ctx, root))
	user, userBox := h.seedPrincipalDomain(t, "user@"+domain)

	hook := func(kind store.WebhookOwnerKind, owner string, by store.PrincipalID) {
		_, err := h.store.Meta().InsertWebhook(h.ctx, store.Webhook{
			OwnerKind: kind, OwnerID: owner, TargetURL: h.receiver.URL, CreatedBy: by,
			HMACSecret: []byte("secret"), DeliveryMode: store.DeliveryModeInline, Active: true,
		})
		must(err)
	}
	hook(store.WebhookOwnerDomain, domain, operator.ID)

	// delivered sends one message to first and then one to the user, and
	// returns the deliveries of the former. One delivery runs at a time, so
	// they are over once the user's has arrived.
	sent := 0
	delivered := func(first store.Mailbox) int {
		t.Helper()
		sent++
		a, b := "a"+uintString(uint64(sent)), "b"+uintString(uint64(sent))
		h.deliverMessage(t, first, a, "Subject: "+a+"\r\n\r\nx\r\n")
		h.deliverMessage(t, userBox, b, "Subject: "+b+"\r\n\r\nx\r\n")
		for {
			req := h.waitForDelivery(t, 5*time.Second)
			if strings.Contains(string(req.body), `"subject":"`+b+`"`) {
				break
			}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		n := 0
		for _, r := range h.received {
			if strings.Contains(string(r.body), `"subject":"`+a+`"`) {
				n++
			}
		}
		return n
	}
	if got := delivered(rootBox); got != 0 {
		t.Errorf("operator's domain webhook received the superadmin's mail %d times", got)
	}
	if got := delivered(userBox); got != 1 {
		t.Errorf("mail of an account in reach: %d deliveries, want 1", got)
	}

	// The account leaves the operator's reach after the webhook exists.
	user.Flags = store.PrincipalFlagAdmin | store.PrincipalFlagSuperAdmin
	must(h.store.Meta().UpdatePrincipal(h.ctx, user))
	other, otherBox := h.seedPrincipalDomain(t, "other@"+domain)
	hook(store.WebhookOwnerPrincipal, uintString(uint64(other.ID)), 0)
	// A super-admin's webhook on one account receives that account's mail
	// alone, and marks the end of a delivery round for the user.
	hook(store.WebhookOwnerPrincipal, uintString(uint64(user.ID)), 0)
	if got := delivered(userBox); got != 1 {
		t.Errorf("after the account gained rights: %d deliveries, want the account's own hook only", got)
	}
	if got := delivered(otherBox); got != 2 {
		t.Errorf("another account's mail: %d deliveries, want the domain hook and its own", got)
	}

	// A demoted operator's webhook receives nothing more.
	operator.Flags = 0
	must(h.store.Meta().UpdatePrincipal(h.ctx, operator))
	if got := delivered(otherBox); got != 1 {
		t.Errorf("after the operator lost the role: %d deliveries, want the account's own hook only", got)
	}
}

func uintString(n uint64) string { return strconv.FormatUint(n, 10) }
