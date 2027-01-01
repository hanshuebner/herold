package protoadmin_test

// Saving an external submission configuration with an empty password keeps the
// stored one, bound to the server it was saved for (re #605).

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
)

func TestPutSubmission_EmptyPassword(t *testing.T) {
	for _, backend := range openSubmissionBackends(t) {
		t.Run(backend.name, func(t *testing.T) {
			var probed []store.IdentitySubmission
			outcome := extsubmit.OutcomeOK
			sh := newSubmissionHarnessWithStore(t, backend.fs, backend.clk, protoadmin.Options{
				ExternalProbe: func(_ context.Context, sub store.IdentitySubmission, _ string) extsubmit.Outcome {
					probed = append(probed, sub)
					return extsubmit.Outcome{State: outcome}
				},
			})
			_, key := sh.bootstrap("admin@example.com")
			res, buf := sh.doRequest("GET", "/api/v1/auth/whoami", key, nil)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("whoami: %d: %s", res.StatusCode, buf)
			}
			var who struct {
				PrincipalID uint64 `json:"principal_id"`
			}
			if err := json.Unmarshal(buf, &who); err != nil {
				t.Fatal(err)
			}
			id := sh.insertIdentity(who.PrincipalID, "admin@example.com")
			path := "/api/v1/identities/" + id + "/submission"

			body := func(change map[string]any) map[string]any {
				b := putSubmissionBody()
				b["password"] = ""
				for k, v := range change {
					b[k] = v
				}
				return b
			}
			stored := func() store.IdentitySubmission {
				t.Helper()
				sub, err := sh.fs.Meta().GetIdentitySubmission(context.Background(), id)
				if err != nil {
					t.Fatalf("GetIdentitySubmission: %v", err)
				}
				return sub
			}
			// refused sends a request that has to be answered with the given
			// problem type without any connection being attempted.
			refused := func(name, problem string, change map[string]any) {
				t.Helper()
				before := len(probed)
				res, buf := sh.doRequest("PUT", path, key, body(change))
				var p struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal(buf, &p)
				want := "https://netzhansa.com/problems/" + problem
				if res.StatusCode != http.StatusBadRequest || p.Type != want {
					t.Errorf("%s: got %d %s; want 400 %s", name, res.StatusCode, buf, want)
				}
				if len(probed) != before {
					t.Errorf("%s: the server was contacted: %+v", name, probed[before:])
				}
			}

			refused("new configuration", "password_required", nil)

			res, buf = sh.doRequest("PUT", path, key, body(map[string]any{"password": "secret-password"}))
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("initial PUT: %d: %s", res.StatusCode, buf)
			}
			first := stored()

			// Same server, other fields changed: the stored password is used.
			res, buf = sh.doRequest("PUT", path, key,
				body(map[string]any{"submit_host": "SMTP.Example.com", "auth_user": "other@example.com"}))
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("empty password: %d: %s", res.StatusCode, buf)
			}
			kept := stored()
			if !bytes.Equal(kept.PasswordCT, first.PasswordCT) {
				t.Error("stored password changed")
			}
			if kept.SubmitUsername != "other@example.com" || kept.SubmitHost != "smtp.example.com" {
				t.Errorf("user %q host %q", kept.SubmitUsername, kept.SubmitHost)
			}
			last := probed[len(probed)-1]
			plain, err := secrets.Open(testDataKey, last.PasswordCT)
			if err != nil || string(plain) != "secret-password" {
				t.Errorf("probe password = %q, %v", plain, err)
			}

			res, buf = sh.doRequest("GET", path, key, nil)
			if res.StatusCode != http.StatusOK || !bytes.Contains(buf, []byte(`"auth_user":"other@example.com"`)) {
				t.Errorf("GET: %d %s", res.StatusCode, buf)
			}
			if bytes.Contains(buf, []byte("secret-password")) {
				t.Errorf("GET leaks the password: %s", buf)
			}

			// A failed connection test leaves the row as it was.
			outcome = extsubmit.OutcomeAuthFailed
			res, buf = sh.doRequest("PUT", path, key, body(map[string]any{"auth_user": "wrong@example.com"}))
			if res.StatusCode != http.StatusUnprocessableEntity {
				t.Errorf("failing probe: %d %s", res.StatusCode, buf)
			}
			after := stored()
			if !bytes.Equal(after.PasswordCT, first.PasswordCT) || after.SubmitUsername != "other@example.com" {
				t.Errorf("row changed by a failed test: %+v", after)
			}
			outcome = extsubmit.OutcomeOK

			// Another server or transport: the password is not reused.
			for name, change := range map[string]map[string]any{
				"host":     {"submit_host": "smtp.attacker.example"},
				"dot":      {"submit_host": "smtp.example.com."},
				"port":     {"submit_port": 2525},
				"security": {"submit_security": "none"},
				"tls mode": {"submit_security": "implicit_tls"},
			} {
				refused(name, "password_required_server_changed", change)
			}
			if got := stored(); got.SubmitHost != "smtp.example.com" || !bytes.Equal(got.PasswordCT, first.PasswordCT) {
				t.Errorf("row changed by a refused request: %+v", got)
			}

			// OAuth configuration, then back to password.
			res, buf = sh.doRequest("PUT", path, key, body(map[string]any{
				"submit_auth_method": "oauth2",
				"oauth_access_token": "token",
				"oauth_client_id":    "user@example.com",
			}))
			if res.StatusCode != http.StatusNoContent {
				t.Fatalf("oauth PUT: %d: %s", res.StatusCode, buf)
			}
			refused("from oauth", "password_required", nil)
		})
	}
}
