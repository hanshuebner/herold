package protomanagesieve_test

// Wire-level tests for the ManageSieve listener (RFC 5804).
//
// The fixture mirrors protoimap's: a per-test harness with a fresh
// principal, a self-signed TLS leaf for STARTTLS, and a *client
// helper that wraps reads/writes around a bufio.Reader. These tests
// drive STARTTLS + AUTHENTICATE and exercise every command the
// listener implements.

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/protomanagesieve"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testharness"
	heroldtls "github.com/hanshuebner/herold/internal/tls"
)

type fixture struct {
	ha       *testharness.Server
	srv      *protomanagesieve.Server
	name     string
	pid      store.PrincipalID
	password string
	dir      *directory.Directory
	tlsCfg   *tls.Config
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	name := "managesieve"
	ha, _ := testharness.Start(t, testharness.Options{
		Listeners: []testharness.ListenerSpec{{Name: name, Protocol: "managesieve"}},
	})
	ctx := context.Background()
	if err := ha.Store.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	dir := directory.New(ha.Store.Meta(), ha.Logger, ha.Clock, rand.Reader)
	password := "correct-horse-staple-battery"
	pid, err := dir.CreatePrincipal(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatalf("create principal: %v", err)
	}

	tlsStore, clientCfg := newTestTLSStore(t)
	srv := protomanagesieve.NewServer(
		ha.Store, dir, tlsStore, ha.Clock, ha.Logger, nil, nil,
		protomanagesieve.Options{
			ServerName:  "herold",
			IdleTimeout: time.Minute,
		},
	)
	ha.AttachManageSieve(name, srv)
	t.Cleanup(func() { _ = srv.Close() })
	return &fixture{
		ha: ha, srv: srv, name: name,
		pid: pid, password: password,
		dir: dir, tlsCfg: clientCfg,
	}
}

// sharedTestCert is the package-wide self-signed leaf used by every
// test fixture. ECDSA P-256 keypair generation + x509.CreateCertificate
// is small in absolute terms (tens of milliseconds in good times) but
// becomes a multi-second outlier under `go test -race ./...`, where
// dozens of test binaries compete for CPU and the runtime cannot
// schedule the cert work fast enough. Generating the cert once and
// reusing it across every fixture removes the per-test setup cost as
// a source of deadline pressure on the wire-protocol round trips.
var (
	sharedTestCertOnce sync.Once
	sharedTestCert     *tls.Certificate
	sharedTestLeaf     *x509.Certificate
	sharedTestCertErr  error
)

func ensureSharedTestCert() error {
	sharedTestCertOnce.Do(func() {
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			sharedTestCertErr = fmt.Errorf("gen key: %w", err)
			return
		}
		tmpl := &x509.Certificate{
			SerialNumber:          big.NewInt(1),
			Subject:               pkix.Name{CommonName: "mail.example.test"},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(time.Hour),
			KeyUsage:              x509.KeyUsageDigitalSignature,
			ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			BasicConstraintsValid: true,
			DNSNames:              []string{"mail.example.test"},
			IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			sharedTestCertErr = fmt.Errorf("cert: %w", err)
			return
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			sharedTestCertErr = fmt.Errorf("parse cert: %w", err)
			return
		}
		sharedTestCert = &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}
		sharedTestLeaf = leaf
	})
	return sharedTestCertErr
}

func newTestTLSStore(t *testing.T) (*heroldtls.Store, *tls.Config) {
	t.Helper()
	if err := ensureSharedTestCert(); err != nil {
		t.Fatalf("shared test cert: %v", err)
	}
	st := heroldtls.NewStore()
	st.SetDefault(sharedTestCert)
	pool := x509.NewCertPool()
	pool.AddCert(sharedTestLeaf)
	return st, &tls.Config{RootCAs: pool, ServerName: "mail.example.test"}
}

// -----------------------------------------------------------------------------
// client helper
// -----------------------------------------------------------------------------

type client struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
}

func (f *fixture) dial(t *testing.T) *client {
	t.Helper()
	conn, err := f.ha.DialManageSieveByName(context.Background(), f.name)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c := &client{t: t, conn: conn, br: bufio.NewReader(conn)}
	c.consumeUntilStatus()
	return c
}

// hangGuard ends a read or write on a connection that hangs. A password
// check alone takes over two seconds under -race on a loaded host.
const hangGuard = 60 * time.Second

func (c *client) write(s string) {
	c.t.Helper()
	_ = c.conn.SetWriteDeadline(time.Now().Add(hangGuard))
	if _, err := c.conn.Write([]byte(s)); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *client) readLine() string {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(hangGuard))
	line, err := c.br.ReadString('\n')
	if err != nil {
		c.t.Fatalf("read: %v (partial=%q)", err, line)
	}
	return strings.TrimRight(line, "\r\n")
}

// consumeUntilStatus reads lines until it sees an OK / NO / BYE
// terminator and returns the slice (including the terminator). Used
// to drain the unsolicited capability list at greeting / post-STARTTLS.
func (c *client) consumeUntilStatus() []string {
	var out []string
	for {
		line := c.readLine()
		out = append(out, line)
		up := strings.ToUpper(line)
		if strings.HasPrefix(up, "OK") || strings.HasPrefix(up, "NO") || strings.HasPrefix(up, "BYE") {
			return out
		}
	}
}

// readN reads exactly n bytes.
func (c *client) readN(n int) []byte {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(hangGuard))
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.br, buf); err != nil {
		c.t.Fatalf("read n=%d: %v", n, err)
	}
	return buf
}

// upgradeTLS wraps the connection in TLS using the fixture's client
// config. Mirrors what a real ManageSieve client does after the
// server's "OK" response to STARTTLS.
func (c *client) upgradeTLS(t *testing.T, cfg *tls.Config) {
	t.Helper()
	tc := tls.Client(c.conn, cfg)
	if err := tc.HandshakeContext(context.Background()); err != nil {
		t.Fatalf("client handshake: %v", err)
	}
	c.conn = tc
	c.br = bufio.NewReader(tc)
	// After the handshake the server re-emits the capability list
	// terminated with OK. Drain it.
	c.consumeUntilStatus()
}

// authenticatePLAIN drives a PLAIN AUTHENTICATE handshake against the
// fixture's principal. The TLS upgrade must already have run.
//
// Per RFC 5804 §2.1 SASL data on the wire is base64-encoded.
func (c *client) authenticatePLAIN(t *testing.T, user, pass string) {
	t.Helper()
	ir := "\x00" + user + "\x00" + pass
	encoded := base64.StdEncoding.EncodeToString([]byte(ir))
	c.write(fmt.Sprintf("AUTHENTICATE \"PLAIN\" \"%s\"\r\n", encoded))
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("AUTHENTICATE failed: %v", resp)
	}
}

// -----------------------------------------------------------------------------
// CAPABILITY
// -----------------------------------------------------------------------------

func TestCAPABILITY_AdvertisesSieveExtensions_FromInterpreter(t *testing.T) {
	f := newFixture(t)
	c := f.dial(t)
	defer c.conn.Close()
	c.write("CAPABILITY\r\n")
	resp := c.consumeUntilStatus()
	joined := strings.Join(resp, "\n")
	for _, ext := range []string{"fileinto", "vacation", "imap4flags", "envelope"} {
		if !strings.Contains(joined, ext) {
			t.Fatalf("missing %q in SIEVE caps: %v", ext, resp)
		}
	}
	if !strings.Contains(joined, "STARTTLS") {
		t.Fatalf("expected STARTTLS in pre-TLS caps: %v", resp)
	}
}

// -----------------------------------------------------------------------------
// STARTTLS advertisement gating on certificate availability (re #108)
// -----------------------------------------------------------------------------

// newFixtureEmptyTLSStore is like newFixture but the TLS store starts empty
// (no certificate loaded yet, simulating the ACME bootstrap window). The
// returned *heroldtls.Store is exposed so the test can add a cert later.
func newFixtureEmptyTLSStore(t *testing.T) (*fixture, *heroldtls.Store) {
	t.Helper()
	name := "managesieve"
	ha, _ := testharness.Start(t, testharness.Options{
		Listeners: []testharness.ListenerSpec{{Name: name, Protocol: "managesieve"}},
	})
	ctx := context.Background()
	if err := ha.Store.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	dir := directory.New(ha.Store.Meta(), ha.Logger, ha.Clock, rand.Reader)
	password := "correct-horse-staple-battery"
	pid, err := dir.CreatePrincipal(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatalf("create principal: %v", err)
	}
	// Empty store: no certificate yet.
	tlsStore := heroldtls.NewStore()
	srv := protomanagesieve.NewServer(
		ha.Store, dir, tlsStore, ha.Clock, ha.Logger, nil, nil,
		protomanagesieve.Options{
			ServerName:  "herold",
			IdleTimeout: time.Minute,
		},
	)
	ha.AttachManageSieve(name, srv)
	t.Cleanup(func() { _ = srv.Close() })
	f := &fixture{
		ha: ha, srv: srv, name: name,
		pid: pid, password: password,
		dir: dir,
	}
	return f, tlsStore
}

// TestSTARTTLS_NotAdvertised_WhenNoTLSCert checks that STARTTLS is absent
// from the capability response when the TLS store exists but holds no
// certificate (ACME bootstrap window).
func TestSTARTTLS_NotAdvertised_WhenNoTLSCert(t *testing.T) {
	f, _ := newFixtureEmptyTLSStore(t)
	c := f.dial(t)
	defer c.conn.Close()

	c.write("CAPABILITY\r\n")
	resp := c.consumeUntilStatus()
	joined := strings.Join(resp, "\n")
	if strings.Contains(joined, "STARTTLS") {
		t.Fatalf("STARTTLS must not be advertised when no certificate is available: %v", resp)
	}
}

// TestSTARTTLS_NotAdvertised_WhenNoTLSCert_Greeting checks that STARTTLS is
// absent from the initial greeting when no certificate is loaded.
func TestSTARTTLS_NotAdvertised_WhenNoTLSCert_Greeting(t *testing.T) {
	f, _ := newFixtureEmptyTLSStore(t)
	// dial() already drains the greeting into consumeUntilStatus; we
	// need to capture raw lines. Open a raw connection instead.
	conn, err := f.ha.DialManageSieveByName(context.Background(), f.name)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	c := &client{t: t, conn: conn, br: bufio.NewReader(conn)}
	resp := c.consumeUntilStatus()
	joined := strings.Join(resp, "\n")
	if strings.Contains(joined, "STARTTLS") {
		t.Fatalf("STARTTLS must not appear in greeting when no certificate is available: %v", resp)
	}
}

// TestSTARTTLS_Advertised_AfterCertAdded checks that once a certificate is
// loaded into the store the CAPABILITY response includes STARTTLS.
func TestSTARTTLS_Advertised_AfterCertAdded(t *testing.T) {
	f, tlsStore := newFixtureEmptyTLSStore(t)

	// Confirm absent before cert.
	conn, err := f.ha.DialManageSieveByName(context.Background(), f.name)
	if err != nil {
		t.Fatalf("dial pre-cert: %v", err)
	}
	c := &client{t: t, conn: conn, br: bufio.NewReader(conn)}
	resp := c.consumeUntilStatus()
	if strings.Contains(strings.Join(resp, "\n"), "STARTTLS") {
		t.Fatalf("STARTTLS must be absent before cert: %v", resp)
	}
	conn.Close()

	// Add a certificate to the store.
	if err := ensureSharedTestCert(); err != nil {
		t.Fatalf("shared test cert: %v", err)
	}
	tlsStore.SetDefault(sharedTestCert)

	// New connection should now advertise STARTTLS.
	conn2, err := f.ha.DialManageSieveByName(context.Background(), f.name)
	if err != nil {
		t.Fatalf("dial post-cert: %v", err)
	}
	defer conn2.Close()
	c2 := &client{t: t, conn: conn2, br: bufio.NewReader(conn2)}
	resp2 := c2.consumeUntilStatus()
	if !strings.Contains(strings.Join(resp2, "\n"), "STARTTLS") {
		t.Fatalf("STARTTLS must be advertised after cert is added: %v", resp2)
	}
}

// TestSTARTTLS_NO_WhenNoCert checks that a STARTTLS command issued while
// no certificate is available returns a clean NO rather than a hard
// handshake failure.
func TestSTARTTLS_NO_WhenNoCert(t *testing.T) {
	f, _ := newFixtureEmptyTLSStore(t)
	c := f.dial(t)
	defer c.conn.Close()

	c.write("STARTTLS\r\n")
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "NO") {
		t.Fatalf("expected NO when no cert available, got %q", resp)
	}
}

// -----------------------------------------------------------------------------
// STARTTLS gating
// -----------------------------------------------------------------------------

func TestSTARTTLS_RequiredBeforeAUTHENTICATE(t *testing.T) {
	f := newFixture(t)
	c := f.dial(t)
	defer c.conn.Close()
	// Without STARTTLS, AUTHENTICATE must be refused with
	// ENCRYPT-NEEDED.
	c.write(`AUTHENTICATE "PLAIN" ""` + "\r\n")
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "NO") {
		t.Fatalf("expected NO, got %q", resp)
	}
	if !strings.Contains(strings.ToUpper(resp), "ENCRYPT-NEEDED") {
		t.Fatalf("expected ENCRYPT-NEEDED code: %v", resp)
	}
}

// newFixtureAllowPlainAuth creates a ManageSieve fixture in the
// loopback-plaintext posture: AllowPlainAuth=true in ListenerOptions,
// mirroring the allow_plain_auth=true / tls="none" system.toml shape
// (issue #8).
func newFixtureAllowPlainAuth(t *testing.T) *fixture {
	t.Helper()
	name := "managesieve"
	ha, _ := testharness.Start(t, testharness.Options{
		Listeners: []testharness.ListenerSpec{{Name: name, Protocol: "managesieve"}},
	})
	ctx := context.Background()
	if err := ha.Store.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	dir := directory.New(ha.Store.Meta(), ha.Logger, ha.Clock, rand.Reader)
	password := "correct-horse-staple-battery"
	pid, err := dir.CreatePrincipal(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatalf("create principal: %v", err)
	}
	tlsStore, clientCfg := newTestTLSStore(t)
	srv := protomanagesieve.NewServer(
		ha.Store, dir, tlsStore, ha.Clock, ha.Logger, nil, nil,
		protomanagesieve.Options{
			ServerName:  "herold",
			IdleTimeout: time.Minute,
		},
	)
	ha.AttachManageSieveWithOptions(name, srv, protomanagesieve.ListenerOptions{AllowPlainAuth: true})
	t.Cleanup(func() { _ = srv.Close() })
	return &fixture{
		ha: ha, srv: srv, name: name,
		pid: pid, password: password,
		dir: dir, tlsCfg: clientCfg,
	}
}

// TestAUTHENTICATE_PLAIN_AllowedWithoutTLS_WhenConfigured verifies that
// AUTHENTICATE PLAIN succeeds over a cleartext connection when the
// listener has AllowPlainAuth set (loopback quickstart posture, re #8).
func TestAUTHENTICATE_PLAIN_AllowedWithoutTLS_WhenConfigured(t *testing.T) {
	f := newFixtureAllowPlainAuth(t)
	c := f.dial(t)
	defer c.conn.Close()
	// Authenticate directly without STARTTLS.
	ir := "\x00alice@example.test\x00" + f.password
	encoded := base64.StdEncoding.EncodeToString([]byte(ir))
	c.write(fmt.Sprintf("AUTHENTICATE \"PLAIN\" \"%s\"\r\n", encoded))
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("expected OK with allow_plain_auth, got %q", resp)
	}
}

// -----------------------------------------------------------------------------
// PUTSCRIPT / CHECKSCRIPT / GETSCRIPT / DELETESCRIPT
// -----------------------------------------------------------------------------

const validSieveScript = `require ["fileinto"];
if header :contains "Subject" "spam" {
    fileinto "Junk";
}
`

// invalidSieveScript is rejected by the validator: it requires the
// "fileinto" extension but never declares it via require.
const invalidSieveScript = `if header :contains "Subject" "spam" {
    fileinto "Junk";
}
`

// authedClient produces a logged-in *client over the TLS-upgraded
// connection. It runs the standard STARTTLS + PLAIN dance.
func authedClient(t *testing.T, f *fixture) *client {
	t.Helper()
	c := f.dial(t)
	c.write("STARTTLS\r\n")
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("STARTTLS: %v", resp)
	}
	c.upgradeTLS(t, f.tlsCfg)
	c.authenticatePLAIN(t, "alice@example.test", f.password)
	return c
}

func TestPUTSCRIPT_ValidScript_Persists(t *testing.T) {
	f := newFixture(t)
	c := authedClient(t, f)
	defer c.conn.Close()

	body := validSieveScript
	c.write(fmt.Sprintf("PUTSCRIPT \"active\" {%d+}\r\n%s\r\n", len(body), body))
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("PUTSCRIPT: %v", resp)
	}
	persisted, err := f.ha.Store.Meta().GetSieveScriptByName(context.Background(), f.pid, "active")
	if err != nil {
		t.Fatalf("GetSieveScriptByName: %v", err)
	}
	if persisted != body {
		t.Fatalf("persisted script mismatch:\nwant=%q\ngot =%q", body, persisted)
	}
}

func TestPUTSCRIPT_InvalidScript_NOWithDiagnostic(t *testing.T) {
	f := newFixture(t)
	c := authedClient(t, f)
	defer c.conn.Close()

	body := invalidSieveScript
	c.write(fmt.Sprintf("PUTSCRIPT \"active\" {%d+}\r\n%s\r\n", len(body), body))
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "NO") {
		t.Fatalf("expected NO, got: %v", resp)
	}
	// The NO line should carry the script name in parentheses and
	// some non-empty diagnostic.
	if !strings.Contains(resp, "active") {
		t.Fatalf("NO should echo script name: %v", resp)
	}
	// Confirm nothing was persisted.
	scripts, err := f.ha.Store.Meta().ListSieveScripts(context.Background(), f.pid)
	if err != nil {
		t.Fatalf("ListSieveScripts: %v", err)
	}
	if len(scripts) != 0 {
		t.Fatalf("script should NOT be persisted on parse error: %#v", scripts)
	}
}

func TestCHECKSCRIPT_ParseOnly_NoPersist(t *testing.T) {
	f := newFixture(t)
	c := authedClient(t, f)
	defer c.conn.Close()

	body := validSieveScript
	c.write(fmt.Sprintf("CHECKSCRIPT {%d+}\r\n%s\r\n", len(body), body))
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("CHECKSCRIPT: %v", resp)
	}
	scripts, err := f.ha.Store.Meta().ListSieveScripts(context.Background(), f.pid)
	if err != nil {
		t.Fatalf("ListSieveScripts: %v", err)
	}
	if len(scripts) != 0 {
		t.Fatalf("CHECKSCRIPT must not persist: %#v", scripts)
	}
}

func TestGETSCRIPT_ReturnsLiteral(t *testing.T) {
	f := newFixture(t)
	body := validSieveScript
	if err := f.ha.Store.Meta().PutSieveScriptByName(context.Background(), f.pid, "active", body); err != nil {
		t.Fatalf("seed script: %v", err)
	}
	c := authedClient(t, f)
	defer c.conn.Close()

	c.write("GETSCRIPT \"active\"\r\n")
	first := c.readLine()
	// Expect "{N}" literal-prefix line.
	if !strings.HasPrefix(first, "{") || !strings.HasSuffix(first, "}") {
		t.Fatalf("expected literal prefix, got %q", first)
	}
	n, perr := strconv.Atoi(first[1 : len(first)-1])
	if perr != nil {
		t.Fatalf("bad literal prefix %q: %v", first, perr)
	}
	bodyOut := string(c.readN(n))
	if bodyOut != body {
		t.Fatalf("body mismatch:\nwant=%q\ngot =%q", body, bodyOut)
	}
	// Trailing CRLF, then OK.
	_ = c.readLine()
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("expected OK, got %q", resp)
	}
}

func TestDELETESCRIPT_RemovesActive(t *testing.T) {
	f := newFixture(t)
	// Seed an *inactive* script so DELETESCRIPT is allowed (RFC 5804
	// §2.10 forbids deleting the active script). The test name's
	// "Active" refers to the slot under the legacy single-slot model;
	// keep the same shape, but exercise the named-script API.
	if err := f.ha.Store.Meta().PutSieveScriptByName(context.Background(), f.pid, "draft", validSieveScript); err != nil {
		t.Fatalf("seed: %v", err)
	}
	c := authedClient(t, f)
	defer c.conn.Close()
	c.write("DELETESCRIPT \"draft\"\r\n")
	resp := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
		t.Fatalf("DELETESCRIPT: %v", resp)
	}
	scripts, err := f.ha.Store.Meta().ListSieveScripts(context.Background(), f.pid)
	if err != nil {
		t.Fatalf("ListSieveScripts: %v", err)
	}
	if len(scripts) != 0 {
		t.Fatalf("expected no scripts after DELETESCRIPT, got %#v", scripts)
	}
}

// -----------------------------------------------------------------------------
// Multi-named-script flow (RFC 5804)
// -----------------------------------------------------------------------------

// TestNamedScripts_FullFlow drives PUTSCRIPT + LISTSCRIPTS + SETACTIVE
// + GETSCRIPT + RENAMESCRIPT + DELETESCRIPT against multiple named
// scripts in one session. Verifies (a) LISTSCRIPTS emits both names in
// alphabetical order with ACTIVE marker only on the active one,
// (b) DELETESCRIPT on the active script returns NO (ACTIVE),
// (c) RENAMESCRIPT to an existing name returns NO (ALREADYEXISTS),
// (d) SETACTIVE "" deactivates without erroring.
func TestNamedScripts_FullFlow(t *testing.T) {
	f := newFixture(t)
	c := authedClient(t, f)
	defer c.conn.Close()

	const a = `keep;`
	const b = `discard;`
	c.write(fmt.Sprintf("PUTSCRIPT \"alpha\" {%d+}\r\n%s\r\n", len(a), a))
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("PUTSCRIPT alpha: %v", r)
	}
	c.write(fmt.Sprintf("PUTSCRIPT \"bravo\" {%d+}\r\n%s\r\n", len(b), b))
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("PUTSCRIPT bravo: %v", r)
	}

	// LISTSCRIPTS before SETACTIVE: both names, no ACTIVE marker.
	c.write("LISTSCRIPTS\r\n")
	var lines []string
	for {
		line := c.readLine()
		if strings.HasPrefix(strings.ToUpper(line), "OK") || strings.HasPrefix(strings.ToUpper(line), "NO") {
			break
		}
		lines = append(lines, line)
	}
	if len(lines) != 2 {
		t.Fatalf("LISTSCRIPTS pre-active: %v", lines)
	}
	if !strings.Contains(lines[0], "alpha") || !strings.Contains(lines[1], "bravo") {
		t.Fatalf("LISTSCRIPTS order: %v", lines)
	}
	for _, l := range lines {
		if strings.Contains(strings.ToUpper(l), "ACTIVE") {
			t.Fatalf("no script should be active yet: %q", l)
		}
	}

	// SETACTIVE "alpha"; LISTSCRIPTS now marks it.
	c.write("SETACTIVE \"alpha\"\r\n")
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("SETACTIVE alpha: %v", r)
	}
	c.write("LISTSCRIPTS\r\n")
	lines = lines[:0]
	for {
		line := c.readLine()
		if strings.HasPrefix(strings.ToUpper(line), "OK") || strings.HasPrefix(strings.ToUpper(line), "NO") {
			break
		}
		lines = append(lines, line)
	}
	var alphaLine, bravoLine string
	for _, l := range lines {
		switch {
		case strings.Contains(l, "alpha"):
			alphaLine = l
		case strings.Contains(l, "bravo"):
			bravoLine = l
		}
	}
	if !strings.Contains(strings.ToUpper(alphaLine), "ACTIVE") {
		t.Fatalf("alpha should be ACTIVE after SETACTIVE: %q", alphaLine)
	}
	if strings.Contains(strings.ToUpper(bravoLine), "ACTIVE") {
		t.Fatalf("bravo should not be ACTIVE: %q", bravoLine)
	}

	// DELETESCRIPT on the active script: NO (ACTIVE).
	c.write("DELETESCRIPT \"alpha\"\r\n")
	r := c.readLine()
	if !strings.HasPrefix(strings.ToUpper(r), "NO") || !strings.Contains(strings.ToUpper(r), "ACTIVE") {
		t.Fatalf("DELETESCRIPT active: want NO (ACTIVE), got %q", r)
	}

	// RENAMESCRIPT to existing: NO (ALREADYEXISTS).
	c.write("RENAMESCRIPT \"alpha\" \"bravo\"\r\n")
	r = c.readLine()
	if !strings.HasPrefix(strings.ToUpper(r), "NO") || !strings.Contains(strings.ToUpper(r), "ALREADYEXISTS") {
		t.Fatalf("RENAMESCRIPT to existing: want NO (ALREADYEXISTS), got %q", r)
	}

	// RENAMESCRIPT happy path on the active script — active flag follows.
	c.write("RENAMESCRIPT \"alpha\" \"primary\"\r\n")
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("RENAMESCRIPT alpha->primary: %v", r)
	}
	if name, ok, err := f.ha.Store.Meta().GetActiveSieveScriptName(context.Background(), f.pid); err != nil || !ok || name != "primary" {
		t.Fatalf("active after rename = (%q, %v, %v); want (\"primary\", true, nil)", name, ok, err)
	}

	// SETACTIVE "" deactivates.
	c.write("SETACTIVE \"\"\r\n")
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("SETACTIVE empty: %v", r)
	}
	if _, ok, _ := f.ha.Store.Meta().GetActiveSieveScriptName(context.Background(), f.pid); ok {
		t.Fatalf("expected no active script after SETACTIVE empty")
	}

	// DELETESCRIPT on now-inactive script: OK.
	c.write("DELETESCRIPT \"primary\"\r\n")
	if r := c.readLine(); !strings.HasPrefix(strings.ToUpper(r), "OK") {
		t.Fatalf("DELETESCRIPT primary after deactivate: %v", r)
	}
}

// -----------------------------------------------------------------------------
// Activity-tagging tests (REQ-OPS-86a)
// -----------------------------------------------------------------------------

// newFixtureWithLogger returns a fixture whose server uses the provided logger.
// It replicates newFixture but accepts a caller-supplied logger so
// AssertActivityTagged can capture all records.
func newFixtureWithLogger(t *testing.T, logger *slog.Logger) *fixture {
	t.Helper()
	name := "managesieve"
	ha, _ := testharness.Start(t, testharness.Options{
		Listeners: []testharness.ListenerSpec{{Name: name, Protocol: "managesieve"}},
		Logger:    logger,
	})
	ctx := context.Background()
	if err := ha.Store.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
		t.Fatalf("insert domain: %v", err)
	}
	dir := directory.New(ha.Store.Meta(), logger, ha.Clock, rand.Reader)
	password := "correct-horse-staple-battery"
	pid, err := dir.CreatePrincipal(ctx, "alice@example.test", password)
	if err != nil {
		t.Fatalf("create principal: %v", err)
	}
	tlsStore, clientCfg := newTestTLSStore(t)
	srv := protomanagesieve.NewServer(
		ha.Store, dir, tlsStore, ha.Clock, logger, nil, nil,
		protomanagesieve.Options{
			ServerName:  "herold",
			IdleTimeout: time.Minute,
		},
	)
	ha.AttachManageSieve(name, srv)
	t.Cleanup(func() { _ = srv.Close() })
	return &fixture{
		ha: ha, srv: srv, name: name,
		pid: pid, password: password,
		dir: dir, tlsCfg: clientCfg,
	}
}

// TestActivityTagging_PUTSCRIPT asserts PUTSCRIPT emits a user/info record
// (REQ-OPS-86a / REQ-OPS-86d).
func TestActivityTagging_PUTSCRIPT(t *testing.T) {
	observe.AssertActivityTagged(t, func(log *slog.Logger) {
		f := newFixtureWithLogger(t, log)
		c := authedClient(t, f)
		defer c.conn.Close()

		body := validSieveScript
		c.write(fmt.Sprintf("PUTSCRIPT \"active\" {%d+}\r\n%s\r\n", len(body), body))
		resp := c.readLine()
		if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
			t.Fatalf("PUTSCRIPT: %v", resp)
		}
	})
}

// TestActivityTagging_AUTHSuccess asserts a successful AUTHENTICATE emits
// an audit/info record (REQ-OPS-86a).
func TestActivityTagging_AUTHSuccess(t *testing.T) {
	observe.AssertActivityTagged(t, func(log *slog.Logger) {
		f := newFixtureWithLogger(t, log)
		// authedClient performs STARTTLS + AUTHENTICATE; both must be tagged.
		c := authedClient(t, f)
		defer c.conn.Close()
	})
}

// TestActivityTagging_AUTHFailure asserts a failed AUTHENTICATE emits an
// audit/warn record (REQ-OPS-86a).
func TestActivityTagging_AUTHFailure(t *testing.T) {
	observe.AssertActivityTagged(t, func(log *slog.Logger) {
		f := newFixtureWithLogger(t, log)
		c := f.dial(t)
		defer c.conn.Close()
		c.write("STARTTLS\r\n")
		resp := c.readLine()
		if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
			t.Fatalf("STARTTLS: %v", resp)
		}
		c.upgradeTLS(t, f.tlsCfg)
		// Send PLAIN with a wrong password.
		ir := "\x00alice@example.test\x00wrongpassword"
		encoded := base64.StdEncoding.EncodeToString([]byte(ir))
		c.write(fmt.Sprintf("AUTHENTICATE \"PLAIN\" \"%s\"\r\n", encoded))
		resp = c.readLine()
		if !strings.HasPrefix(strings.ToUpper(resp), "NO") {
			t.Fatalf("expected NO for bad auth, got %q", resp)
		}
	})
}

// TestActivityTagging_CHECKSCRIPT asserts CHECKSCRIPT emits a user/info
// record (REQ-OPS-86a).
func TestActivityTagging_CHECKSCRIPT(t *testing.T) {
	observe.AssertActivityTagged(t, func(log *slog.Logger) {
		f := newFixtureWithLogger(t, log)
		c := authedClient(t, f)
		defer c.conn.Close()

		body := validSieveScript
		c.write(fmt.Sprintf("CHECKSCRIPT {%d+}\r\n%s\r\n", len(body), body))
		resp := c.readLine()
		if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
			t.Fatalf("CHECKSCRIPT: %v", resp)
		}
	})
}

// TestActivityTagging_DELETESCRIPT asserts DELETESCRIPT emits a user/info
// record (REQ-OPS-86a).
func TestActivityTagging_DELETESCRIPT(t *testing.T) {
	observe.AssertActivityTagged(t, func(log *slog.Logger) {
		f := newFixtureWithLogger(t, log)
		if err := f.ha.Store.Meta().PutSieveScriptByName(context.Background(), f.pid, "draft", validSieveScript); err != nil {
			t.Fatalf("seed: %v", err)
		}
		c := authedClient(t, f)
		defer c.conn.Close()
		c.write("DELETESCRIPT \"draft\"\r\n")
		resp := c.readLine()
		if !strings.HasPrefix(strings.ToUpper(resp), "OK") {
			t.Fatalf("DELETESCRIPT: %v", resp)
		}
	})
}
