package imapimport

import (
	"errors"
	"testing"

	imap "github.com/emersion/go-imap/v2"
)

func TestSignInError(t *testing.T) {
	no := func(code imap.ResponseCode, text string) error {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: code, Text: text}
	}
	for name, tc := range map[string]struct {
		err     error
		refused bool
	}{
		"authentication failed": {no(imap.ResponseCodeAuthenticationFailed, "no"), true},
		"authorization failed":  {no(imap.ResponseCodeAuthorizationFailed, "no"), true},
		"expired":               {no(imap.ResponseCodeExpired, "no"), true},
		"app password": {no(imap.ResponseCodeAlert,
			"Application-specific password required: https://support.google.com/accounts/answer/185833 (Failure)"), true},
		"other alert": {no(imap.ResponseCodeAlert, "Too many simultaneous connections"), false},
		"bare NO":     {no("", "LOGIN failed"), false},
		"unavailable": {no(imap.ResponseCodeUnavailable, "try later"), false},
		"network":     {errors.New("read: connection reset by peer"), false},
	} {
		if got := errors.Is(signInError("LOGIN", tc.err), errSignInRefused); got != tc.refused {
			t.Errorf("%s: refused = %v, want %v", name, got, tc.refused)
		}
	}
}
