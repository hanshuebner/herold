package storetest

import (
	"errors"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// testLastSuperAdmin: once there is a super-admin who can sign in, no update
// and no deletion leaves none.
func testLastSuperAdmin(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	account := func(email string, flags store.PrincipalFlags) store.Principal {
		p, err := s.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: email, Flags: flags,
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		return p
	}
	only := account("only@example.com", store.SuperAdminFlags)
	off := account("off@example.com", store.SuperAdminFlags|store.PrincipalFlagDisabled)
	for _, flags := range []store.PrincipalFlags{0, store.PrincipalFlagAdmin, store.SuperAdminMask} {
		next := only
		next.Flags = flags
		if err := s.Meta().UpdatePrincipal(ctx, next); !errors.Is(err, store.ErrLastSuperAdmin) {
			t.Fatalf("update to flags %d: %v, want ErrLastSuperAdmin", flags, err)
		}
	}
	if err := s.Meta().DeletePrincipal(ctx, only.ID); !errors.Is(err, store.ErrLastSuperAdmin) {
		t.Fatalf("delete: %v, want ErrLastSuperAdmin", err)
	}
	// A change that keeps the right, and one of an account that cannot sign
	// in, go through.
	only.DisplayName = "Only"
	if err := s.Meta().UpdatePrincipal(ctx, only); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := s.Meta().DeletePrincipal(ctx, off.ID); err != nil {
		t.Fatalf("delete the disabled super-admin: %v", err)
	}
	second := account("second@example.com", store.SuperAdminFlags)
	if err := s.Meta().DeletePrincipal(ctx, only.ID); err != nil {
		t.Fatalf("delete with another super-admin: %v", err)
	}
	second.Flags = 0
	if err := s.Meta().UpdatePrincipal(ctx, second); !errors.Is(err, store.ErrLastSuperAdmin) {
		t.Fatalf("demote the remaining one: %v, want ErrLastSuperAdmin", err)
	}
}
