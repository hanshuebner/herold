package protoimap

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	imap "github.com/emersion/go-imap/v2"

	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/sasl"
	"github.com/hanshuebner/herold/internal/signin"
	"github.com/hanshuebner/herold/internal/store"
	heroldtls "github.com/hanshuebner/herold/internal/tls"
)

// appendSpillThreshold is the literal size above which APPEND literals
// are streamed to a temp spill file instead of being held in RAM.
// Non-APPEND literals (passwords, mailbox names) are always well below
// this so they take the in-memory path.
const appendSpillThreshold = 64 * 1024

// sessionState enumerates the IMAP state-machine positions we track.
type sessionState int

const (
	stateNotAuthed sessionState = iota
	stateAuthed
	stateSelected
	stateLogout
)

// session is one IMAP connection. All per-connection state lives here; the
// server keeps a set of pointers for shutdown fan-out.
type session struct {
	// signIn holds the authenticated account; nil before authentication.
	signIn         *signin.Hold
	s              *Server
	conn           net.Conn
	br             *bufio.Reader
	resp           *respWriter
	remote         string
	tlsActive      bool
	allowPlainAuth bool // per-listener override of Options.AllowPlainLoginWithoutTLS (issue #114)
	state          sessionState
	logger         *slog.Logger
	sessID         string // correlates every trace/log record for this connection (issue #320)
	pid            store.PrincipalID
	bypassDeadline bool // PrincipalFlagBypassResponseDeadline cached at login time
	bucket         *tokenBucket
	cmdCount       int

	// serverEndpoint is the RFC 5929 tls-server-end-point binding bytes
	// for the active TLS connection (zero-length when TLS is not up).
	// SCRAM-SHA-256-PLUS reads this through the SASL ctx.
	serverEndpoint []byte

	// selected mailbox state
	selMu sync.Mutex
	sel   selectedMailbox

	// cs is the CONDSTORE / QRESYNC per-session state; the type is
	// declared in condstore.go.
	cs condstoreState

	// compressed is set by the COMPRESS=DEFLATE wire upgrade; the
	// toggle lives in compress.go (installDeflate sets it true).
	compressed bool

	// notify holds the active NOTIFY subscription set (RFC 5465). The
	// type lives in notify.go (Phase 2 Wave 2.2). Guarded by selMu so
	// the IDLE / dispatcher loops reload it atomically.
	notify notifyState
}

type selectedMailbox struct {
	id          store.MailboxID
	name        string
	uidValidity store.UIDValidity
	uidNext     store.UID
	msgs        []store.Message // ordered by UID ascending; sequence number is index+1
	readOnly    bool
	// reported is the client's view of the mailbox, which IDLE
	// reconciles with the store. Guarded by ses.selMu.
	reported []reportedMsg
	// knownKeywords is the set of user-defined keyword flags that have been
	// advertised to the client via a "* FLAGS" untagged response for this
	// selected mailbox.  Guarded by ses.selMu.  RFC 3501 §7.2.6 requires that
	// any keyword appearing in a FETCH FLAGS response was previously named in
	// "* FLAGS"; we emit a fresh "* FLAGS" (and matching PERMANENTFLAGS)
	// whenever the set grows.
	knownKeywords map[string]struct{}
}

func newSession(s *Server, c net.Conn, tlsActive, allowPlainAuth bool) *session {
	sessID := newIMAPSessionID()
	ses := &session{
		s:              s,
		conn:           c,
		br:             bufio.NewReaderSize(c, 16*1024),
		remote:         c.RemoteAddr().String(),
		tlsActive:      tlsActive,
		allowPlainAuth: allowPlainAuth,
		state:          stateNotAuthed,
		sessID:         sessID,
		// Pre-scope subsystem, session_id, remote_addr so per-event
		// records only add activity and event-specific attrs (STANDARDS
		// §7, REQ-OPS-86). principal_id is added by handleLOGIN /
		// handleAUTHENTICATE via a logger replacement once authentication
		// succeeds; ses.resp is kept in sync via respWriter.setLogger so
		// the trace-level wire log (issue #320) carries the same fields
		// on both the command and response sides.
		logger: s.logger.With(
			"subsystem", "protoimap",
			"session_id", sessID,
			"remote_addr", c.RemoteAddr().String(),
		),
	}
	ses.resp = newRespWriter(c, ses.logger)
	if s.opts.DownloadBytesPerSecond > 0 {
		ses.bucket = newTokenBucket(s.clk, s.opts.DownloadBytesPerSecond, s.opts.DownloadBurstBytes)
	}
	return ses
}

func (ses *session) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer func() { ses.signIn.Release() }()

	greet := "* OK [CAPABILITY " + ses.capabilityString() + "] " + ses.s.opts.ServerName + " IMAP ready"
	if err := ses.resp.writeLine(greet); err != nil {
		ses.logger.Debug("protoimap: greeting write failed", "activity", "internal", "err", err)
		return
	}
	for {
		if ses.state == stateLogout {
			return
		}
		if ses.s.opts.MaxCommandsPerSession > 0 && ses.cmdCount >= ses.s.opts.MaxCommandsPerSession {
			_ = ses.resp.writeLine("* BYE command budget exhausted")
			return
		}
		// SetReadDeadline must use wall time because net.Conn deadlines
		// are compared against the OS clock, not our injected Clock.
		_ = ses.conn.SetReadDeadline(time.Now().Add(30 * time.Minute))
		cmd, err := readCommand(ses.br, ses.readLiteral)
		if err != nil {
			if !isClose(err) {
				rawLine := ""
				if cmd != nil {
					rawLine = cmd.Raw
				}
				ses.logger.Debug("protoimap: read command",
					"activity", "internal",
					"err", err,
					"raw", rawLine,
				)
			}
			return
		}
		if cmd.Tag == "" && cmd.Op == "" {
			continue
		}
		if !ses.signIn.Valid(ctx) {
			_ = ses.resp.writeLine("* BYE your sign-in ended")
			return
		}
		ses.traceCommand(ctx, cmd)
		ses.cmdCount++
		if err := ses.dispatch(ctx, cmd); err != nil {
			// A dispatch error ends the session (protocol violation).
			ses.logger.Debug("protoimap: dispatch", "activity", "internal", "err", err)
			_ = ses.resp.taggedBAD(cmd.Tag, "", fmt.Sprintf("error: %v", err))
			return
		}
	}
}

func isClose(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF)
}

// readLiteral satisfies the parser's literalReader hook. For a synchronising
// literal we write a "+ Ready for literal data" continuation then read the
// declared bytes. LITERAL+ skips the continuation.
//
// Literals >= appendSpillThreshold are streamed to a temp file (REQ-STORE-17);
// smaller literals are returned in-memory. The caller must close and remove
// the spill file when done.
func (ses *session) readLiteral(size int64, nonSync bool) (data []byte, spill *os.File, err error) {
	if !nonSync {
		if err := ses.resp.continuation("Ready for literal data"); err != nil {
			return nil, nil, err
		}
	}
	if size >= appendSpillThreshold {
		spillDir := ses.s.opts.SpillDir // empty string → os.TempDir() per os.CreateTemp contract
		f, ferr := os.CreateTemp(spillDir, "herold-imap-append-spill-*")
		if ferr != nil {
			return nil, nil, fmt.Errorf("protoimap: create spill: %w", ferr)
		}
		n, cerr := io.CopyN(f, ses.br, size)
		if cerr != nil || n != size {
			name := f.Name()
			_ = f.Close()
			_ = os.Remove(name)
			if cerr != nil {
				return nil, nil, cerr
			}
			return nil, nil, fmt.Errorf("protoimap: short literal read: got %d want %d", n, size)
		}
		return nil, f, nil
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(ses.br, buf); err != nil {
		return nil, nil, err
	}
	return buf, nil, nil
}

// dispatch routes a parsed command to its handler. Handlers return an
// error only for fatal protocol faults (which end the session); per-IMAP
// "NO" / "BAD" results are written to the client as tagged responses and
// the handler returns nil.
//
// Per REQ-PERF-DEADLINE-01..11 the handler runs under a per-command
// deadline. On expiry the deferred trailer writes a tagged NO [INUSE]
// to the client, suppresses the inner error (so the session continues),
// and records the outcome on herold_imap_command_duration_seconds.
func (ses *session) dispatch(parentCtx context.Context, c *Command) (err error) {
	// Record the command on a bounded label set: only the verbs the
	// dispatch table understands are passed through; everything else
	// rolls up to "unknown" so cardinality is fixed.
	cmdLabel := imapCommandLabel(c.Op)
	observe.IMAPCommandsTotal.WithLabelValues(cmdLabel).Inc()
	ctx, cancel := ses.applyCommandDeadline(parentCtx, cmdLabel)
	if cancel != nil {
		defer cancel()
	}
	start := time.Now()
	defer func() {
		// On deadline expiry write a tagged NO [INUSE] to the client and
		// clear err so the session continues. The inner err might be the
		// handler's report of cancellation, a write failure that happens
		// after the deadline, or nil if the handler observed the ctx
		// cancellation before doing more work.
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			ses.logDeadlineExceeded(parentCtx, cmdLabel, time.Since(start))
			_ = ses.resp.taggedNO(c.Tag, "INUSE", "deadline exceeded")
			err = nil
		}
		observeIMAPCommandOutcome(ctx, cmdLabel, err, time.Since(start))
	}()
	switch c.Op {
	case "CAPABILITY":
		return ses.handleCAPABILITY(c)
	case "NOOP":
		return ses.resp.taggedOK(c.Tag, "", "NOOP completed")
	case "LOGOUT":
		if err := ses.resp.writeLine("* BYE bye"); err != nil {
			return err
		}
		ses.state = stateLogout
		return ses.resp.taggedOK(c.Tag, "", "LOGOUT completed")
	case "ID":
		ses.logger.Debug("protoimap: ID", "activity", "access", "params", c.IDParams)
		// Respond with a minimal server ID.
		if err := ses.resp.untagged("ID (\"name\" \"" + ses.s.opts.ServerName + "\")"); err != nil {
			return err
		}
		return ses.resp.taggedOK(c.Tag, "", "ID completed")
	case "ENABLE":
		return ses.handleENABLE(ctx, c)
	case "NAMESPACE":
		if err := ses.resp.untagged(`NAMESPACE (("" "/")) NIL NIL`); err != nil {
			return err
		}
		return ses.resp.taggedOK(c.Tag, "", "NAMESPACE completed")
	case "STARTTLS":
		return ses.handleSTARTTLS(ctx, c)
	case "AUTHENTICATE":
		return ses.handleAUTHENTICATE(ctx, c)
	case "LOGIN":
		return ses.handleLOGIN(ctx, c)
	case "SELECT":
		return ses.handleSELECT(ctx, c, false)
	case "EXAMINE":
		return ses.handleSELECT(ctx, c, true)
	case "UNSELECT", "CLOSE":
		if ses.state != stateSelected {
			return ses.resp.taggedBAD(c.Tag, "", "not in SELECTED state")
		}
		ses.state = stateAuthed
		ses.sel = selectedMailbox{}
		return ses.resp.taggedOK(c.Tag, "", c.Op+" completed")
	case "CHECK":
		if ses.state != stateSelected {
			return ses.resp.taggedBAD(c.Tag, "", "not in SELECTED state")
		}
		return ses.resp.taggedOK(c.Tag, "", "CHECK completed")
	case "CREATE":
		return ses.handleCREATE(ctx, c)
	case "DELETE":
		return ses.handleDELETE(ctx, c)
	case "RENAME":
		return ses.handleRENAME(ctx, c)
	case "SUBSCRIBE", "UNSUBSCRIBE":
		return ses.handleSUBSCRIBE(ctx, c, c.Op == "SUBSCRIBE")
	case "LIST", "LSUB":
		return ses.handleLIST(ctx, c, c.Op == "LSUB")
	case "STATUS":
		return ses.handleSTATUS(ctx, c)
	case "APPEND":
		// Spill files for all items are always cleaned up on return,
		// whether the command succeeds or fails. handleAPPEND may also
		// defer cleanup on individual items via cleanupSpill for the
		// single-message path (where it takes ownership to nil out
		// c.AppendSpill); cleanupAppendSpills is safe to call redundantly.
		defer cleanupAppendSpills(c)
		return ses.handleAPPEND(ctx, c)
	case "FETCH":
		return ses.handleFETCH(ctx, c)
	case "STORE":
		return ses.handleSTORE(ctx, c)
	case "SEARCH":
		return ses.handleSEARCH(ctx, c)
	case "EXPUNGE":
		return ses.handleEXPUNGE(ctx, c)
	case "IDLE":
		return ses.handleIDLE(ctx, c)
	case "MOVE":
		return ses.handleMOVE(ctx, c)
	case "COPY":
		return ses.handleCOPY(ctx, c)
	case "NOTIFY":
		return ses.handleNOTIFY(ctx, c)
	case "COMPRESS":
		return ses.handleCOMPRESS(ctx, c)
	case "SETACL":
		return ses.handleSETACL(ctx, c)
	case "DELETEACL":
		return ses.handleDELETEACL(ctx, c)
	case "GETACL":
		return ses.handleGETACL(ctx, c)
	case "MYRIGHTS":
		return ses.handleMYRIGHTS(ctx, c)
	case "LISTRIGHTS":
		return ses.handleLISTRIGHTS(ctx, c)
	default:
		return ses.resp.taggedBAD(c.Tag, "", "unknown command "+c.Op)
	}
}

// capabilityString returns the space-separated capability list for the
// session's current state. REQ-PROTO-04 demands it match implementation.
func (ses *session) capabilityString() string {
	caps := []string{
		string(imap.CapIMAP4rev2),
		string(imap.CapIMAP4rev1),
		string(imap.CapEnable),
		string(imap.CapIdle),
		string(imap.CapLiteralPlus),
		string(imap.CapUIDPlus),
		string(imap.CapESearch),
		string(imap.CapSearchRes),
		string(imap.CapUnselect),
		string(imap.CapNamespace),
		string(imap.CapID),
		string(imap.CapListExtended),
		string(imap.CapListStatus),
		string(imap.CapSpecialUse),
		string(imap.CapCreateSpecialUse),
		string(imap.CapUTF8Accept),
		string(imap.CapQuota),
		string(imap.CapSASLIR),
		// RFC 4314 ACL — wired in Wave 2.2.
		"ACL",
		// Phase 2 Wave 2.2: advanced capabilities. Each token is
		// advertised only because the matching command path is
		// implemented in this package; STANDARDS rule 10 forbids
		// advertising a wire extension we cannot honour.
		string(imap.CapCondStore),
		string(imap.CapQResync),
		string(imap.CapMove),
		string(imap.CapMultiAppend),
		string(imap.CapNotify),
		"COMPRESS=DEFLATE",
	}
	if !ses.tlsActive && ses.startTLSAllowed() {
		caps = append(caps, string(imap.CapStartTLS))
	}
	// Auth mechanisms depend on TLS state: PLAIN / LOGIN over TLS only.
	// SCRAM-SHA-256-PLUS is advertised only when TLS is up *and* a
	// tls-server-end-point binding is available (RFC 5802 §6 forbids
	// PLUS over cleartext, and STANDARDS rule 10 forbids advertising a
	// wire extension we cannot honour).
	if ses.tlsActive {
		caps = append(caps,
			"AUTH=PLAIN", "AUTH=LOGIN",
			"AUTH=SCRAM-SHA-256",
		)
		if ses.s.passwords != nil && len(ses.serverEndpoint) > 0 {
			caps = append(caps, "AUTH=SCRAM-SHA-256-PLUS")
		}
		caps = append(caps, "AUTH=OAUTHBEARER", "AUTH=XOAUTH2")
	} else {
		// SCRAM does not require TLS; OAuth tokens arguably also refuse
		// over cleartext but we advertise them under the same gate.
		caps = append(caps, "AUTH=SCRAM-SHA-256")
		if ses.plainAuthAllowed() {
			caps = append(caps, "AUTH=PLAIN", "AUTH=LOGIN")
		} else {
			caps = append(caps, "LOGINDISABLED")
		}
	}
	return strings.Join(caps, " ")
}

// plainAuthAllowed reports whether PLAIN / LOGIN authentication is
// permitted on this session. PLAIN / LOGIN over cleartext is refused
// by default (REQ-PROTO-12); operators may opt a specific plaintext
// listener in via the per-listener allow_plain_auth flag (issue #114),
// or the whole server in via Options.AllowPlainLoginWithoutTLS.
func (ses *session) plainAuthAllowed() bool {
	return ses.allowPlainAuth || ses.s.opts.AllowPlainLoginWithoutTLS
}

func (ses *session) startTLSAllowed() bool {
	// STARTTLS is meaningful only on plaintext listeners that have at least
	// one usable certificate. An ACME-sourced store that is still pending
	// its first certificate must not advertise STARTTLS: a client that
	// honours the advertisement and issues STARTTLS would hit a hard
	// handshake failure instead of a clean NO (ADR-0001, issue #108).
	return !ses.tlsActive && ses.s.tlsStore != nil && ses.s.tlsStore.HasAny()
}

func (ses *session) handleCAPABILITY(c *Command) error {
	if err := ses.resp.untagged("CAPABILITY " + ses.capabilityString()); err != nil {
		return err
	}
	return ses.resp.taggedOK(c.Tag, "", "CAPABILITY completed")
}

func (ses *session) handleSTARTTLS(ctx context.Context, c *Command) error {
	if ses.tlsActive {
		return ses.resp.taggedBAD(c.Tag, "", "TLS already active")
	}
	if ses.s.tlsStore == nil {
		return ses.resp.taggedNO(c.Tag, "", "TLS not available")
	}
	// Certificate may not yet be available (e.g. ACME still pending).
	// Return a clean NO rather than sending OK and letting the handshake
	// fail; once a certificate is provisioned the advertisement appears
	// in CAPABILITY and clients can retry (ADR-0001, issue #108).
	if !ses.s.tlsStore.HasAny() {
		return ses.resp.taggedNO(c.Tag, "", "TLS not available: no certificate provisioned yet")
	}
	if err := ses.resp.taggedOK(c.Tag, "", "Begin TLS negotiation now"); err != nil {
		return err
	}
	cap := sasl.NewCapturingTLSConfig(heroldtls.TLSConfig(ses.s.tlsStore, heroldtls.Intermediate, nil))
	tlsConn := tls.Server(ses.conn, cap.Config())
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		ses.logger.Warn("protoimap: STARTTLS handshake failed",
			"activity", "internal",
			"err", err,
		)
		return err
	}
	ses.conn = tlsConn
	ses.br = bufio.NewReaderSize(tlsConn, 16*1024)
	ses.resp = newRespWriter(tlsConn, ses.logger)
	ses.tlsActive = true
	if leaf := cap.Leaf(); leaf != nil {
		if cb, err := sasl.TLSServerEndpoint(leaf); err == nil {
			ses.serverEndpoint = cb
		}
	}
	return nil
}

func (ses *session) handleLOGIN(ctx context.Context, c *Command) error {
	if ses.state != stateNotAuthed {
		return ses.resp.taggedBAD(c.Tag, "", "already authenticated")
	}
	if !ses.tlsActive && !ses.plainAuthAllowed() {
		return ses.resp.taggedNO(c.Tag, "PRIVACYREQUIRED", "LOGIN refused without TLS")
	}
	ctx = directory.WithAuthSource(ctx, ses.remote)
	mark := signin.Mark(ses.s.store.Meta())
	pid, err := ses.s.dir.Authenticate(ctx, c.LoginUser, c.LoginPass)
	if err != nil {
		ses.logger.Warn("protoimap: LOGIN failed",
			"activity", "audit",
			"username", c.LoginUser,
		)
		return ses.resp.taggedNO(c.Tag, "AUTHENTICATIONFAILED", "LOGIN failed")
	}
	ses.pid = pid
	ses.state = stateAuthed
	ses.holdSignIn(ctx, pid, mark)
	ses.cachePrincipalFlags(ctx, pid)
	// Narrow the session logger to include the authenticated principal so
	// all subsequent records carry principal_id (STANDARDS §7, REQ-OPS-86).
	ses.logger = ses.logger.With("principal_id", pid)
	ses.resp.setLogger(ses.logger)
	ses.logger.Info("protoimap: LOGIN succeeded",
		"activity", "audit",
		"username", c.LoginUser,
	)
	return ses.resp.taggedOK(c.Tag, "CAPABILITY "+ses.capabilityString(), "LOGIN completed")
}

// holdSignIn ties the session to the account's sign-ins: it closes when
// they end, which also stops IDLE and NOTIFY pushes (re #642).
func (ses *session) holdSignIn(ctx context.Context, pid store.PrincipalID, mark uint64) {
	conn := ses.conn
	ses.signIn = signin.New(ctx, ses.s.store.Meta(), ses.s.clk, pid, mark, func() { _ = conn.Close() })
}

// cachePrincipalFlags reads the authenticated principal's flag bitfield
// once at login time so the per-command deadline path does not pay a
// store round-trip per command. A failed lookup leaves the cache at
// the zero value (no bypass), which is the safe default.
func (ses *session) cachePrincipalFlags(ctx context.Context, pid store.PrincipalID) {
	p, err := ses.s.store.Meta().GetPrincipalByID(ctx, pid)
	if err != nil {
		ses.logger.Warn("protoimap: principal flag fetch failed",
			"activity", "internal",
			"err", err.Error())
		return
	}
	ses.bypassDeadline = p.Flags.Has(store.PrincipalFlagBypassResponseDeadline)
}

func (ses *session) handleAUTHENTICATE(ctx context.Context, c *Command) error {
	if ses.state != stateNotAuthed {
		return ses.resp.taggedBAD(c.Tag, "", "already authenticated")
	}
	mech, err := ses.makeMechanism(c.AuthMechanism)
	if err != nil {
		return ses.resp.taggedNO(c.Tag, "AUTHENTICATIONFAILED", err.Error())
	}
	if ses.tlsActive {
		ctx = sasl.WithTLS(ctx, true)
		if len(ses.serverEndpoint) > 0 {
			ctx = sasl.WithTLSServerEndpoint(ctx, ses.serverEndpoint)
		}
	}
	// SASL-IR (RFC 4959): the initial response, when present, is the
	// base64 encoding of the mechanism-specific initial response bytes.
	// AuthInitial is nil if no IR was sent, []byte{} for the "=" zero-
	// length sentinel, or the raw base64 token otherwise.
	var initial []byte
	switch {
	case c.AuthInitial == nil:
		initial = nil
	case len(c.AuthInitial) == 0:
		initial = []byte{}
	default:
		decoded, derr := decodeB64(string(c.AuthInitial))
		if derr != nil {
			return ses.resp.taggedBAD(c.Tag, "", "invalid base64 in initial response")
		}
		initial = decoded
	}
	var (
		challenge []byte
		done      bool
	)
	mark := signin.Mark(ses.s.store.Meta())
	challenge, done, err = mech.Start(ctx, initial)
	if err != nil {
		ses.logger.Warn("protoimap: AUTHENTICATE failed",
			"activity", "audit",
			"mechanism", c.AuthMechanism,
		)
		return ses.resp.taggedNO(c.Tag, "AUTHENTICATIONFAILED", "SASL failure")
	}
	for !done {
		if err := ses.resp.continuation(encodeB64(challenge)); err != nil {
			return err
		}
		line, rerr := readLine(ses.br)
		if rerr != nil {
			return rerr
		}
		if line == "*" {
			return ses.resp.taggedBAD(c.Tag, "", "client aborted SASL")
		}
		resp, derr := decodeB64(line)
		if derr != nil {
			return ses.resp.taggedBAD(c.Tag, "", "bad base64")
		}
		challenge, done, err = mech.Next(ctx, resp)
		if err != nil {
			ses.logger.Warn("protoimap: AUTHENTICATE failed",
				"activity", "audit",
				"mechanism", c.AuthMechanism,
			)
			return ses.resp.taggedNO(c.Tag, "AUTHENTICATIONFAILED", "SASL failure")
		}
	}
	pid, perr := mech.Principal()
	if perr != nil {
		ses.logger.Warn("protoimap: AUTHENTICATE failed",
			"activity", "audit",
			"mechanism", c.AuthMechanism,
		)
		return ses.resp.taggedNO(c.Tag, "AUTHENTICATIONFAILED", "SASL failure")
	}
	// Final challenge (for SCRAM success message) needs to go before OK.
	if len(challenge) > 0 {
		if err := ses.resp.continuation(encodeB64(challenge)); err != nil {
			return err
		}
		// Consume the mandatory "" client response line.
		_, _ = readLine(ses.br)
	}
	ses.pid = pid
	ses.state = stateAuthed
	ses.holdSignIn(ctx, pid, mark)
	ses.cachePrincipalFlags(ctx, pid)
	// Narrow the session logger to include the authenticated principal so
	// all subsequent records carry principal_id (STANDARDS §7, REQ-OPS-86).
	ses.logger = ses.logger.With("principal_id", pid)
	ses.resp.setLogger(ses.logger)
	ses.logger.Info("protoimap: AUTHENTICATE succeeded",
		"activity", "audit",
		"mechanism", c.AuthMechanism,
	)
	return ses.resp.taggedOK(c.Tag, "CAPABILITY "+ses.capabilityString(), "AUTHENTICATE completed")
}

func (ses *session) makeMechanism(name string) (sasl.Mechanism, error) {
	switch name {
	case "PLAIN":
		if !ses.tlsActive && !ses.plainAuthAllowed() {
			return nil, errors.New("PLAIN requires TLS")
		}
		return sasl.NewPLAIN(ses.s.dir), nil
	case "LOGIN":
		if !ses.tlsActive && !ses.plainAuthAllowed() {
			return nil, errors.New("LOGIN requires TLS")
		}
		return sasl.NewLOGIN(ses.s.dir), nil
	case "SCRAM-SHA-256":
		return sasl.NewSCRAMSHA256(ses.s.dir, ses.s.passwords, false), nil
	case "SCRAM-SHA-256-PLUS":
		if !ses.tlsActive {
			return nil, errors.New("SCRAM-SHA-256-PLUS requires TLS")
		}
		if len(ses.serverEndpoint) == 0 {
			return nil, errors.New("SCRAM-SHA-256-PLUS requires tls-server-end-point binding")
		}
		return sasl.NewSCRAMSHA256(ses.s.dir, ses.s.passwords, true), nil
	case "OAUTHBEARER":
		if ses.s.tokens == nil {
			return nil, errors.New("OAUTHBEARER unsupported")
		}
		return sasl.NewOAUTHBEARER(ses.s.tokens), nil
	case "XOAUTH2":
		if ses.s.tokens == nil {
			return nil, errors.New("XOAUTH2 unsupported")
		}
		return sasl.NewXOAUTH2(ses.s.tokens), nil
	}
	return nil, fmt.Errorf("mechanism %q not supported", name)
}

// applyCommandDeadline returns a ctx scoped to the deadline that
// applies to cmd (REQ-PERF-DEADLINE-01..23). Resolution: the
// session-cached bypass flag wins; otherwise the per-command override
// from CommandDeadlines beats DefaultCommandDeadline. Returns
// (parentCtx, nil) when no deadline is enforced.
func (ses *session) applyCommandDeadline(parentCtx context.Context, cmd string) (context.Context, context.CancelFunc) {
	// IDLE lasts until the client ends it, up to IdleMaxDuration.
	if ses.bypassDeadline || cmd == "IDLE" {
		return parentCtx, nil
	}
	d := ses.s.opts.DefaultCommandDeadline
	if override, ok := ses.s.opts.CommandDeadlines[cmd]; ok && override > 0 {
		d = override
	}
	if d <= 0 {
		return parentCtx, nil
	}
	return context.WithTimeout(parentCtx, d)
}

// logDeadlineExceeded emits the single WARN entry per REQ-PERF-DEADLINE-12.
// Tagged activity=user (REQ-OPS-86a) since the record is always emitted
// against a caller-issued IMAP command.
func (ses *session) logDeadlineExceeded(ctx context.Context, cmd string, elapsed time.Duration) {
	ses.logger.LogAttrs(ctx, slog.LevelWarn, "response deadline exceeded",
		slog.String("activity", observe.ActivityUser),
		slog.String("subsystem", "perf-deadline"),
		slog.String("protocol", "imap"),
		slog.String("command", cmd),
		slog.Int64("elapsed_ms", elapsed.Milliseconds()),
		slog.Uint64("principal_id", uint64(ses.pid)),
	)
}

// observeIMAPCommandOutcome records the per-command duration histogram
// and the cross-protocol shape counters per REQ-PERF-METRIC-02..04.
// The outcome label derives from the dispatch error and the request
// context: a cancelled deadline maps to "deadline_exceeded", an
// un-indexed-scan refusal maps to "unindexed_refused" (set once
// REQ-PERF-IMPL-04 lands), any other fatal protocol error maps to
// "error", and a clean return (including per-command tagged NO/BAD,
// which the handlers write themselves and report nil) maps to "ok".
func observeIMAPCommandOutcome(ctx context.Context, cmd string, err error, dur time.Duration) {
	if observe.IMAPCommandDuration == nil {
		return
	}
	outcome := "ok"
	switch {
	case err == nil:
		// outcome stays "ok"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		outcome = "deadline_exceeded"
		if observe.RequestDeadlineExceededTotal != nil {
			observe.RequestDeadlineExceededTotal.WithLabelValues("imap", cmd).Inc()
		}
	case errors.Is(err, errIMAPUnindexedScan):
		outcome = "unindexed_refused"
		if observe.RequestUnindexedRefusedTotal != nil {
			observe.RequestUnindexedRefusedTotal.WithLabelValues("imap", cmd).Inc()
		}
	default:
		outcome = "error"
	}
	observe.IMAPCommandDuration.WithLabelValues(cmd, outcome).Observe(dur.Seconds())
}

// errIMAPUnindexedScan is the sentinel a future REQ-PERF-IMPL-04 commit
// will return from a SEARCH whose criteria cannot be reached through
// FTS, so observeIMAPCommandOutcome can label the metric correctly.
// Defined now so the metric vocabulary is fixed before the feature
// lands.
var errIMAPUnindexedScan = errors.New("imap: unindexed scan refused")

// imapCommandLabel folds an arbitrary command opcode into the bounded
// label set the herold_imap_commands_total metric expects. Unknown
// verbs roll up to "unknown" so a malicious client cannot blow up
// cardinality with random opcodes.
func imapCommandLabel(op string) string {
	switch op {
	case "CAPABILITY", "NOOP", "LOGOUT", "ID", "ENABLE", "NAMESPACE",
		"STARTTLS", "AUTHENTICATE", "LOGIN",
		"SELECT", "EXAMINE", "UNSELECT", "CLOSE", "CHECK",
		"CREATE", "DELETE", "RENAME", "SUBSCRIBE", "UNSUBSCRIBE",
		"LIST", "LSUB", "STATUS", "APPEND",
		"FETCH", "STORE", "SEARCH", "EXPUNGE", "IDLE",
		"SETACL", "DELETEACL", "GETACL", "MYRIGHTS", "LISTRIGHTS",
		"MOVE", "COPY", "NOTIFY", "COMPRESS":
		return op
	default:
		return "unknown"
	}
}
