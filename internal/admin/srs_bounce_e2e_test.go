package admin

// Bounces of mail forwarded through an external-target alias (re #599),
// driven through admin.StartServer: the inbound SMTP listener, the
// outbound queue, the outbound SMTP client (pointed at a scripted smart
// host) and the return path, on both backends.

import (
	"bufio"
	"cmp"
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// sinkTxn is one message the scripted smart host accepted.
type sinkTxn struct {
	from string
	to   string
	data string
}

// scriptedSink is a smart host that accepts every message except those
// for the recipients it is told to refuse.
type scriptedSink struct {
	ln         net.Listener
	refuseRcpt string
	refuseData string
	// rcptReply overrides the reply to a refused recipient.
	rcptReply string
	mu        sync.Mutex
	txns      []sinkTxn
	wg        sync.WaitGroup
}

func newScriptedSink(t *testing.T, refuseRcpt, refuseData string) *scriptedSink {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &scriptedSink{ln: ln, refuseRcpt: refuseRcpt, refuseData: refuseData}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(conn)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func sinkPath(line string) string {
	_, rest, _ := strings.Cut(line, "<")
	addr, _, _ := strings.Cut(rest, ">")
	return addr
}

func (s *scriptedSink) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(conn)
	say := func(l string) { _, _ = conn.Write([]byte(l + "\r\n")) }
	say("220 sink.example ESMTP")
	var from, to string
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(verb, "MAIL FROM:"):
			from = sinkPath(line)
			say("250 2.1.0 ok")
		case strings.HasPrefix(verb, "RCPT TO:"):
			to = sinkPath(line)
			if s.refuseRcpt != "" && strings.EqualFold(to, s.refuseRcpt) {
				say(cmp.Or(s.rcptReply, "550 5.1.1 no such user"))
				continue
			}
			say("250 2.1.5 ok")
		case verb == "DATA":
			say("354 go ahead")
			var body strings.Builder
			for {
				l, err := br.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				body.WriteString(l)
			}
			if s.refuseData != "" && strings.EqualFold(to, s.refuseData) {
				say("554 5.7.1 message refused")
				continue
			}
			s.mu.Lock()
			s.txns = append(s.txns, sinkTxn{from: from, to: to, data: body.String()})
			s.mu.Unlock()
			say("250 2.0.0 queued")
		case verb == "QUIT":
			say("221 2.0.0 bye")
			return
		default:
			say("250 ok")
		}
	}
}

// waitTo returns the n-th (1-based) message accepted for rcpt.
func (s *scriptedSink) waitTo(t *testing.T, rcpt string, n int) sinkTxn {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		seen := 0
		for _, x := range s.txns {
			if x.to == rcpt {
				if seen++; seen == n {
					s.mu.Unlock()
					return x
				}
			}
		}
		s.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("message %d for %s did not reach the smart host; got %+v", n, rcpt, s.txns)
	return sinkTxn{}
}

// srsSMTPSend submits one message to the inbound listener and returns the
// first reply that is not a 2xx or 354, or "" when the message was accepted.
func srsSMTPSend(t *testing.T, addr, mailFrom, rcpt, body string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial smtp: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(conn)
	reply := func() string {
		for {
			l, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("read smtp reply: %v", err)
			}
			if len(l) >= 4 && l[3] == ' ' {
				return strings.TrimRight(l, "\r\n")
			}
		}
	}
	reply()
	for _, cmd := range []string{"EHLO client.example", "MAIL FROM:<" + mailFrom + ">", "RCPT TO:<" + rcpt + ">", "DATA", body + "\r\n."} {
		if _, err := conn.Write([]byte(cmd + "\r\n")); err != nil {
			t.Fatalf("write: %v", err)
		}
		if r := reply(); r[0] != '2' && r[0] != '3' {
			return r
		}
	}
	_, _ = conn.Write([]byte("QUIT\r\n"))
	return ""
}

func runSRSBounceE2E(t *testing.T, backend, refuse string) {
	if testing.Short() {
		t.Skip("e2e wiring test")
	}
	var pgDSN string
	if backend == "postgres" {
		pgDSN = os.Getenv("HEROLD_PG_DSN")
		if pgDSN == "" {
			t.Skip("HEROLD_PG_DSN not set; skipping Postgres leg")
		}
	}
	const (
		sender = "Sender.Name@example.org"
		// The queue stores domains in lower case and keeps the local-part.
		target = "target@example.net"
	)
	var refuseRcpt, refuseData string
	switch refuse {
	case "rcpt":
		refuseRcpt = target
	case "data":
		refuseData = target
	}
	sink := newScriptedSink(t, refuseRcpt, refuseData)
	host, port, err := net.SplitHostPort(sink.ln.Addr().String())
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	smartHost := "[server.smart_host]\nenabled = true\nhost = \"" + host + "\"\nport = " + port +
		"\ntls_mode = \"none\"\nauth_method = \"none\"\nfallback_policy = \"smart_host_only\"\ntls_verify_mode = \"insecure_skip_verify\"\n"
	h := startClassifyMatrixServer(t, backend, pgDSN, smartHost, 0)

	st := h.openVerifyStore(t)
	if _, err := st.Meta().InsertAlias(context.Background(), store.Alias{
		LocalPart: "fwd", Domain: h.domain, TargetAddress: target,
	}); err != nil {
		t.Fatalf("InsertAlias: %v", err)
	}
	_ = st.Close()

	msg := "From: " + sender + "\r\nTo: fwd@" + h.domain + "\r\nSubject: forwarded\r\n" +
		"Message-ID: <srs-e2e@example.org>\r\n\r\nbody"
	if r := srsSMTPSend(t, h.smtpAddr, sender, "fwd@"+h.domain, msg); r != "" {
		t.Fatalf("original message refused: %s", r)
	}

	if refuse != "" {
		// herold composes the failure notice; it reaches the sender.
		dsn := sink.waitTo(t, "Sender.Name@example.org", 1)
		if dsn.from != "" {
			t.Errorf("notice MAIL FROM = %q, want the null sender", dsn.from)
		}
		if !strings.Contains(dsn.data, "report-type=delivery-status") || !strings.Contains(dsn.data, target) {
			t.Errorf("notice is not a DSN naming %s:\n%s", target, dsn.data)
		}
		return
	}

	forwarded := sink.waitTo(t, target, 1)
	if !strings.HasSuffix(forwarded.from, "@"+h.domain) || !strings.HasPrefix(strings.ToUpper(forwarded.from), "SRS0=") {
		t.Fatalf("forwarded MAIL FROM = %q, want an SRS0 address in %s", forwarded.from, h.domain)
	}
	bounce := "From: mailer-daemon@example.net\r\nTo: sender@example.org\r\nSubject: bounce\r\n" +
		"Message-ID: <srs-e2e-bounce@example.net>\r\n\r\nundeliverable"
	for _, v := range []struct{ name, rcpt string }{
		{"as_given", forwarded.from},
		{"lower", strings.ToLower(forwarded.from)},
		{"upper", strings.ToUpper(forwarded.from)},
	} {
		name, rcpt := v.name, v.rcpt
		if r := srsSMTPSend(t, h.smtpAddr, "", rcpt, bounce); r != "" {
			t.Fatalf("%s: bounce to %s refused: %s", name, rcpt, r)
		}
		// A case change by the bouncing MTA carries into the recovered
		// local-part; the unchanged address recovers it exactly.
		want := "Sender.Name@example.org"
		switch name {
		case "lower":
			want = "sender.name@example.org"
		case "upper":
			want = "SENDER.NAME@example.org"
		}
		got := sink.waitTo(t, want, 1)
		if got.from != "" {
			t.Errorf("%s: relayed bounce MAIL FROM = %q, want the null sender", name, got.from)
		}
		if !strings.Contains(got.data, "undeliverable") {
			t.Errorf("%s: relayed body = %q", name, got.data)
		}
	}

	tampered := "SRS0=AAAAAAAA" + forwarded.from[strings.Index(forwarded.from[5:], "=")+5:]
	if r := srsSMTPSend(t, h.smtpAddr, "", tampered, bounce); !strings.HasPrefix(r, "550") {
		t.Errorf("tampered address: reply = %q, want 550", r)
	}
}

func TestSRSBounceE2E(t *testing.T) {
	for name, refuse := range map[string]string{
		"target_bounces":         "",
		"target_refuses_at_rcpt": "rcpt",
		"target_refuses_at_data": "data",
	} {
		t.Run(name, func(t *testing.T) {
			t.Run("sqlite", func(t *testing.T) { runSRSBounceE2E(t, "sqlite", refuse) })
			t.Run("postgres", func(t *testing.T) { runSRSBounceE2E(t, "postgres", refuse) })
		})
	}
}
