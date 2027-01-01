package extsubmit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/protosmtp/session"
	"github.com/hanshuebner/herold/internal/store"
)

// ErrGrantRefused marks a token refresh the OAuth provider answered with
// invalid_grant: the user's authorisation is no longer accepted. It accompanies
// ErrAuthFailed.
var ErrGrantRefused = errors.New("extsubmit: oauth grant refused")

// credentialsRefused reports whether err is the remote server or the OAuth
// provider rejecting the credentials themselves (re #607): invalid_grant from
// the token endpoint, or SMTP 535 (RFC 4954: credentials invalid) and 534
// (mechanism not sufficient, which Gmail sends to demand an app password or a
// web login). Every other reply, including the 4xx ones Gmail throttles with,
// leaves the verdict open.
func credentialsRefused(err error) bool {
	if errors.Is(err, ErrGrantRefused) {
		return true
	}
	var ae *session.AuthError
	return errors.As(err, &ae) && (ae.Code == 535 || ae.Code == 534)
}

// OutcomeStore is the store surface RecordOutcome needs.
type OutcomeStore interface {
	SetIdentitySubmissionState(ctx context.Context, read store.IdentitySubmission, state store.IdentitySubmissionState, at time.Time) error
}

// RecordOutcome writes what an attempt says about the credentials of the
// configuration attempted, the row the attempt was made with: auth-failed when
// they were refused, ok when it succeeded. Any other outcome leaves the row as
// it is, and so does a configuration removed or saved during the attempt.
// changed reports a write that moved the state.
func RecordOutcome(ctx context.Context, meta OutcomeStore, attempted store.IdentitySubmission, o Outcome, now time.Time) (changed bool, err error) {
	var want store.IdentitySubmissionState
	switch {
	case o.State == OutcomeOK:
		want = store.IdentitySubmissionStateOK
	case o.CredentialsRefused:
		want = store.IdentitySubmissionStateAuthFailed
	default:
		return false, nil
	}
	if attempted.State == want {
		return false, nil
	}
	err = meta.SetIdentitySubmissionState(ctx, attempted, want, now)
	if errors.Is(err, store.ErrConflict) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("extsubmit: write submission state: %w", err)
	}
	return true, nil
}
