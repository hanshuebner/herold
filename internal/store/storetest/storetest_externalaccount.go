package storetest

import (
	"context"
	"testing"
	"time"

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

	// The conditional writes keep the time of the refusal in step with the
	// state they write.
	read := func() store.IdentitySubmission {
		t.Helper()
		got, err := meta.GetIdentitySubmission(ctx, identityID)
		if err != nil {
			t.Fatalf("GetIdentitySubmission: %v", err)
		}
		return got
	}
	for _, step := range []struct {
		name    string
		write   func(store.IdentitySubmission) error
		refused bool
		changes int64
	}{
		{"set ok", func(r store.IdentitySubmission) error {
			return meta.SetIdentitySubmissionState(ctx, r, store.IdentitySubmissionStateOK, r.StateAt.Add(time.Second))
		}, false, 1},
		{"set auth-failed", func(r store.IdentitySubmission) error {
			return meta.SetIdentitySubmissionState(ctx, r, store.IdentitySubmissionStateAuthFailed, r.StateAt.Add(time.Second))
		}, true, 1},
		{"set unreachable", func(r store.IdentitySubmission) error {
			return meta.SetIdentitySubmissionState(ctx, r, store.IdentitySubmissionStateUnreachable, r.StateAt.Add(time.Second))
		}, true, 0},
		{"keep password", func(r store.IdentitySubmission) error {
			return meta.UpdateIdentitySubmissionKeepingPassword(ctx, r, "user")
		}, false, 1},
		{"set auth-failed again", func(r store.IdentitySubmission) error {
			return meta.SetIdentitySubmissionState(ctx, r, store.IdentitySubmissionStateAuthFailed, r.StateAt.Add(time.Second))
		}, true, 1},
	} {
		before := state()
		if err := step.write(read()); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got := since(smtp) != 0; got != step.refused || state() != before+step.changes {
			t.Fatalf("%s: refused = %v, state +%d; want %v, +%d", step.name, got, state()-before, step.refused, step.changes)
		}
	}

	// A disabled import attempts no sign-in, so it is not refused.
	imap := refs[2]
	setImportState := func(st store.IMAPImportAccountState) {
		t.Helper()
		if err := meta.SetIMAPImportAccountState(ctx, imp.ID, st, "", nil); err != nil {
			t.Fatalf("SetIMAPImportAccountState: %v", err)
		}
	}
	updateImport := func(st store.IMAPImportAccountState) {
		t.Helper()
		if _, err := meta.UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
			ID: imp.ID, PrincipalID: p.ID, AccountName: imp.AccountName, Host: imp.Host, Port: imp.Port,
			TLSMode: imp.TLSMode, Username: imp.Username, AuthMethod: imp.AuthMethod, State: st,
		}); err != nil {
			t.Fatalf("UpdateIMAPImportAccount: %v", err)
		}
	}
	for _, disable := range []func(store.IMAPImportAccountState){setImportState, updateImport} {
		set(imap, true, true)
		before := state()
		disable(store.IMAPImportAccountStateDisabled)
		if since(imap) != 0 || state() != before+1 {
			t.Fatalf("disable: since = %d, state +%d; want 0, +1", since(imap), state()-before)
		}
		// An attempt that ends after the import was disabled.
		set(imap, true, false)
		disable(store.IMAPImportAccountStateEnabled)
	}

	// Deleting a refused account advances the state.
	set(refs[0], true, true)
	set(imap, true, true)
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

// testExternalAccountCascade: a refused account that leaves its principal by a
// cascade or a rebind advances the ExternalAccount state.
func testExternalAccountCascade(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	owner := mustInsertPrincipal(t, s, "external-cascade@example.com")
	other := mustInsertPrincipal(t, s, "external-cascade-other@example.com")
	state := func(p store.Principal) int64 {
		t.Helper()
		st, err := meta.GetJMAPStates(ctx, p.ID)
		if err != nil {
			t.Fatalf("GetJMAPStates: %v", err)
		}
		return st.ExternalAccount
	}
	refuse := func(ref store.ExternalAccountRef) {
		t.Helper()
		if changed, err := meta.SetExternalAccountRefused(ctx, ref, true); err != nil || !changed {
			t.Fatalf("refuse %s: %v, %v", ref.Kind, changed, err)
		}
	}
	identity := func(id string, p store.Principal) {
		t.Helper()
		if err := meta.InsertJMAPIdentity(ctx, store.JMAPIdentity{
			ID: id, PrincipalID: p.ID, Name: id, Email: p.CanonicalEmail, MayDelete: true,
		}); err != nil {
			t.Fatalf("InsertJMAPIdentity: %v", err)
		}
	}
	submission := func(id string) {
		t.Helper()
		if err := meta.UpsertIdentitySubmission(ctx, store.IdentitySubmission{
			IdentityID: id, SubmitHost: "smtp.example.com", SubmitPort: 587,
			SubmitSecurity: "starttls", SubmitAuthMethod: "password", PasswordCT: []byte("v1:pw"),
		}); err != nil {
			t.Fatalf("UpsertIdentitySubmission: %v", err)
		}
		refuse(store.ExternalAccountRef{Kind: store.ExternalAccountSMTP, ID: id})
	}
	imported := func(identityID string, p store.Principal) string {
		t.Helper()
		acc, err := meta.CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
			PrincipalID: p.ID, IdentityID: identityID, AccountName: "a " + identityID, Host: "imap.example.com", Port: 993,
			TLSMode: store.IMAPImportTLSModeImplicit, Username: "u " + identityID,
			AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:pw"),
		})
		if err != nil {
			t.Fatalf("CreateIMAPImportAccount: %v", err)
		}
		refuse(store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: acc.ID})
		return acc.ID
	}
	// step runs do and asserts how far each state moved.
	step := func(name string, ownerMoves, otherMoves int64, do func() error) {
		t.Helper()
		a, b := state(owner), state(other)
		if err := do(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if state(owner)-a != ownerMoves || state(other)-b != otherMoves {
			t.Errorf("%s: states moved %d, %d; want %d, %d",
				name, state(owner)-a, state(other)-b, ownerMoves, otherMoves)
		}
	}

	identity("9001", owner)
	submission("9001")
	step("destroy identity with a refused submission", 1, 0, func() error { return meta.DeleteJMAPIdentity(ctx, "9001") })

	identity("9002", owner)
	imported("9002", owner)
	step("destroy identity with a refused import", 1, 0, func() error { return meta.DeleteJMAPIdentity(ctx, "9002") })

	identity("9003", owner)
	submission("9003")
	accountID := imported("9003", owner)
	step("rebind identity", 1, 1, func() error { return meta.RebindJMAPIdentityPrincipal(ctx, "9003", other.ID) })
	step("rebind import", 1, 1, func() error { return meta.RebindIMAPImportAccountPrincipal(ctx, accountID, other.ID, 0) })

	identity("9004", other)
	imported("9004", owner)
	before := state(owner)
	if err := meta.DeletePrincipal(ctx, other.ID); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if got := state(owner) - before; got != 1 {
		t.Errorf("delete the principal of the identity: state moved %d, want 1", got)
	}
}
