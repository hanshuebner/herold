package imapimport

import (
	"context"
	"errors"
	"fmt"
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
	mu       sync.Mutex
	last     dialParams
	attempts int
}

func (d *recordingDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.attempts
}

func (d *recordingDialer) Dial(_ context.Context, p dialParams) (Conn, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.last = p
	d.attempts++
	return nil, errors.New("authenticate: sign-in failed")
}

func (d *recordingDialer) seen() dialParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last
}

// A worker that is retrying signs in with newly saved connection settings, and
// does so within its recheck interval (re #602).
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

	waitFor := func(step time.Duration, steps int, password, host, username string) {
		t.Helper()
		for range steps {
			fc.Advance(step)
			// Give the worker, once woken, time to make its attempt.
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				p := dialer.seen()
				if p.CredentialPlaintext == password && p.Host == host && p.Username == username {
					return
				}
			}
		}
		p := dialer.seen()
		t.Fatalf("last attempt used host %q user %q and another password; want %q %q", p.Host, p.Username, host, username)
	}
	waitFor(backoffCap+time.Second, 100, "old-password", "imap.example.test", "ivy")
	// Fail often enough for the wait between attempts to reach its cap.
	for i := 0; dialer.count() < 12; i++ {
		if i >= 500 {
			t.Fatalf("only %d attempts", dialer.count())
		}
		fc.Advance(backoffCap + time.Second)
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)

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
	// Three rechecks are far less than the capped wait.
	waitFor(stateRecheckInterval, 3, "new-password", "imap2.example.test", "ivy2")
}

// savingDialer saves a new credential while its first attempt is under way and
// then refuses that attempt; the second attempt ends the run.
type savingDialer struct {
	save   func()
	stop   context.CancelFunc
	passes []string
}

func (d *savingDialer) Dial(ctx context.Context, p dialParams) (Conn, error) {
	d.passes = append(d.passes, p.CredentialPlaintext)
	if len(d.passes) == 1 {
		d.save()
		return nil, fmt.Errorf("authenticate: %w", errSignInRefused)
	}
	d.stop()
	return nil, ctx.Err()
}

// The failure of an attempt made with settings that have been replaced in the
// meantime is recorded nowhere: the repaired account stays enabled and not
// refused (re #602).
func TestFailureOfReplacedSettingsIsNotRecorded(t *testing.T) {
	ha, _ := testharness.Start(t, testharness.Options{})
	acc := makeAccount(t, ha.Store, accountCfg{
		email:               "jo@example.test",
		host:                "imap.example.test",
		port:                993,
		tlsMode:             store.IMAPImportTLSModeImplicit,
		username:            "jo",
		authMethod:          store.IMAPImportAuthMethodPassword,
		credentialPlaintext: "old-password",
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialer := &savingDialer{stop: cancel}
	dialer.save = func() {
		if _, err := ha.Store.Meta().UpdateIMAPImportAccount(context.Background(), store.IMAPImportAccountUpdate{
			ID: acc.ID, PrincipalID: acc.PrincipalID, AccountName: acc.AccountName,
			Host: acc.Host, Port: acc.Port, TLSMode: acc.TLSMode, Username: acc.Username,
			AuthMethod: acc.AuthMethod, CredentialCT: sealCred(t, "new-password"), State: acc.State,
		}); err != nil {
			t.Errorf("UpdateIMAPImportAccount: %v", err)
		}
	}
	w := newAccountWorker(accountWorkerOpts{
		account:                acc,
		store:                  ha.Store,
		dataKey:                testDataKey(t),
		cfg:                    sysconfig.IMAPImportConfig{},
		log:                    newTestLogger(t),
		clk:                    clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		dialer:                 dialer,
		categoriser:            noopCategoriser{},
		maxConsecutiveFailures: 1,
	})
	w.run(ctx)

	got, err := ha.Store.Meta().GetIMAPImportAccount(context.Background(), acc.ID)
	if err != nil {
		t.Fatalf("GetIMAPImportAccount: %v", err)
	}
	if got.State != store.IMAPImportAccountStateEnabled || got.LastError != "" || !got.RefusedSince.IsZero() {
		t.Fatalf("state %q, last error %q, refused since %v; want an untouched enabled account",
			got.State, got.LastError, got.RefusedSince)
	}
	if len(dialer.passes) != 2 || dialer.passes[1] != "new-password" {
		t.Fatalf("attempts used %q; want the new password on the second", dialer.passes)
	}
}
