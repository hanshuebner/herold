package protojmap_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// TestEventSource_SubAccountExternalAccount: a refused sign-in of a
// sub-account's import advances the ExternalAccount state on its parent's
// stream, under the parent's accountId (re #636).
func TestEventSource_SubAccountExternalAccount(t *testing.T) {
	forEachStateBackend(t, func(t *testing.T, f *stateFixture) {
		ctx := context.Background()
		meta := f.st.Meta()
		p := f.alice
		const identityID = "side-identity"
		if err := meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
			ID: identityID, PrincipalID: p.ID, Name: "Side", Email: "side@example.com", MayDelete: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := meta.MarkIdentityVerified(ctx, identityID); err != nil {
			t.Fatal(err)
		}
		imp, err := meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID: p.ID, IdentityID: identityID, AccountName: "a", Host: "imap.example.test", Port: 993,
			TLSMode: store.IMAPImportTLSModeImplicit, Username: "u",
			AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:secret"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SeparateIdentity(ctx, f.st, p.ID, identityID); err != nil {
			t.Fatalf("SeparateIdentity: %v", err)
		}

		rec := newFlushRecorder()
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- f.srv.RunEventSourceForTest(
				runCtx, slog.Default(), rec, rec, p, map[string]struct{}{"ExternalAccount": {}},
				false, 60*time.Second, meta.ReadChangeFeed,
			)
		}()
		waitForSSEEventCount(t, f.clk, rec, 1, 5*time.Second)
		if _, err := meta.SetExternalAccountRefused(ctx,
			store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: imp.ID}, true); err != nil {
			t.Fatalf("SetExternalAccountRefused: %v", err)
		}
		waitForSSEEventCount(t, f.clk, rec, 2, 5*time.Second)
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("runEventSource returned: %v", err)
		}
		events := parseSSEStateChanges(t, rec.bytes())
		acct := string(protojmap.AccountIDForPrincipal(p.ID))
		if before, after := events[0].Changed[acct]["ExternalAccount"], events[1].Changed[acct]["ExternalAccount"]; before != "0" || after != "1" {
			t.Fatalf("ExternalAccount states = %q, %q; want 0, 1", before, after)
		}
	})
}
