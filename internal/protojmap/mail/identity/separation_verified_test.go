package identity

// Separation of an Identity into a sub-account requires a verified
// address (re #615): the sub-account's canonical address is taken from
// the identity, and readers treat a canonical address as owned.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

type separationSetup func(t *testing.T) (*handlerSet, store.Store, store.Principal)

func separationBackends(t *testing.T, fn func(t *testing.T, setup separationSetup)) {
	// Identities for addresses outside the hosted domains are allowed,
	// as with the server's default identity-creation policy.
	anyDomain := func(setup separationSetup) separationSetup {
		return func(t *testing.T) (*handlerSet, store.Store, store.Principal) {
			h, st, p := setup(t)
			h.externalDomain = func(string) bool { return true }
			return h, st, p
		}
	}
	t.Run("sqlite", func(t *testing.T) { fn(t, anyDomain(newHandlersWithSubAccounts)) })
	t.Run("postgres", func(t *testing.T) { fn(t, anyDomain(newHandlersWithSubAccountsPostgres)) })
}

func setIdentity(t *testing.T, h *handlerSet, p store.Principal, body map[string]any) setResponse {
	t.Helper()
	body["accountId"] = protojmap.AccountIDForPrincipal(p.ID)
	args, _ := json.Marshal(body)
	resp, mErr := setHandler{h: h}.executeAs(p, args)
	if mErr != nil {
		t.Fatalf("Identity/set: %v", mErr)
	}
	return resp.(setResponse)
}

func separate(t *testing.T, h *handlerSet, p store.Principal, id string) setResponse {
	t.Helper()
	return setIdentity(t, h, p, map[string]any{"update": map[string]any{id: map[string]any{"separated": true}}})
}

func assertSeparationRefused(t *testing.T, h *handlerSet, st store.Store, p store.Principal, id, address string) {
	t.Helper()
	ctx := context.Background()
	resp := separate(t, h, p, id)
	se, ok := resp.NotUpdated[id]
	if !ok {
		t.Fatalf("separating unverified %s was accepted: %+v", address, resp.Updated)
	}
	if se.Type != "forbidden" || !strings.Contains(se.Description, "not verified") {
		t.Fatalf("setError = %+v; want forbidden naming the missing verification", se)
	}
	if _, err := st.Meta().GetPrincipalByEmail(ctx, address); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("principal for %s exists after refusal (err=%v)", address, err)
	}
	row, err := st.Meta().GetJMAPIdentity(ctx, id)
	if err != nil || row.PrincipalID != p.ID {
		t.Fatalf("identity moved despite refusal: %+v err=%v", row, err)
	}
}

// verifyAndSeparate marks id verified and separates it, waiting for the
// background sweep so the store can be closed afterwards.
func verifyAndSeparate(t *testing.T, h *handlerSet, st store.Store, p store.Principal, id, address string) {
	t.Helper()
	ctx := context.Background()
	if err := st.Meta().MarkIdentityVerified(ctx, id); err != nil {
		t.Fatalf("MarkIdentityVerified: %v", err)
	}
	resp := separate(t, h, p, id)
	if _, ok := resp.Updated[id]; !ok {
		t.Fatalf("separating verified %s refused: %+v", address, resp.NotUpdated)
	}
	sub, err := st.Meta().GetPrincipalByEmail(ctx, address)
	if err != nil || sub.Kind != store.PrincipalKindSubAccount || sub.ParentPrincipalID != p.ID {
		t.Fatalf("sub-account for %s = %+v err=%v", address, sub, err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		mig, err := st.Meta().GetSubAccountMigrationByIdentity(ctx, id)
		if err != nil {
			t.Fatalf("GetSubAccountMigrationByIdentity: %v", err)
		}
		if mig.Status == store.SubAccountMigrationStatusDone {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("migration still %s", mig.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func uniqueAddress(local string) string {
	return fmt.Sprintf("%s-%d@outside.test", local, time.Now().UnixNano())
}

func TestIdentity_Set_Separation_RequiresVerifiedIdentity(t *testing.T) {
	separationBackends(t, func(t *testing.T, setup separationSetup) {
		h, st, p := setup(t)
		address := uniqueAddress("victim")
		created := createIdentity(t, h, p, "ext", "External", address)
		assertSeparationRefused(t, h, st, p, created.ID, address)
		verifyAndSeparate(t, h, st, p, created.ID, address)
	})
}

// An identity's address is immutable. A different address needs a new
// Identity, which starts unverified.
func TestIdentity_Set_Separation_ChangedAddressNeedsVerification(t *testing.T) {
	separationBackends(t, func(t *testing.T, setup separationSetup) {
		h, st, p := setup(t)
		ctx := context.Background()
		address := uniqueAddress("mine")
		other := uniqueAddress("other")
		created := createIdentity(t, h, p, "ext", "External", address)
		if err := st.Meta().MarkIdentityVerified(ctx, created.ID); err != nil {
			t.Fatalf("MarkIdentityVerified: %v", err)
		}
		resp := setIdentity(t, h, p, map[string]any{"update": map[string]any{created.ID: map[string]any{"email": other}}})
		if _, ok := resp.NotUpdated[created.ID]; !ok {
			t.Fatalf("email update accepted: %+v", resp.Updated)
		}
		row, err := st.Meta().GetJMAPIdentity(ctx, created.ID)
		if err != nil {
			t.Fatalf("GetJMAPIdentity: %v", err)
		}
		row.Email = other
		if err := st.Meta().UpdateJMAPIdentity(ctx, row); err != nil {
			t.Fatalf("UpdateJMAPIdentity: %v", err)
		}
		row, err = st.Meta().GetJMAPIdentity(ctx, created.ID)
		if err != nil || row.Email != address {
			t.Fatalf("stored address = %q err=%v; want %q", row.Email, err, address)
		}

		setIdentity(t, h, p, map[string]any{"destroy": []string{created.ID}})
		changed := createIdentity(t, h, p, "ext2", "External", other)
		assertSeparationRefused(t, h, st, p, changed.ID, other)
		verifyAndSeparate(t, h, st, p, changed.ID, other)
	})
}

// A sub-account created for an unverified address (before separation
// required verification) is listed, left unchanged, and does not own the
// address for sending until its identity is verified.
func TestSubAccount_UnverifiedAddress_ListedAndNotOwned(t *testing.T) {
	separationBackends(t, func(t *testing.T, setup separationSetup) {
		h, st, p := setup(t)
		ctx := context.Background()
		address := uniqueAddress("legacy")
		created := createIdentity(t, h, p, "ext", "External", address)
		sub, err := st.Meta().InsertSubPrincipal(ctx, p.ID, store.Principal{CanonicalEmail: address})
		if err != nil {
			t.Fatalf("InsertSubPrincipal: %v", err)
		}
		if err := st.Meta().RebindJMAPIdentityPrincipal(ctx, created.ID, sub.ID); err != nil {
			t.Fatalf("RebindJMAPIdentityPrincipal: %v", err)
		}
		listed := func() *store.UnverifiedSubAccount {
			all, err := store.ListUnverifiedSubAccounts(ctx, st.Meta())
			if err != nil {
				t.Fatalf("ListUnverifiedSubAccounts: %v", err)
			}
			for i := range all {
				if all[i].SubAccount.ID == sub.ID {
					return &all[i]
				}
			}
			return nil
		}
		owns := func() bool {
			ok, err := sendpolicy.StoreChecker{Meta: st.Meta()}.PrincipalOwnsAddress(ctx, sub, address)
			if err != nil {
				t.Fatalf("PrincipalOwnsAddress: %v", err)
			}
			return ok
		}
		got := listed()
		if got == nil || got.IdentityID != created.ID || got.Parent.ID != p.ID {
			t.Fatalf("listing = %+v; want identity %s of parent %d", got, created.ID, p.ID)
		}
		if owns() {
			t.Fatalf("unverified sub-account owns %s", address)
		}
		if _, err := st.Meta().GetPrincipalByID(ctx, sub.ID); err != nil {
			t.Fatalf("sub-account gone after listing: %v", err)
		}
		if err := st.Meta().MarkIdentityVerified(ctx, created.ID); err != nil {
			t.Fatalf("MarkIdentityVerified: %v", err)
		}
		if got := listed(); got != nil {
			t.Fatalf("verified sub-account still listed: %+v", got)
		}
		if !owns() {
			t.Fatalf("verified sub-account does not own %s", address)
		}
	})
}
