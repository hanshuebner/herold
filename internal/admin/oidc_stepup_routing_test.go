package admin

// oidc_stepup_routing_test.go drives the confirmation of a session at a
// second-factor OIDC provider through the composed public handler of a
// started server (re #628, REQ-AUTH-83).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
)

func TestOIDCStepUp_ThroughPublicListener(t *testing.T) {
	_, cfg := minimalConfigFixture(t)
	idp := fakeoidc.New(t, fakeoidc.Options{ClientID: "herold", ClientSecret: "s3cret", RequirePKCE: true})
	idp.SetIdentity(fakeoidc.Identity{Subject: "boss-passkey"})
	secretFile := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretFile, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const email, password = "boss@example.test", "correct-horse-battery-staple"
	ctx := context.Background()
	st, err := storesqlite.Open(ctx, cfg.Server.Storage.SQLite.Path, discardLogger(), clock.NewReal())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
		t.Fatal(err)
	}
	pid, err := directory.New(st.Meta(), discardLogger(), clock.NewReal(), nil).CreatePrincipal(ctx, email, password)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.Meta().GetPrincipalByID(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	p.Flags |= store.PrincipalFlagAdmin
	if err := st.Meta().UpdatePrincipal(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := st.Meta().InsertOIDCProvider(ctx, store.OIDCProvider{
		Name: "PocketID", IssuerURL: idp.IssuerURL(), ClientID: "herold",
		ClientSecretRef: "file:" + secretFile,
		SecondFactor:    true, SecondFactorAMR: []string{"phr"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Meta().LinkOIDC(ctx, store.OIDCLink{PrincipalID: pid, ProviderName: "PocketID", Subject: "boss-passkey"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	base := "http://" + startOAuth2RoutingTestServer(t, cfg)
	// Cookies are held by name, so a Secure attribute does not matter on
	// this plain-HTTP test listener.
	cookies := map[string]string{}
	csrfName := ""
	do := func(method, path string, body any) (*http.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rdr = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, base+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range cookies {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		if csrfName != "" {
			req.Header.Set("X-CSRF-Token", cookies[csrfName])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		for _, c := range res.Cookies() {
			cookies[c.Name] = c.Value
			if strings.HasSuffix(c.Name, "_csrf") {
				csrfName = c.Name
			}
		}
		return res, out
	}
	must := func(want int, method, path string, body any) map[string]any {
		t.Helper()
		res, raw := do(method, path, body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, res.StatusCode, want, raw)
		}
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	must(http.StatusOK, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": password})
	must(http.StatusForbidden, http.MethodGet, "/api/v1/principals", nil)
	begin := must(http.StatusOK, http.MethodPost, "/api/v1/auth/step-up/oidc/begin",
		map[string]string{"provider_id": "PocketID", "mode": "popup"})
	back := fakeoidc.FollowAuthorizeURL(t, begin["auth_url"].(string))

	res, page := do(http.MethodGet, back.Path+"?"+back.RawQuery, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(page), `src="/api/v1/oidc/step-up.js"`) ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("callback through the public listener: %d %v %s", res.StatusCode, res.Header, page)
	}
	res, script := do(http.MethodGet, "/api/v1/oidc/step-up.js", nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(script), "/api/v1/auth/step-up/oidc/complete") {
		t.Fatalf("script through the public listener: %d %s", res.StatusCode, script)
	}
	q, err := url.ParseQuery(back.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	must(http.StatusOK, http.MethodPost, "/api/v1/auth/step-up/oidc/complete",
		map[string]string{"state": q.Get("state"), "code": q.Get("code")})
	must(http.StatusOK, http.MethodGet, "/api/v1/principals", nil)
}
