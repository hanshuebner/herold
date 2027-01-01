package directoryoidc_test

// secondfactor_test.go: a step-up state completes nothing but a step-up,
// and the accepted amr values are validated.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
)

func TestStepUpState_CompletesNeitherLinkNorSignIn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, complete := range []string{"link", "sign-in"} {
		t.Run(complete, func(t *testing.T) {
			e := newIDTokenEnv(t)
			if _, err := e.rp.SetSecondFactor(ctx, "idp", true, nil); err != nil {
				t.Fatalf("SetSecondFactor: %v", err)
			}
			authURL, state, err := e.rp.BeginStepUp(ctx, directoryoidc.StepUpStart{
				PrincipalID: e.pid, SessionID: "session-1", ProviderID: "idp", RedirectURL: idTokenRedirect,
			})
			if err != nil {
				t.Fatalf("BeginStepUp: %v", err)
			}
			if !directoryoidc.IsStepUpState(state) {
				t.Fatalf("state %q is not marked as a step-up", state)
			}
			// A subject no account is linked to: completing this flow as a
			// link would attach it.
			e.idp.SetIdentity(fakeoidc.Identity{Subject: "sub-other"})
			code, _ := fakeoidc.FollowAuthorize(t, authURL, idTokenRedirect)
			if complete == "link" {
				_, err = e.rp.CompleteLink(ctx, state, code)
			} else {
				_, err = e.rp.CompleteSignIn(ctx, state, code)
			}
			if !errors.Is(err, directoryoidc.ErrInvalidState) {
				t.Fatalf("complete as %s = %v, want ErrInvalidState", complete, err)
			}
		})
	}
}

func TestLinkAndSignInStates_CompleteNoStepUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newIDTokenEnv(t)
	authURL, state, err := e.rp.BeginSignInAt(ctx, "idp", idTokenRedirect)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := fakeoidc.FollowAuthorize(t, authURL, idTokenRedirect)
	_, err = e.rp.CompleteStepUp(ctx, state, code, e.pid, "session-1")
	var refusal *directoryoidc.StepUpRefusal
	if !errors.As(err, &refusal) || refusal.Reason != directoryoidc.StepUpExpired {
		t.Fatalf("CompleteStepUp with a sign-in state = %v, want refusal %q", err, directoryoidc.StepUpExpired)
	}
}

func TestNormalizeSecondFactorAMR(t *testing.T) {
	t.Parallel()
	got, err := directoryoidc.NormalizeSecondFactorAMR(nil)
	if err != nil || strings.Join(got, ",") != "phr" {
		t.Fatalf("default = %v, %v; want [phr]", got, err)
	}
	got, err = directoryoidc.NormalizeSecondFactorAMR([]string{" hwk ", "phr", "hwk"})
	if err != nil || strings.Join(got, ",") != "hwk,phr" {
		t.Fatalf("normalised = %v, %v; want [hwk phr]", got, err)
	}
	for _, bad := range [][]string{{""}, {"a,b"}, {"a b"}, {strings.Repeat("x", 65)}} {
		if _, err := directoryoidc.NormalizeSecondFactorAMR(bad); !errors.Is(err, directoryoidc.ErrInvalidAMR) {
			t.Fatalf("NormalizeSecondFactorAMR(%q) = %v, want ErrInvalidAMR", bad, err)
		}
	}
}
