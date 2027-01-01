package fakeimap_test

import (
	"crypto/tls"
	"errors"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/hanshuebner/herold/internal/testfakes/fakeimap"
)

func TestModes(t *testing.T) {
	s, err := fakeimap.NewServer()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.AddUser("u@example.test", "pw"); err != nil {
		t.Fatal(err)
	}
	login := func() error {
		c, err := imapclient.DialTLS(s.Addr(), &imapclient.Options{
			TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // self-signed test certificate
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.Login("u@example.test", "pw").Wait()
	}
	for mode, want := range map[fakeimap.Mode]imap.ResponseCode{
		fakeimap.ModeRefused:     imap.ResponseCodeAuthenticationFailed,
		fakeimap.ModeUnavailable: imap.ResponseCodeUnavailable,
		fakeimap.ModeOK:          "",
	} {
		s.SetMode(mode)
		err := login()
		var ie *imap.Error
		switch {
		case want == "" && err != nil:
			t.Errorf("mode %s: %v", mode, err)
		case want != "" && (!errors.As(err, &ie) || ie.Code != want):
			t.Errorf("mode %s: got %v, want code %s", mode, err, want)
		}
	}
}
