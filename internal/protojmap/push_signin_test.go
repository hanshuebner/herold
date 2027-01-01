package protojmap_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// endingStore ends the account's sign-ins right after the next read of the
// account row, which is the one the request is authenticated by.
type endingStore struct {
	store.Store
	m *endingMeta
}

func (s endingStore) Meta() store.Metadata { return s.m }

type endingMeta struct {
	store.Metadata
	armed atomic.Bool
}

func (m *endingMeta) GetPrincipalByID(ctx context.Context, pid store.PrincipalID) (store.Principal, error) {
	p, err := m.Metadata.GetPrincipalByID(ctx, pid)
	if err == nil && m.armed.CompareAndSwap(true, false) {
		changed := p
		changed.PasswordHash = "changed"
		err = m.Metadata.UpdatePrincipal(ctx, changed)
	}
	return p, err
}

// An event source whose account's sign-ins end between the authentication
// and the start of the stream ends too (re #642).
func TestEventSource_SignInEndsDuringAuthentication(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	inner, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "store.db"), nil, clk)
	if err != nil {
		t.Fatalf("storesqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = inner.Close() })
	st := endingStore{inner, &endingMeta{Metadata: inner.Meta()}}
	if err := st.Meta().InsertDomain(ctx, store.Domain{Name: "example.com", IsLocal: true}); err != nil {
		t.Fatalf("seed domain: %v", err)
	}
	dir := directory.New(st.Meta(), nil, clk, nil)
	pid, err := dir.CreatePrincipal(ctx, "alice@example.com", "correct-horse-battery-staple-1")
	if err != nil {
		t.Fatalf("create principal: %v", err)
	}
	key, _, err := createAPIKey(ctx, st, pid)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	srv := protojmap.NewServer(st, dir, nil, nil, clk, protojmap.Options{PushPingInterval: time.Minute})
	httpd := httptest.NewServer(srv.Handler())
	t.Cleanup(httpd.Close)

	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet,
		httpd.URL+"/jmap/eventsource?types=*&closeafter=no", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	st.m.armed.Store(true)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d", res.StatusCode)
	}
	if _, err := io.ReadAll(res.Body); err != nil {
		t.Fatalf("the stream stays open: %v", err)
	}
	if st.m.armed.Load() {
		t.Fatal("the sign-ins never ended")
	}
}
