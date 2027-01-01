package imapimport

import (
	"context"
	"errors"

	"github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
)

// ProbeOAuth signs in to the upstream of account with accessToken over
// XOAUTH2 and logs out again. It verifies that a newly consented token belongs
// to the account's user name before the token is stored. refused reports that
// the upstream answered the sign-in with NO, as opposed to being unreachable
// or temporarily unavailable.
func ProbeOAuth(ctx context.Context, cfg sysconfig.IMAPImportConfig, account store.IMAPImportAccount, accessToken string) (refused bool, err error) {
	conn, err := newProductionDialer(cfg).Dial(ctx, dialParams{
		AccountID:           account.ID,
		Host:                account.Host,
		Port:                account.Port,
		TLSMode:             string(account.TLSMode),
		Username:            account.Username,
		AuthMethod:          string(store.IMAPImportAuthMethodXOAuth2),
		CredentialPlaintext: accessToken,
	})
	if err != nil {
		var ierr *imap.Error
		if errors.As(err, &ierr) && ierr.Type == imap.StatusResponseTypeNo &&
			ierr.Code != imap.ResponseCodeUnavailable {
			return true, err
		}
		return false, err
	}
	_ = conn.Logout()
	conn.Close()
	return false, nil
}
