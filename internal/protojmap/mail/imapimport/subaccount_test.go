package imapimport

// IMAPImport on a sub-account's accountId (re #636), on SQLite and Postgres
// (HEROLD_PG_DSN): the parent reads and repairs the import of a separated
// identity; every other principal is refused.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	worker "github.com/hanshuebner/herold/internal/imapimport"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storepg"
	"github.com/hanshuebner/herold/internal/sysconfig"
	"github.com/hanshuebner/herold/internal/testfakes/fakeimap"
)

func forEachBackend(t *testing.T, fn func(t *testing.T, st store.Store)) {
	t.Run("sqlite", func(t *testing.T) { fn(t, newTestStore(t)) })
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("HEROLD_PG_DSN")
		if dsn == "" {
			t.Skip("HEROLD_PG_DSN not set")
		}
		st, err := storepg.Open(context.Background(), dsn, t.TempDir(), nil, clock.NewFake(fakeNow))
		if err != nil {
			t.Fatalf("storepg.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		tr, ok := st.(interface{ TruncateAll(context.Context) error })
		if !ok {
			t.Fatal("storepg has no TruncateAll")
		}
		if err := tr.TruncateAll(context.Background()); err != nil {
			t.Fatalf("truncate: %v", err)
		}
		fn(t, st)
	})
}

func newUser(t *testing.T, st store.Store, email string, flags store.PrincipalFlags) store.Principal {
	t.Helper()
	p, err := st.Meta().InsertPrincipal(context.Background(), store.Principal{
		Kind: store.PrincipalKindUser, CanonicalEmail: email, DisplayName: email, Flags: flags,
	})
	if err != nil {
		t.Fatalf("insert %s: %v", email, err)
	}
	return p
}

// separate gives parent an identity with a refused import and separates it.
func separate(t *testing.T, st store.Store, parent store.Principal, email string, port int) (store.Principal, string) {
	t.Helper()
	ctx := context.Background()
	identityID := "identity-" + email
	if err := st.Meta().InsertJMAPIdentity(ctx, store.JMAPIdentity{
		ID: identityID, PrincipalID: parent.ID, Name: "side", Email: email, MayDelete: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Meta().MarkIdentityVerified(ctx, identityID); err != nil {
		t.Fatal(err)
	}
	imp, err := st.Meta().CreateIMAPImportAccount(ctx, store.IMAPImportAccountCreate{
		PrincipalID: parent.ID, IdentityID: identityID, AccountName: "a", Host: "127.0.0.1", Port: port,
		TLSMode: store.IMAPImportTLSModeImplicit, Username: "import@fakeimap.test",
		AuthMethod: store.IMAPImportAuthMethodPassword, CredentialCT: []byte("v1:stale"),
	})
	if err != nil {
		t.Fatal(err)
	}
	mig, err := store.SeparateIdentity(ctx, st, parent.ID, identityID)
	if err != nil {
		t.Fatalf("SeparateIdentity: %v", err)
	}
	if _, err := st.Meta().SetExternalAccountRefused(ctx,
		store.ExternalAccountRef{Kind: store.ExternalAccountIMAP, ID: imp.ID}, true); err != nil {
		t.Fatal(err)
	}
	sub, err := st.Meta().GetPrincipalByID(ctx, mig.SubPrincipalID)
	if err != nil {
		t.Fatal(err)
	}
	return sub, imp.ID
}

func args(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSubAccount_ParentRepairsImport(t *testing.T) {
	forEachBackend(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		srv, err := fakeimap.NewServer()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Close)
		if err := srv.AddUser("import@fakeimap.test", "fakeimap-password"); err != nil {
			t.Fatal(err)
		}
		if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
			t.Fatal(err)
		}
		parent := newUser(t, st, "parent@example.test", 0)
		sub, id := separate(t, st, parent, "side@example.test", srv.Port())
		h := &handlerSet{store: st, clk: clock.NewFake(fakeNow),
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dataKey: testDataKey}

		r, merr := getHandler{h: h}.executeAs(parent, args(t, map[string]any{"accountId": accountID(sub)}))
		if merr != nil {
			t.Fatalf("get: %v", merr)
		}
		got := r.(getResponse)
		if got.AccountID != accountID(sub) || len(got.List) != 1 || got.List[0].ID != id {
			t.Fatalf("get = %+v", got)
		}

		r, merr = setHandler{h: h}.executeAs(parent, args(t, map[string]any{
			"accountId": accountID(sub),
			"ifInState": got.State,
			"update":    map[string]any{id: map[string]any{"credential": "fakeimap-password", "state": "enabled"}},
		}))
		if merr != nil {
			t.Fatalf("set: %v", merr)
		}
		set := r.(setResponse)
		if set.AccountID != accountID(sub) || set.Updated[id] == nil || set.OldState != got.State || set.NewState == got.State {
			t.Fatalf("set = %+v", set)
		}
		r, merr = changesHandler{h: h}.executeAs(parent, args(t, map[string]any{
			"accountId": accountID(sub), "sinceState": got.State,
		}))
		if merr != nil {
			t.Fatalf("changes: %v", merr)
		}
		if ch := r.(changesResponse); ch.NewState != set.NewState || len(ch.Updated) != 1 {
			t.Fatalf("changes = %+v", ch)
		}

		// The import pool signs in with the new password.
		runCtx, cancel := context.WithCancel(ctx)
		pool := worker.NewPool(worker.PoolOptions{
			Store: st, DataKey: testDataKey, Config: sysconfig.IMAPImportConfig{InsecureSkipTLSVerify: true},
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Clock: clock.NewReal(),
		})
		stopped := make(chan struct{})
		go func() { defer close(stopped); _ = pool.Run(runCtx) }()
		defer func() { cancel(); <-stopped }()
		deadline := time.Now().Add(30 * time.Second)
		for {
			acc, err := st.Meta().GetIMAPImportAccount(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if acc.LastSuccessAt != nil && acc.RefusedSince.IsZero() {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("no successful sign-in: %+v", acc)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

func TestSubAccount_OthersRefused(t *testing.T) {
	forEachBackend(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "example.test", IsLocal: true}); err != nil {
			t.Fatal(err)
		}
		parent := newUser(t, st, "parent@example.test", 0)
		sub, id := separate(t, st, parent, "side@example.test", 1)
		sibling, _ := separate(t, st, parent, "sibling@example.test", 2)
		other := newUser(t, st, "other@example.test", 0)
		separate(t, st, other, "other-side@example.test", 3)
		admin := newUser(t, st, "admin@example.test", store.PrincipalFlagAdmin)
		sharee := newUser(t, st, "sharee@example.test", 0)
		boxes, err := st.Meta().ListMailboxes(ctx, sub.ID)
		if err != nil || len(boxes) == 0 {
			t.Fatalf("mailboxes = %v, %v", boxes, err)
		}
		for _, mb := range boxes {
			if err := st.Meta().SetMailboxACL(ctx, mb.ID, &sharee.ID, ^store.ACLRights(0), sub.ID); err != nil {
				t.Fatal(err)
			}
		}
		h := &handlerSet{store: st, clk: clock.NewFake(fakeNow),
			logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dataKey: testDataKey}
		before, err := st.Meta().GetIMAPImportAccount(ctx, id)
		if err != nil {
			t.Fatal(err)
		}

		for name, p := range map[string]store.Principal{
			"admin": admin, "sibling sub-account": sibling,
			"parent of another sub-account": other, "mailbox sharee": sharee,
		} {
			req := args(t, map[string]any{
				"accountId": accountID(sub), "sinceState": "0",
				"update":  map[string]any{id: map[string]any{"state": "disabled"}},
				"destroy": []string{id},
			})
			for method, run := range map[string]func(store.Principal, json.RawMessage) (any, *protojmap.MethodError){
				"get": getHandler{h: h}.executeAs, "changes": changesHandler{h: h}.executeAs, "set": setHandler{h: h}.executeAs,
			} {
				if r, merr := run(p, req); merr == nil || merr.Type != "accountNotFound" {
					t.Fatalf("%s: %s = %s, %v; want accountNotFound", name, method, fmt.Sprint(r), merr)
				}
			}
			// The id is unknown under the caller's own account.
			r, merr := setHandler{h: h}.executeAs(p, args(t, map[string]any{
				"accountId": accountID(p), "destroy": []string{id},
			}))
			if merr != nil || r.(setResponse).NotDestroyed[id].Type != "notFound" {
				t.Fatalf("%s: destroy under own account = %+v, %v", name, r, merr)
			}
		}
		after, err := st.Meta().GetIMAPImportAccount(ctx, id)
		if err != nil {
			t.Fatalf("import after refusals: %v", err)
		}
		if after.State != before.State || after.PrincipalID != sub.ID {
			t.Fatalf("a refused request changed the import: %+v", after)
		}
	})
}
