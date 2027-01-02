package protoadmin_test

// Acceptance tests for the external accounts of sub-accounts (re #636): an
// identity separated with store.SeparateIdentity, seen and repaired by its
// parent over REST, and refused to every other principal. Each runs on SQLite
// and, with HEROLD_PG_DSN set, on Postgres. The EventSource, push and
// IMAPImport legs are in protojmap, webpush and protojmap/mail/imapimport.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/imapimport"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakeidp"
	"github.com/hanshuebner/herold/internal/testfakes/fakesmtp"
)

const subAddress = "side@example.test"

// subAccountEnv is an externalEnv signed in as a parent that is no admin.
type subAccountEnv struct {
	*externalEnv
	adminKey   string
	sub        store.PrincipalID
	identityID string
}

// newSubAccountEnv creates a parent with one verified identity. setup gives
// the identity its external accounts before separate moves them.
func newSubAccountEnv(t *testing.T, open externalStore, opts protoadmin.Options) *subAccountEnv {
	t.Helper()
	e := newExternalEnv(t, open, opts)
	s := &subAccountEnv{externalEnv: e, adminKey: e.key}
	s.key, s.pid = s.newUser("parent@example.test")
	s.identityID = s.newIdentity(s.pid, subAddress)
	return s
}

func (s *subAccountEnv) newUser(email string) (string, store.PrincipalID) {
	s.t.Helper()
	key := s.createUser(s.adminKey, email)
	p, err := s.fs.Meta().GetPrincipalByEmail(context.Background(), email)
	if err != nil {
		s.t.Fatal(err)
	}
	return key, p.ID
}

func (s *subAccountEnv) newIdentity(pid store.PrincipalID, email string) string {
	s.t.Helper()
	id := "identity-" + email
	ctx := context.Background()
	if err := s.fs.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: id, PrincipalID: pid, Name: "Side", Email: email, MayDelete: true,
	}); err != nil {
		s.t.Fatal(err)
	}
	if err := s.fs.Meta().MarkIdentityVerified(ctx, id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

func (s *subAccountEnv) separate(parent store.PrincipalID, identityID string) store.PrincipalID {
	s.t.Helper()
	mig, err := store.SeparateIdentity(context.Background(), s.fs, parent, identityID)
	if err != nil {
		s.t.Fatalf("SeparateIdentity: %v", err)
	}
	return mig.SubPrincipalID
}

// identityImport creates an import bound to the identity.
func (s *subAccountEnv) identityImport(port int, method store.IMAPImportAuthMethod, credential string, key []byte) store.IMAPImportAccount {
	s.t.Helper()
	sealed, err := secrets.Seal(key, []byte(credential))
	if err != nil {
		s.t.Fatal(err)
	}
	acc, err := s.fs.Meta().CreateIMAPImportAccount(context.Background(), store.IMAPImportAccountCreate{
		PrincipalID: s.pid, IdentityID: s.identityID, AccountName: "fake", Host: "127.0.0.1", Port: port,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "import@fakeimap.test",
		AuthMethod: method, CredentialCT: sealed,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return acc
}

func (s *subAccountEnv) refuse(kind store.ExternalAccountKind, id string) {
	s.t.Helper()
	if _, err := s.fs.Meta().SetExternalAccountRefused(context.Background(),
		store.ExternalAccountRef{Kind: kind, ID: id}, true); err != nil {
		s.t.Fatal(err)
	}
}

func (s *subAccountEnv) state(pid store.PrincipalID) int64 {
	s.t.Helper()
	st, err := s.fs.Meta().GetJMAPStates(context.Background(), pid)
	if err != nil {
		s.t.Fatal(err)
	}
	return st.ExternalAccount
}

// advanced asserts that the parent's ExternalAccount state moved by n since
// the previous call and that the sub-principal carries none.
func (s *subAccountEnv) advanced(step string, n int64) {
	s.t.Helper()
	got := s.state(s.pid)
	if got != s.seq+n {
		s.t.Fatalf("%s: parent ExternalAccount = %d, want %d", step, got, s.seq+n)
	}
	s.seq = got
	if sub := s.state(s.sub); sub != 0 {
		s.t.Fatalf("%s: sub-principal ExternalAccount = %d, want 0", step, sub)
	}
}

func (s *subAccountEnv) assertSub(id string) {
	s.t.Helper()
	got := s.entry(id)
	want := string(protojmap.AccountIDForPrincipal(s.sub))
	if got.SubAccount == nil || got.SubAccount.ID != want || got.SubAccount.Name != subAddress {
		s.t.Fatalf("sub_account of %s = %+v, want %s %s", id, got.SubAccount, want, subAddress)
	}
}

func TestExternalAccounts_SubAccountListAndState(t *testing.T) {
	eachExternalBackend(t, testSubAccountListAndState)
}

func testSubAccountListAndState(t *testing.T, open externalStore) {
	s := newSubAccountEnv(t, open, protoadmin.Options{})
	s.passwordSMTP(s.identityID, fakesmtp.New(t, fakesmtp.Options{}))
	imp := s.identityImport(1, store.IMAPImportAuthMethodPassword, "x", testDataKey)
	own, err := s.fs.Meta().CreateIMAPImportAccount(context.Background(), store.IMAPImportAccountCreate{
		PrincipalID: s.pid, AccountName: "own", Host: "imap.example.test", Port: 993,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "own@example.test",
		AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.refuse(store.ExternalAccountSMTP, s.identityID)
	s.refuse(store.ExternalAccountIMAP, imp.ID)
	s.seq = s.state(s.pid)

	// Each refused account that moves changes the parent's list once.
	s.sub = s.separate(s.pid, s.identityID)
	s.advanced("separated", 2)
	for _, id := range []string{s.identityID, imp.ID} {
		s.assertSub(id)
		if got := s.entry(id); got.State != "refused" {
			t.Fatalf("entry = %+v", got)
		}
	}
	if got := s.entry(own.ID); got.SubAccount != nil {
		t.Fatalf("own entry names a sub-account: %+v", got)
	}

	// Removing the sub-account hands the accounts back.
	if err := store.RemoveSubAccount(context.Background(), s.fs, s.sub, false); err != nil {
		t.Fatalf("RemoveSubAccount: %v", err)
	}
	got := s.state(s.pid)
	if got != s.seq+2 {
		t.Fatalf("removed: parent ExternalAccount = %d, want %d", got, s.seq+2)
	}
	for _, id := range []string{s.identityID, imp.ID} {
		if e := s.entry(id); e.SubAccount != nil {
			t.Fatalf("entry after removal = %+v", e)
		}
	}
}

// TestExternalAccounts_SubAccountDeletes: deleting the identity or purging the
// sub-account advances the parent's state for each refused account.
func TestExternalAccounts_SubAccountDeletes(t *testing.T) {
	for _, tc := range []struct {
		name string
		del  func(s *subAccountEnv) error
	}{
		{"identity", func(s *subAccountEnv) error {
			return s.fs.Meta().DeleteJMAPIdentity(context.Background(), s.identityID)
		}},
		{"purge", func(s *subAccountEnv) error {
			return store.RemoveSubAccount(context.Background(), s.fs, s.sub, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eachExternalBackend(t, func(t *testing.T, open externalStore) {
				s := newSubAccountEnv(t, open, protoadmin.Options{})
				s.passwordSMTP(s.identityID, fakesmtp.New(t, fakesmtp.Options{}))
				imp := s.identityImport(1, store.IMAPImportAuthMethodPassword, "x", testDataKey)
				s.sub = s.separate(s.pid, s.identityID)
				s.seq = s.state(s.pid)
				s.refuse(store.ExternalAccountSMTP, s.identityID)
				s.advanced("smtp refused", 1)
				s.refuse(store.ExternalAccountIMAP, imp.ID)
				s.advanced("imap refused", 1)
				if err := tc.del(s); err != nil {
					t.Fatal(err)
				}
				if got := s.state(s.pid); got != s.seq+2 {
					t.Fatalf("parent ExternalAccount = %d, want %d", got, s.seq+2)
				}
				res, buf := s.doRequest("GET", "/api/v1/me/external-accounts", s.key, nil)
				if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"items":[]`) {
					t.Fatalf("list = %d: %s", res.StatusCode, buf)
				}
			})
		})
	}
}

// subSMTP builds a separated identity whose submission the parent drives, with
// the real probe and test sender against fakesmtp.
func subSMTP(t *testing.T, open externalStore, idp *fakeidp.Server) (*subAccountEnv, *fakesmtp.Server) {
	t.Helper()
	smtp := fakesmtp.New(t, fakesmtp.Options{})
	var sender atomic.Pointer[extsubmit.Submitter]
	opts := protoadmin.Options{
		ExternalTestSender: func(ctx context.Context, sub store.IdentitySubmission, env extsubmit.Envelope) extsubmit.Outcome {
			return sender.Load().Submit(ctx, sub, env)
		},
		// The OAuth callback probes the provider's SMTP host, so OAuth leaves
		// the probe at the harness default.
	}
	if idp == nil {
		opts.ExternalProbe = func(ctx context.Context, sub store.IdentitySubmission, from string) extsubmit.Outcome {
			return sender.Load().Probe(ctx, sub, from)
		}
	} else {
		opts.OAuthProviders = map[string]protoadmin.OAuthProviderOptions{"gmail": {
			ClientID: idp.ClientID(), ClientSecret: idp.ClientSecret(),
			AuthURL: idp.AuthorizeURL(), TokenURL: idp.TokenURL(), Scopes: []string{"https://mail.google.com/"},
		}}
	}
	s := newSubAccountEnv(t, open, opts)
	x := &extsubmit.Submitter{DataKey: testDataKey, Now: s.clk.Now}
	if idp != nil {
		x.Refresher = &extsubmit.Refresher{Meta: s.fs.Meta(), DataKey: testDataKey, Now: s.clk.Now}
		x.OAuthCredsByTokenURL = map[string]extsubmit.OAuthClientCredentials{
			idp.TokenURL(): {ClientID: idp.ClientID(), ClientSecret: idp.ClientSecret(), TokenEndpoint: idp.TokenURL()},
		}
	}
	sender.Store(x)
	return s, smtp
}

func TestExternalAccounts_SubAccountSMTPPasswordRepair(t *testing.T) {
	eachExternalBackend(t, testSubAccountSMTPPassword)
}

func testSubAccountSMTPPassword(t *testing.T, open externalStore) {
	s, smtp := subSMTP(t, open, nil)
	s.passwordSMTP(s.identityID, smtp)
	s.sub = s.separate(s.pid, s.identityID)
	s.seq = s.state(s.pid)

	smtp.SetRejectAuth(true)
	s.sendTest(s.identityID)
	s.expect("refused", s.identityID, "refused", 1)
	s.assertSub(s.identityID)

	smtp.SetRejectAuth(false)
	host, portStr, err := net.SplitHostPort(smtp.Addr())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	res, buf := s.doRequest("PUT", "/api/v1/identities/"+s.identityID+"/submission", s.key, map[string]any{
		"submit_host": host, "submit_port": port, "submit_security": "none",
		"submit_auth_method": "password", "password": "smtp-password",
	})
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("put = %d: %s", res.StatusCode, buf)
	}
	s.expect("repaired", s.identityID, "ok", 1)
	res, buf = s.doRequest("GET", "/api/v1/identities/"+s.identityID+"/submission", s.key, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(buf), `"configured":true`) {
		t.Fatalf("get = %d: %s", res.StatusCode, buf)
	}
	res, buf = s.doRequest("DELETE", "/api/v1/identities/"+s.identityID+"/submission", s.key, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", res.StatusCode, buf)
	}
}

// startSMTPOAuth runs the parent's start request and returns the callback path.
func (s *subAccountEnv) startSMTPOAuth() string {
	s.t.Helper()
	res, buf := s.doRequest("POST", "/api/v1/identities/"+s.identityID+"/submission/oauth/start?provider=gmail", s.key, nil)
	loc := res.Header.Get("Location")
	if loc == "" {
		s.t.Fatalf("start = %d: %s", res.StatusCode, buf)
	}
	return followToCallback(s.t, s.submissionHarness, loc)
}

func TestExternalAccounts_SubAccountSMTPOAuthRepair(t *testing.T) {
	eachExternalBackend(t, testSubAccountSMTPOAuth)
}

func testSubAccountSMTPOAuth(t *testing.T, open externalStore) {
	idp := fakeidp.New(t, fakeidp.Options{AccessTTL: time.Second})
	s, smtp := subSMTP(t, open, idp)
	s.passwordSMTP(s.identityID, smtp)
	s.sub = s.separate(s.pid, s.identityID)
	s.seq = s.state(s.pid)
	connect := func() { s.connectSMTP(s.identityID, smtp) }
	connect()
	s.expect("connected", s.identityID, "ok", 0)
	s.clk.Advance(time.Hour)
	idp.RevokeAll()
	s.sendTest(s.identityID)
	s.expect("revoked", s.identityID, "refused", 1)
	connect()
	s.expect("reconnected", s.identityID, "ok", 1)
	s.assertSub(s.identityID)

	// A consent begun before the identity changed its account writes nothing.
	s.refuse(store.ExternalAccountSMTP, s.identityID)
	before, err := s.fs.Meta().GetIdentitySubmission(context.Background(), s.identityID)
	if err != nil {
		t.Fatal(err)
	}
	callback := s.startSMTPOAuth()
	if err := s.fs.Meta().RebindJMAPIdentityPrincipal(context.Background(), s.identityID, s.pid); err != nil {
		t.Fatal(err)
	}
	res, buf := s.doRequest("GET", callback, "", nil)
	if res.StatusCode != http.StatusConflict || !strings.Contains(string(buf), "identity_moved") {
		t.Fatalf("callback after move = %d: %s", res.StatusCode, buf)
	}
	after, err := s.fs.Meta().GetIdentitySubmission(context.Background(), s.identityID)
	if err != nil {
		t.Fatal(err)
	}
	if string(after.OAuthAccessCT) != string(before.OAuthAccessCT) || after.RefusedSince.IsZero() {
		t.Fatal("callback wrote to a moved identity")
	}
}

func TestExternalAccounts_SubAccountIMAPOAuthRepair(t *testing.T) {
	eachExternalBackend(t, testSubAccountIMAPOAuth)
}

func testSubAccountIMAPOAuth(t *testing.T, open externalStore) {
	srv := newFakeIMAP(t)
	if err := srv.AddUser("import@fakeimap.test", "unused"); err != nil {
		t.Fatal(err)
	}
	idp := fakeidp.New(t, fakeidp.Options{})
	t.Setenv("FAKEIDP_SECRET_636", idp.ClientSecret())
	cfg := sysconfig.IMAPImportConfig{
		InsecureSkipTLSVerify: true,
		OAuth: map[string]sysconfig.IMAPImportOAuthProvider{"fake": {
			ClientID: idp.ClientID(), ClientSecretRef: "$FAKEIDP_SECRET_636", TokenEndpoint: idp.TokenURL(),
			AuthURL: idp.AuthorizeURL(), Scopes: []string{"https://mail.google.com/"},
		}},
	}
	s := newSubAccountEnv(t, open, protoadmin.Options{
		IMAPImportDataKey: testDataKey,
		IMAPImport:        cfg,
		IMAPImportOAuthProbe: func(ctx context.Context, a store.IMAPImportAccount, token string) (bool, error) {
			return imapimport.ProbeOAuth(ctx, cfg, a, token)
		},
	})
	old := idp.AuthenticateOffline(t, "http://x.test/cb", "s", "").RefreshToken
	imp := s.identityImport(srv.Port(), store.IMAPImportAuthMethodXOAuth2, old, testDataKey)
	s.sub = s.separate(s.pid, s.identityID)
	s.seq = s.state(s.pid)
	idp.RevokeAll()
	s.importRun(cfg, imp.ID, failedAttempt)
	s.expect("revoked", imp.ID, "refused", 1)
	s.assertSub(imp.ID)

	// start returns the callback path and the flow cookies.
	start := func() (string, []*http.Cookie) {
		t.Helper()
		req, err := http.NewRequest("POST", s.baseURL+startPath(imp.ID), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+s.key)
		req.Header.Set("Accept", "application/json")
		res, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			AuthURL string `json:"auth_url"`
		}
		if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&out) != nil {
			t.Fatalf("start = %d", res.StatusCode)
		}
		u, err := url.Parse(out.AuthURL)
		if err != nil {
			t.Fatal(err)
		}
		return consent(t, u), res.Cookies()
	}
	callback := func(path string, cookies []*http.Cookie) string {
		t.Helper()
		req, err := http.NewRequest("GET", s.baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		res, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.Header.Get("Location")
	}

	if loc := callback(start()); loc != "/#/settings?imap_oauth=connected" {
		t.Fatalf("location = %q", loc)
	}
	s.expect("reconnected", imp.ID, "ok", 1)
	row, err := s.fs.Meta().GetIMAPImportAccount(context.Background(), imp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.PrincipalID != s.sub || row.OAuthProvider != "fake" {
		t.Fatalf("row = principal %d provider %q", row.PrincipalID, row.OAuthProvider)
	}
	s.importRun(cfg, imp.ID, succeededCycle)

	// A consent begun before the import changed its account writes nothing.
	path, cookies := start()
	if err := s.fs.Meta().RebindIMAPImportAccountPrincipal(context.Background(), imp.ID, s.pid, 0); err != nil {
		t.Fatal(err)
	}
	before, err := s.fs.Meta().GetIMAPImportAccount(context.Background(), imp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loc := callback(path, cookies); loc != "/#/settings?imap_oauth=removed" {
		t.Fatalf("callback after move = %q", loc)
	}
	after, err := s.fs.Meta().GetIMAPImportAccount(context.Background(), imp.ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(after.CredentialCT) != string(before.CredentialCT) {
		t.Fatal("callback wrote to a moved import")
	}
}

// TestExternalAccounts_SubAccountOAuthAudit: every audit record of the two
// OAuth callbacks names the principal that started the flow as its actor, and
// the account and identity or import concerned, for an owner on an own account
// and for a parent on a sub-account.
func TestExternalAccounts_SubAccountOAuthAudit(t *testing.T) {
	eachExternalBackend(t, testSubAccountOAuthAudit)
}

func testSubAccountOAuthAudit(t *testing.T, open externalStore) {
	idp := fakeidp.New(t, fakeidp.Options{})
	t.Setenv("FAKEIDP_SECRET_636_AUDIT", idp.ClientSecret())
	var probeFails atomic.Bool
	s := newSubAccountEnv(t, open, protoadmin.Options{
		OAuthProviders: map[string]protoadmin.OAuthProviderOptions{"gmail": {
			ClientID: idp.ClientID(), ClientSecret: idp.ClientSecret(),
			AuthURL: idp.AuthorizeURL(), TokenURL: idp.TokenURL(), Scopes: []string{"https://mail.google.com/"},
		}},
		ExternalProbe: func(context.Context, store.IdentitySubmission, string) extsubmit.Outcome {
			if probeFails.Load() {
				return extsubmit.Outcome{State: extsubmit.OutcomeAuthFailed, Diagnostic: "no"}
			}
			return extsubmit.Outcome{State: extsubmit.OutcomeOK}
		},
		IMAPImportDataKey: testDataKey,
		IMAPImport: sysconfig.IMAPImportConfig{
			OAuth: map[string]sysconfig.IMAPImportOAuthProvider{"fake": {
				ClientID: idp.ClientID(), ClientSecretRef: "$FAKEIDP_SECRET_636_AUDIT", TokenEndpoint: idp.TokenURL(),
				AuthURL: idp.AuthorizeURL(), Scopes: []string{"https://mail.google.com/"},
			}},
		},
		IMAPImportOAuthProbe: func(context.Context, store.IMAPImportAccount, string) (bool, error) {
			return false, nil
		},
	})
	imp := s.identityImport(993, store.IMAPImportAuthMethodXOAuth2, "old", testDataKey)

	check := func(step, action, subject string, outcome store.AuditOutcome, owner store.PrincipalID) {
		t.Helper()
		entries, err := s.fs.Meta().ListAuditLog(context.Background(), store.AuditLogFilter{Action: action, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			t.Fatalf("%s: no %s record", step, action)
		}
		got := slices.MaxFunc(entries, func(a, b store.AuditLogEntry) int { return cmp.Compare(a.ID, b.ID) })
		if got.ActorKind != store.ActorPrincipal || got.ActorID != fmt.Sprint(uint64(s.pid)) ||
			got.Subject != subject || got.Outcome != outcome ||
			got.Metadata["principal_id"] != fmt.Sprint(uint64(owner)) {
			t.Fatalf("%s: record = actor %v %q subject %q outcome %q principal_id %q, want actor %d subject %q principal_id %d",
				step, got.ActorKind, got.ActorID, got.Subject, got.Outcome, got.Metadata["principal_id"],
				s.pid, subject, owner)
		}
	}
	smtp := func(step string, owner store.PrincipalID) {
		t.Helper()
		subject := "identity:" + s.identityID
		for _, fails := range []bool{true, false} {
			probeFails.Store(fails)
			res, buf := s.doRequest("GET", s.startSMTPOAuth(), "", nil)
			if fails {
				check(step+" probe failure", "submission.external.failure", subject, store.OutcomeFailure, owner)
				continue
			}
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("%s: callback = %d: %s", step, res.StatusCode, buf)
			}
			check(step+" success", "identity.submission.set", subject, store.OutcomeSuccess, owner)
		}
	}
	imapFlow := func(step string, owner store.PrincipalID) {
		t.Helper()
		for _, declined := range []bool{true, false} {
			req, err := http.NewRequest("POST", s.baseURL+startPath(imp.ID), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+s.key)
			req.Header.Set("Accept", "application/json")
			res, err := s.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				AuthURL string `json:"auth_url"`
			}
			err = json.NewDecoder(res.Body).Decode(&out)
			res.Body.Close()
			if res.StatusCode != http.StatusOK || err != nil {
				t.Fatalf("%s: start = %d %v", step, res.StatusCode, err)
			}
			u, err := url.Parse(out.AuthURL)
			if err != nil {
				t.Fatal(err)
			}
			path, outcome, want := consent(t, u), "connected", store.OutcomeSuccess
			if declined {
				path = "/api/v1/oauth/imap-import/callback?error=access_denied&state=" + u.Query().Get("state")
				outcome, want = "cancelled", store.OutcomeFailure
			}
			back, err := http.NewRequest("GET", s.baseURL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range res.Cookies() {
				back.AddCookie(c)
			}
			done, err := s.client.Do(back)
			if err != nil {
				t.Fatal(err)
			}
			done.Body.Close()
			if loc := done.Header.Get("Location"); loc != "/#/settings?imap_oauth="+outcome {
				t.Fatalf("%s: location = %q", step, loc)
			}
			check(step+" "+outcome, "imap_import.oauth", "imap_import:"+imp.ID, want, owner)
		}
	}

	smtp("own smtp", s.pid)
	imapFlow("own imap", s.pid)
	s.sub = s.separate(s.pid, s.identityID)
	smtp("sub-account smtp", s.sub)
	imapFlow("sub-account imap", s.sub)
}

// TestExternalAccounts_SubAccountRefusals: only the parent reaches a
// sub-account's external accounts.
func TestExternalAccounts_SubAccountRefusals(t *testing.T) {
	eachExternalBackend(t, testSubAccountRefusals)
}

func testSubAccountRefusals(t *testing.T, open externalStore) {
	ctx := context.Background()
	idp := fakeidp.New(t, fakeidp.Options{})
	s, smtp := subSMTP(t, open, idp)
	s.passwordSMTP(s.identityID, smtp)
	imp := s.identityImport(newFakeIMAP(t).Port(), store.IMAPImportAuthMethodPassword, "x", testDataKey)
	s.sub = s.separate(s.pid, s.identityID)

	// A second sub-account of the same parent, holding a key of its own, which
	// authentication refuses.
	sibling := s.separate(s.pid, s.newIdentity(s.pid, "sibling@example.test"))
	siblingKey := fmt.Sprintf("hk_sibling_%d", sibling)
	if _, err := s.fs.Meta().InsertAPIKey(ctx, store.APIKey{
		PrincipalID: sibling, Hash: protoadmin.HashAPIKey(siblingKey), Name: "sibling",
		ScopeJSON: `["end-user"]`,
	}); err != nil {
		t.Fatal(err)
	}
	// The parent of a different sub-account.
	otherKey, otherPID := s.newUser("other@example.test")
	s.separate(otherPID, s.newIdentity(otherPID, "other-side@example.test"))
	// A principal the sub-account shares a mailbox with.
	shareeKey, shareePID := s.newUser("sharee@example.test")
	boxes, err := s.fs.Meta().ListMailboxes(ctx, s.sub)
	if err != nil || len(boxes) == 0 {
		t.Fatalf("mailboxes = %v, %v", boxes, err)
	}
	for _, mb := range boxes {
		if err := s.fs.Meta().SetMailboxACL(ctx, mb.ID, &shareePID, ^store.ACLRights(0), s.sub); err != nil {
			t.Fatal(err)
		}
	}
	before, err := s.fs.Meta().GetIdentitySubmission(ctx, s.identityID)
	if err != nil {
		t.Fatal(err)
	}

	base := "/api/v1/identities/" + s.identityID + "/submission"
	put := map[string]any{
		"submit_host": "127.0.0.1", "submit_port": 1, "submit_security": "none",
		"submit_auth_method": "password", "password": "intruder",
	}
	for _, who := range []struct{ name, key string }{
		{"admin", s.adminKey},
		{"sibling sub-account", siblingKey},
		{"parent of another sub-account", otherKey},
		{"mailbox sharee", shareeKey},
	} {
		res, buf := s.doRequest("GET", "/api/v1/me/external-accounts", who.key, nil)
		if strings.Contains(string(buf), s.identityID) || strings.Contains(string(buf), imp.ID) ||
			strings.Contains(string(buf), subAddress) {
			t.Fatalf("%s sees the entries: %d %s", who.name, res.StatusCode, buf)
		}
		for _, req := range []struct {
			method, path string
			body         any
		}{
			{"GET", base, nil},
			{"PUT", base, put},
			{"DELETE", base, nil},
			{"POST", base + "/test", nil},
			{"POST", base + "/oauth/start?provider=gmail", nil},
			{"POST", startPath(imp.ID), nil},
		} {
			res, buf := s.doRequest(req.method, req.path, who.key, req.body)
			refused := res.StatusCode == http.StatusForbidden ||
				(who.key == siblingKey && res.StatusCode == http.StatusUnauthorized)
			if !refused {
				t.Fatalf("%s: %s %s = %d: %s", who.name, req.method, req.path, res.StatusCode, buf)
			}
		}
	}
	after, err := s.fs.Meta().GetIdentitySubmission(ctx, s.identityID)
	if err != nil {
		t.Fatalf("submission after refusals: %v", err)
	}
	if string(after.PasswordCT) != string(before.PasswordCT) || after.SubmitPort != before.SubmitPort {
		t.Fatal("a refused request changed the row")
	}
	if res, buf := s.doRequest("GET", base, s.key, nil); res.StatusCode != http.StatusOK {
		t.Fatalf("parent = %d: %s", res.StatusCode, buf)
	}
}

// TestExternalAccounts_SubAccountImportStatus: the live worker status of a
// sub-account's import reaches its parent and no other principal.
func TestExternalAccounts_SubAccountImportStatus(t *testing.T) {
	eachExternalBackend(t, testSubAccountImportStatus)
}

func testSubAccountImportStatus(t *testing.T, open externalStore) {
	provider := &fakeStatusProvider{}
	s := newSubAccountEnv(t, open, protoadmin.Options{IMAPImportStatus: provider})
	s.sub = s.separate(s.pid, s.identityID)
	otherKey, otherPID := s.newUser("other@example.test")
	otherSub := s.separate(otherPID, s.newIdentity(otherPID, "other-side@example.test"))
	row := func(account string, pid store.PrincipalID) protoadmin.IMAPImportWorkerStatus {
		return protoadmin.IMAPImportWorkerStatus{
			AccountID: account, PrincipalID: strconv.FormatUint(uint64(pid), 10),
			AccountName: account, Phase: "idle", Connected: true,
		}
	}
	provider.snap = []protoadmin.IMAPImportWorkerStatus{
		row("own", s.pid), row("sub", s.sub), row("other", otherPID), row("other-sub", otherSub),
	}
	for _, tc := range []struct {
		name, key string
		want      []string
	}{
		{"parent", s.key, []string{"own", "sub"}},
		{"another parent", otherKey, []string{"other", "other-sub"}},
		{"admin", s.adminKey, []string{}},
	} {
		res, buf := s.doRequest("GET", "/api/v1/me/imap-imports/status", tc.key, nil)
		var out struct {
			Items []struct {
				AccountID string `json:"account_id"`
				Phase     string `json:"phase"`
				Connected bool   `json:"connected"`
			} `json:"items"`
		}
		if res.StatusCode != http.StatusOK || json.Unmarshal(buf, &out) != nil {
			t.Fatalf("%s: status = %d: %s", tc.name, res.StatusCode, buf)
		}
		got := []string{}
		for _, it := range out.Items {
			if it.Phase != "idle" || !it.Connected {
				t.Fatalf("%s: row = %+v", tc.name, it)
			}
			got = append(got, it.AccountID)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s sees %v, want %v", tc.name, got, tc.want)
		}
	}
}
