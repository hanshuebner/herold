// Package fakeimap is a deterministic IMAP server for tests and development
// that can be told to refuse a sign-in. It serves implicit TLS with a
// self-signed certificate over an in-memory mailbox store and accepts LOGIN,
// AUTHENTICATE PLAIN and AUTHENTICATE XOAUTH2 (any non-empty bearer token).
//
// The sign-in behaviour is switched with SetMode, or over HTTP through
// ControlHandler: POST /mode?set=ok|refused|unavailable|app-password.
package fakeimap

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-sasl"
)

// Mode selects how the server answers a sign-in.
type Mode string

const (
	// ModeOK accepts valid credentials.
	ModeOK Mode = "ok"
	// ModeRefused answers every sign-in with NO [AUTHENTICATIONFAILED].
	ModeRefused Mode = "refused"
	// ModeUnavailable answers every sign-in with NO [UNAVAILABLE], a
	// temporary server failure.
	ModeUnavailable Mode = "unavailable"
	// ModeAppPassword answers every sign-in as Gmail does an account
	// password it no longer takes: NO [ALERT] with its demand for an
	// application-specific password.
	ModeAppPassword Mode = "app-password"
)

// Server is a running fake IMAP server.
type Server struct {
	ln      net.Listener
	imap    *imapserver.Server
	backend *imapmemserver.Server

	mu    sync.Mutex
	mode  Mode
	users map[string]string // user name -> password
}

// NewServer starts a server on a kernel-picked port of 127.0.0.1.
func NewServer() (*Server, error) {
	cert, err := selfSigned()
	if err != nil {
		return nil, err
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		return nil, fmt.Errorf("fakeimap: listen: %w", err)
	}
	s := &Server{ln: ln, backend: imapmemserver.New(), mode: ModeOK, users: map[string]string{}}
	s.imap = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			inner, ok := s.backend.NewSession().(imapserver.SessionIMAP4rev2)
			if !ok {
				return nil, nil, fmt.Errorf("fakeimap: backend session is not IMAP4rev2")
			}
			return &session{SessionIMAP4rev2: inner, srv: s}, nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev2: {}},
	})
	go func() { _ = s.imap.Serve(ln) }()
	return s, nil
}

// Close stops the server.
func (s *Server) Close() { _ = s.imap.Close() }

// Addr is the host:port the server listens on (implicit TLS).
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Port is the listening port.
func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// AddUser creates a user with an INBOX holding one message.
func (s *Server) AddUser(name, password string) error {
	u := imapmemserver.NewUser(name, password)
	if err := u.Create("INBOX", nil); err != nil {
		return fmt.Errorf("fakeimap: create INBOX: %w", err)
	}
	msg := []byte("From: sender@example.test\r\nTo: " + name + "\r\nSubject: fake IMAP welcome\r\n" +
		"Message-ID: <welcome@fakeimap>\r\n\r\nHello.\r\n")
	if _, err := u.Append("INBOX", literal{bytes.NewReader(msg)}, &imap.AppendOptions{}); err != nil {
		return fmt.Errorf("fakeimap: append: %w", err)
	}
	s.backend.AddUser(u)
	s.mu.Lock()
	s.users[name] = password
	s.mu.Unlock()
	return nil
}

// SetMode switches how later sign-ins are answered. Open connections stay
// open.
func (s *Server) SetMode(m Mode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mode = m
}

// ControlHandler serves POST /mode?set=<mode>.
func (s *Server) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /mode", func(w http.ResponseWriter, r *http.Request) {
		switch m := Mode(r.URL.Query().Get("set")); m {
		case ModeOK, ModeRefused, ModeUnavailable, ModeAppPassword:
			s.SetMode(m)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "set must be ok, refused, unavailable or app-password", http.StatusBadRequest)
		}
	})
	return mux
}

// check returns the IMAP error of the current mode, or nil.
func (s *Server) check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.mode {
	case ModeRefused:
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAuthenticationFailed, Text: "Invalid credentials"}
	case ModeUnavailable:
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeUnavailable, Text: "Temporary authentication failure"}
	case ModeAppPassword:
		return &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAlert,
			Text: "Application-specific password required: https://support.google.com/accounts/answer/185833 (Failure)"}
	}
	return nil
}

func (s *Server) password(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.users[name]
	return p, ok
}

type session struct {
	imapserver.SessionIMAP4rev2
	srv *Server
}

func (c *session) Login(username, password string) error {
	if err := c.srv.check(); err != nil {
		return err
	}
	return c.SessionIMAP4rev2.Login(username, password)
}

// AuthenticateMechanisms implements imapserver.SessionSASL.
func (c *session) AuthenticateMechanisms() []string { return []string{"PLAIN", "XOAUTH2"} }

// Authenticate implements imapserver.SessionSASL.
func (c *session) Authenticate(mech string) (sasl.Server, error) {
	switch mech {
	case "PLAIN":
		return sasl.NewPlainServer(func(_, username, password string) error {
			return c.Login(username, password)
		}), nil
	case "XOAUTH2":
		return &xoauth2Server{c: c}, nil
	}
	return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Text: "unsupported mechanism"}
}

type xoauth2Server struct{ c *session }

// Next consumes the initial response "user=U\x01auth=Bearer T\x01\x01".
func (x *xoauth2Server) Next(response []byte) ([]byte, bool, error) {
	if response == nil {
		return []byte{}, false, nil
	}
	var user, token string
	for _, f := range bytes.Split(response, []byte{1}) {
		if v, ok := bytes.CutPrefix(f, []byte("user=")); ok {
			user = string(v)
		}
		if v, ok := bytes.CutPrefix(f, []byte("auth=Bearer ")); ok {
			token = string(v)
		}
	}
	if err := x.c.srv.check(); err != nil {
		return nil, true, err
	}
	password, ok := x.c.srv.password(user)
	if !ok || token == "" {
		return nil, true, &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAuthenticationFailed, Text: "Invalid credentials"}
	}
	return nil, true, x.c.SessionIMAP4rev2.Login(user, password)
}

type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return int64(l.Len()) }

func selfSigned() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("fakeimap: key: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "fakeimap"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		DNSNames:     []string{"localhost"},
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("fakeimap: certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
