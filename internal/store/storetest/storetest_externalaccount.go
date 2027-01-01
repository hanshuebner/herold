package storetest

import (
	"context"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// testExternalAccountRefusal covers SetExternalAccountRefused for the three
// kinds: only a transition writes, a repeated refusal keeps RefusedSince, and
// each transition advances the ExternalAccount state and the change feed.
func testExternalAccountRefusal(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	p := mustInsertPrincipal(t, s, "external-refusal@example.com")
	identityID := mustMaterializeDefaultIdentity(t, s, p.ID)
	if err := meta.UpsertCalendarGrant(ctx, store.CalendarGrant{PrincipalID: p.ID, Provider: "google"}); err != nil {
		t.Fatalf("UpsertCalendarGrant: %v", err)
	}
	sub := store.IdentitySubmission{
		IdentityID: identityID, SubmitHost: "smtp.example.com", SubmitPort: 587,
		SubmitSecurity: "starttls", SubmitAuthMethod: "password", PasswordCT: []byte("v1:pw"),
	}
	if err := meta.UpsertIdentitySubmission(ctx, sub); err != nil {
		t.Fatalf("UpsertIdentitySubmission: %v", err)
	}
	imp, err := meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID: p.ID, AccountName: "a", Host: "imap.example.com", Port: 993,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "u",
		AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:pw"),
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}

	state := func() int64 {
		t.Helper()
		st, err := meta.GetJMAPStates(ctx, p.ID)
		if err != nil {
			t.Fatalf("GetJMAPStates: %v", err)
		}
		return st.ExternalAccount
	}
	changes := func() int {
		t.Helper()
		feed, err := meta.ReadChangeFeed(context.Background(), p.ID, 0, 1000)
		if err != nil {
			t.Fatalf("ReadChangeFeed: %v", err)
		}
		n := 0
		for _, c := range feed {
			if c.Kind == store.EntityKindExternalAccount {
				n++
			}
		}
		return n
	}
	since := func(ref store.ExternalAccountRef) int64 {
		t.Helper()
		switch ref.Kind {
		case store.ExternalAccountCalendar:
			g, err := meta.GetCalendarGrant(ctx, p.ID, ref.ID)
			if err != nil {
				t.Fatalf("GetCalendarGrant: %v", err)
			}
			if g.RefusedSince.IsZero() {
				return 0
			}
			return g.RefusedSince.UnixMicro()
		case store.ExternalAccountSMTP:
			got, err := meta.GetIdentitySubmission(ctx, ref.ID)
			if err != nil {
				t.Fatalf("GetIdentitySubmission: %v", err)
			}
			if got.RefusedSince.IsZero() {
				return 0
			}
			return got.RefusedSince.UnixMicro()
		default:
			got, err := meta.GetIMAPImportAccount(ctx, ref.ID)
			if err != nil {
				t.Fatalf("GetIMAPImportAccount: %v", err)
			}
			if got.RefusedSince.IsZero() {
				return 0
			}
			return got.RefusedSince.UnixMicro()
		}
	}

	refs := []store.ExternalAccountRef{
		{Kind: store.ExternalAccountCalendar, PrincipalID: p.ID, ID: "google"},
		{Kind: store.ExternalAccountSMTP, ID: identityID},
		{Kind: store.ExternalAccountIMAP, ID: imp.ID},
	}
	set := func(ref store.ExternalAccountRef, refused, wantChanged bool) {
		t.Helper()
		before := state()
		changed, err := meta.SetExternalAccountRefused(ctx, ref, refused)
		if err != nil || changed != wantChanged {
			t.Fatalf("%s set %v: changed = %v, %v; want %v", ref.Kind, refused, changed, err, wantChanged)
		}
		want := before
		if wantChanged {
			want++
		}
		if got := state(); got != want {
			t.Fatalf("%s set %v: state = %d, want %d", ref.Kind, refused, got, want)
		}
	}
	for _, ref := range refs {
		if since(ref) != 0 {
			t.Fatalf("%s: new account is refused", ref.Kind)
		}
		set(ref, false, false)
		set(ref, true, true)
		first := since(ref)
		if first == 0 {
			t.Fatalf("%s: RefusedSince not set", ref.Kind)
		}
		set(ref, true, false)
		if since(ref) != first {
			t.Fatalf("%s: repeated refusal moved RefusedSince", ref.Kind)
		}
		set(ref, false, true)
		if since(ref) != 0 {
			t.Fatalf("%s: recovery kept RefusedSince", ref.Kind)
		}
	}
	if got := changes(); got != 6 {
		t.Fatalf("external_account changes = %d, want 6", got)
	}

	// The submission's State drives its refusal; unreachable leaves it.
	smtp := refs[1]
	for _, step := range []struct {
		state   store.IdentitySubmissionState
		refused bool
	}{
		{store.IdentitySubmissionStateUnreachable, false},
		{store.IdentitySubmissionStateAuthFailed, true},
		{store.IdentitySubmissionStateUnreachable, true},
		{store.IdentitySubmissionStateOK, false},
		{store.IdentitySubmissionStateAuthFailed, true},
	} {
		sub.State = step.state
		if err := meta.UpsertIdentitySubmission(ctx, sub); err != nil {
			t.Fatalf("UpsertIdentitySubmission(%s): %v", step.state, err)
		}
		if got := since(smtp) != 0; got != step.refused {
			t.Fatalf("state %s: refused = %v, want %v", step.state, got, step.refused)
		}
	}

	// Deleting a refused account advances the state.
	set(refs[0], true, true)
	set(refs[2], true, true)
	for _, del := range []func() error{
		func() error { return meta.DeleteCalendarGrant(ctx, p.ID, "google") },
		func() error { return meta.DeleteIdentitySubmission(ctx, identityID) },
		func() error { return meta.DeleteIMAPImportAccount(ctx, p.ID, imp.ID) },
	} {
		before := state()
		if err := del(); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if got := state(); got != before+1 {
			t.Fatalf("delete: state = %d, want %d", got, before+1)
		}
	}
	for _, ref := range refs {
		set(ref, true, false)
	}
}
