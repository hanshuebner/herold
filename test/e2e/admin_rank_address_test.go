package e2e

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

const gainPassword = "correct-horse-battery-9"

func (e *reachEnv) superAdmin() store.PrincipalID {
	return e.account(e.t, "root"+e.next()+"@"+reachOwnDomain, store.SuperAdminFlags|store.PrincipalFlagTOTPEnabled)
}

// An operator names an address only when mail for it stays within its reach,
// read the way account creation and delivery read it (re #634).
func TestAddressIsJudgedByItsDelivery(t *testing.T) {
	runStepUpCase(t, func(t *testing.T, e *reachEnv) {
		boss := e.superAdmin()
		p, err := e.st.Meta().GetPrincipalByID(context.Background(), boss)
		e.must(err)
		rootLocal, _, _ := strings.Cut(p.CanonicalEmail, "@")
		e.alias("postmaster", reachOwnDomain, boss)
		mine := e.account(t, "mine@"+reachOwnDomain, 0)
		op := e.as(e.operator)
		account := func(addr string) (int, string) {
			return op(http.MethodPost, "/api/v1/principals", map[string]any{"email": addr, "password": gainPassword})
		}
		alias := func(local string) (int, string) {
			return op(http.MethodPost, "/api/v1/aliases", map[string]any{"local": local, "domain": reachOwnDomain, "target_principal_id": mine})
		}
		refused := func(what string, st int, body string) {
			t.Helper()
			if st != http.StatusForbidden {
				t.Errorf("%s: %d %s", what, st, body)
			}
		}
		for _, addr := range []string{
			`"postmaster"@` + reachOwnDomain, `"Postmaster"@` + reachOwnDomain,
			"x <postmaster@" + reachOwnDomain + ">", rootLocal + "+bank@" + reachOwnDomain,
		} {
			st, body := account(addr)
			refused("account "+addr, st, body)
		}
		for _, local := range []string{rootLocal + "+bank", `"postmaster"`, "postmaster+x"} {
			st, body := alias(local)
			refused("alias "+local, st, body)
		}
		// A catch-all takes the plus addresses of every account.
		st, body := alias("*")
		refused("catch-all", st, body)

		// With a catch-all to the super-admin, mail for an unused address
		// goes there.
		e.alias("*", reachOwnDomain, boss)
		st, body = account("newperson@" + reachOwnDomain)
		refused("account under a catch-all", st, body)
		st, body = alias("sales")
		refused("alias under a catch-all", st, body)
	})
}
