package e2e

// flow_signin_end_test.go: a flow that a session or a key started completes
// only while that session or key is valid (re #642). One table runs the
// provider link, the calendar grant, the IMAP import sign-in and the
// external sending sign-in against each way of ending the sign-in, on
// SQLite and Postgres.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

var flowDataKey = bytes.Repeat([]byte{7}, 32)

// flowActor starts a flow: a browser with a session, or one sending a key.
type flowActor struct {
	b      *stepUpBrowser
	pid    store.PrincipalID
	header map[string]string
}

// start calls the begin route and returns the URL the provider gets.
func (a flowActor) start(t *testing.T, path string, body any) *url.URL {
	t.Helper()
	header := map[string]string{"Accept": "application/json"}
	for k, v := range a.header {
		header[k] = v
	}
	res, raw := a.b.raw(http.MethodPost, path, body, header)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	for _, field := range []string{"auth_url", "redirect_url"} {
		if s, ok := out[field].(string); ok {
			u, err := url.Parse(s)
			if err != nil {
				t.Fatalf("parse %q: %v", s, err)
			}
			return u
		}
	}
	t.Fatalf("POST %s: %d %s", path, res.StatusCode, raw)
	return nil
}

// flow begins one kind of flow and returns the step that completes it,
// which reports whether the result was stored.
type flow func(t *testing.T, e *stepUpEnv, a flowActor) (complete func() bool)

func callbackOf(path string, authURL *url.URL) string {
	return path + "?code=c&state=" + url.QueryEscape(authURL.Query().Get("state"))
}

func flowProviderLink(t *testing.T, e *stepUpEnv, a flowActor) func() bool {
	e.idp.SetIdentity(fakeoidc.Identity{
		Subject: "linked-" + strconv.Itoa(int(a.pid)), Email: "l@idp.test", EmailVerified: true,
	})
	authURL := a.start(t, principalPath(a.pid)+"/oidc-links/begin", map[string]any{"provider_id": stepUpProvider})
	return func() bool {
		back := fakeoidc.FollowAuthorizeURL(t, authURL.String())
		a.b.raw(http.MethodGet, back.String(), nil, nil)
		links, err := e.st.Meta().ListOIDCLinksByPrincipal(context.Background(), a.pid)
		if err != nil {
			t.Fatalf("ListOIDCLinksByPrincipal: %v", err)
		}
		return len(links) > 0
	}
}

func flowCalendarGrant(t *testing.T, e *stepUpEnv, a flowActor) func() bool {
	authURL := a.start(t, principalPath(a.pid)+"/calendar-grants/google/begin", nil)
	return func() bool {
		a.b.raw(http.MethodGet, callbackOf("/api/v1/calendar-grants/google/callback", authURL), nil, nil)
		_, err := e.st.Meta().GetCalendarGrant(context.Background(), a.pid, store.CalendarProviderGoogle)
		return err == nil
	}
}

func flowIMAPImport(t *testing.T, e *stepUpEnv, a flowActor) func() bool {
	ctx := context.Background()
	importIdentity := "import-identity-" + strconv.Itoa(int(a.pid))
	if err := e.st.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: importIdentity, PrincipalID: a.pid, Name: "Import", Email: "i@upstream.test", MayDelete: true,
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	sealed, err := secrets.Seal(flowDataKey, []byte("rt"))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	acc, err := e.st.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		IdentityID: importIdentity, PrincipalID: a.pid, Host: "imap.upstream.test", Port: 993,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "u@upstream.test",
		AuthMethod: store.IMAPImportAuthMethodXOAuth2, CredentialCT: sealed,
	})
	if err != nil {
		t.Fatalf("CreateIMAPImportAccount: %v", err)
	}
	authURL := a.start(t, "/api/v1/me/imap-imports/"+acc.ID+"/oauth/start", nil)
	return func() bool {
		a.b.raw(http.MethodGet, callbackOf("/api/v1/oauth/imap-import/callback", authURL), nil, nil)
		got, err := e.st.Meta().GetIMAPImportAccount(ctx, acc.ID)
		if err != nil {
			t.Fatalf("GetIMAPImportAccount: %v", err)
		}
		return got.OAuthProvider == "fake"
	}
}

func flowExternalSending(t *testing.T, e *stepUpEnv, a flowActor) func() bool {
	ctx := context.Background()
	id := "flow-identity-" + strconv.Itoa(int(a.pid))
	if err := e.st.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: id, PrincipalID: a.pid, Name: "Flow", Email: "u@upstream.test", MayDelete: true,
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	authURL := a.start(t, "/api/v1/identities/"+id+"/submission/oauth/start?provider=gmail", nil)
	return func() bool {
		a.b.raw(http.MethodGet, callbackOf("/api/v1/oauth/external-submission/callback", authURL), nil, nil)
		_, err := e.st.Meta().GetIdentitySubmission(ctx, id)
		return err == nil
	}
}

func TestStartedFlowsEndWithSignIns(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		testStartedFlows(t, fixtures.Prepare(t, newStore))
	})
}

func testStartedFlows(t *testing.T, st store.Store) {
	// The token endpoint of every provider.
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"u@upstream.test","email_verified":true}`))
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "refresh_token": "rt", "expires_in": 3600,
			"token_type": "Bearer", "id_token": "h." + claims + ".s",
		})
	}))
	t.Cleanup(tokens.Close)
	secretFile := filepath.Join(t.TempDir(), "imap-secret")
	if err := os.WriteFile(secretFile, []byte("s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataKey := flowDataKey
	e := newStepUpEnv(t, st, func(o *protoadmin.Options) {
		o.CalendarGrants = protoadmin.CalendarGrantOptions{Service: &calendargrant.Service{DataKey: dataKey}}
		o.IMAPImportDataKey = dataKey
		o.IMAPImport = sysconfig.IMAPImportConfig{OAuth: map[string]sysconfig.IMAPImportOAuthProvider{"fake": {
			AuthURL: "https://provider.test/auth", Scopes: []string{"mail"},
			ClientID: "c", ClientSecretRef: "file:" + secretFile, TokenEndpoint: tokens.URL,
		}}}
		o.IMAPImportOAuthProbe = func(context.Context, store.IMAPImportAccount, string) (bool, error) {
			return false, nil
		}
		o.ExternalSubmissionDataKey = dataKey
		o.ExternalProbe = func(context.Context, store.IdentitySubmission, string) extsubmit.Outcome {
			return extsubmit.Outcome{State: extsubmit.OutcomeOK}
		}
		o.OAuthProviders = map[string]protoadmin.OAuthProviderOptions{"gmail": {
			ClientID: "c", ClientSecret: "s", AuthURL: "https://provider.test/auth", TokenURL: tokens.URL,
		}}
	})
	admin := e.adminKey(t, e.pid, "flows", `["admin"]`, false)
	res, raw := e.browser(t).raw(http.MethodPost, "/api/v1/calendar/oauth-clients", map[string]any{
		"client_id": "c", "client_secret": "s", "auth_url": "https://provider.test/auth",
		"token_url": tokens.URL, "revoke_url": tokens.URL,
	}, admin)
	if res.StatusCode >= 300 {
		t.Fatalf("calendar client: %d %s", res.StatusCode, raw)
	}

	ctx := context.Background()
	n := 0
	for name, begin := range map[string]flow{
		"provider-link": flowProviderLink, "calendar": flowCalendarGrant,
		"imap-import": flowIMAPImport, "external-sending": flowExternalSending,
	} {
		for _, event := range []string{"none", "password", "disable", "logout", "key-kept", "key-deleted"} {
			t.Run(name+"/"+event, func(t *testing.T) {
				n++
				email := "flow" + strconv.Itoa(n) + "@stepup.example.test"
				pid := e.account(t, email, 0)
				var a flowActor
				var keyID store.APIKeyID
				if event == "key-kept" || event == "key-deleted" {
					a = flowActor{b: e.browser(t), pid: pid, header: e.adminKey(t, pid, "flow", `["end-user"]`, false)}
					keys, err := e.st.Meta().ListAPIKeysByPrincipal(ctx, pid)
					if err != nil || len(keys) != 1 {
						t.Fatalf("keys: %v %v", keys, err)
					}
					keyID = keys[0].ID
				} else {
					a = flowActor{b: e.signedIn(t, email), pid: pid}
				}
				complete := begin(t, e, a)
				switch event {
				case "password", "disable":
					p, err := e.st.Meta().GetPrincipalByID(ctx, pid)
					if err != nil {
						t.Fatal(err)
					}
					if event == "password" {
						p.PasswordHash += "x"
					} else {
						p.Flags |= store.PrincipalFlagDisabled
					}
					if err := e.st.Meta().UpdatePrincipal(ctx, p); err != nil {
						t.Fatal(err)
					}
				case "logout":
					if status, body := a.b.call(http.MethodPost, "/api/v1/auth/logout", nil); status >= 300 {
						t.Fatalf("logout: %d %v", status, body)
					}
				case "key-deleted":
					if err := e.st.Meta().DeleteAPIKey(ctx, keyID); err != nil {
						t.Fatal(err)
					}
				}
				want := event == "none" || event == "key-kept"
				if got := complete(); got != want {
					t.Errorf("completed = %v, want %v", got, want)
				}
			})
		}
	}
}
