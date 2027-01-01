package storetest

import (
	"errors"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// testGainRights: a gain writes the account and ends its sign-ins in one
// step, and a key asked for by a credential that is gone is not created.
func testGainRights(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	meta := s.Meta()
	account := func(email string, flags store.PrincipalFlags) store.Principal {
		p, err := meta.InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: email, Flags: flags,
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		return p
	}
	key := func(pid store.PrincipalID, hash string) store.APIKey {
		k, err := meta.InsertAPIKey(ctx, store.APIKey{PrincipalID: pid, Name: hash, Hash: hash})
		if err != nil {
			t.Fatalf("InsertAPIKey: %v", err)
		}
		return k
	}
	keys := func(pid store.PrincipalID) int {
		rows, err := meta.ListAPIKeysByPrincipal(ctx, pid)
		if err != nil {
			t.Fatalf("ListAPIKeysByPrincipal: %v", err)
		}
		return len(rows)
	}
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)

	// A refused write leaves the sign-ins.
	only := account("only@gain.test", store.SuperAdminFlags)
	key(only.ID, "gain-only")
	demoted := only
	demoted.Flags = store.PrincipalFlagAdmin
	if err := meta.GainRights(ctx, store.RightsGain{Principal: demoted, Now: now}); !errors.Is(err, store.ErrLastSuperAdmin) {
		t.Fatalf("GainRights: %v, want ErrLastSuperAdmin", err)
	}
	if keys(only.ID) != 1 {
		t.Fatal("a refused gain removed a key")
	}

	p := account("p@gain.test", 0)
	sub, err := meta.InsertSubPrincipal(ctx, p.ID, store.Principal{CanonicalEmail: "sub@gain.test"})
	if err != nil {
		t.Fatalf("InsertSubPrincipal: %v", err)
	}
	if err := meta.MarkOperatorAccess(ctx, sub.ID); err != nil {
		t.Fatalf("MarkOperatorAccess: %v", err)
	}
	p, err = meta.GetPrincipalByID(ctx, p.ID)
	if err != nil || !p.Flags.Has(store.PrincipalFlagOperatorAccess) {
		t.Fatalf("parent of the marked sub-account: %v %v", p.Flags, err)
	}
	mb, err := meta.InsertMailbox(ctx, store.Mailbox{PrincipalID: sub.ID, Name: "Shared"})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	if err := meta.SetMailboxACL(ctx, mb.ID, &only.ID, store.ACLRightLookup, only.ID); err != nil {
		t.Fatalf("SetMailboxACL: %v", err)
	}
	if err := meta.SetSieveScript(ctx, p.ID, `redirect "out@elsewhere.test";`); err != nil {
		t.Fatalf("SetSieveScript: %v", err)
	}
	if err := meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: "gain-identity", PrincipalID: p.ID, Email: "p@gain.test",
		BccJSON: []byte(`[{"email":"copy@elsewhere.test"}]`),
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	asking := key(p.ID, "gain-p")

	p.Flags = store.PrincipalFlagAdmin
	if err := meta.GainRights(ctx, store.RightsGain{Principal: p, ResetAccess: true, Now: now}); err != nil {
		t.Fatalf("GainRights: %v", err)
	}
	if keys(p.ID) != 0 {
		t.Error("the gain left a key")
	}
	if ids, err := meta.ListJMAPIdentities(ctx, p.ID); err != nil || len(ids) != 1 || len(ids[0].BccJSON) != 0 {
		t.Errorf("identity copies: %+v %v", ids, err)
	}
	if acl, err := meta.GetMailboxACL(ctx, mb.ID); err != nil || len(acl) != 0 {
		t.Errorf("sub-account shares: %v %v", acl, err)
	}
	if script, err := meta.GetSieveScript(ctx, p.ID); err != nil || script != "" {
		t.Errorf("active script: %q %v", script, err)
	}
	if saved, err := meta.GetSieveScriptByName(ctx, p.ID, store.SavedSieveScriptName); err != nil || saved == "" {
		t.Errorf("saved script: %q %v", saved, err)
	}
	if _, err := meta.InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Name: "late", Hash: "gain-late", IssuedByKey: asking.ID,
	}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("key asked for by a removed key: %v, want ErrConflict", err)
	}
	if _, err := meta.InsertAPIKey(ctx, store.APIKey{
		PrincipalID: p.ID, Name: "late", Hash: "gain-late", IssuedBySession: "gone",
	}); !errors.Is(err, store.ErrConflict) {
		t.Errorf("key asked for by an ended session: %v, want ErrConflict", err)
	}
}
