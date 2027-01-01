package imapimport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/store"
)

// errSignInRefused marks an attempt on which the upstream server or the OAuth
// provider rejected the credentials (re #607).
var errSignInRefused = errors.New("sign-in refused")

// appPasswordRequired is the text of Gmail's answer to a sign-in with an
// account password where it takes only an application-specific one. It comes
// with the ALERT code, so the text identifies it.
const appPasswordRequired = "application-specific password required"

// signInError wraps the failure of an authentication command. It is a refusal
// when the server says so with a response code of RFC 5530:
// AUTHENTICATIONFAILED, AUTHORIZATIONFAILED or EXPIRED, or with Gmail's demand
// for an application-specific password. Any other NO (UNAVAILABLE, LIMIT,
// ALERT or no code at all) is what servers also send when throttling or
// failing temporarily, so it is not.
func signInError(command string, err error) error {
	var ie *imap.Error
	if errors.As(err, &ie) {
		switch ie.Code {
		case imap.ResponseCodeAuthenticationFailed, imap.ResponseCodeAuthorizationFailed, imap.ResponseCodeExpired:
			return fmt.Errorf("imapimport: %s: %w: %w", command, errSignInRefused, err)
		}
		if strings.Contains(strings.ToLower(ie.Text), appPasswordRequired) {
			return fmt.Errorf("imapimport: %s: %w: %w", command, errSignInRefused, err)
		}
	}
	return fmt.Errorf("imapimport: %s: %w", command, err)
}

// setRefused records or clears the account's refused condition. It is
// independent of the account state: errored still follows from consecutive
// failures of any kind.
func (w *accountWorker) setRefused(ctx context.Context, refused bool) {
	if _, err := w.opts.store.Meta().SetExternalAccountRefused(ctx,
		store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: w.opts.account.ID}, refused); err != nil {
		w.opts.log.Warn("imapimport: failed to persist the sign-in condition",
			slog.String("account_id", w.opts.account.ID),
			slog.String("error", err.Error()))
	}
}
