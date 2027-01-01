package storetest

import (
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// testSignInEnds: the writes that end an account's sign-ins are reported,
// other writes are not (re #642).
func testSignInEnds(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	meta := s.Meta()
	account := func(email string) store.Principal {
		p, err := meta.InsertPrincipal(ctx, store.Principal{Kind: store.PrincipalKindUser, CanonicalEmail: email})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		return p
	}
	check := func(name string, want bool, write func(p store.Principal) error) {
		t.Helper()
		p := account(name + "@signin.test")
		mark := meta.SignIns().Mark()
		told := make(chan struct{})
		stop := meta.SignIns().OnEnd(p.ID, mark, func() { close(told) })
		defer stop()
		if err := write(p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := meta.SignIns().EndedSince(p.ID, mark); got != want {
			t.Errorf("%s: ended = %v, want %v", name, got, want)
		}
		if want {
			select {
			case <-told:
			case <-time.After(10 * time.Second):
				t.Errorf("%s: the watcher was not told", name)
			}
		}
	}
	update := func(change func(*store.Principal)) func(store.Principal) error {
		return func(p store.Principal) error {
			change(&p)
			return meta.UpdatePrincipal(ctx, p)
		}
	}
	check("password", true, update(func(p *store.Principal) { p.PasswordHash = "other" }))
	check("disable", true, update(func(p *store.Principal) { p.Flags |= store.PrincipalFlagDisabled }))
	check("admin", true, update(func(p *store.Principal) { p.Flags |= store.PrincipalFlagAdmin }))
	check("name", false, update(func(p *store.Principal) { p.DisplayName = "x" }))
	check("totp", false, update(func(p *store.Principal) { p.Flags |= store.PrincipalFlagTOTPEnabled }))
	check("gain", true, func(p store.Principal) error {
		return meta.GainRights(ctx, store.RightsGain{Principal: p, Now: time.Now()})
	})
	check("delete", true, func(p store.Principal) error { return meta.DeletePrincipal(ctx, p.ID) })
}
