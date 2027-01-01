package admin

// A key that has expired, that was consumed, or that belongs to a
// disabled account is answered as an unknown key, on every surface of a
// composed server that takes one (re #637).

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

func TestRefusedKeysOnEverySurface(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			cfgPath, cfg := minimalConfigFixture(t)
			if backend == "postgres" {
				usePostgres(t, cfgPath, cfg)
			}
			ctx := context.Background()
			st, err := openStore(ctx, cfg, discardLogger(), clock.NewReal())
			if err != nil {
				t.Fatalf("openStore: %v", err)
			}
			if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "test.local", IsLocal: true}); err != nil {
				t.Fatalf("InsertDomain: %v", err)
			}
			account := func(email string, flags store.PrincipalFlags) store.PrincipalID {
				p, err := st.Meta().InsertPrincipal(ctx, store.Principal{
					Kind: store.PrincipalKindUser, CanonicalEmail: email, Flags: flags,
				})
				if err != nil {
					t.Fatalf("InsertPrincipal: %v", err)
				}
				return p.ID
			}
			alice := account("alice@test.local", 0)
			off := account("off@test.local", store.PrincipalFlagDisabled)
			key := func(name string, pid store.PrincipalID, mutate func(*store.APIKey)) string {
				plain := protoadmin.APIKeyPrefix + name
				k := store.APIKey{
					PrincipalID: pid, Name: name, Hash: protoadmin.HashAPIKey(plain),
					ScopeJSON: `["end-user","mail.send","mail.receive"]`,
				}
				if mutate != nil {
					mutate(&k)
				}
				if _, err := st.Meta().InsertAPIKey(ctx, k); err != nil {
					t.Fatalf("InsertAPIKey: %v", err)
				}
				return plain
			}
			good := key("good", alice, nil)
			expired := key("expired", alice, func(k *store.APIKey) { k.ExpiresAt = time.Now().Add(-time.Hour) })
			disabled := key("disabled", off, nil)
			consumedOwner := account("once@test.local", 0)
			consumed := key("consumed", consumedOwner, func(k *store.APIKey) { k.OneShot = true })
			// What a successful TOTP confirm does with the one-time key.
			if _, err := st.Meta().DeleteOneShotAPIKeysByPrincipal(ctx, consumedOwner); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if err := st.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			addrs, done, cancel := startTestServerWithConfig(t, cfg)
			t.Cleanup(func() {
				cancel()
				<-done
			})
			public, adminURL := "http://"+addrs["public"], "http://"+addrs["admin"]

			surfaces := []struct{ name, method, url, body string }{
				{"admin REST", "GET", adminURL + "/api/v1/principals/1", ""},
				{"public REST", "GET", public + "/api/v1/principals/1", ""},
				{"JMAP session", "GET", public + "/.well-known/jmap", ""},
				{"JMAP API", "POST", public + "/jmap", `{"using":[],"methodCalls":[]}`},
				{"JMAP push", "GET", public + "/jmap/eventsource?types=*&closeafter=state&ping=0", ""},
				{"send API", "GET", public + "/api/v1/mail/quota", ""},
				{"call credentials", "POST", public + "/api/v1/call/credentials", ""},
				{"image proxy", "GET", public + "/proxy/image?url=https%3A%2F%2Fimages.invalid%2Fa.png", ""},
			}
			client := &http.Client{Timeout: 30 * time.Second}
			call := func(method, url, body, token string) (int, string) {
				req, err := http.NewRequest(method, url, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				res, err := client.Do(req)
				if err != nil {
					t.Fatalf("%s %s: %v", method, url, err)
				}
				defer res.Body.Close()
				// A stream an accepted key opened is not read to its end.
				if res.StatusCode != http.StatusUnauthorized {
					return res.StatusCode, ""
				}
				b, _ := io.ReadAll(res.Body)
				return res.StatusCode, string(b)
			}
			for _, s := range surfaces {
				unknownStatus, _ := call(s.method, s.url, s.body, protoadmin.APIKeyPrefix+"unknown")
				if unknownStatus != http.StatusUnauthorized {
					t.Errorf("%s: unknown key = %d, want 401", s.name, unknownStatus)
				}
				if status, body := call(s.method, s.url, s.body, good); status == http.StatusUnauthorized {
					t.Errorf("%s: valid key = %d %s", s.name, status, body)
				}
				for which, token := range map[string]string{"expired": expired, "consumed": consumed, "disabled account": disabled} {
					if status, _ := call(s.method, s.url, s.body, token); status != http.StatusUnauthorized {
						t.Errorf("%s: %s key = %d, want 401", s.name, which, status)
					}
				}
			}
		})
	}
}
