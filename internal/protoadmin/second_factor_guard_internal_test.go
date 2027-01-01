package protoadmin

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// TestGrantSessionElevation_StaleGeneration: a change of second factors
// between the check of a provider's answer and the grant withholds the
// elevation (REQ-AUTH-83).
func TestGrantSessionElevation_StaleGeneration(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewReal()
	st, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), nil, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := NewServer(st, nil, nil, nil, clk, Options{})

	stale := elevationSource{provider: "PocketID", generation: s.secondFactorGeneration()}
	s.secondFactorGen++
	_, granted, err := s.grantSessionElevation(ctx, "session", store.PrincipalID(1), stale)
	if err != nil || granted {
		t.Fatalf("granted = %v, err = %v, want no grant", granted, err)
	}
	if _, err := st.Meta().GetActiveElevation(ctx, "session", clk.Now().UnixMicro()); err == nil {
		t.Fatal("an elevation was stored")
	}
}
