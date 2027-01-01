package admin

// Queued recipients that are external-target aliases of a hosted domain
// (re #598), exercised through a real *queue.Queue, loopbackDeliverer and
// localityChecker on both backends.

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/queue"
	"github.com/hanshuebner/herold/internal/srs"
	"github.com/hanshuebner/herold/internal/store"
)

// aliasOutbound records what the outbound SMTP deliverer is asked to send.
type aliasOutbound struct {
	// outcome, when non-nil, answers every delivery.
	outcome *queue.DeliveryOutcome

	mu     sync.Mutex
	reqs   []queue.DeliveryRequest
	bodies []string
}

func (a *aliasOutbound) Deliver(_ context.Context, req queue.DeliveryRequest) (queue.DeliveryOutcome, error) {
	body, err := io.ReadAll(req.Message)
	if err != nil {
		return queue.DeliveryOutcome{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reqs = append(a.reqs, req)
	a.bodies = append(a.bodies, string(body))
	if a.outcome != nil {
		return *a.outcome, nil
	}
	return queue.DeliveryOutcome{Status: queue.DeliveryStatusSuccess}, nil
}

func (a *aliasOutbound) sent() ([]queue.DeliveryRequest, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]queue.DeliveryRequest(nil), a.reqs...), append([]string(nil), a.bodies...)
}

type aliasIngester struct {
	mu   sync.Mutex
	reqs []protosmtp.IngestRequest
}

func (a *aliasIngester) IngestBytes(_ context.Context, req protosmtp.IngestRequest) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reqs = append(a.reqs, req)
	return nil
}

func (a *aliasIngester) ingested() []protosmtp.IngestRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]protosmtp.IngestRequest(nil), a.reqs...)
}

// prefixSigner stands in for the DKIM signer by prepending a marker header.
type prefixSigner struct{}

const prefixSignature = "DKIM-Signature: test\r\n"

func (prefixSigner) SignStream(_ context.Context, _ string, src io.ReadSeeker) (io.Reader, error) {
	return io.MultiReader(strings.NewReader(prefixSignature), src), nil
}

type aliasFixture struct {
	st   store.Store
	q    *queue.Queue
	out  *aliasOutbound
	ing  *aliasIngester
	dir  *directory.Directory
	clk  *clock.FakeClock
	ctx  context.Context
	t    *testing.T
	apid directory.PrincipalID

	bounces *switchBounces
	signer  *maillist.TokenSigner
}

// newAliasFixture seeds the hosted domain example.local with the principal
// alice. wrap, when non-nil, decorates the address resolver.
func newAliasFixture(t *testing.T, st store.Store, wrap func(addressResolver) addressResolver) *aliasFixture {
	t.Helper()
	return newAliasFixtureMeta(t, st, st.Meta(), wrap)
}

// newAliasFixtureMeta is newAliasFixture with meta as the metadata store of
// the loopback deliverer and the locality checker. The queue and the
// directory use st.
func newAliasFixtureMeta(t *testing.T, st store.Store, meta store.Metadata, wrap func(addressResolver) addressResolver, mods ...func(*queue.Options)) *aliasFixture {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "example.local", IsLocal: true}); err != nil {
		t.Fatalf("InsertDomain: %v", err)
	}
	dir := directory.New(st.Meta(), nil, clk, nil)
	pid, err := dir.CreatePrincipal(ctx, "alice@example.local", "correct-horse-battery-1")
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	var res addressResolver = dir
	if wrap != nil {
		res = wrap(dir)
	}
	f := &aliasFixture{st: st, out: &aliasOutbound{}, ing: &aliasIngester{}, dir: dir, clk: clk, ctx: ctx, t: t, apid: pid}
	f.signer = maillist.NewTokenSigner([]byte(strings.Repeat("k", 32)))
	f.bounces = &switchBounces{next: maillist.NewBounceProcessor(st.Meta(), st.Blobs(), f.signer, clk, discardLog())}
	opts := queue.Options{
		Store: st,
		Deliverer: loopbackDeliverer{
			inner: f.out, smtp: f.ing, meta: meta, dir: res, clk: clk, log: discardLog(),
			bounces: f.bounces,
		},
		Signer:                prefixSigner{},
		LocalRecipientChecker: localityChecker{meta: meta, dir: res, clk: clk},
		Logger:                discardLog(),
		Clock:                 clk,
		Concurrency:           4,
		PerHostMax:            2,
		PollInterval:          30 * time.Millisecond,
		Hostname:              "example.local",
		ShutdownGrace:         2 * time.Second,
		Retry:                 queue.RetryPolicy{Schedule: []time.Duration{time.Hour}},
	}
	for _, mod := range mods {
		mod(&opts)
	}
	f.q = queue.New(opts)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.q.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return f
}

func (f *aliasFixture) alias(local, target string) {
	f.t.Helper()
	if _, err := f.st.Meta().InsertAlias(f.ctx, store.Alias{
		LocalPart: local, Domain: "example.local", TargetAddress: target,
	}); err != nil {
		f.t.Fatalf("InsertAlias %s -> %s: %v", local, target, err)
	}
}

// send submits one signed message and returns its queue row once it has
// left the queued and in-flight states.
func (f *aliasFixture) send(sub queue.Submission) store.QueueItem {
	f.t.Helper()
	sub.Body = strings.NewReader("Subject: alias\r\n\r\nbody\r\n")
	envID, err := f.q.Submit(f.ctx, sub)
	if err != nil {
		f.t.Fatalf("Submit: %v", err)
	}
	var row store.QueueItem
	if !loopbackQueueWaitFor(f.t, 10*time.Second, func() bool {
		rows, _ := f.st.Meta().ListQueueItems(f.ctx, store.QueueFilter{EnvelopeID: envID})
		if len(rows) != 1 {
			return false
		}
		row = rows[0]
		return row.State != store.QueueStateQueued && row.State != store.QueueStateInflight
	}) {
		f.t.Fatalf("row did not settle: %+v", row)
	}
	return row
}

func fromAlice(rcpt string) queue.Submission {
	return queue.Submission{
		MailFrom: "alice@example.local", Recipients: []string{rcpt},
		Sign: true, SigningDomain: "example.local",
		AuthenticatedLocal: true,
		// Failure DSNs would reach alice's mailbox through IngestBytes.
		DSNNotify: store.DSNNotifyNever,
	}
}

// requireOutbound asserts the row is done and exactly one message went out.
func (f *aliasFixture) requireOutbound(row store.QueueItem, rcpt string) (queue.DeliveryRequest, string) {
	f.t.Helper()
	if row.State != store.QueueStateDone {
		f.t.Fatalf("row state = %s (%q), want done", row.State, row.LastError)
	}
	reqs, bodies := f.out.sent()
	if len(reqs) != 1 || reqs[0].Recipient != rcpt {
		f.t.Fatalf("outbound = %+v, want one delivery to %s", reqs, rcpt)
	}
	if n := len(f.ing.ingested()); n != 0 {
		f.t.Fatalf("IngestBytes calls = %d, want 0", n)
	}
	return reqs[0], bodies[0]
}

func runAliasLocalUser(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("fwd", "someone@example.net")
	sub := fromAlice("fwd@example.local")
	sub.REQUIRETLS = true
	sub.DSNNotify = store.DSNNotifyFailure
	sub.DSNRet = store.DSNRetHeaders
	sub.DSNEnvelopeID = "envid-598"
	row := f.send(sub)
	req, body := f.requireOutbound(row, "someone@example.net")
	if req.MailFrom != "alice@example.local" {
		t.Errorf("MAIL FROM = %q, want the local submitter", req.MailFrom)
	}
	if !req.REQUIRETLS {
		t.Errorf("REQUIRETLS dropped")
	}
	if !strings.HasPrefix(body, prefixSignature) {
		t.Errorf("message left unsigned: %q", body)
	}
	if row.DSNNotify != store.DSNNotifyFailure || row.DSNRet != store.DSNRetHeaders || row.DSNEnvID != "envid-598" {
		t.Errorf("DSN parameters = %v %v %q", row.DSNNotify, row.DSNRet, row.DSNEnvID)
	}
}

// A MAIL FROM outside the hosted domains is SRS-rewritten into the alias
// domain, and the rewritten address decodes back to the sender.
func runAliasForeignSender(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("fwd", "someone@example.net")
	sub := fromAlice("fwd@example.local")
	sub.MailFrom = "bob@example.org"
	req, _ := f.requireOutbound(f.send(sub), "someone@example.net")
	local, dom := splitEmailAddr(req.MailFrom)
	if dom != "example.local" || !srs.IsSRSAddress(local) {
		t.Fatalf("MAIL FROM = %q, want an SRS address in example.local", req.MailFrom)
	}
	_, secrets, err := srs.Secrets(f.ctx, st.Meta(), nil)
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	gotLocal, gotDom, err := srs.Decode(secrets, f.clk.Now(), srs.MaxAgeDefault, local)
	if err != nil || gotLocal+"@"+gotDom != "bob@example.org" {
		t.Errorf("Decode = %s@%s, %v; want bob@example.org", gotLocal, gotDom, err)
	}
}

// A null sender and a MAIL FROM already in a hosted domain (list VERP
// address, Sieve redirect SRS address) leave the server unchanged.
func runAliasSenderKept(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("fwd", "someone@example.net")
	for i, from := range []string{"", "list+bounce-token@example.local"} {
		sub := fromAlice("fwd@example.local")
		sub.MailFrom = from
		if row := f.send(sub); row.State != store.QueueStateDone {
			t.Fatalf("%q: row state = %s (%q)", from, row.State, row.LastError)
		}
		reqs, _ := f.out.sent()
		if len(reqs) != i+1 || reqs[i].MailFrom != from {
			t.Fatalf("%q: outbound = %+v", from, reqs)
		}
	}
}

// A principal wins over an external alias of the same name, and an
// address holds at most one alias.
func runAliasPrecedence(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("alice", "someone@example.net")
	row := f.send(fromAlice("alice@example.local"))
	if row.State != store.QueueStateDone {
		t.Fatalf("row state = %s (%q)", row.State, row.LastError)
	}
	if reqs, _ := f.out.sent(); len(reqs) != 0 {
		t.Fatalf("outbound = %+v, want none", reqs)
	}
	ing := f.ing.ingested()
	if len(ing) != 1 || ing[0].Recipients[0].PrincipalID != f.apid {
		t.Fatalf("ingest = %+v, want alice", ing)
	}
	if _, err := st.Meta().InsertAlias(f.ctx, store.Alias{
		LocalPart: "alice", Domain: "example.local", TargetPrincipal: f.apid,
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second alias for one address: err = %v, want ErrConflict", err)
	}
}

// Alias targets in hosted domains are resolved again: to an external
// address, or to a local principal, which takes the message unsigned.
func runAliasChain(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("one", "two@example.local")
	f.alias("two", "someone@example.net")
	_, body := f.requireOutbound(f.send(fromAlice("one@example.local")), "someone@example.net")
	if !strings.HasPrefix(body, prefixSignature) {
		t.Errorf("message left unsigned: %q", body)
	}

	f.alias("home", "alice@example.local")
	if row := f.send(fromAlice("home@example.local")); row.State != store.QueueStateDone {
		t.Fatalf("local target: row state = %s (%q)", row.State, row.LastError)
	}
	ing := f.ing.ingested()
	if len(ing) != 1 || ing[0].Recipients[0].PrincipalID != f.apid || ing[0].Recipients[0].Addr != "alice@example.local" {
		t.Fatalf("local target: ingest = %+v", ing)
	}
	if strings.HasPrefix(string(ing[0].Body), prefixSignature) {
		t.Errorf("local target: message was signed")
	}
}

// A target whose domain becomes hosted after the alias was created is
// resolved locally from then on.
func runAliasTargetBecomesLocal(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("fwd", "someone@example.net")
	if err := st.Meta().InsertDomain(f.ctx, store.Domain{Name: "example.net", IsLocal: true}); err != nil {
		t.Fatalf("InsertDomain: %v", err)
	}
	row := f.send(fromAlice("fwd@example.local"))
	if row.State != store.QueueStateFailed || !strings.Contains(row.LastError, "no such recipient") {
		t.Fatalf("row state = %s (%q), want failed: no such recipient", row.State, row.LastError)
	}
	if reqs, _ := f.out.sent(); len(reqs) != 0 {
		t.Fatalf("outbound = %+v, want none", reqs)
	}
}

func runAliasBounded(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	f.alias("loop1", "loop2@example.local")
	f.alias("loop2", "loop1@example.local")
	f.alias("self", "self@example.local")
	// A chain of maxAliasHops resolves; one more hop fails.
	for i := 0; i <= maxAliasHops; i++ {
		target := "hop" + strconv.Itoa(i+1) + "@example.local"
		if i == maxAliasHops {
			target = "someone@example.net"
		}
		f.alias("hop"+strconv.Itoa(i), target)
	}
	for _, rcpt := range []string{"loop1@example.local", "self@example.local", "hop0@example.local"} {
		row := f.send(fromAlice(rcpt))
		if row.State != store.QueueStateFailed || !strings.Contains(row.LastError, "alias") {
			t.Errorf("%s: row state = %s (%q), want failed on the alias chain", rcpt, row.State, row.LastError)
		}
	}
	if reqs, _ := f.out.sent(); len(reqs) != 0 {
		t.Fatalf("outbound = %+v, want none", reqs)
	}
	f.requireOutbound(f.send(fromAlice("hop1@example.local")), "someone@example.net")
}

func runAliasUnknown(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	row := f.send(fromAlice("nobody@example.local"))
	if row.State != store.QueueStateFailed || !strings.Contains(row.LastError, "no such recipient") {
		t.Fatalf("row state = %s (%q), want failed: no such recipient", row.State, row.LastError)
	}
}

type failingExternalLookup struct{ addressResolver }

func (failingExternalLookup) ResolveExternalAlias(context.Context, string, string) (string, error) {
	return "", errors.New("store unavailable")
}

// requireDeferred asserts the row is rescheduled with the lookup error and
// the message went nowhere.
func (f *aliasFixture) requireDeferred(row store.QueueItem, cause string) {
	f.t.Helper()
	if row.State != store.QueueStateDeferred || !strings.Contains(row.LastError, cause) {
		f.t.Errorf("row state = %s (%q), want deferred: %s", row.State, row.LastError, cause)
	}
	if reqs, _ := f.out.sent(); len(reqs) != 0 {
		f.t.Errorf("outbound = %+v, want none", reqs)
	}
	if ing := f.ing.ingested(); len(ing) != 0 {
		f.t.Errorf("ingest = %+v, want none", ing)
	}
}

type failingAddressLookup struct{ addressResolver }

func (failingAddressLookup) ResolveAddress(context.Context, string, string) (directory.PrincipalID, error) {
	return 0, errors.New("store unavailable")
}

func runAliasTransientAddress(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, func(r addressResolver) addressResolver {
		return failingAddressLookup{r}
	})
	f.requireDeferred(f.send(fromAlice("alice@example.local")), "store unavailable")
}

type failingDomainLookup struct{ store.Metadata }

func (failingDomainLookup) GetDomain(context.Context, string) (store.Domain, error) {
	return store.Domain{}, errors.New("store unavailable")
}

func runAliasTransientDomain(t *testing.T, st store.Store) {
	f := newAliasFixtureMeta(t, st, failingDomainLookup{st.Meta()}, nil)
	f.alias("fwd", "someone@example.net")
	f.requireDeferred(f.send(fromAlice("fwd@example.local")), "store unavailable")
}

type failingSRSSecrets struct{ store.Metadata }

func (failingSRSSecrets) ListSRSSecrets(context.Context) ([]store.SRSSecret, error) {
	return nil, errors.New("store unavailable")
}

// A sender that needs SRS rewriting waits until the secret loads.
func runAliasTransientSRSSecret(t *testing.T, st store.Store) {
	f := newAliasFixtureMeta(t, st, failingSRSSecrets{st.Meta()}, nil)
	f.alias("fwd", "someone@example.net")
	sub := fromAlice("fwd@example.local")
	sub.MailFrom = "bob@example.org"
	f.requireDeferred(f.send(sub), "store unavailable")
}

// A message for an SRS return-path waits until the secret loads.
func runAliasTransientSRSRecipient(t *testing.T, st store.Store) {
	f := newAliasFixtureMeta(t, st, failingSRSSecrets{st.Meta()}, nil)
	secret, _, err := srs.Secrets(f.ctx, st.Meta(), strings.NewReader(strings.Repeat("s", 64)))
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	rcpt := srs.EncodeSRS0(secret, f.clk.Now(), "Jane", "example.org") + "@example.local"
	f.requireDeferred(f.send(queue.Submission{
		Recipients: []string{rcpt}, DSNNotify: store.DSNNotifyNever,
	}), "store unavailable")
}

func runAliasTransient(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, func(r addressResolver) addressResolver {
		return failingExternalLookup{r}
	})
	f.alias("fwd", "someone@example.net")
	row := f.send(fromAlice("fwd@example.local"))
	if row.State != store.QueueStateDeferred || !strings.Contains(row.LastError, "store unavailable") {
		t.Fatalf("row state = %s (%q), want deferred", row.State, row.LastError)
	}
}

// A queued message for an SRS return-path in a hosted domain, such as the
// failure notice for a forwarded message, goes to the sender it encodes.
func runAliasSRSRecipient(t *testing.T, st store.Store) {
	f := newAliasFixture(t, st, nil)
	secret, _, err := srs.Secrets(f.ctx, st.Meta(), strings.NewReader(strings.Repeat("s", 64)))
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	now := f.clk.Now()
	notice := func(rcpt string) store.QueueItem {
		return f.send(queue.Submission{Recipients: []string{rcpt}, DSNNotify: store.DSNNotifyNever})
	}

	external := srs.EncodeSRS0(secret, now, "Jane", "example.org") + "@example.local"
	f.requireOutbound(notice(external), "Jane@example.org")

	// Two layers on hosted domains unwind to a local principal.
	inner := srs.EncodeSRS0(secret, now, "alice", "example.local")
	nested := srs.EncodeSRS1(secret, inner, "example.local") + "@example.local"
	if row := notice(strings.ToLower(nested)); row.State != store.QueueStateDone {
		t.Fatalf("nested: row state = %s (%q)", row.State, row.LastError)
	}
	ing := f.ing.ingested()
	if len(ing) != 1 || ing[0].Recipients[0].PrincipalID != f.apid {
		t.Fatalf("nested: ingest = %+v, want alice", ing)
	}

	tampered := strings.Replace(external, "=Jane@", "=Mallory@", 1)
	row := notice(tampered)
	if row.State != store.QueueStateFailed || !strings.Contains(row.LastError, "no such recipient") {
		t.Fatalf("tampered: row state = %s (%q)", row.State, row.LastError)
	}
	if reqs, _ := f.out.sent(); len(reqs) != 1 {
		t.Fatalf("tampered: outbound = %+v", reqs)
	}
}

func TestQueueAlias(t *testing.T) {
	for name, run := range map[string]func(*testing.T, store.Store){
		"local_user":           runAliasLocalUser,
		"foreign_sender":       runAliasForeignSender,
		"sender_kept":          runAliasSenderKept,
		"precedence":           runAliasPrecedence,
		"chain":                runAliasChain,
		"target_becomes_local": runAliasTargetBecomesLocal,
		"bounded":              runAliasBounded,
		"unknown":              runAliasUnknown,
		"transient":            runAliasTransient,
		"srs_recipient":        runAliasSRSRecipient,
		"transient_address":    runAliasTransientAddress,
		"transient_domain":     runAliasTransientDomain,
		"transient_srs_secret": runAliasTransientSRSSecret,
		"transient_srs_rcpt":   runAliasTransientSRSRecipient,
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { run(t, openSQLiteStore(t)) })
			t.Run("postgres", func(t *testing.T) { run(t, openPostgresStoreForLoopback(t)) })
		})
	}
}
