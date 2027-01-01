package queue

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime/quotedprintable"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	dsnfields "github.com/hanshuebner/herold/internal/dsn"
	"github.com/hanshuebner/herold/internal/mailhdr"
	"github.com/hanshuebner/herold/internal/store"
)

// DSNKind classifies a DSN into the three RFC 3464 categories the
// orchestrator emits. The values are persisted only as a metric label;
// not stored in the database.
type DSNKind uint8

// DSNKind values.
const (
	// DSNKindUnknown is the zero value and must not be persisted.
	DSNKindUnknown DSNKind = iota
	// DSNKindSuccess corresponds to "delivered" actions (RFC 3464
	// §2.3.3). Emitted when NOTIFY=SUCCESS is set and the receiver
	// accepted the message.
	DSNKindSuccess
	// DSNKindFailure corresponds to "failed" actions. Emitted on
	// permanent failure (5xx, retry exhaustion) when NOTIFY=FAILURE is
	// set or NOTIFY is absent.
	DSNKindFailure
	// DSNKindDelay corresponds to "delayed" actions. Emitted when a
	// row remains deferred longer than the operator-configured delay
	// threshold, if NOTIFY=DELAY was requested.
	DSNKindDelay
)

// String returns the lowercase metric-label token for k.
func (k DSNKind) String() string {
	switch k {
	case DSNKindSuccess:
		return "success"
	case DSNKindFailure:
		return "failure"
	case DSNKindDelay:
		return "delay"
	default:
		return "unknown"
	}
}

// dsnAction returns the RFC 3464 §2.3.3 action token for k.
func (k DSNKind) action() string {
	switch k {
	case DSNKindSuccess:
		return "delivered"
	case DSNKindFailure:
		return "failed"
	case DSNKindDelay:
		return "delayed"
	default:
		return "failed"
	}
}

// dsnInput collects every field the DSN builder needs. It is small on
// purpose — most fields default sensibly when zero — so the tests can
// assert against a stable, minimal shape.
type dsnInput struct {
	Kind            DSNKind
	ReportingMTA    string // "dns; <hostname>"
	From            string // postmaster@<hostname>
	To              string // original MAIL FROM (or empty for double-bounce protection)
	OriginalRcpt    string
	FinalRcpt       string
	OriginalEnvID   string
	DiagnosticCode  string    // "smtp; 550 5.1.1 user unknown"
	StatusCode      string    // "5.1.1"
	RemoteMTA       string    // "dns; mx.example.test"
	WillRetryUntil  time.Time // for delay DSNs
	OriginalHeaders []byte
	Now             time.Time
	MessageID       string // optional; generated when empty
	Subject         string // optional override
	// LocalFailure marks a failure the recipient's server did not decide.
	LocalFailure bool
	// Original, when set, names the failed message in the human-readable
	// part of a failure DSN.
	Original *DSNOriginal
}

// DSNOriginal identifies the message a DSN is about.
type DSNOriginal struct {
	// Subject is the decoded Subject header.
	Subject string
	// Sent is the time the message was sent; zero omits the line.
	Sent time.Time
	// Unavailable is set when the message no longer exists, so that its
	// subject is unknown.
	Unavailable bool
}

// maxSubjectLen bounds the subject quoted in a DSN, in octets.
const maxSubjectLen = 200

// describe renders the lines that name the message.
func (o *DSNOriginal) describe() string {
	var b strings.Builder
	subject := singleLine(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(o.Subject, "?")), maxSubjectLen)
	switch {
	case o.Unavailable:
		b.WriteString("Subject: not available, the message no longer exists\r\n")
	case subject == "":
		b.WriteString("Subject: (none)\r\n")
	default:
		fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	}
	if !o.Sent.IsZero() {
		fmt.Fprintf(&b, "Sent: %s\r\n", o.Sent.UTC().Format(time.RFC1123Z))
	}
	return b.String()
}

// writeTextPart writes the headers and body of a UTF-8 text part, encoded
// quoted-printable when the text is not ASCII.
func writeTextPart(buf *bytes.Buffer, text string) error {
	writeHeader(buf, "Content-Type", "text/plain; charset=utf-8")
	if strings.IndexFunc(text, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
		buf.WriteString("\r\n")
		buf.WriteString(text)
		return nil
	}
	writeHeader(buf, "Content-Transfer-Encoding", "quoted-printable")
	buf.WriteString("\r\n")
	w := quotedprintable.NewWriter(buf)
	if _, err := w.Write([]byte(text)); err != nil {
		return fmt.Errorf("queue: dsn encode text: %w", err)
	}
	return w.Close()
}

// DSNInput is the exported form of dsnInput for callers outside the queue
// package that need to render the same RFC 3464 DSN shape the local queue
// produces on a permanent failure (re #511: the external-submission relay
// injects a DSN directly into the Inbox rather than through a queue row).
type DSNInput = dsnInput

// BuildDSN is the exported form of buildDSN.
func BuildDSN(in DSNInput) ([]byte, error) { return buildDSN(in) }

// buildDSN renders a complete RFC 3464 multipart/report message.
// Output is CRLF-terminated and ready to enqueue. The boundary string
// is derived from a 16-byte crypto/rand draw so each invocation
// produces a unique multipart wrapper.
func buildDSN(in dsnInput) ([]byte, error) {
	if in.Kind == DSNKindUnknown {
		return nil, fmt.Errorf("queue: dsn kind unset")
	}
	boundary, err := newBoundary()
	if err != nil {
		return nil, err
	}
	msgID := in.MessageID
	if msgID == "" {
		// Best-effort message-id; collisions are not security-relevant.
		var rb [12]byte
		if _, err := rand.Read(rb[:]); err != nil {
			return nil, fmt.Errorf("queue: dsn message-id rand: %w", err)
		}
		host := strings.TrimPrefix(in.From, "postmaster@")
		if host == "" {
			host = "localhost"
		}
		msgID = fmt.Sprintf("<%s.dsn@%s>", hex.EncodeToString(rb[:]), host)
	}
	subject := in.Subject
	if subject == "" {
		switch in.Kind {
		case DSNKindFailure:
			subject = "Delivery Status Notification (Failure)"
		case DSNKindDelay:
			subject = "Delivery Status Notification (Delay)"
		case DSNKindSuccess:
			subject = "Delivery Status Notification (Success)"
		}
	}

	// The diagnostic is the remote server's reply text; render it as a
	// single bounded line of text.
	in.DiagnosticCode = sanitizeDiagnostic(in.DiagnosticCode)

	var buf bytes.Buffer
	// Outer headers.
	writeHeader(&buf, "From", in.From)
	to := in.To
	if to == "" {
		// Empty MAIL FROM (null sender, "<>") would loop a bounce; per
		// RFC 5321 §6.1 we deliver the bounce locally as a
		// double-bounce. The To: address is the postmaster.
		to = in.From
	}
	writeHeader(&buf, "To", to)
	writeHeader(&buf, "Subject", subject)
	writeHeader(&buf, "Date", in.Now.UTC().Format(time.RFC1123Z))
	writeHeader(&buf, "Message-ID", msgID)
	writeHeader(&buf, "MIME-Version", "1.0")
	writeHeader(&buf, "Auto-Submitted", "auto-replied")
	writeHeader(&buf, "Content-Type",
		fmt.Sprintf(`multipart/report; report-type=delivery-status; boundary="%s"`, boundary))
	buf.WriteString("\r\n")

	// Part 1: human-readable.
	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	var text bytes.Buffer
	switch in.Kind {
	case DSNKindFailure:
		about := ""
		if in.Original != nil {
			about = in.Original.describe() + "\r\n"
		}
		fmt.Fprintf(&text,
			"This is the Herold mail-delivery system.\r\n\r\n"+
				"Your message could not be delivered to one or more recipients.\r\n\r\n"+
				"%s"+
				"  %s\r\n\r\n"+
				"Diagnostic: %s\r\n",
			about, in.FinalRcpt, in.DiagnosticCode)
	case DSNKindDelay:
		until := ""
		if !in.WillRetryUntil.IsZero() {
			until = " until " + in.WillRetryUntil.UTC().Format(time.RFC1123Z)
		}
		fmt.Fprintf(&text,
			"This is the Herold mail-delivery system.\r\n\r\n"+
				"Your message has not yet been delivered to:\r\n\r\n"+
				"  %s\r\n\r\n"+
				"The system will retry%s.\r\n",
			in.FinalRcpt, until)
	case DSNKindSuccess:
		fmt.Fprintf(&text,
			"This is the Herold mail-delivery system.\r\n\r\n"+
				"Your message was successfully delivered to:\r\n\r\n"+
				"  %s\r\n",
			in.FinalRcpt)
	}
	if err := writeTextPart(&buf, text.String()); err != nil {
		return nil, err
	}
	buf.WriteString("\r\n")

	// Part 2: machine-readable per-recipient delivery-status.
	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	writeHeader(&buf, "Content-Type", "message/delivery-status")
	buf.WriteString("\r\n")
	// Per-message fields.
	if in.ReportingMTA != "" {
		writeHeader(&buf, "Reporting-MTA", in.ReportingMTA)
	}
	if in.OriginalEnvID != "" {
		writeHeader(&buf, "Original-Envelope-Id", in.OriginalEnvID)
	}
	writeHeader(&buf, "Arrival-Date", in.Now.UTC().Format(time.RFC1123Z))
	buf.WriteString("\r\n")
	// Per-recipient fields.
	if in.OriginalRcpt != "" {
		writeHeader(&buf, "Original-Recipient", "rfc822;"+in.OriginalRcpt)
	}
	finalRcpt := in.FinalRcpt
	if finalRcpt == "" {
		finalRcpt = in.OriginalRcpt
	}
	writeHeader(&buf, "Final-Recipient", "rfc822;"+finalRcpt)
	writeHeader(&buf, "Action", in.Kind.action())
	if in.StatusCode != "" {
		writeHeader(&buf, "Status", in.StatusCode)
	} else {
		// RFC 3463 default for kind: 2.0.0 success, 4.0.0 delay,
		// 5.0.0 failure.
		switch in.Kind {
		case DSNKindSuccess:
			writeHeader(&buf, "Status", "2.0.0")
		case DSNKindDelay:
			writeHeader(&buf, "Status", "4.0.0")
		default:
			writeHeader(&buf, "Status", "5.0.0")
		}
	}
	if in.RemoteMTA != "" {
		writeHeader(&buf, "Remote-MTA", in.RemoteMTA)
	}
	if in.DiagnosticCode != "" {
		buf.WriteString(mailhdr.Fold("Diagnostic-Code", in.DiagnosticCode))
	}
	if in.LocalFailure {
		writeHeader(&buf, dsnfields.FailureOrigin, dsnfields.FailureOriginLocal)
	}
	if in.Kind == DSNKindDelay && !in.WillRetryUntil.IsZero() {
		writeHeader(&buf, "Will-Retry-Until",
			in.WillRetryUntil.UTC().Format(time.RFC1123Z))
	}
	buf.WriteString("\r\n")

	// Part 3: original headers. Omit the part entirely when the
	// OriginalHeaders blob is empty — emitting a zero-byte part would
	// cause mail clients and the suite to show an empty attachment chip
	// (RFC 3462 §2 permits but does not require this part).
	if len(in.OriginalHeaders) > 0 {
		fmt.Fprintf(&buf, "--%s\r\n", boundary)
		writeHeader(&buf, "Content-Type", "message/rfc822-headers")
		buf.WriteString("\r\n")
		buf.Write(ensureCRLF(in.OriginalHeaders))
		// Ensure trailing CRLF.
		if !bytes.HasSuffix(buf.Bytes(), []byte("\r\n")) {
			buf.WriteString("\r\n")
		}
		buf.WriteString("\r\n")
	}

	fmt.Fprintf(&buf, "--%s--\r\n", boundary)
	return buf.Bytes(), nil
}

// maxDiagnosticLen bounds the diagnostic text in octets.
const maxDiagnosticLen = 512

// sanitizeDiagnostic turns s into a single line of text: every CR, LF and
// other control character becomes a space, runs of whitespace collapse to
// one space, and the result is cut to maxDiagnosticLen octets at a rune
// boundary (marked with "...").
func sanitizeDiagnostic(s string) string {
	return singleLine(s, maxDiagnosticLen)
}

// singleLine applies the rules of sanitizeDiagnostic with the given bound.
func singleLine(s string, limit int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(s) <= limit {
		return s
	}
	cut := limit - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// writeHeader writes a single "Name: value\r\n" header line. value is
// folded only if it already contains CRLF; the caller controls folding.
func writeHeader(buf *bytes.Buffer, name, value string) {
	buf.WriteString(name)
	buf.WriteString(": ")
	buf.WriteString(value)
	buf.WriteString("\r\n")
}

// newBoundary returns a 16-byte hex-encoded multipart boundary.
func newBoundary() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("queue: dsn boundary rand: %w", err)
	}
	return "herold-dsn-" + hex.EncodeToString(b[:]), nil
}

// ensureCRLF returns a CRLF-line-ended copy of in. Bare LF and bare CR
// are normalised; existing CRLF pairs are preserved. The implementation
// matches the canonicaliser in the blob store so DSNs inserted via
// Blobs.Put round-trip cleanly.
func ensureCRLF(in []byte) []byte {
	out := make([]byte, 0, len(in)+8)
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch c {
		case '\r':
			out = append(out, '\r')
			if i+1 < len(in) && in[i+1] == '\n' {
				out = append(out, '\n')
				i++
			} else {
				out = append(out, '\n')
			}
		case '\n':
			out = append(out, '\r', '\n')
		default:
			out = append(out, c)
		}
	}
	return out
}

// shouldEmitFailureDSN reports whether a failure DSN should be emitted
// for the given queue row given its NOTIFY mask. RFC 3461 §4.1: when
// NEVER is set no DSN is emitted; when NOTIFY is empty (DSNNotifyNone)
// the receiver default is failure-deliver; otherwise FAILURE must be
// present.
func shouldEmitFailureDSN(notify store.DSNNotifyFlags) bool {
	if notify&store.DSNNotifyNever != 0 {
		return false
	}
	if notify == store.DSNNotifyNone {
		return true
	}
	return notify&store.DSNNotifyFailure != 0
}

// shouldEmitSuccessDSN reports whether a success DSN should be
// emitted. The receiver default is success-suppress, so SUCCESS must be
// explicitly requested.
func shouldEmitSuccessDSN(notify store.DSNNotifyFlags) bool {
	if notify&store.DSNNotifyNever != 0 {
		return false
	}
	return notify&store.DSNNotifySuccess != 0
}

// shouldEmitDelayDSN reports whether a delayed-delivery DSN should be
// emitted for a row that is still being retried past the configured
// delay threshold. RFC 3461 §4.1: NEVER suppresses; an explicit DELAY
// flag requests the DSN; absent NOTIFY (DSNNotifyNone) follows the
// receiver default which the type comment fixes as delay-deliver,
// matching REQ-FLOW-76's "delay-then-failure" guidance and the
// operator expectation set by Postfix and Sendmail.
func shouldEmitDelayDSN(notify store.DSNNotifyFlags) bool {
	if notify&store.DSNNotifyNever != 0 {
		return false
	}
	if notify == store.DSNNotifyNone {
		return true
	}
	return notify&store.DSNNotifyDelay != 0
}
