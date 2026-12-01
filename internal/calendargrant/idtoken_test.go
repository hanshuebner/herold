package calendargrant_test

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/store"
)

func jwtWithClaims(claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc([]byte(claims)) + ".sig"
}

func TestEmailFromIDToken(t *testing.T) {
	cases := []struct {
		name, token, want string
		wantErr           bool
	}{
		{"verified bool", jwtWithClaims(`{"email":"me@gmail.example.test","email_verified":true}`), "me@gmail.example.test", false},
		{"verified string", jwtWithClaims(`{"email":"me@gmail.example.test","email_verified":"true"}`), "me@gmail.example.test", false},
		{"verified absent", jwtWithClaims(`{"email":"me@gmail.example.test"}`), "me@gmail.example.test", false},
		{"padded claims", "x." + base64.URLEncoding.EncodeToString([]byte(`{"email":"p@x.test"}`)) + ".s", "p@x.test", false},
		{"unverified", jwtWithClaims(`{"email":"me@gmail.example.test","email_verified":false}`), "", true},
		{"unverified string", jwtWithClaims(`{"email":"me@gmail.example.test","email_verified":"false"}`), "", true},
		{"no email", jwtWithClaims(`{"sub":"1"}`), "", true},
		{"empty email", jwtWithClaims(`{"email":"  "}`), "", true},
		{"not an address", jwtWithClaims(`{"email":"nobody"}`), "", true},
		{"claims not json", jwtWithClaims(`nope`), "", true},
		{"claims not base64", "a.!!!.c", "", true},
		{"not a jwt", "abc", "", true},
		{"empty", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := calendargrant.EmailFromIDToken(c.token)
			if c.wantErr {
				if !errors.Is(err, calendargrant.ErrNoAccountEmail) {
					t.Fatalf("err = %v, want ErrNoAccountEmail", err)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q err=%v, want %q", got, err, c.want)
			}
		})
	}
}

func TestAccessToken_GrantWithoutAccountEmailNeedsConsent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	g, err := e.st.Meta().GetCalendarGrant(ctx, e.pid, store.CalendarProviderGoogle)
	if err != nil {
		t.Fatal(err)
	}
	g.AccountEmail = ""
	if err := e.st.Meta().UpsertCalendarGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AccessToken(ctx, e.pid, store.CalendarProviderGoogle); !errors.Is(err, calendargrant.ErrNoGrant) {
		t.Fatalf("err = %v, want ErrNoGrant", err)
	}
}
