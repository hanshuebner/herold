package protoadmin_test

// The result of a test send is recorded only on the configuration it was made
// with (re #611).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
)

func TestTestSubmission_ChangedDuringSend(t *testing.T) {
	for _, backend := range openSubmissionBackends(t) {
		t.Run(backend.name, func(t *testing.T) {
			var during func()
			sh := newSubmissionHarnessWithStore(t, backend.fs, backend.clk, protoadmin.Options{
				ExternalTestSender: func(context.Context, store.IdentitySubmission, extsubmit.Envelope) extsubmit.Outcome {
					if during != nil {
						during()
					}
					return extsubmit.Outcome{State: extsubmit.OutcomeOK}
				},
			})
			_, key := sh.bootstrap("admin@example.com")
			res, buf := sh.doRequest("GET", "/api/v1/auth/whoami", key, nil)
			var who struct {
				PrincipalID uint64 `json:"principal_id"`
			}
			if err := json.Unmarshal(buf, &who); err != nil {
				t.Fatalf("whoami %d: %v", res.StatusCode, err)
			}
			id := sh.insertIdentity(who.PrincipalID, "admin@example.com")
			path := "/api/v1/identities/" + id + "/submission"
			ctx := context.Background()
			meta := sh.fs.Meta()

			seed := func() store.IdentitySubmission {
				t.Helper()
				during = nil
				if res, buf := sh.doRequest("PUT", path, key, putSubmissionBody()); res.StatusCode != http.StatusNoContent {
					t.Fatalf("seed: %d: %s", res.StatusCode, buf)
				}
				row, err := meta.GetIdentitySubmission(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				row.State = store.IdentitySubmissionStateAuthFailed
				if err := meta.UpsertIdentitySubmission(ctx, row); err != nil {
					t.Fatal(err)
				}
				return row
			}
			send := func() {
				t.Helper()
				if res, buf := sh.doRequest("POST", path+"/test", key, nil); res.StatusCode != http.StatusOK {
					t.Fatalf("test send: %d: %s", res.StatusCode, buf)
				}
			}
			current := func() store.IdentitySubmission {
				t.Helper()
				row, err := meta.GetIdentitySubmission(ctx, id)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}

			seed()
			send()
			if got := current().State; got != store.IdentitySubmissionStateOK {
				t.Errorf("unchanged configuration: state %q; want ok", got)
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

			newCT, err := secrets.Seal(testDataKey, []byte("new-password"))
			if err != nil {
				t.Fatal(err)
			}
			for name, change := range map[string]func(*store.IdentitySubmission){
				"new password": func(s *store.IdentitySubmission) { s.PasswordCT = newCT },
				"new host":     func(s *store.IdentitySubmission) { s.SubmitHost = "smtp.new.example" },
				// The same values saved again, later: the newer state stands.
				"saved again": func(*store.IdentitySubmission) {},
			} {
				want := seed()
				change(&want)
				during = func() {
					backend.clk.Advance(time.Second)
					want.StateAt = backend.clk.Now()
					if err := meta.UpsertIdentitySubmission(ctx, want); err != nil {
						t.Error(err)
					}
				}
				send()
				got := current()
				if !bytes.Equal(got.PasswordCT, want.PasswordCT) || got.SubmitHost != want.SubmitHost {
					t.Errorf("%s: values overwritten: %+v", name, got)
				}
				if got.State != store.IdentitySubmissionStateAuthFailed || !got.StateAt.Equal(want.StateAt) {
					t.Errorf("%s: state %q at %v; want auth-failed at %v", name, got.State, got.StateAt, want.StateAt)
				}
			}
		})
	}
}
