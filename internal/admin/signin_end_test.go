package admin

// A change that ends an account's sign-ins reaches the connections that are
// already open (re #642): IMAP (also while idling), ManageSieve, SMTP
// submission, the chat WebSocket and the JMAP event source, on SQLite and,
// with HEROLD_PG_DSN set, on Postgres.

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	signInEndPassword = "sign-in-end-password-1"
	signInEndNext     = "sign-in-end-password-2"
)

type signInConn struct {
	t *testing.T
	c net.Conn
	r *bufio.Reader
}

func dialSignIn(t *testing.T, addr string) *signInConn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	// A connection the server neither answers nor closes fails the test here.
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	return &signInConn{t: t, c: c, r: bufio.NewReader(c)}
}

func (s *signInConn) send(line string) { _, _ = io.WriteString(s.c, line+"\r\n") }

// line reads until a line starting with one of prefixes; "" means the
// server closed the connection first.
func (s *signInConn) line(prefixes ...string) string {
	s.t.Helper()
	for {
		l, err := s.r.ReadString('\n')
		for _, p := range prefixes {
			if strings.HasPrefix(l, p) {
				return l
			}
		}
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				s.t.Errorf("the connection stayed open without an answer")
			}
			return ""
		}
	}
}

func (s *signInConn) expect(prefix string) {
	s.t.Helper()
	if l := s.line(prefix); l == "" {
		s.t.Fatalf("connection closed while waiting for %q", prefix)
	}
}

func (s *signInConn) startTLS() {
	s.t.Helper()
	tc := tls.Client(s.c, &tls.Config{InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		s.t.Fatalf("TLS: %v", err)
	}
	s.c, s.r = tc, bufio.NewReader(tc)
}

// signInHolder opens a signed-in connection and returns a check that it no
// longer serves the account.
type signInHolder func(t *testing.T, addrs map[string]string, email string) (refused func())

func imapPlainLogin(t *testing.T, addr, email string) *signInConn {
	t.Helper()
	c := dialSignIn(t, addr)
	c.expect("* OK")
	c.send("a STARTTLS")
	c.expect("a OK")
	c.startTLS()
	c.send("b LOGIN " + email + " " + signInEndPassword)
	c.expect("b OK")
	return c
}

func holdIMAP(t *testing.T, addrs map[string]string, email string) func() {
	c := imapPlainLogin(t, addrs["imap"], email)
	return func() {
		c.send(`c LIST "" "*"`)
		if l := c.line("c OK"); l != "" {
			t.Errorf("IMAP still answers LIST: %q", l)
		}
	}
}

func holdIMAPIdle(t *testing.T, addrs map[string]string, email string) func() {
	c := imapPlainLogin(t, addrs["imap"], email)
	c.send("c SELECT INBOX")
	c.expect("c OK")
	c.send("d IDLE")
	c.expect("+")
	return func() {
		// Nothing is sent: the server ends the idle connection itself.
		if l := c.line("d OK"); l != "" {
			t.Errorf("IMAP IDLE ended with %q, want a closed connection", l)
		}
	}
}

func holdManageSieve(t *testing.T, addrs map[string]string, email string) func() {
	c := dialSignIn(t, addrs["sieve"])
	c.expect("OK")
	c.send("STARTTLS")
	c.expect("OK")
	c.startTLS()
	c.expect("OK")
	c.send(`AUTHENTICATE "PLAIN" "` + base64.StdEncoding.EncodeToString([]byte("\x00"+email+"\x00"+signInEndPassword)) + `"`)
	c.expect("OK")
	return func() {
		c.send("LISTSCRIPTS")
		if l := c.line("OK", "NO"); l != "" {
			t.Errorf("ManageSieve still answers LISTSCRIPTS: %q", l)
		}
	}
}

func holdSubmission(t *testing.T, addrs map[string]string, email string) func() {
	c := dialSignIn(t, addrs["submission"])
	c.expect("220 ")
	c.send("EHLO client.test")
	c.expect("250 ")
	c.send("STARTTLS")
	c.expect("220 ")
	c.startTLS()
	c.send("EHLO client.test")
	c.expect("250 ")
	c.send("AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00"+email+"\x00"+signInEndPassword)))
	c.expect("235 ")
	return func() {
		c.send("MAIL FROM:<" + email + ">")
		if l := c.line("250 "); l != "" {
			t.Errorf("submission still accepts MAIL FROM: %q", l)
		}
	}
}

// publicSession signs in on the public listener and returns the cookie
// header of the session.
func publicSession(t *testing.T, addr, email string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "password": signInEndPassword})
	res, err := http.Post("http://"+addr+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(res.Body)
		t.Fatalf("login: %d %s", res.StatusCode, raw)
	}
	var cookies []string
	for _, ck := range res.Cookies() {
		cookies = append(cookies, ck.Name+"="+ck.Value)
	}
	return strings.Join(cookies, "; ")
}

func holdChat(t *testing.T, addrs map[string]string, email string) func() {
	cookie := publicSession(t, addrs["public"], email)
	c := dialSignIn(t, addrs["public"])
	c.send("GET /chat/ws HTTP/1.1\r\nHost: " + addrs["public"] +
		"\r\nOrigin: http://" + addrs["public"] + "\r\nCookie: " + cookie +
		"\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13" +
		"\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n")
	c.expect("HTTP/1.1 101")
	c.expect("\r\n")
	return func() {
		if _, err := io.Copy(io.Discard, c.r); err != nil {
			t.Errorf("chat connection stays open: %v", err)
		}
	}
}

func holdEventSource(t *testing.T, addrs map[string]string, email string) func() {
	cookie := publicSession(t, addrs["public"], email)
	c := dialSignIn(t, addrs["public"])
	c.send("GET /jmap/eventsource?types=*&closeafter=no&ping=0 HTTP/1.1\r\nHost: " + addrs["public"] +
		"\r\nCookie: " + cookie + "\r\n")
	c.expect("HTTP/1.1 200")
	return func() {
		// The chunked body ends with an empty chunk.
		if l := c.line("0\r\n"); l == "" {
			t.Errorf("event source stays open")
		}
	}
}

func TestOpenConnectionsEndWithSignIns(t *testing.T) {
	backends := []string{"sqlite"}
	if os.Getenv("HEROLD_PG_DSN") != "" {
		backends = append(backends, "postgres")
	}
	holders := map[string]signInHolder{
		"imap": holdIMAP, "imap-idle": holdIMAPIdle, "managesieve": holdManageSieve,
		"submission": holdSubmission, "chat": holdChat, "eventsource": holdEventSource,
	}
	changes := map[string]struct {
		method, path string
		body         map[string]any
	}{
		"password": {http.MethodPut, "/password", map[string]any{"new_password": signInEndNext}},
		"disable":  {http.MethodPatch, "", map[string]any{"flags": []string{"disabled"}}},
	}
	for _, backend := range backends {
		t.Run(backend, func(t *testing.T) {
			_, cfg := minimalConfigFixture(t)
			for _, l := range cfg.Listener {
				if l.Name == "imap" {
					l.Name, l.Protocol = "sieve", "managesieve"
					cfg.Listener = append(cfg.Listener, l)
				}
				if l.Name == "smtp" {
					l.Name, l.Protocol = "submission", "smtp-submission"
					cfg.Listener = append(cfg.Listener, l)
				}
			}
			if backend == "postgres" {
				dsn, blobDir := os.Getenv("HEROLD_PG_DSN"), t.TempDir()
				truncatePostgres(t, dsn, blobDir)
				cfg.Server.Storage.Backend = "postgres"
				cfg.Server.Storage.Postgres.DSN = dsn
				cfg.Server.Storage.Postgres.BlobDir = blobDir
			}
			addrs, done, cancel := startTestServerWithConfig(t, cfg)
			t.Cleanup(func() { cancel(); <-done })
			_, key, _, _ := bootstrapAndGetAPIKey(t, addrs["admin"])
			do := func(t *testing.T, method, path string, body any) []byte {
				t.Helper()
				raw, _ := json.Marshal(body)
				req, err := http.NewRequest(method, "http://"+addrs["admin"]+path, bytes.NewReader(raw))
				if err != nil {
					t.Fatalf("request: %v", err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+key)
				res, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("%s %s: %v", method, path, err)
				}
				defer res.Body.Close()
				out, _ := io.ReadAll(res.Body)
				if res.StatusCode >= 300 {
					t.Fatalf("%s %s: %d %s", method, path, res.StatusCode, out)
				}
				return out
			}
			n := 0
			for name, hold := range holders {
				for change, c := range changes {
					t.Run(name+"/"+change, func(t *testing.T) {
						n++
						email := fmt.Sprintf("held%d@example.com", n)
						var p struct {
							ID uint64 `json:"id"`
						}
						out := do(t, http.MethodPost, "/api/v1/principals",
							map[string]any{"email": email, "password": signInEndPassword})
						if err := json.Unmarshal(out, &p); err != nil {
							t.Fatalf("decode: %v", err)
						}
						refused := hold(t, addrs, email)
						do(t, c.method, fmt.Sprintf("/api/v1/principals/%d%s", p.ID, c.path), c.body)
						refused()
					})
				}
			}
		})
	}
}
