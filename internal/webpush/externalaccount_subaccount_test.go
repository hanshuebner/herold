package webpush

// The refused-sign-in notice for the external accounts of a sub-account
// (REQ-PUSH-110, re #636), on SQLite and Postgres.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

func TestExternalAccountPush_SubAccount(t *testing.T) {
	forBothBackends(t, func(t *testing.T, e *extEnv) {
		ctx := context.Background()
		meta := e.st.Meta()
		e.subscribe("")
		identityID := "side-" + e.unique
		address := "side-" + e.unique + "@example.test"
		if err := meta.InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
			t.Logf("InsertDomain: %v", err) // a shared database already holds it
		}
		if err := meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
			ID: identityID, PrincipalID: e.pid, Name: "side", Email: address, MayDelete: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := meta.MarkIdentityVerified(ctx, identityID); err != nil {
			t.Fatal(err)
		}
		if err := meta.UpsertIdentitySubmission(ctx, store.IdentitySubmission{
			IdentityID: identityID, SubmitHost: "smtp.example.test", SubmitPort: 587, SubmitSecurity: "starttls",
			SubmitAuthMethod: "password", SubmitUsername: "smtp-user", PasswordCT: []byte("v1:secret"),
			State: store.IdentitySubmissionStateOK,
		}); err != nil {
			t.Fatal(err)
		}
		imp, err := meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID: e.pid, IdentityID: identityID, AccountName: "a", Host: "imap.example.test", Port: 993,
			TLSMode: store.IMAPImportTLSModeImplicit, Username: "imap-user",
			AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:secret"),
		})
		if err != nil {
			t.Fatal(err)
		}
		mig, err := store.SeparateIdentity(ctx, e.st, e.pid, identityID)
		if err != nil {
			t.Fatalf("SeparateIdentity: %v", err)
		}

		// Another principal's subscriptions hear nothing: they share the
		// gateways, so a push to them would raise the counts.
		other := e.principal("bob")
		if _, err := meta.InsertPushSubscription(ctx, store.PushSubscription{
			PrincipalID: other, DeviceClientID: "bob", URL: e.web.URL(), Verified: true,
			P256DH: e.priv.PublicKey().Bytes(), Auth: e.auth,
		}); err != nil {
			t.Fatal(err)
		}

		set := func(kind store.ExternalAccountKind, id string, refused bool) {
			t.Helper()
			e.clk.Advance(time.Second)
			if _, err := meta.SetExternalAccountRefused(ctx, store.ExternalAccountRef{Kind: kind, ID: id}, refused); err != nil {
				t.Fatal(err)
			}
		}
		assert := func(kind, id, account string) {
			t.Helper()
			got := e.last()
			changed, _ := got["changed"].(map[string]any)
			types, _ := changed[fmt.Sprintf("a%d", e.pid)].(map[string]any)
			if types["ExternalAccount"] == nil {
				t.Fatalf("envelope = %v", got)
			}
			delete(got, "@type")
			delete(got, "changed")
			want := map[string]any{
				"kind": "external-account", "type": "external-account",
				"accountKind": kind, "accountId": id, "account": account,
				"url":          "/#/settings/external-accounts/" + kind + "/" + id,
				"subAccountId": string(protojmap.AccountIDForPrincipal(mig.SubPrincipalID)),
				"subAccount":   address,
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("payload = %v, want %v", got, want)
			}
		}

		for i, a := range []struct {
			kind        store.ExternalAccountKind
			id, account string
		}{
			{store.ExternalAccountIMAP, imp.ID, "imap-user"},
			{store.ExternalAccountSMTP, identityID, "smtp-user"},
		} {
			sent := i * 2
			set(a.kind, a.id, true)
			e.tick()
			e.expect(sent + 1)
			assert(string(a.kind), a.id, a.account)

			set(a.kind, a.id, true) // repeated
			e.restart()
			e.tick()
			e.expect(sent + 1)

			set(a.kind, a.id, false) // repair
			e.tick()
			e.expect(sent + 1)
			set(a.kind, a.id, true)
			e.tick()
			e.expect(sent + 2)
			assert(string(a.kind), a.id, a.account)
		}
	})
}
