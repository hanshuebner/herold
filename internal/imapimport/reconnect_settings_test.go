package imapimport

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testharness"
)

// recordingDialer fails every attempt and keeps what it was asked to use.
type recordingDialer struct {
	mu   sync.Mutex
	last dialParams
}

func (d *recordingDialer) Dial(_ context.Context, p dialParams) (Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = p
	return nil, errors.New("authenticate: sign-in failed")
}

func (d *recordingDialer) seen() dialParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// A worker that is retrying signs in with the connection settings saved since
// its last attempt (re #602).
func TestRetryUsesSavedConnectionSettings(t *testing.T) {
	ha, _ := testharness.Start(t, testharness.Options{})
	acc := makeAccount(t, ha.Store, accountCfg{
		email:               "ivy@example.test",
		host:                "imap.example.test",
		port:                993,
		tlsMode:             store.IMAPImportTLSModeImplicit,
		username:            "ivy",
		authMethod:          store.IMAPImportAuthMethodPassword,
		credentialPlaintext: "old-password",
	})
	fc := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	dialer := &recordingDialer{}
	w := newAccountWorker(accountWorkerOpts{
		account:                acc,
		store:                  ha.Store,
		dataKey:                testDataKey(t),
		cfg:                    sysconfig.IMAPImportConfig{},
		log:                    newTestLogger(t),
		clk:                    fc,
		dialer:                 dialer,
		categoriser:            noopCategoriser{},
		maxConsecutiveFailures: 1000,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx)
	}()
	defer func() { cancel(); <-done }()

	waitFor := func(password, host, username string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			p := dialer.seen()
			if p.CredentialPlaintext == password && p.Host == host && p.Username == username {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("last attempt used host %q user %q and another password; want %q %q", p.Host, p.Username, host, username)
			}
			fc.Advance(backoffCap + time.Second)
			time.Sleep(time.Millisecond)
		}
	}
	waitFor("old-password", "imap.example.test", "ivy")

	if _, err := ha.Store.Meta().UpdateIMAPImportAccount(ctx, store.IMAPImportAccountUpdate{
		ID:           acc.ID,
		PrincipalID:  acc.PrincipalID,
		AccountName:  acc.AccountName,
		Host:         "imap2.example.test",
		Port:         acc.Port,
		TLSMode:      acc.TLSMode,
		Username:     "ivy2",
		AuthMethod:   acc.AuthMethod,
		CredentialCT: sealCred(t, "new-password"),
		State:        acc.State,
	}); err != nil {
		t.Fatalf("UpdateIMAPImportAccount: %v", err)
	}
	waitFor("new-password", "imap2.example.test", "ivy2")
}
