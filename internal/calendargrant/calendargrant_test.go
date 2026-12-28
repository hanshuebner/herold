package calendargrant_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite/sqlitetest"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

type env struct {
	svc  *calendargrant.Service
	fake *fakegcal.Server
	st   store.Store
	pid  store.PrincipalID
	cl   store.CalendarOAuthClient
}

// newEnv stores an OAuth client row pointing at the fake and completes a
// consent against it, leaving an active grant for one principal.
func newEnv(t *testing.T) *env {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	st := sqlitetest.Open(t, clk)
	ctx := context.Background()
	fake := fakegcal.New(t, fakegcal.Options{ClientID: "cid", ClientSecret: "secret"})
	svc := &calendargrant.Service{Store: st, DataKey: bytes.Repeat([]byte{9}, 32), Clock: clk}
	sealed, err := svc.SealSecret("secret")
	if err != nil {
		t.Fatal(err)
	}
	cl := store.CalendarOAuthClient{
		Provider: store.CalendarProviderGoogle, ClientID: "cid", ClientSecretSealed: sealed,
		AuthURL: fake.AuthURL(), TokenURL: fake.TokenURL(), RevokeURL: fake.RevokeURL(),
		Scope: "https://www.googleapis.com/auth/calendar.events " + calendargrant.ScopeCalendarList,
	}
	if err := st.Meta().UpsertCalendarOAuthClient(ctx, cl); err != nil {
		t.Fatal(err)
	}
	p, err := st.Meta().InsertPrincipal(ctx, store.Principal{Kind: store.PrincipalKindUser, CanonicalEmail: "alice@example.test"})
	if err != nil {
		t.Fatal(err)
	}

	// Consent: the fake's authorize endpoint redirects with a code.
	const redirect = "http://herold.test/callback"
	q := url.Values{
		"client_id": {"cid"}, "response_type": {"code"}, "redirect_uri": {redirect},
		"access_type": {"offline"}, "scope": {cl.Scope},
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Get(fake.AuthURL() + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	loc, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := svc.ExchangeCode(ctx, cl, loc.Query().Get("code"), "", redirect)
	if err != nil || tr.RefreshToken == "" {
		t.Fatalf("ExchangeCode: %+v %v", tr, err)
	}
	rt, err := svc.SealSecret(tr.RefreshToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
		PrincipalID: p.ID, Provider: store.CalendarProviderGoogle,
		RefreshTokenSealed: rt, Status: store.CalendarGrantStatusActive,
		AccountEmail: "alice@gmail.example.test", Scope: cl.Scope,
	}); err != nil {
		t.Fatal(err)
	}
	return &env{svc: svc, fake: fake, st: st, pid: p.ID, cl: cl}
}

func TestAccessToken_MintsAndCaches(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil || a == "" {
		t.Fatalf("AccessToken: %q %v", a, err)
	}
	b, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil || b != a {
		t.Fatalf("second AccessToken = %q (%v), want the cached %q", b, err, a)
	}
	e.svc.Forget(e.pid, store.CalendarProviderGoogle)
	c, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil || c == a {
		t.Fatalf("AccessToken after Forget = %q (%v), want a fresh token", c, err)
	}
}

func TestAccessToken_NoGrant(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.AccessToken(context.Background(), e.pid+100, store.CalendarProviderGoogle)
	if !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want ErrNoGrant", err)
	}
}

func TestAccessToken_RejectedRefreshTokenMarksNeedsConsent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.fake.RevokeAll()
	_, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle)
	if !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want ErrNoGrant", err)
	}
	g, err := e.st.Meta().GetCalendarGrant(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil || g.Status != store.CalendarGrantStatusNeedsConsent {
		t.Fatalf("grant = %+v err=%v, want needs-consent", g, err)
	}
	// A grant awaiting consent hands out no token and makes no provider call.
	if _, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle); !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want ErrNoGrant", err)
	}
}

func TestAccessToken_ProviderOutageIsTransient(t *testing.T) {
	e := newEnv(t)
	e.fake.Close()
	_, err := e.svc.AccessToken(context.Background(), e.pid, store.CalendarProviderGoogle)
	if err == nil || errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want a non-grant error", err)
	}
	g, gerr := e.st.Meta().GetCalendarGrant(context.Background(), e.pid, store.CalendarProviderGoogle)
	if gerr != nil || g.Status != store.CalendarGrantStatusActive {
		t.Fatalf("grant = %+v err=%v, want it left active", g, gerr)
	}
}

func TestRevoke_InvalidatesRefreshToken(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g, err := e.st.Meta().GetCalendarGrant(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Revoke(ctx, g, e.cl); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle); !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("AccessToken after revoke: %v, want ErrNoGrant", err)
	}
}

func TestAccessToken_GrantWithoutCalendarListScopeNeedsConsent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g, err := e.st.Meta().GetCalendarGrant(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil {
		t.Fatal(err)
	}
	if got := calendargrant.EffectiveStatus(g); got != store.CalendarGrantStatusActive {
		t.Fatalf("status with the list scope = %q", got)
	}
	g.Scope = "openid email https://www.googleapis.com/auth/calendar.events"
	if got := calendargrant.EffectiveStatus(g); got != store.CalendarGrantStatusNeedsConsent {
		t.Fatalf("status without the list scope = %q", got)
	}
	if err := e.st.Meta().UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle); !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want ErrNoGrant", err)
	}
}
