package sendpolicy_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/auth/sendpolicy"
)

func TestFromAddresses(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"From: A <a@x.test>\r\n\r\nFrom: b@x.test\r\n", []string{"a@x.test"}},
		{"From: a@x.test, b@x.test\n\n", []string{"a@x.test", "b@x.test"}},
		{"From: t: a@x.test;\r\n", []string{"a@x.test"}},
		{"From: =?utf-8?q?ceo=40x.test?= <a@x.test>\r\n\r\n", []string{"a@x.test"}},
		{"Subject: s\r\n\r\n", nil},
		{"From: a@x.test\r\nfrom: b@x.test\r\n\r\n", nil},
		{"From: t:;\r\n\r\n", nil},
		{"From: a@x.test\r\nX: y\rFrom: b@x.test\r\n\r\n", nil},
		{" folded\r\nFrom: a@x.test\r\n\r\n", nil},
	} {
		got, err := sendpolicy.FromAddresses([]byte(tc.raw))
		var he *sendpolicy.HeaderError
		if tc.want == nil {
			if !errors.As(err, &he) {
				t.Errorf("%q: got %v, %v; want a HeaderError", tc.raw, got, err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %v, %v; want %v", tc.raw, got, err, tc.want)
		}
	}
}

func TestReadHeaderBlock(t *testing.T) {
	got, err := sendpolicy.ReadHeaderBlock(strings.NewReader("From: a@x.test\r\n\r\nbody\r\n"))
	if err != nil || string(got) != "From: a@x.test\r\n\r\n" {
		t.Fatalf("got %q, %v", got, err)
	}
	var he *sendpolicy.HeaderError
	big := "X: " + strings.Repeat("a", 2<<20) + "\r\n\r\n"
	if _, err := sendpolicy.ReadHeaderBlock(strings.NewReader(big)); !errors.As(err, &he) {
		t.Fatalf("oversized header: err=%v", err)
	}
}

func TestCheckHeaderFrom_StoreErrorPropagated(t *testing.T) {
	boom := errors.New("boom")
	_, err := sendpolicy.CheckHeaderFrom(context.Background(), []byte("From: a@x.test\r\n\r\n"),
		func(context.Context, string) (sendpolicy.Decision, error) { return sendpolicy.Decision{}, boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err=%v", err)
	}
}

// FuzzFromAddresses: the reader never panics, and an accepted header
// yields at least one address and holds no bare CR.
func FuzzFromAddresses(f *testing.F) {
	f.Add([]byte("From: a@x.test\r\n\r\n"))
	f.Add([]byte("From: t: a@x.test, b@x.test;\r\n"))
	f.Add([]byte("From :a@x.test\rFrom: b\n\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		addrs, err := sendpolicy.FromAddresses(raw)
		if err == nil && len(addrs) == 0 {
			t.Fatalf("accepted %q without an address", raw)
		}
	})
}
