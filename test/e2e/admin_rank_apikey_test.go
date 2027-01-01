package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

// A key made with a key has at most its scopes, its maker and its end
// (re #639).
func TestKeyMadeWithAKeyCarriesNoMore(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		ctx := context.Background()
		pid := e.account(t, "sender@"+reachOwnDomain, 0)
		end := e.clk.Now().Add(time.Hour).Truncate(time.Microsecond)
		bearer := "hk_parent_639"
		_, err := e.st.Meta().InsertAPIKey(ctx, store.APIKey{
			PrincipalID: pid, Hash: protoadmin.HashAPIKey(bearer), Name: "parent",
			ScopeJSON: `["end-user","mail.send"]`, CreatedBy: e.operator, ExpiresAt: end,
		})
		e.must(err)
		client := e.browser(t)
		create := func(label string, scope ...string) int {
			res, _ := client.raw(http.MethodPost, principalPath(pid)+"/api-keys",
				map[string]any{"label": label, "scope": scope}, map[string]string{"Authorization": "Bearer " + bearer})
			return res.StatusCode
		}
		if st := create("wider", "mail.send", "mail.receive"); st != http.StatusForbidden {
			t.Errorf("wider: %d", st)
		}
		for label, scope := range map[string][]string{"narrower": {"mail.send"}, "equal": {"end-user", "mail.send"}} {
			if st := create(label, scope...); st != http.StatusCreated {
				t.Errorf("%s: %d", label, st)
			}
		}
		keys, err := e.st.Meta().ListAPIKeysByPrincipal(ctx, pid)
		e.must(err)
		if len(keys) != 3 {
			t.Fatalf("keys: %d", len(keys))
		}
		for _, k := range keys {
			if k.CreatedBy != e.operator || !k.ExpiresAt.Equal(end) {
				t.Errorf("%s: created_by=%d expires=%v", k.Name, k.CreatedBy, k.ExpiresAt)
			}
		}
	})
}
