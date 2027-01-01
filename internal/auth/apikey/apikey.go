// Package apikey signs a caller in with a Bearer key: operator-issued API
// keys, device tokens, OAuth2 access tokens and the one-time keys of
// bootstrap and recovery all are rows of the same table, and every surface
// that accepts one calls Authenticate (re #637).
package apikey

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hanshuebner/herold/internal/adminreach"
	"github.com/hanshuebner/herold/internal/store"
)

// Prefix starts every plaintext key.
const Prefix = "hk_"

// ErrRefused is the one answer for a key that does not sign in: unknown,
// expired, consumed, or of an account that cannot sign in.
var ErrRefused = errors.New("apikey: refused")

// Hash returns the stored form of a plaintext key.
func Hash(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// Authenticate returns the account and key that token signs in at now, and
// records the use. A one-time key is deleted by the step that consumes it,
// so a consumed one is unknown here. Errors other than ErrRefused are store
// failures.
func Authenticate(ctx context.Context, meta store.Metadata, now time.Time, token string) (store.Principal, store.APIKey, error) {
	refuse := func(err error) (store.Principal, store.APIKey, error) {
		if err == nil || errors.Is(err, store.ErrNotFound) {
			err = ErrRefused
		}
		return store.Principal{}, store.APIKey{}, err
	}
	if !strings.HasPrefix(token, Prefix) {
		return refuse(nil)
	}
	hashed := Hash(token)
	key, err := meta.GetAPIKeyByHash(ctx, hashed)
	if err != nil {
		return refuse(err)
	}
	// Guards against a backend that matches by prefix.
	if subtle.ConstantTimeCompare([]byte(key.Hash), []byte(hashed)) != 1 {
		return refuse(nil)
	}
	// A zero ExpiresAt means the key ends only when it is revoked.
	if !key.ExpiresAt.IsZero() && !now.Before(key.ExpiresAt) {
		return refuse(nil)
	}
	p, err := meta.GetPrincipalByID(ctx, key.PrincipalID)
	if err != nil {
		return refuse(err)
	}
	// Disabled accounts and sub-accounts sign in with no credential
	// (REQ-SUBACCT-02).
	if !p.IsAuthenticatable() {
		return refuse(nil)
	}
	// A key a domain operator made for the account lasts while that
	// operator reaches it; one that no longer does ends here (re #634).
	if key.CreatedBy != 0 {
		ok, err := makerReaches(ctx, meta, now, key.CreatedBy, p.ID)
		if err != nil {
			return refuse(err)
		}
		if !ok {
			if err := meta.DeleteAPIKey(ctx, key.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return refuse(err)
			}
			return refuse(nil)
		}
	}
	if err := meta.TouchAPIKey(ctx, key.ID, now); err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Principal{}, store.APIKey{}, fmt.Errorf("apikey: record use: %w", err)
	}
	return p, key, nil
}

// Live reports whether the key id of account pid still signs in at now.
func Live(ctx context.Context, meta store.Metadata, now time.Time, id store.APIKeyID, pid store.PrincipalID) bool {
	key, err := meta.GetAPIKeyByID(ctx, id)
	if err != nil || key.PrincipalID != pid || (!key.ExpiresAt.IsZero() && !now.Before(key.ExpiresAt)) {
		return false
	}
	if key.CreatedBy != 0 {
		ok, err := makerReaches(ctx, meta, now, key.CreatedBy, pid)
		return err == nil && ok
	}
	return true
}

func makerReaches(ctx context.Context, meta store.Metadata, now time.Time, maker, pid store.PrincipalID) (bool, error) {
	m, err := meta.GetPrincipalByID(ctx, maker)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return adminreach.New(ctx, meta, now, m).Account(ctx, pid)
}
