package apikey

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// EndSignIns ends every way of being signed in as pid: web sessions and
// their elevations, OAuth2 refresh tokens, and all API keys, device and
// access tokens among them. It runs when the account gains the admin role,
// so that nothing made for it before carries the role (re #634).
func EndSignIns(ctx context.Context, meta store.Metadata, now time.Time, pid store.PrincipalID) error {
	gone := func(err error) bool { return err == nil || errors.Is(err, store.ErrNotFound) }
	sessions, err := meta.ListSessionsByPrincipal(ctx, pid, now.UnixMicro())
	if err != nil {
		return fmt.Errorf("apikey: list sessions: %w", err)
	}
	for _, s := range sessions {
		if err := meta.DeleteSession(ctx, s.SessionID); !gone(err) {
			return fmt.Errorf("apikey: end session: %w", err)
		}
		if err := meta.DeleteElevation(ctx, s.SessionID); !gone(err) {
			return fmt.Errorf("apikey: end elevation: %w", err)
		}
	}
	tokens, err := meta.ListOAuthRefreshTokensByPrincipal(ctx, pid)
	if err != nil {
		return fmt.Errorf("apikey: list refresh tokens: %w", err)
	}
	for _, t := range tokens {
		if _, err := meta.RevokeOAuthRefreshTokenFamily(ctx, t.FamilyID, now); !gone(err) {
			return fmt.Errorf("apikey: revoke refresh token: %w", err)
		}
	}
	keys, err := meta.ListAPIKeysByPrincipal(ctx, pid)
	if err != nil {
		return fmt.Errorf("apikey: list keys: %w", err)
	}
	for _, k := range keys {
		if err := meta.DeleteAPIKey(ctx, k.ID); !gone(err) {
			return fmt.Errorf("apikey: delete key: %w", err)
		}
	}
	return nil
}
