package extsubmit

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/protosmtp/session"
	"github.com/hanshuebner/herold/internal/secrets"
	"github.com/hanshuebner/herold/internal/store"
)

// dialFunc is the injectable dialer type, identical to net.Dialer.DialContext.
type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Submitter performs external SMTP submission for a single IdentitySubmission.
// It is safe for concurrent use; each call to Submit or Probe creates its own
// SMTP session.
type Submitter struct {
	// DataKey is the 32-byte AEAD key used to unseal credential fields.
	DataKey []byte
	// HostName is the EHLO identity the submitter announces. Defaults to
	// "localhost" when empty.
	HostName string
	// Refresher handles OAuth token refresh. May be nil if no OAuth
	// identities will be submitted.
	Refresher *Refresher
	// OAuthCredsByTokenURL maps a token endpoint URL to the operator-level
	// OAuth application credentials (client_id + client_secret) for that
	// provider. accessToken looks up by sub.OAuthTokenEndpoint to obtain the
	// correct credentials for token refresh (re #131).
	OAuthCredsByTokenURL map[string]OAuthClientCredentials
	// dialFn is injectable for tests; nil uses net.Dialer.
	dialFn dialFunc
	// tlsWrapFn is injectable for tests; nil uses tls.Client with standard
	// verification against system roots.
	tlsWrapFn func(conn net.Conn, serverName string) (*tls.Conn, error)
	// Now is a clock function injected for deterministic testing.
	Now func() time.Time
	// Timeouts bounds the phases of a session. The zero value selects
	// session.DefaultTimeouts.
	Timeouts session.Timeouts
	// SessionLimit bounds a whole session, so that a server answering just
	// within every phase timeout cannot hold an attempt open. Zero selects
	// one hour.
	SessionLimit time.Duration
}

// UncertainDiagnostic opens the diagnostic of an attempt that may have
// delivered the message.
const UncertainDiagnostic = "the connection ended before the server confirmed the message; it may have been delivered and is not sent again"

func (s *Submitter) timeouts() session.Timeouts {
	if s.Timeouts == (session.Timeouts{}) {
		return session.DefaultTimeouts()
	}
	return s.Timeouts
}

// withSessionLimit derives the context one session runs under.
func (s *Submitter) withSessionLimit(ctx context.Context) (context.Context, context.CancelFunc) {
	limit := s.SessionLimit
	if limit <= 0 {
		limit = time.Hour
	}
	return context.WithTimeout(ctx, limit)
}

// SetDialFn installs an injectable dialer for tests. The default dialer uses
// net.Dialer with a 30-second timeout. Tests should call this before Submit.
func (s *Submitter) SetDialFn(fn func(ctx context.Context, network, addr string) (net.Conn, error)) {
	s.dialFn = fn
}

// SetTLSWrapFn installs an injectable TLS wrapper for tests. The default
// wrapper performs a standard TLS handshake against system roots.
func (s *Submitter) SetTLSWrapFn(fn func(conn net.Conn, serverName string) (*tls.Conn, error)) {
	s.tlsWrapFn = fn
}

func (s *Submitter) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Submitter) hostName() string {
	if s.HostName != "" {
		return s.HostName
	}
	return "localhost"
}

// dial opens a TCP connection to host:port.
func (s *Submitter) dial(ctx context.Context, host string, port int) (net.Conn, error) {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	if s.dialFn != nil {
		return s.dialFn(ctx, "tcp", addr)
	}
	d := &net.Dialer{Timeout: 30 * time.Second}
	return d.DialContext(ctx, "tcp", addr)
}

// tlsWrap upgrades conn to TLS against serverName.
func (s *Submitter) tlsWrap(conn net.Conn, serverName string) (*tls.Conn, error) {
	if d := s.timeouts().Command; d > 0 {
		_ = conn.SetDeadline(time.Now().Add(d))
	}
	if s.tlsWrapFn != nil {
		return s.tlsWrapFn(conn, serverName)
	}
	cfg := &tls.Config{
		ServerName: serverName,
		MinVersion: tls.VersionTLS12,
	}
	tlsConn := tls.Client(conn, cfg)
	if err := tlsConn.Handshake(); err != nil {
		return nil, err
	}
	return tlsConn, nil
}

// accessToken returns the plaintext access token for sub, refreshing it if
// needed. The returned slice must be zeroed by the caller when done.
func (s *Submitter) accessToken(ctx context.Context, sub store.IdentitySubmission) ([]byte, error) {
	// If the token is not expired or refresh is not due yet, just open it.
	if s.Refresher != nil && !sub.RefreshDue.IsZero() && !s.now().Before(sub.RefreshDue) {
		// Token refresh is due. Refresher obtains and stores the new token;
		// Refresh returns plaintext so we use it directly without a second seal.
		if len(sub.OAuthRefreshCT) == 0 {
			// No refresh token; fall through to opening the current access token.
		} else {
			// Build credentials for the token endpoint. Look up the operator-level
			// client_id/secret from OAuthCredsByTokenURL (keyed by the row's
			// token endpoint URL). This is the correct credentials source — the
			// per-row OAuthClientID holds the XOAUTH2 user= field (the user's
			// email address), not an OAuth client_id (re #131).
			creds := OAuthClientCredentials{
				TokenEndpoint: sub.OAuthTokenEndpoint,
			}
			if opCreds, ok := s.OAuthCredsByTokenURL[sub.OAuthTokenEndpoint]; ok {
				creds.ClientID = opCreds.ClientID
				creds.ClientSecret = opCreds.ClientSecret
			} else {
				// Fallback: use per-row fields. Supports old rows or public
				// clients that carry their own credentials.
				creds.ClientID = sub.OAuthClientID
				if len(sub.OAuthClientSecretCT) > 0 {
					cs, err := secrets.Open(s.DataKey, sub.OAuthClientSecretCT)
					if err != nil {
						return nil, fmt.Errorf("extsubmit: open client secret: %w", err)
					}
					creds.ClientSecret = string(cs)
					for i := range cs {
						cs[i] = 0
					}
				}
			}
			plaintext, err := s.Refresher.Refresh(ctx, sub, creds)
			if err != nil {
				return nil, err
			}
			return []byte(plaintext), nil
		}
	}
	return openAccessToken(s.DataKey, sub)
}

// buildSession dials, optionally wraps in TLS (implicit), reads the greeting,
// sends EHLO, optionally upgrades to TLS (STARTTLS), re-EHLOs, and returns the
// ready session. The caller owns the conn and must close it. The connection is
// closed as soon as ctx ends, which unblocks whatever phase is waiting.
func (s *Submitter) buildSession(ctx context.Context, sub store.IdentitySubmission) (*session.Session, net.Conn, error) {
	conn, err := s.dial(ctx, sub.SubmitHost, sub.SubmitPort)
	if err != nil {
		return nil, nil, fmt.Errorf("dial %s:%d: %w", sub.SubmitHost, sub.SubmitPort, err)
	}

	// Closing the TCP connection also ends a TLS session running over it.
	context.AfterFunc(ctx, func() { _ = conn.Close() })

	var sess *session.Session

	switch sub.SubmitSecurity {
	case "implicit_tls":
		tlsConn, terr := s.tlsWrap(conn, sub.SubmitHost)
		if terr != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("implicit TLS %s: %w", sub.SubmitHost, terr)
		}
		sess = session.New(tlsConn)
		conn = tlsConn
	default:
		sess = session.New(conn)
	}

	sess.SetTimeouts(s.timeouts())

	// Greeting.
	gr, err := sess.ReadGreeting()
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("greeting: %w", err)
	}
	if !gr.IsSuccess() {
		conn.Close()
		return nil, nil, fmt.Errorf("greeting rejected: %d %s", gr.Code, gr.Text)
	}

	// EHLO.
	er, err := sess.Ehlo(s.hostName())
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("ehlo: %w", err)
	}
	if er.Code != 250 {
		conn.Close()
		return nil, nil, fmt.Errorf("ehlo rejected: %d %s", er.Code, er.Text)
	}

	// STARTTLS.
	if sub.SubmitSecurity == "starttls" {
		if !sess.HasExtension("STARTTLS") {
			conn.Close()
			return nil, nil, fmt.Errorf("server %s does not offer STARTTLS but submit_security=starttls", sub.SubmitHost)
		}
		r, err := sess.Cmd("STARTTLS")
		if err != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("STARTTLS: %w", err)
		}
		if r.Code != 220 {
			conn.Close()
			return nil, nil, fmt.Errorf("STARTTLS rejected: %d %s", r.Code, r.Text)
		}
		tlsConn, terr := s.tlsWrap(conn, sub.SubmitHost)
		if terr != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("STARTTLS handshake %s: %w", sub.SubmitHost, terr)
		}
		sess.UpgradeConn(tlsConn)
		conn = tlsConn
		// Re-EHLO per RFC 3207 §4.2.
		er2, err := sess.Ehlo(s.hostName())
		if err != nil {
			conn.Close()
			return nil, nil, fmt.Errorf("post-TLS ehlo: %w", err)
		}
		if er2.Code != 250 {
			conn.Close()
			return nil, nil, fmt.Errorf("post-TLS ehlo rejected: %d %s", er2.Code, er2.Text)
		}
	}

	return sess, conn, nil
}

// passwordAuthUser returns the SMTP AUTH username for password auth: it
// prefers sub.SubmitUsername when set, and falls back to emailFallback (the
// identity's email address) otherwise.
func passwordAuthUser(sub store.IdentitySubmission, emailFallback string) string {
	if sub.SubmitUsername != "" {
		return sub.SubmitUsername
	}
	return emailFallback
}

// auth performs the configured SASL AUTH exchange for sess.
// emailFallback is the identity's email address used as the AUTH username
// when no explicit override is configured. For password auth the username is
// sub.SubmitUsername when set, otherwise emailFallback. For oauth2 the XOAUTH2
// user= field is emailFallback when non-empty, falling back to sub.OAuthClientID.
func (s *Submitter) auth(ctx context.Context, sess *session.Session, sub store.IdentitySubmission, emailFallback string) error {
	switch sub.SubmitAuthMethod {
	case "password":
		authUser := passwordAuthUser(sub, emailFallback)
		pass, err := openPassword(s.DataKey, sub)
		if err != nil {
			return err
		}
		defer func() {
			for i := range pass {
				pass[i] = 0
			}
		}()
		// Try PLAIN first; fall back to LOGIN when the server does not
		// advertise PLAIN in its AUTH list.
		authParam := strings.ToUpper(sess.ExtensionParam("AUTH"))
		if strings.Contains(authParam, "PLAIN") {
			return sess.AuthPlain(authUser, string(pass))
		}
		return sess.AuthLogin(authUser, string(pass))

	case "oauth2":
		// XOAUTH2 user= field: use the supplied email when present; fall back
		// to the per-row OAuthClientID for callers (Probe) that pass an empty
		// string when no identity address is known.
		oauthUser := emailFallback
		if oauthUser == "" {
			oauthUser = sub.OAuthClientID
		}
		token, err := s.accessToken(ctx, sub)
		if err != nil {
			return fmt.Errorf("access token: %w", err)
		}
		defer func() {
			for i := range token {
				token[i] = 0
			}
		}()
		return sess.AuthXOAUTH2(oauthUser, string(token))

	default:
		return fmt.Errorf("unsupported submit_auth_method %q", sub.SubmitAuthMethod)
	}
}

// Submit performs the full SMTP exchange for env using the credentials and
// endpoint in sub. It returns an Outcome for every code path; errors are
// captured in Outcome.Diagnostic rather than returned as Go errors, matching
// the pattern used by the queue delivery workers.
//
// No local retry: the returned Outcome is final (REQ-AUTH-EXT-SUBMIT-05).
// Emits herold_external_submission_total and
// herold_external_submission_duration_seconds on every call.
func (s *Submitter) Submit(ctx context.Context, sub store.IdentitySubmission, env Envelope) Outcome {
	start := s.now()
	out := Outcome{CorrelationID: env.CorrelationID}
	defer func() {
		observe.RecordSubmissionOutcome(string(out.State), s.now().Sub(start))
	}()

	ctx, cancel := s.withSessionLimit(ctx)
	defer cancel()
	sess, conn, err := s.buildSession(ctx, sub)
	if err != nil {
		out.State = OutcomeUnreachable
		out.Diagnostic = err.Error()
		return out
	}
	defer func() {
		_ = sess.Quit()
		_ = conn.Close()
	}()

	// AUTH. Pass env.MailFrom as the email fallback: auth() uses
	// sub.SubmitUsername for password auth when set, otherwise env.MailFrom;
	// for oauth2 auth() uses env.MailFrom as the XOAUTH2 user= field.
	// MAIL FROM always uses env.MailFrom regardless of the AUTH username.
	if err := s.auth(ctx, sess, sub, env.MailFrom); err != nil {
		if isAuthError(err) {
			out.CredentialsRefused = credentialsRefused(err)
			out.State = OutcomeAuthFailed
			out.Diagnostic = fmt.Sprintf("auth: %s", err.Error())
		} else {
			out.State = OutcomeUnreachable
			out.Diagnostic = fmt.Sprintf("auth: %s", err.Error())
		}
		return out
	}

	// MAIL FROM.
	mailFrom := env.MailFrom
	r, err := sess.MailFrom(mailFrom)
	if err != nil {
		out.State = OutcomeUnreachable
		out.Diagnostic = fmt.Sprintf("MAIL FROM: %s", err.Error())
		return out
	}
	if !r.IsSuccess() {
		out.State = mapSMTPCode(r.Code)
		out.Diagnostic = fmt.Sprintf("MAIL FROM: %d %s", r.Code, r.Text)
		return out
	}

	// RCPT TO (all recipients). A rejected recipient does not abort the
	// transaction (re #511): the loop continues so a malformed or
	// permanently-rejected co-recipient never blocks delivery to the
	// others. A transport error (not an SMTP reply) still aborts
	// immediately since the connection itself is no longer usable.
	recipients := make([]RecipientOutcome, 0, len(env.RcptTo))
	anyAccepted := false
	anyPermanent := false
	for _, rcpt := range env.RcptTo {
		r, err := sess.RcptTo(rcpt)
		if err != nil {
			out.State = OutcomeUnreachable
			out.Diagnostic = fmt.Sprintf("RCPT TO <%s>: %s", rcpt, err.Error())
			return out
		}
		if r.IsSuccess() {
			anyAccepted = true
			recipients = append(recipients, RecipientOutcome{
				Rcpt: rcpt, Accepted: true,
				Reply: fmt.Sprintf("%d %s", r.Code, r.Text),
			})
			continue
		}
		cat := mapSMTPCode(r.Code)
		if cat == OutcomePermanent {
			anyPermanent = true
		}
		recipients = append(recipients, RecipientOutcome{
			Rcpt: rcpt, Accepted: false, Category: cat,
			Reply: fmt.Sprintf("%d %s", r.Code, r.Text),
		})
	}
	out.Recipients = recipients
	if !anyAccepted {
		// Every recipient was rejected; nothing to send. Classify the
		// whole attempt by the rejections: any 5xx makes it permanent,
		// otherwise transient.
		if anyPermanent {
			out.State = OutcomePermanent
		} else {
			out.State = OutcomeTransient
		}
		out.Diagnostic = fmt.Sprintf("all %d recipient(s) rejected: %s", len(recipients), recipients[0].Reply)
		return out
	}

	// DATA. REQ-FLOW-35: strip the herold-internal X-Herold-Recipient
	// header from the body before relaying it to the external smart
	// host. The header is per-recipient and herold-internal; leaking
	// it would expose local routing metadata.
	bodyBytes, rerr := io.ReadAll(env.Body)
	if rerr != nil {
		out.State = OutcomeUnreachable
		out.Diagnostic = fmt.Sprintf("read body: %s", rerr.Error())
		return out
	}
	bodyBytes = mailparse.StripXHeroldRecipient(bodyBytes)
	mtaID, err := sess.Data(bytes.NewReader(bodyBytes))
	if err != nil {
		// err text already includes the SMTP code.
		diag := fmt.Sprintf("DATA: %s", err.Error())
		if errors.Is(err, session.ErrDeliveryUncertain) {
			out.State = OutcomePermanent
			out.Uncertain = true
			diag = UncertainDiagnostic + " (" + err.Error() + ")"
		} else if strings.HasPrefix(err.Error(), "DATA final:") {
			out.State = OutcomePermanent // default; mapSMTPCode not accessible here
		} else {
			out.State = OutcomeUnreachable
		}
		out.Diagnostic = diag
		// DATA covers the whole transaction: a rejection here means no
		// recipient actually received the message, including those
		// accepted at RCPT TO. Downgrade them so per-recipient reporting
		// reflects reality.
		for i := range out.Recipients {
			if out.Recipients[i].Accepted {
				out.Recipients[i].Accepted = false
				out.Recipients[i].Category = out.State
				out.Recipients[i].Reply = out.Diagnostic
			}
		}
		return out
	}

	out.State = OutcomeOK
	out.MTAID = mtaID
	out.Diagnostic = fmt.Sprintf("accepted by %s: %s", sub.SubmitHost, mtaID)
	return out
}

// Probe verifies, before a submission config is persisted, that the
// configured endpoint both accepts the credentials and will accept mail
// from the identity's own address (REQ-AUTH-EXT-SUBMIT-11). It runs
// EHLO + AUTH + MAIL FROM:<fromAddr> + RCPT TO:<fromAddr> + RSET, then
// QUIT — proving send capability without ever transmitting a message
// body. fromAddr is the identity's own addr-spec; the RCPT TO targets the
// identity itself so the probe never injects mail to a third party. A 5xx
// on MAIL FROM / RCPT TO is mapped to OutcomePermanent (permanent reject);
// a 4xx to OutcomeTransient; a transport failure to OutcomeUnreachable; an
// AUTH rejection to OutcomeAuthFailed.
//
// When fromAddr is empty the probe degrades to an AUTH-only check (no
// MAIL FROM is issued), which avoids the MAIL FROM:<> some providers
// reject; callers should supply the identity address whenever it is known.
func (s *Submitter) Probe(ctx context.Context, sub store.IdentitySubmission, fromAddr string) Outcome {
	out := Outcome{}

	ctx, cancel := s.withSessionLimit(ctx)
	defer cancel()
	sess, conn, err := s.buildSession(ctx, sub)
	if err != nil {
		out.State = OutcomeUnreachable
		out.Diagnostic = err.Error()
		return out
	}
	defer func() {
		_ = sess.Quit()
		_ = conn.Close()
	}()

	// AUTH: pass fromAddr as the email fallback. For password auth, auth()
	// uses sub.SubmitUsername when set, otherwise fromAddr. For oauth2,
	// auth() uses fromAddr when non-empty and falls back to sub.OAuthClientID.
	if err := s.auth(ctx, sess, sub, fromAddr); err != nil {
		if isAuthError(err) {
			out.CredentialsRefused = credentialsRefused(err)
			out.State = OutcomeAuthFailed
			out.Diagnostic = fmt.Sprintf("auth probe: %s", err.Error())
		} else {
			out.State = OutcomeUnreachable
			out.Diagnostic = fmt.Sprintf("auth probe: %s", err.Error())
		}
		return out
	}

	// Send-capability check (REQ-AUTH-EXT-SUBMIT-11). Skipped only when the
	// identity address is unknown.
	if fromAddr != "" {
		r, err := sess.MailFrom(fromAddr)
		if err != nil {
			out.State = OutcomeUnreachable
			out.Diagnostic = fmt.Sprintf("MAIL FROM probe: %s", err.Error())
			return out
		}
		if !r.IsSuccess() {
			out.State = mapSMTPCode(r.Code)
			out.Diagnostic = fmt.Sprintf("MAIL FROM probe <%s>: %d %s", fromAddr, r.Code, r.Text)
			return out
		}
		r, err = sess.RcptTo(fromAddr)
		if err != nil {
			out.State = OutcomeUnreachable
			out.Diagnostic = fmt.Sprintf("RCPT TO probe: %s", err.Error())
			return out
		}
		if !r.IsSuccess() {
			out.State = mapSMTPCode(r.Code)
			out.Diagnostic = fmt.Sprintf("RCPT TO probe <%s>: %d %s", fromAddr, r.Code, r.Text)
			return out
		}
		// RSET aborts the transaction so no body is transmitted. Send
		// capability is already proven by the accepted RCPT TO, so an
		// RSET hiccup does not fail the probe (best-effort; QUIT follows).
		_, _ = sess.Cmd("RSET")
	}

	out.State = OutcomeOK
	out.Diagnostic = fmt.Sprintf("probe ok: authenticated to %s", sub.SubmitHost)
	return out
}

// isAuthError reports whether err originated from an AUTH rejection.
// It checks for the error patterns produced by session.AuthPlain,
// AuthLogin, AuthXOAUTH2, and ErrAuthFailed from the OAuth refresher.
func isAuthError(err error) bool {
	if err == nil {
		return false
	}
	// A network failure carries addresses and ports whose digits mean nothing.
	var netErr net.Error
	if errors.As(err, &netErr) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "auth plain:") ||
		strings.Contains(msg, "auth login:") ||
		strings.Contains(msg, "auth xoauth2:") ||
		strings.Contains(msg, "auth failed") ||
		// 535 appears in AUTH rejection messages from session methods.
		strings.Contains(msg, "535")
}

// mapSMTPCode maps a non-2xx SMTP reply code to an OutcomeState.
func mapSMTPCode(code int) OutcomeState {
	switch code / 100 {
	case 4:
		return OutcomeTransient
	case 5:
		return OutcomePermanent
	default:
		return OutcomeTransient
	}
}
