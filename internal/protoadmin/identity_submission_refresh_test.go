package protoadmin_test

// A token refresh during a test send writes the tokens of the configuration it
// read, and nothing once that configuration is gone (re #611).

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
)

func TestTestSubmission_ChangedDuringTokenRefresh(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		t.Run(be.name, func(t *testing.T) {
			// during runs while the token endpoint answers.
			var during func()
			tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if during != nil {
					during()
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "fresh", "token_type": "Bearer", "expires_in": 3600,
				})
			}))
			t.Cleanup(tokenSrv.Close)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go serveOAuthCheckSMTP(conn, "fresh")
				}
			}()
			meta := be.fs.Meta()
			submitter := &extsubmit.Submitter{
				DataKey: testDataKey, HostName: "client.test",
				Refresher: &extsubmit.Refresher{Meta: meta, DataKey: testDataKey, Now: be.clk.Now},
				Now:       be.clk.Now,
			}
			submitter.SetDialFn(func(context.Context, string, string) (net.Conn, error) {
				return net.Dial("tcp", ln.Addr().String())
			})
			sh := newSubmissionHarnessWithStore(t, be.fs, be.clk, protoadmin.Options{
				ExternalTestSender: protoadmin.DefaultTestSenderFromSubmitter(submitter),
			})
			_, key := sh.bootstrap("refresh@example.com")
			res, buf := sh.doRequest("GET", "/api/v1/auth/whoami", key, nil)
			var who struct {
				PrincipalID uint64 `json:"principal_id"`
			}
			if err := json.Unmarshal(buf, &who); err != nil {
				t.Fatalf("whoami %d: %v", res.StatusCode, err)
			}
			id := sh.insertIdentity(who.PrincipalID, "refresh@example.com")
			ctx := context.Background()
			seal := func(s string) []byte {
				ct, err := secrets.Seal(testDataKey, []byte(s))
				if err != nil {
					t.Fatal(err)
				}
				return ct
			}
			seed := func() {
				t.Helper()
				during = nil
				if err := meta.UpsertIdentitySubmission(ctx, store.IdentitySubmission{
					IdentityID: id, SubmitHost: "smtp.example.com", SubmitPort: 587,
					SubmitSecurity: "none", SubmitAuthMethod: "oauth2",
					OAuthAccessCT: seal("stale"), OAuthRefreshCT: seal("refresh"),
					OAuthTokenEndpoint: tokenSrv.URL, OAuthClientID: "refresh@example.com",
					State:      store.IdentitySubmissionStateAuthFailed,
					RefreshDue: be.clk.Now().Add(-time.Minute),
				}); err != nil {
					t.Fatal(err)
				}
			}
			send := func() {
				t.Helper()
				res, buf := sh.doRequest("POST", "/api/v1/identities/"+id+"/submission/test", key, nil)
				var out struct {
					OK bool `json:"ok"`
				}
				if err := json.Unmarshal(buf, &out); err != nil || !out.OK {
					t.Fatalf("test send: %d %s", res.StatusCode, buf)
				}
			}

			seed()
			send()
			got, err := meta.GetIdentitySubmission(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if pt, err := secrets.Open(testDataKey, got.OAuthAccessCT); err != nil || string(pt) != "fresh" {
				t.Errorf("access token not persisted: %q, %v", pt, err)
			}
			if got.State != store.IdentitySubmissionStateOK {
				t.Errorf("state %q after a successful test", got.State)
			}

			seed()
			during = func() {
				if err := meta.DeleteIdentitySubmission(ctx, id); err != nil {
					t.Error(err)
				}
			}
			send()
			if row, err := meta.GetIdentitySubmission(ctx, id); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("removed configuration is back: %+v, %v", row, err)
			}

			seed()
			pwCT := seal("password")
			during = func() {
				if err := meta.UpsertIdentitySubmission(ctx, store.IdentitySubmission{
					IdentityID: id, SubmitHost: "smtp.new.example", SubmitPort: 465,
					SubmitSecurity: "implicit_tls", SubmitAuthMethod: "password", PasswordCT: pwCT,
				}); err != nil {
					t.Error(err)
				}
			}
			send()
			got, err = meta.GetIdentitySubmission(ctx, id)
			if err != nil || got.SubmitAuthMethod != "password" || got.SubmitHost != "smtp.new.example" ||
				len(got.OAuthRefreshCT) != 0 {
				t.Errorf("saved password configuration overwritten: %+v, %v", got, err)
			}
		})
	}
}
