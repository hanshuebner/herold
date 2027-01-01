package srs_test

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // builds the four-character address form under test
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/srs"
)

// legacyHash builds the four-character, case-sensitive hash of the address
// form herold issued before re #599.
func legacyHash(input string) string {
	m := hmac.New(sha1.New, testSecret)
	m.Write([]byte(input))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))[:4]
}

// dayCounter is the two-character day counter of t.
func dayCounter(t time.Time) string {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	d := int(t.Unix()/86400) % 1024
	return string([]byte{alpha[d/32], alpha[d%32]})
}

var caseNow = time.Date(2027, 1, 5, 10, 0, 0, 0, time.UTC)

func TestDecode_AnyLetterCase(t *testing.T) {
	srs0 := srs.EncodeSRS0(testSecret, caseNow, "Jane.Doe", "Sender.Example")
	srs1 := srs.EncodeSRS1(testSecret, "SRS0=AbCd=EF=Origin.Example=Bob", "Relay.Example")
	for _, tc := range []struct {
		name, addr, local, domain string
	}{
		{"srs0", srs0, "Jane.Doe", "sender.example"},
		{"srs1", srs1, "SRS0=AbCd=EF=Origin.Example=Bob", "relay.example"},
	} {
		for variant, fold := range map[string]func(string) string{
			"as_issued": func(s string) string { return s },
			"lower":     strings.ToLower,
			"upper":     strings.ToUpper,
		} {
			t.Run(tc.name+"/"+variant, func(t *testing.T) {
				addr := fold(tc.addr)
				if !srs.IsSRSAddress(addr) {
					t.Fatalf("IsSRSAddress(%q) = false", addr)
				}
				local, domain, err := srs.Decode([][]byte{testSecret}, caseNow, srs.MaxAgeDefault, addr)
				if err != nil {
					t.Fatalf("Decode(%q): %v", addr, err)
				}
				if local != fold(tc.local) || domain != tc.domain {
					t.Errorf("Decode(%q) = (%q, %q), want (%q, %q)", addr, local, domain, fold(tc.local), tc.domain)
				}
			})
		}
	}
}

func TestDecode_TamperedAnyCaseRejected(t *testing.T) {
	srs0 := srs.EncodeSRS0(testSecret, caseNow, "jane", "sender.example")
	srs1 := srs.EncodeSRS1(testSecret, srs0, "relay.example")
	for _, addr := range []string{
		strings.Replace(srs0, "=jane", "=mallory", 1),
		strings.Replace(srs0, "sender.example", "victim.example", 1),
		strings.Replace(srs1, "relay.example==", "victim.example==", 1),
		// A hash of one form does not validate the other.
		"SRS1=" + srs0[len("SRS0="):len("SRS0=")+8] + "=sender.example==jane",
	} {
		for _, a := range []string{addr, strings.ToLower(addr), strings.ToUpper(addr)} {
			if _, _, err := srs.Decode([][]byte{testSecret}, caseNow, srs.MaxAgeDefault, a); !errors.Is(err, srs.ErrTamper) {
				t.Errorf("Decode(%q) = %v, want ErrTamper", a, err)
			}
		}
	}
}

func TestDecode_LowerCasedStaleAndUnknownSecretRejected(t *testing.T) {
	addr := strings.ToLower(srs.EncodeSRS0(testSecret, caseNow, "jane", "sender.example"))
	if _, _, err := srs.Decode([][]byte{testSecret}, caseNow.Add(23*24*time.Hour), srs.MaxAgeDefault, addr); !errors.Is(err, srs.ErrStale) {
		t.Errorf("stale: %v, want ErrStale", err)
	}
	if _, _, err := srs.Decode([][]byte{otherSecret}, caseNow, srs.MaxAgeDefault, addr); !errors.Is(err, srs.ErrTamper) {
		t.Errorf("unknown secret: %v, want ErrTamper", err)
	}
}

// Four-character addresses lower-cased by the queue decode until
// LegacyHashUntil when the MAC input was lower case to begin with.
func TestDecode_LegacyLowerCasedAddresses(t *testing.T) {
	ts := dayCounter(caseNow)
	legacy0 := func(local, domain string) string {
		return "SRS0=" + legacyHash(ts+"="+domain+"="+local) + "=" + ts + "=" + domain + "=" + local
	}
	legacy1 := func(prevLocal, prevDomain string) string {
		return "SRS1=" + legacyHash(prevDomain+"=="+prevLocal) + "=" + prevDomain + "==" + prevLocal
	}
	decode := func(now time.Time, addr string) (string, error) {
		local, domain, err := srs.Decode([][]byte{testSecret}, now, srs.MaxAgeDefault, addr)
		return local + "@" + domain, err
	}
	for _, tc := range []struct{ issued, want string }{
		{legacy0("jane", "sender.example"), "jane@sender.example"},
		{legacy1("srs0=abcd=ef=origin.example=bob", "relay.example"), "srs0=abcd=ef=origin.example=bob@relay.example"},
	} {
		for _, addr := range []string{tc.issued, strings.ToLower(tc.issued)} {
			if got, err := decode(caseNow, addr); err != nil || got != tc.want {
				t.Errorf("Decode(%q) = %q, %v; want %q", addr, got, err, tc.want)
			}
			if _, err := decode(srs.LegacyHashUntil, addr); err == nil {
				t.Errorf("Decode(%q) at LegacyHashUntil succeeded", addr)
			}
		}
	}
	// The case of an upper-case letter in the sender is not recoverable.
	lost := strings.ToLower(legacy0("Jane", "sender.example"))
	if _, err := decode(caseNow, lost); !errors.Is(err, srs.ErrTamper) {
		t.Errorf("Decode(%q) = %v, want ErrTamper", lost, err)
	}
}
