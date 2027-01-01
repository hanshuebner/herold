package emailsubmission

// The state a delivery records applies to the configuration it was made with
// (re #611).

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

type hookSubmitter struct {
	during  func()
	outcome extsubmit.Outcome
}

func (f *hookSubmitter) Submit(context.Context, store.IdentitySubmission, extsubmit.Envelope) extsubmit.Outcome {
	if f.during != nil {
		f.during()
	}
	return f.outcome
}

func TestEmailSubmission_External_StateWrite(t *testing.T) {
	run := func(t *testing.T, setup func(*testing.T, extsubmit.Outcome) (
		*handlerSet, store.Store, store.Principal, store.MessageID,
		*fakeExternalSubmitter, *fakeExternalRouter,
	)) {
		for name, tc := range map[string]struct {
			before, want store.IdentitySubmissionState
			outcome      extsubmit.OutcomeState
			remove       bool
			// temporary is an AUTH failure that leaves the credentials
			// unjudged.
			temporary bool
		}{
			"temporary AUTH failure": {before: store.IdentitySubmissionStateOK, outcome: extsubmit.OutcomeAuthFailed, want: store.IdentitySubmissionStateOK, temporary: true},
			"refused":                {before: store.IdentitySubmissionStateOK, outcome: extsubmit.OutcomeAuthFailed, want: store.IdentitySubmissionStateAuthFailed},
			"accepted again":         {before: store.IdentitySubmissionStateAuthFailed, outcome: extsubmit.OutcomeOK, want: store.IdentitySubmissionStateOK},
			"removed, refused":       {before: store.IdentitySubmissionStateOK, outcome: extsubmit.OutcomeAuthFailed, remove: true},
			"removed, accepted":      {before: store.IdentitySubmissionStateAuthFailed, outcome: extsubmit.OutcomeOK, remove: true},
		} {
			t.Run(name, func(t *testing.T) {
				h, st, p, mid, _, router := setup(t, extsubmit.Outcome{})
				ctx := context.Background()
				id, err := st.Meta().MaterializeDefaultIdentity(ctx, p.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err := st.Meta().UpsertIdentitySubmission(ctx, store.IdentitySubmission{
					IdentityID: id, SubmitHost: "smtp.example.test", SubmitPort: 587,
					SubmitSecurity: "starttls", SubmitAuthMethod: "password",
					PasswordCT: []byte("v1:pw"), State: tc.before,
				}); err != nil {
					t.Fatal(err)
				}
				if router.cfg, err = st.Meta().GetIdentitySubmission(ctx, id); err != nil {
					t.Fatal(err)
				}
				sub := &hookSubmitter{outcome: extsubmit.Outcome{
					State:              tc.outcome,
					CredentialsRefused: tc.outcome == extsubmit.OutcomeAuthFailed && !tc.temporary,
				}}
				if tc.remove {
					sub.during = func() {
						if err := st.Meta().DeleteIdentitySubmission(ctx, id); err != nil {
							t.Error(err)
						}
					}
				}
				h.externalSubmit = sub
				externalState := func() int64 {
					st, err := st.Meta().GetJMAPStates(ctx, p.ID)
					if err != nil {
						t.Fatal(err)
					}
					return st.ExternalAccount
				}
				stateBefore := externalState()
				args, _ := json.Marshal(map[string]any{
					"accountId": protojmap.AccountIDForPrincipal(p.ID),
					"create": map[string]any{
						"k1": map[string]any{"identityId": "default", "emailId": renderEmailID(mid)},
					},
				})
				if _, mErr := (setHandler{h: h}).executeAs(p, args); mErr != nil {
					t.Fatalf("EmailSubmission/set: %v", mErr)
				}
				h.Wait()
				got, err := st.Meta().GetIdentitySubmission(ctx, id)
				if tc.remove {
					if !errors.Is(err, store.ErrNotFound) {
						t.Errorf("removed configuration is back: %+v, %v", got, err)
					}
				} else if err != nil || got.State != tc.want {
					t.Errorf("state %q, %v; want %q", got.State, err, tc.want)
				} else {
					// The refusal and its push state follow the identity
					// state (re #607).
					want := stateBefore
					if tc.want != tc.before {
						want++
					}
					refused := tc.want == store.IdentitySubmissionStateAuthFailed
					if !got.RefusedSince.IsZero() != refused || externalState() != want {
						t.Errorf("refused since %v, ExternalAccount %d; want refused %v, %d",
							got.RefusedSince, externalState(), refused, want)
					}
				}
			})
		}
	}
	t.Run("sqlite", func(t *testing.T) { run(t, newExternalSetup) })
	t.Run("postgres", func(t *testing.T) {
		if os.Getenv("HEROLD_PG_DSN") == "" {
			t.Skip("HEROLD_PG_DSN not set")
		}
		run(t, newExternalSetupPostgres)
	})
}
