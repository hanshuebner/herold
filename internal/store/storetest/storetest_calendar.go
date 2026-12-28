package storetest

import (
	"bytes"
	"errors"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// Calendar provider compliance (issue #574, migration 0123). Runs
// against both storesqlite and storepg via storetest.Run.

func testCalendar_OAuthClient(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()

	if _, err := meta.GetCalendarOAuthClient(ctx, "google"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(absent) = %v, want ErrNotFound", err)
	}
	if err := meta.UpsertCalendarOAuthClient(ctx, store.CalendarOAuthClient{}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("Upsert(empty provider) = %v, want ErrInvalidArgument", err)
	}
	c := store.CalendarOAuthClient{
		Provider:           "google",
		ClientID:           "cid",
		ClientSecretSealed: []byte{0x00, 0xff, 0x10, 'v', '1'},
		AuthURL:            "https://a.example.test/auth",
		TokenURL:           "https://a.example.test/token",
		RevokeURL:          "https://a.example.test/revoke",
		Scope:              "https://www.googleapis.com/auth/calendar.events",
	}
	if err := meta.UpsertCalendarOAuthClient(ctx, c); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, err := meta.GetCalendarOAuthClient(ctx, "google")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ClientID != "cid" || !bytes.Equal(got.ClientSecretSealed, c.ClientSecretSealed) ||
		got.AuthURL != c.AuthURL || got.TokenURL != c.TokenURL ||
		got.RevokeURL != c.RevokeURL || got.Scope != c.Scope ||
		got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("Get = %+v", got)
	}

	c.ClientID = "cid2"
	c.ClientSecretSealed = []byte("v1:other")
	if err := meta.UpsertCalendarOAuthClient(ctx, c); err != nil {
		t.Fatalf("Upsert (replace): %v", err)
	}
	got2, err := meta.GetCalendarOAuthClient(ctx, "google")
	if err != nil {
		t.Fatalf("Get after replace: %v", err)
	}
	if got2.ClientID != "cid2" || string(got2.ClientSecretSealed) != "v1:other" {
		t.Fatalf("replace not applied: %+v", got2)
	}
	if !got2.CreatedAt.Equal(got.CreatedAt) {
		t.Fatalf("CreatedAt changed on replace: %v -> %v", got.CreatedAt, got2.CreatedAt)
	}

	if err := meta.DeleteCalendarOAuthClient(ctx, "google"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := meta.DeleteCalendarOAuthClient(ctx, "google"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete(gone) = %v, want ErrNotFound", err)
	}
	if _, err := meta.GetCalendarOAuthClient(ctx, "google"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get after delete = %v", err)
	}
}

func testCalendar_Grants(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	alice := mustInsertPrincipal(t, s, "cal-alice@example.test").ID
	bob := mustInsertPrincipal(t, s, "cal-bob@example.test").ID

	if _, err := meta.GetCalendarGrant(ctx, alice, "google"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(absent) = %v, want ErrNotFound", err)
	}
	if err := meta.UpsertCalendarGrant(ctx, store.CalendarGrant{PrincipalID: 999999, Provider: "google"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Upsert(unknown principal) = %v, want ErrNotFound", err)
	}
	if err := meta.UpsertCalendarGrant(ctx, store.CalendarGrant{PrincipalID: alice, Provider: "google", Status: "bogus"}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("Upsert(bad status) = %v, want ErrInvalidArgument", err)
	}

	g := store.CalendarGrant{
		PrincipalID:        alice,
		Provider:           "google",
		RefreshTokenSealed: []byte{0, 1, 2, 0xfe},
		Scope:              "scope-a",
		AccountEmail:       "alice@gmail.example.test",
	}
	if err := meta.UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, err := meta.GetCalendarGrant(ctx, alice, "google")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != store.CalendarGrantStatusActive || !bytes.Equal(got.RefreshTokenSealed, g.RefreshTokenSealed) ||
		got.Scope != "scope-a" || got.AccountEmail != "alice@gmail.example.test" || got.PrincipalID != alice || got.Provider != "google" ||
		got.ConnectedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Fatalf("Get = %+v", got)
	}

	// The grant's last error is set, kept beside the status, cleared by an
	// empty message and by a new consent (issue #595).
	if err := meta.SetCalendarGrantError(ctx, alice, "google", "calendar list failed"); err != nil {
		t.Fatalf("SetCalendarGrantError: %v", err)
	}
	if got, _ = meta.GetCalendarGrant(ctx, alice, "google"); got.LastError != "calendar list failed" ||
		got.Status != store.CalendarGrantStatusActive {
		t.Fatalf("after SetCalendarGrantError: %+v", got)
	}
	if err := meta.SetCalendarGrantError(ctx, alice, "google", ""); err != nil {
		t.Fatalf("clear SetCalendarGrantError: %v", err)
	}
	if got, _ = meta.GetCalendarGrant(ctx, alice, "google"); got.LastError != "" {
		t.Fatalf("LastError not cleared: %q", got.LastError)
	}
	if err := meta.SetCalendarGrantError(ctx, bob, "google", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetCalendarGrantError without grant = %v", err)
	}
	if err := meta.SetCalendarGrantError(ctx, alice, "google", "stale"); err != nil {
		t.Fatalf("SetCalendarGrantError: %v", err)
	}
	if err := meta.SetCalendarGrantStatus(ctx, alice, "google", store.CalendarGrantStatusNeedsConsent); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	got, _ = meta.GetCalendarGrant(ctx, alice, "google")
	if got.Status != store.CalendarGrantStatusNeedsConsent {
		t.Fatalf("status = %q", got.Status)
	}
	if err := meta.SetCalendarGrantStatus(ctx, alice, "google", "bogus"); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("SetStatus(bogus) = %v", err)
	}
	if err := meta.SetCalendarGrantStatus(ctx, bob, "google", store.CalendarGrantStatusActive); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("SetStatus(absent) = %v, want ErrNotFound", err)
	}

	// Re-consent replaces the token and flips the status back to active.
	g.RefreshTokenSealed = []byte("v1:new")
	g.AccountEmail = "alice2@gmail.example.test"
	if err := meta.UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatalf("Upsert (replace): %v", err)
	}
	got, _ = meta.GetCalendarGrant(ctx, alice, "google")
	if got.Status != store.CalendarGrantStatusActive || string(got.RefreshTokenSealed) != "v1:new" ||
		got.AccountEmail != "alice2@gmail.example.test" {
		t.Fatalf("replace not applied: %+v", got)
	}

	if got.LastError != "" {
		t.Fatalf("re-upsert kept LastError %q", got.LastError)
	}
	if err := meta.UpsertCalendarGrant(ctx, store.CalendarGrant{PrincipalID: alice, Provider: "other"}); err != nil {
		t.Fatalf("Upsert other: %v", err)
	}
	if err := meta.UpsertCalendarGrant(ctx, store.CalendarGrant{PrincipalID: bob, Provider: "google"}); err != nil {
		t.Fatalf("Upsert bob: %v", err)
	}
	list, err := meta.ListCalendarGrants(ctx, alice)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 || list[0].Provider != "google" || list[1].Provider != "other" {
		t.Fatalf("List = %+v", list)
	}

	// Deleting a grant deletes that principal+provider's links only.
	for _, l := range []store.CalendarEventLink{
		{PrincipalID: alice, Provider: "google", ICalUID: "u1", RemoteEventID: "r1"},
		{PrincipalID: alice, Provider: "other", ICalUID: "u1", RemoteEventID: "r2"},
		{PrincipalID: bob, Provider: "google", ICalUID: "u1", RemoteEventID: "r3"},
	} {
		if err := meta.UpsertCalendarEventLink(ctx, l); err != nil {
			t.Fatalf("UpsertCalendarEventLink: %v", err)
		}
	}
	if err := meta.DeleteCalendarGrant(ctx, alice, "google"); err != nil {
		t.Fatalf("DeleteGrant: %v", err)
	}
	if err := meta.DeleteCalendarGrant(ctx, alice, "google"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("DeleteGrant(gone) = %v", err)
	}
	if _, err := meta.GetCalendarEventLink(ctx, alice, "google", "u1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link survived grant delete: %v", err)
	}
	if _, err := meta.GetCalendarEventLink(ctx, alice, "other", "u1"); err != nil {
		t.Fatalf("other-provider link: %v", err)
	}
	if _, err := meta.GetCalendarEventLink(ctx, bob, "google", "u1"); err != nil {
		t.Fatalf("other-principal link: %v", err)
	}

	// Principal deletion cascades grants and links.
	if err := meta.DeletePrincipal(ctx, alice); err != nil {
		t.Fatalf("DeletePrincipal: %v", err)
	}
	if list, err := meta.ListCalendarGrants(ctx, alice); err != nil || len(list) != 0 {
		t.Fatalf("grants after principal delete = %v, %v", list, err)
	}
	if _, err := meta.GetCalendarEventLink(ctx, alice, "other", "u1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link survived principal delete: %v", err)
	}
	if _, err := meta.GetCalendarGrant(ctx, bob, "google"); err != nil {
		t.Fatalf("bob grant: %v", err)
	}
}

func testCalendar_EventLinks(t *testing.T, s store.Store) {
	t.Helper()
	ctx := ctxT(t)
	meta := s.Meta()
	pid := mustInsertPrincipal(t, s, "cal-link@example.test").ID

	if _, err := meta.GetCalendarEventLink(ctx, pid, "google", "u"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(absent) = %v", err)
	}
	if err := meta.UpsertCalendarEventLink(ctx, store.CalendarEventLink{PrincipalID: 999999, Provider: "google", ICalUID: "u"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Upsert(unknown principal) = %v, want ErrNotFound", err)
	}
	if err := meta.UpsertCalendarEventLink(ctx, store.CalendarEventLink{PrincipalID: pid, Provider: "google"}); !errors.Is(err, store.ErrInvalidArgument) {
		t.Fatalf("Upsert(empty uid) = %v, want ErrInvalidArgument", err)
	}
	l := store.CalendarEventLink{PrincipalID: pid, Provider: "google", ICalUID: "uid-1@example.test", RemoteEventID: "evt-1", Sequence: 1}
	if err := meta.UpsertCalendarEventLink(ctx, l); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	got, err := meta.GetCalendarEventLink(ctx, pid, "google", l.ICalUID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.PrincipalID != pid || got.RemoteEventID != "evt-1" || got.Sequence != 1 || got.ResponseStatus != "" || got.UpdatedAt.IsZero() {
		t.Fatalf("Get = %+v", got)
	}
	l.RemoteEventID, l.Sequence, l.ResponseStatus = "evt-2", 4, "tentative"
	if err := meta.UpsertCalendarEventLink(ctx, l); err != nil {
		t.Fatalf("Upsert (replace): %v", err)
	}
	got, _ = meta.GetCalendarEventLink(ctx, pid, "google", l.ICalUID)
	if got.RemoteEventID != "evt-2" || got.Sequence != 4 || got.ResponseStatus != "tentative" {
		t.Fatalf("replace not applied: %+v", got)
	}
	if err := meta.DeleteCalendarEventLink(ctx, pid, "google", l.ICalUID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := meta.DeleteCalendarEventLink(ctx, pid, "google", l.ICalUID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Delete(gone) = %v", err)
	}
}

func testDataConversionRecord(t *testing.T, s store.Store) {
	ctx := ctxT(t)
	done := func() bool {
		t.Helper()
		got, err := s.Meta().DataConversionDone(ctx, "example")
		if err != nil {
			t.Fatalf("DataConversionDone: %v", err)
		}
		return got
	}
	if done() {
		t.Fatalf("done before it was recorded")
	}
	for range 2 {
		if err := s.Meta().MarkDataConversionDone(ctx, "example"); err != nil {
			t.Fatalf("MarkDataConversionDone: %v", err)
		}
	}
	if !done() {
		t.Fatalf("not done after it was recorded")
	}
}
