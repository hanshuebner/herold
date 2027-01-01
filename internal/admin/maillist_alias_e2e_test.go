package admin

// Aliases that target a list's group principal, created through the admin
// REST API (re #609).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// aliasToList makes alice an administrator and has her create
// local@domain as an alias of ml, in the one form the API accepts for a
// hosted address. It returns the alias address.
func (h *listPostHarness) aliasToList(t *testing.T, local string, ml store.MailingList) string {
	t.Helper()
	ctx := context.Background()
	alice, err := h.st.Meta().GetPrincipalByID(ctx, h.pid)
	if err != nil {
		t.Fatalf("GetPrincipalByID: %v", err)
	}
	alice.Flags |= store.PrincipalFlagAdmin | store.PrincipalFlagSuperAdmin
	if err := h.st.Meta().UpdatePrincipal(ctx, alice); err != nil {
		t.Fatalf("UpdatePrincipal: %v", err)
	}
	body, _ := json.Marshal(map[string]any{
		"local": local, "domain": h.domain, "target_principal_id": ml.PrincipalID,
	})
	req, err := http.NewRequest(http.MethodPost, "http://"+h.adminAddr+"/api/v1/aliases", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+listPostAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("create alias: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("create alias: status=%d body=%s", resp.StatusCode, raw)
	}
	return h.addr(local)
}

// A post to an alias of a list reaches the members with the list's
// headers and return paths, on every route.
func TestMailingListAlias_Delivered(t *testing.T) {
	for _, route := range []string{"smtp", "jmap", "send_api"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, h.addr("bob"))
				h.post(t, route, h.aliasToList(t, "staff", ml))
				h.wantCopies(t, map[string]int{listPostExternal: 1})
				if c := h.sinkCopies(listPostExternal); len(c) == 1 &&
					(!strings.HasPrefix(c[0].from, "news+bounce-") ||
						!strings.Contains(c[0].data, "List-Post: <mailto:"+ml.PostingAddress+">")) {
					t.Errorf("copy: from %q, want the list's return path and headers", c[0].from)
				}
				if n := len(h.mail(t, h.bob)); n != 1 {
					t.Errorf("local member messages = %d, want 1", n)
				}
				if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
					t.Errorf("group principal messages = %d, want 0", n)
				}
			})
		})
	}
}

// The posting policy judges a post through an alias.
func TestMailingListAlias_Policy(t *testing.T) {
	for _, route := range []string{"smtp", "send_api"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				ml := h.addList(t, "news", h.bob, store.MailingListPostingMembersOnly, listPostExternal)
				staff := h.aliasToList(t, "staff", ml)
				if route == "smtp" {
					// The policy is applied at DATA and queues nothing.
					msg := strings.TrimSuffix(h.message(staff, route), "\r\n")
					if r := srsSMTPSend(t, h.smtpAddr, "poster@example.org", staff, msg); r != "" {
						t.Fatalf("post refused: %s", r)
					}
				} else {
					h.post(t, route, staff)
					notices := h.mail(t, h.pid)
					if len(notices) != 1 || !strings.Contains(notices[0], "posting policy of "+ml.PostingAddress) {
						t.Errorf("sender messages = %q, want one notice naming the policy", notices)
					}
				}
				h.wantCopies(t, map[string]int{listPostExternal: 0})
				if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
					t.Errorf("group principal messages = %d, want 0", n)
				}
			})
		})
	}
}

// A member that is an alias of a list is that list, and an alias of the
// list itself among its members does not loop.
func TestMailingListAlias_Member(t *testing.T) {
	for _, route := range []string{"smtp", "send_api"} {
		t.Run(route, func(t *testing.T) {
			forListPostBackends(t, func(t *testing.T, backend string) {
				h := startListPostServer(t, backend)
				inner := h.addList(t, "dev", h.bob, store.MailingListPostingOpen, nestedExternal)
				developers := h.aliasToList(t, "developers", inner)
				outer := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, developers, h.addr("staff"))
				h.aliasToList(t, "staff", outer)
				h.post(t, route, outer.PostingAddress)
				h.wantCopies(t, map[string]int{listPostExternal: 1, nestedExternal: 1})
				for _, ml := range []store.MailingList{outer, inner} {
					if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
						t.Errorf("%s group principal messages = %d, want 0", ml.PostingAddress, n)
					}
				}
			})
		})
	}
}

// A member whose Sieve script redirects to an alias of the list does not
// loop.
func TestMailingListAlias_SieveRedirect(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal, h.addr("bob"))
		staff := h.aliasToList(t, "staff", ml)
		if err := h.st.Meta().SetSieveScript(context.Background(), h.bob, `redirect "`+staff+`";`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		h.post(t, "send_api", staff)
		h.wantCopies(t, map[string]int{listPostExternal: 1})
		if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
			t.Errorf("group principal messages = %d, want 0", n)
		}
	})
}

// A sub-address of a posting address is a post to the list over SMTP.
func TestMailingListAlias_SubAddress(t *testing.T) {
	forListPostBackends(t, func(t *testing.T, backend string) {
		h := startListPostServer(t, backend)
		ml := h.addList(t, "news", h.bob, store.MailingListPostingOpen, listPostExternal)
		h.post(t, "smtp", h.addr("news+tag"))
		h.wantCopies(t, map[string]int{listPostExternal: 1})
		if n := len(h.mail(t, ml.PrincipalID)); n != 0 {
			t.Errorf("group principal messages = %d, want 0", n)
		}
	})
}
