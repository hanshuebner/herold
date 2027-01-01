package e2e

// second_factor_lock_test.go: the lock that serialises second-factor
// changes is held around the store alone, covers what it must, and each
// confirmation at a provider is checked against changes made while it was
// under way (re #628, REQ-AUTH-44, REQ-AUTH-83). SQLite and Postgres.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakeoidc"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// hookStore runs a test's function inside chosen store calls.
type hookStore struct {
	store.Store
	meta *hookMeta
}

func (s hookStore) Meta() store.Metadata { return s.meta }

type hookMeta struct {
	store.Metadata
	mu       sync.Mutex
	onUpdate func(store.Principal)
}

func (m *hookMeta) setOnUpdate(fn func(store.Principal)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

func (m *hookMeta) UpdatePrincipal(ctx context.Context, p store.Principal) error {
	m.mu.Lock()
	fn := m.onUpdate
	m.mu.Unlock()
	if fn != nil {
		fn(p)
	}
	return m.Metadata.UpdatePrincipal(ctx, p)
}

// GainRights writes the principal too, so the hook sees it.
func (m *hookMeta) GainRights(ctx context.Context, g store.RightsGain) error {
	m.mu.Lock()
	fn := m.onUpdate
	m.mu.Unlock()
	if fn != nil {
		fn(g.Principal)
	}
	return m.Metadata.GainRights(ctx, g)
}

// stuckWriter is the response of a client that does not read: the first
// Write blocks until release is closed.
type stuckWriter struct {
	header           http.Header
	writing, release chan struct{}
	once             sync.Once
	status           int
}

func newStuckWriter() *stuckWriter {
	return &stuckWriter{header: http.Header{}, writing: make(chan struct{}), release: make(chan struct{})}
}

func (w *stuckWriter) Header() http.Header  { return w.header }
func (w *stuckWriter) WriteHeader(code int) { w.status = code }
func (w *stuckWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.writing) })
	<-w.release
	return len(p), nil
}

func TestSecondFactorLock(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		run := func(name string, fn func(t *testing.T, e *stepUpEnv, hooks *hookMeta)) {
			t.Run(name, func(t *testing.T) {
				st := fixtures.Prepare(t, newStore)
				meta := &hookMeta{Metadata: st.Meta()}
				fn(t, newStepUpEnv(t, hookStore{Store: st, meta: meta}), meta)
			})
		}
		run("unread_response", testLockUnreadResponse)
		run("patch_holds_lock", testLockPrincipalPatch)
		run("provider_read_inside", testLockProviderRead)
		run("change_during_exchange", testLockChangeDuringExchange)
		run("relying_admin_beyond_first_page", testLockPaging)
		run("submission_gates", testSubmissionGates)
		run("display_name", testDisplayNameLimit)
	})
}

// testLockUnreadResponse: whatever a request that takes the lock answers,
// another user's confirmation goes through while the answer is unread.
func testLockUnreadResponse(t *testing.T, e *stepUpEnv, _ *hookMeta) {
	user := e.account(t, "nobody@stepup.example.test", 0)
	own := e.adminKey(t, user, "own", `["end-user"]`, false)
	second := e.account(t, "cli@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	cli := e.adminKey(t, second, "cli", `["admin"]`, false)
	only := e.account(t, "totponly@stepup.example.test", store.PrincipalFlagAdmin)
	e.giveTOTP(t, only)
	prov := "/api/v1/oidc/providers/" + stepUpProvider
	handler := e.srv.Handler()
	victim := e.signedIn(t, e.email)

	cases := []struct {
		name, method, path string
		body               any
		header             map[string]string
		status             int
	}{
		{"patch own name", http.MethodPatch, principalPath(user), map[string]any{"display_name": "N"}, own, http.StatusOK},
		{"patch refused", http.MethodPatch, principalPath(user), map[string]any{"quota_bytes": 1}, own, http.StatusForbidden},
		{"grant refused", http.MethodPatch, principalPath(user), map[string]any{"flags": []string{"admin"}}, cli, http.StatusConflict},
		{"setting refused", http.MethodPatch, prov, map[string]any{"second_factor": false}, cli, http.StatusConflict},
		{"provider kept", http.MethodDelete, prov, nil, cli, http.StatusConflict},
		{"unlink refused", http.MethodDelete, principalPath(e.pid) + "/oidc-links/" + stepUpProvider, nil, cli, http.StatusConflict},
		{"totp refused", http.MethodDelete, principalPath(only) + "/totp", map[string]any{"current_password": stepUpPassword}, cli, http.StatusConflict},
		{"setting widened", http.MethodPatch, prov, map[string]any{"second_factor_amr": []string{"phr", "hwk"}}, cli, http.StatusOK},
		{"unknown provider", http.MethodPatch, "/api/v1/oidc/providers/none", map[string]any{"second_factor": false}, cli, http.StatusNotFound},
	}
	for _, tc := range cases {
		var body io.Reader
		if tc.body != nil {
			raw, _ := json.Marshal(tc.body)
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(tc.method, e.base+tc.path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.RemoteAddr = "192.0.2.7:1234"
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		f := victim.confirm()
		w := newStuckWriter()
		served := make(chan struct{})
		go func() {
			defer close(served)
			handler.ServeHTTP(w, req)
		}()
		<-w.writing
		done := make(chan int, 1)
		go func() {
			status, _ := victim.call(http.MethodPost, stepUpComplete, f.body())
			done <- status
		}()
		blocked := false
		select {
		case status := <-done:
			if status != http.StatusOK {
				t.Errorf("%s: confirmation answered %d", tc.name, status)
			}
		case <-time.After(5 * time.Second):
			blocked = true
		}
		close(w.release)
		<-served
		if blocked {
			<-done
			t.Fatalf("%s: a confirmation waits for an unread response", tc.name)
		}
		if w.status != tc.status {
			t.Fatalf("%s: status %d, want %d", tc.name, w.status, tc.status)
		}
	}
}

// testLockPrincipalPatch: an unlink that arrives between the check and the
// write of an admin grant waits for the grant, and is then refused.
func testLockPrincipalPatch(t *testing.T, e *stepUpEnv, hooks *hookMeta) {
	second := e.account(t, "cli@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	cli := e.adminKey(t, second, "cli", `["admin"]`, false)
	target := e.account(t, "deputy@stepup.example.test", 0)
	e.link(t, target, "deputy-subject")

	unlinked := make(chan int, 1)
	early := false
	hooks.setOnUpdate(func(p store.Principal) {
		if p.ID != target {
			return
		}
		go func() {
			res, _ := e.browser(t).raw(http.MethodDelete, principalPath(target)+"/oidc-links/"+stepUpProvider, nil, cli)
			unlinked <- res.StatusCode
		}()
		select {
		case status := <-unlinked:
			early = true
			unlinked <- status
		case <-time.After(time.Second):
		}
	})
	res, raw := e.browser(t).raw(http.MethodPatch, principalPath(target), map[string]any{"flags": []string{"admin"}}, cli)
	hooks.setOnUpdate(nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("grant: %d %s", res.StatusCode, raw)
	}
	if status := <-unlinked; early || status != http.StatusConflict {
		t.Fatalf("unlink ran during the grant = %v, status %d, want it to wait and answer 409", early, status)
	}
}

// testLockProviderRead: whether a provider patch withdraws the second
// factor is decided on the record as it is when the patch gets its turn.
func testLockProviderRead(t *testing.T, e *stepUpEnv, hooks *hookMeta) {
	ctx := context.Background()
	second := e.account(t, "cli@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	cli := e.adminKey(t, second, "cli", `["admin"]`, false)
	other := e.account(t, "other@stepup.example.test", 0)
	if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, false, nil); err != nil {
		t.Fatal(err)
	}
	patched := make(chan int, 1)
	hooks.setOnUpdate(func(p store.Principal) {
		if p.ID != other {
			return
		}
		// The patch of the other account holds the lock: the provider
		// patch queues behind it, and the setting comes on meanwhile.
		go func() {
			res, _ := e.browser(t).raw(http.MethodPatch, "/api/v1/oidc/providers/"+stepUpProvider,
				map[string]any{"second_factor": false}, cli)
			patched <- res.StatusCode
		}()
		time.Sleep(time.Second)
		if _, err := e.rp.SetSecondFactor(ctx, stepUpProvider, true, nil); err != nil {
			t.Error(err)
		}
	})
	res, raw := e.browser(t).raw(http.MethodPatch, principalPath(other), map[string]any{"display_name": "x"}, cli)
	hooks.setOnUpdate(nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("patch: %d %s", res.StatusCode, raw)
	}
	if status := <-patched; status != http.StatusConflict {
		t.Fatalf("provider patch: %d, want 409", status)
	}
}

// testLockChangeDuringExchange: a second-factor change made while the code
// exchange is in flight withholds the elevation, at sign-in and at step-up.
// The change here leaves this flow's provider and link alone, so the
// change counter is what notices it.
func testLockChangeDuringExchange(t *testing.T, e *stepUpEnv, _ *hookMeta) {
	second := e.account(t, "cli@stepup.example.test", store.PrincipalFlagAdmin|store.PrincipalFlagSuperAdmin)
	cli := e.adminKey(t, second, "cli", `["admin"]`, false)
	change := func(n int) func() {
		pid := e.account(t, "bystander"+strconv.Itoa(n)+"@stepup.example.test", 0)
		e.link(t, pid, "bystander-"+strconv.Itoa(n))
		return func() {
			res, raw := e.browser(t).raw(http.MethodDelete, principalPath(pid)+"/oidc-links/"+stepUpProvider, nil, cli)
			if res.StatusCode != http.StatusNoContent {
				t.Errorf("unlink: %d %s", res.StatusCode, raw)
			}
		}
	}

	b := e.signedIn(t, e.email)
	f := b.confirm()
	e.idp.SetTokenHook(change(1))
	b.requireRefused(f, "provider_disabled")

	s := e.browser(t)
	status, begin := s.call(http.MethodPost, "/api/v1/auth/oidc/begin", map[string]any{"provider_id": stepUpProvider})
	if status != http.StatusOK {
		t.Fatalf("begin sign-in: %d %v", status, begin)
	}
	back := fakeoidc.FollowAuthorizeURL(t, begin["auth_url"].(string))
	e.idp.SetTokenHook(change(2))
	if res, raw := s.raw(http.MethodGet, back.String(), nil, nil); res.StatusCode != http.StatusFound {
		t.Fatalf("sign-in: %d %s", res.StatusCode, raw)
	}
	e.idp.SetTokenHook(nil)
	if s.elevated() {
		t.Fatal("sign-in elevated although a second factor changed during the exchange")
	}
}

// testLockPaging: an admin beyond the first page of accounts counts.
func testLockPaging(t *testing.T, e *stepUpEnv, _ *hookMeta) {
	ctx := context.Background()
	e.giveTOTP(t, e.pid)
	cli := e.adminKey(t, e.pid, "cli", `["admin"]`, false)
	insert := func(email string, flags store.PrincipalFlags) store.PrincipalID {
		p, err := e.st.Meta().InsertPrincipal(ctx, store.Principal{
			Kind: store.PrincipalKindUser, CanonicalEmail: email, Flags: flags,
		})
		if err != nil {
			t.Fatalf("InsertPrincipal: %v", err)
		}
		return p.ID
	}
	for i := 0; i < 1000; i++ {
		insert("filler"+strconv.Itoa(i)+"@stepup.example.test", 0)
	}
	far := insert("far@stepup.example.test", store.PrincipalFlagAdmin)
	e.link(t, far, "far-subject")
	res, raw := e.browser(t).raw(http.MethodDelete, "/api/v1/oidc/providers/"+stepUpProvider, nil, cli)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	requireStranded(t, res.StatusCode, body, "far@stepup.example.test")
}

// testSubmissionGates: writing external submission credentials and starting
// their OAuth flow need the step-up (REQ-AUTH-78).
func testSubmissionGates(t *testing.T, e *stepUpEnv, _ *hookMeta) {
	if err := e.st.Meta().InsertJMAPIdentity(context.Background(), store.JMAPIdentity{
		ID: "4711", PrincipalID: e.pid, Name: "Boss", Email: "boss@elsewhere.test",
	}); err != nil {
		t.Fatalf("InsertJMAPIdentity: %v", err)
	}
	b := e.signedIn(t, e.email)
	gated := []struct {
		method, path string
	}{
		{http.MethodPut, "/api/v1/identities/4711/submission"},
		{http.MethodPost, "/api/v1/identities/4711/submission/oauth/start?provider=google"},
	}
	for _, g := range gated {
		status, body := b.call(g.method, g.path, map[string]any{})
		if status != http.StatusForbidden || body["step_up_required"] != true {
			t.Fatalf("%s %s unelevated: %d %v", g.method, g.path, status, body)
		}
	}
	b.elevate()
	for _, g := range gated {
		status, body := b.call(g.method, g.path, map[string]any{})
		if body["step_up_required"] == true || status == http.StatusForbidden || status == http.StatusNotFound {
			t.Fatalf("%s %s elevated: %d %v", g.method, g.path, status, body)
		}
	}
}

// testDisplayNameLimit: create and patch bound the display name.
func testDisplayNameLimit(t *testing.T, e *stepUpEnv, _ *hookMeta) {
	cli := e.adminKey(t, e.pid, "cli", `["admin"]`, false)
	send := func(method, path string, body any) int {
		res, _ := e.browser(t).raw(method, path, body, cli)
		return res.StatusCode
	}
	long, fits := strings.Repeat("é", 257), strings.Repeat("é", 256)
	if got := send(http.MethodPatch, principalPath(e.pid), map[string]any{"display_name": long}); got != http.StatusBadRequest {
		t.Fatalf("patch with 257 characters: %d", got)
	}
	if got := send(http.MethodPatch, principalPath(e.pid), map[string]any{"display_name": fits}); got != http.StatusOK {
		t.Fatalf("patch with 256 characters: %d", got)
	}
	create := map[string]any{"email": "long@stepup.example.test", "password": stepUpPassword, "display_name": long}
	if got := send(http.MethodPost, "/api/v1/principals", create); got != http.StatusBadRequest {
		t.Fatalf("create with 257 characters: %d", got)
	}
	if _, err := e.st.Meta().GetPrincipalByEmail(context.Background(), "long@stepup.example.test"); err == nil {
		t.Fatal("the refused create left an account")
	}
	create["display_name"] = fits
	if got := send(http.MethodPost, "/api/v1/principals", create); got != http.StatusCreated {
		t.Fatalf("create with 256 characters: %d", got)
	}
}
