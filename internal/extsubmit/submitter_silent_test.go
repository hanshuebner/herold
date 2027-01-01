package extsubmit_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protosmtp/session"
	"github.com/hanshuebner/herold/internal/store"
)

// silentPhase is the point at which the server stops answering.
type silentPhase struct {
	name     string
	security string
	// after is the number of client commands the server answers before it
	// goes silent; -1 withholds the greeting.
	after int
}

var silentPhases = []silentPhase{
	{"tls handshake", "implicit_tls", -1},
	{"greeting", "none", -1},
	{"ehlo", "none", 0},
	{"starttls", "starttls", 1},
	{"starttls handshake", "starttls", 2},
	{"auth", "none", 1},
	{"mail from", "none", 2},
	{"rcpt to", "none", 3},
	{"data command", "none", 4},
	{"message body", "none", 5},
	{"reply to body", "none", 6},
}

// silentServer follows the submission dialogue up to p and then neither reads
// nor answers. reached receives a value once it has gone silent.
func silentServer(t *testing.T, p silentPhase) (*smtpServer, chan struct{}) {
	t.Helper()
	reached := make(chan struct{}, 1)
	stop := make(chan struct{})
	srv := newSMTPServer(t, func(conn net.Conn) {
		defer conn.Close()
		silent := func() {
			reached <- struct{}{}
			<-stop
		}
		if p.after < 0 {
			silent()
			return
		}
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		srvWrite(w, "220 smtp.test ESMTP")
		replies := []string{
			"250-smtp.test\r\n250-STARTTLS\r\n250 AUTH PLAIN",
			"235 ok", "250 ok", "250 ok", "354 send",
		}
		if p.security == "starttls" {
			replies = []string{replies[0], "220 go ahead"}
		}
		for i := 0; i < p.after && i < len(replies); i++ {
			srvRead(r)
			srvWrite(w, replies[i])
		}
		if p.after == 6 {
			for {
				line, err := r.ReadString('\n')
				if err != nil || strings.TrimRight(line, "\r\n") == "." {
					break
				}
			}
		}
		silent()
	})
	t.Cleanup(func() { close(stop) })
	return srv, reached
}

func silentCall(t *testing.T, s *extsubmit.Submitter, p silentPhase, srv *smtpServer) (store.IdentitySubmission, extsubmit.Envelope) {
	t.Helper()
	s.DataKey, s.HostName = testDataKey, "client.test"
	s.SetDialFn(func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := net.Dial("tcp", srv.addr())
		if err == nil {
			// A small send buffer makes an unread message body block.
			_ = conn.(*net.TCPConn).SetWriteBuffer(4096)
		}
		return conn, err
	})
	body := "Subject: test\r\n\r\nHello\r\n"
	if p.name == "message body" {
		body += strings.Repeat(strings.Repeat("x", 78)+"\r\n", 200_000)
	}
	return store.IdentitySubmission{
			IdentityID: "silent", SubmitHost: "smtp.test", SubmitPort: 587,
			SubmitSecurity: p.security, SubmitAuthMethod: "password",
			PasswordCT: sealSecret(t, "pw"),
		}, extsubmit.Envelope{
			MailFrom: "alice@example.com", RcptTo: []string{"bob@example.com"},
			Body: strings.NewReader(body),
		}
}

func TestSubmit_SilentServer_CancelledContextEndsSession(t *testing.T) {
	for _, p := range silentPhases {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			srv, reached := silentServer(t, p)
			s := &extsubmit.Submitter{}
			sub, env := silentCall(t, s, p, srv)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan extsubmit.Outcome, 1)
			go func() { done <- s.Submit(ctx, sub, env) }()
			<-reached
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("Submit still blocked 10s after the context was cancelled")
			}
		})
	}
}

// With no cancellation, the phase timeouts end the session. Only silence after
// the complete body leaves the delivery uncertain.
func TestSubmit_SilentServer_PhaseTimeouts(t *testing.T) {
	short := session.Timeouts{
		Greeting: 200 * time.Millisecond, Command: 200 * time.Millisecond,
		DataInit: 200 * time.Millisecond, DataBlock: 200 * time.Millisecond,
		DataFinal: 200 * time.Millisecond, Quit: 200 * time.Millisecond,
	}
	for _, p := range silentPhases {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			srv, _ := silentServer(t, p)
			s := &extsubmit.Submitter{Timeouts: short}
			sub, env := silentCall(t, s, p, srv)
			done := make(chan extsubmit.Outcome, 1)
			go func() { done <- s.Submit(context.Background(), sub, env) }()
			var out extsubmit.Outcome
			select {
			case out = <-done:
			case <-time.After(20 * time.Second):
				t.Fatalf("Submit still blocked after 20s")
			}
			want, uncertain := extsubmit.OutcomeUnreachable, false
			if p.name == "reply to body" {
				want, uncertain = extsubmit.OutcomePermanent, true
			}
			if out.State != want || out.Uncertain != uncertain {
				t.Errorf("state = %q uncertain = %v, want %q %v: %s",
					out.State, out.Uncertain, want, uncertain, out.Diagnostic)
			}
			for _, r := range out.Recipients {
				if p.after == 6 && (r.Accepted || !strings.Contains(r.Reply, "may have been delivered")) {
					t.Errorf("recipient = %+v", r)
				}
			}
		})
	}
}

// A connection that drops after the body leaves the delivery as uncertain as a
// silent one.
func TestSubmit_ConnectionLostAfterBody(t *testing.T) {
	srv := newSMTPServer(t, func(conn net.Conn) {
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		srvWrite(w, "220 smtp.test ESMTP")
		for _, reply := range []string{"250-smtp.test\r\n250 AUTH PLAIN", "235 ok", "250 ok", "250 ok", "354 send"} {
			srvRead(r)
			srvWrite(w, reply)
		}
		for line := srvRead(r); line != "."; line = srvRead(r) {
		}
	})
	s := &extsubmit.Submitter{}
	sub, env := silentCall(t, s, silentPhase{security: "none"}, srv)
	out := s.Submit(context.Background(), sub, env)
	if out.State != extsubmit.OutcomePermanent || !out.Uncertain {
		t.Errorf("state = %q uncertain = %v: %s", out.State, out.Uncertain, out.Diagnostic)
	}
}
