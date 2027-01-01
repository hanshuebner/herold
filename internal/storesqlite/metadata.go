package storesqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/store"
)

// metadata implements store.Metadata against SQLite. All writes go
// through runTx, which takes the writer mutex and opens a BEGIN
// IMMEDIATE transaction so readers never race a half-applied state.
type metadata struct {
	s *Store
}

// SignIns implements store.Metadata.
func (m *metadata) SignIns() *store.SignIns { return &m.s.signIns }

// DescriptorEpochs implements store.DescriptorEpochSource.
func (m *metadata) DescriptorEpochs() *store.DescriptorEpochs { return &m.s.epochs }

// mapErr converts a SQLite driver error into the public sentinel
// vocabulary. Unknown errors are returned unchanged (wrapped by callers
// with fmt.Errorf("...: %w", err)).
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return store.ErrNotFound
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE,
			sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return store.ErrConflict
		}
	}
	return err
}

// usMicros converts t to Unix microseconds. Zero time -> 0.
func usMicros(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMicro()
}

// fromMicros converts a stored Unix-micros value to UTC time. 0 -> zero
// time.
func fromMicros(us int64) time.Time {
	if us == 0 {
		return time.Time{}
	}
	return time.UnixMicro(us).UTC()
}

// boolToInt64 maps a Go bool to the {0,1} encoding the SQLite schema
// uses for boolean-shaped columns (no native BOOL type in modernc).
func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// runTx begins a BEGIN IMMEDIATE transaction with the writer mutex held,
// runs fn, and commits or rolls back. The write lock is acquired at BEGIN
// time (via the _txlock=immediate DSN parameter), so busy_timeout governs
// contention and the deferred-upgrade SQLITE_BUSY path is never reached.
// The writer mutex additionally prevents BUSY-retry churn when multiple
// runTx callers compete: only one races for the write lock at a time.
func (m *metadata) runTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	m.s.writerMu.Lock()
	defer m.s.writerMu.Unlock()
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storesqlite: begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storesqlite: commit: %w", err)
	}
	return nil
}

// -- principals -------------------------------------------------------

func (m *metadata) InsertPrincipal(ctx context.Context, p store.Principal) (store.Principal, error) {
	now := m.s.clock.Now().UTC()
	var id int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var telemetry *int64
		if p.ClientlogTelemetryEnabled != nil {
			v := boolToInt(*p.ClientlogTelemetryEnabled)
			telemetry = &v
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO principals (kind, canonical_email, display_name, password_hash,
			  totp_secret, quota_bytes, flags, used_bytes, created_at_us, updated_at_us,
			  clientlog_telemetry_enabled, parent_principal_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
			int64(p.Kind), strings.ToLower(p.CanonicalEmail), p.DisplayName, p.PasswordHash,
			p.TOTPSecret, p.QuotaBytes, int64(p.Flags), usMicros(now), usMicros(now),
			nullable(telemetry), nullablePrincipalID(p.ParentPrincipalID))
		if err != nil {
			return fmt.Errorf("account %q: %w", strings.ToLower(p.CanonicalEmail), mapErr(err))
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.Principal{}, err
	}
	p.ID = store.PrincipalID(id)
	p.CreatedAt = now
	p.UpdatedAt = now
	p.SeenAddressesEnabled = true // default: enabled
	p.CanonicalEmail = strings.ToLower(p.CanonicalEmail)
	return p, nil
}

func (m *metadata) GetPrincipalByID(ctx context.Context, id store.PrincipalID) (store.Principal, error) {
	return m.selectPrincipal(ctx, `WHERE id = ?`, int64(id))
}

func (m *metadata) GetPrincipalByEmail(ctx context.Context, email string) (store.Principal, error) {
	return m.selectPrincipal(ctx, `WHERE canonical_email = ?`, strings.ToLower(email))
}

func (m *metadata) selectPrincipal(ctx context.Context, where string, args ...any) (store.Principal, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, kind, canonical_email, display_name, password_hash, totp_secret,
		       quota_bytes, flags, seen_addresses_enabled,
		       avatar_blob_hash, avatar_blob_size, xface_enabled,
		       clientlog_telemetry_enabled,
		       parent_principal_id,
		       created_at_us, updated_at_us
		  FROM principals `+where, args...)
	var p store.Principal
	var kind int64
	var flags int64
	var seenAddrEnabled int64
	var xfaceEnabled int64
	var avatarHash sql.NullString
	var telemetryEnabled sql.NullInt64
	var parentID sql.NullInt64
	var createdUs, updatedUs int64
	var totp []byte
	var id int64
	err := row.Scan(&id, &kind, &p.CanonicalEmail, &p.DisplayName, &p.PasswordHash,
		&totp, &p.QuotaBytes, &flags, &seenAddrEnabled,
		&avatarHash, &p.AvatarBlobSize, &xfaceEnabled,
		&telemetryEnabled,
		&parentID,
		&createdUs, &updatedUs)
	if err != nil {
		return store.Principal{}, mapErr(err)
	}
	p.ID = store.PrincipalID(id)
	p.Kind = store.PrincipalKind(kind)
	p.Flags = store.PrincipalFlags(flags)
	p.SeenAddressesEnabled = seenAddrEnabled != 0
	p.XFaceEnabled = xfaceEnabled != 0
	if avatarHash.Valid {
		p.AvatarBlobHash = avatarHash.String
	}
	if telemetryEnabled.Valid {
		v := telemetryEnabled.Int64 != 0
		p.ClientlogTelemetryEnabled = &v
	}
	if parentID.Valid {
		p.ParentPrincipalID = store.PrincipalID(parentID.Int64)
	}
	p.CreatedAt = fromMicros(createdUs)
	p.UpdatedAt = fromMicros(updatedUs)
	if len(totp) > 0 {
		p.TOTPSecret = totp
	}
	return p, nil
}

// nullablePrincipalID returns nil for the zero PrincipalID (no parent) or
// the id as int64 otherwise, for binding into a nullable FK column.
func nullablePrincipalID(id store.PrincipalID) any {
	if id == 0 {
		return nil
	}
	return int64(id)
}

// quotaPrincipalID resolves the principal whose quota_bytes/used_bytes
// govern storage owned by pid: pid itself, unless pid is a sub-principal
// (REQ-SUBACCT-05), in which case its parent. Every used_bytes read or
// write in this file goes through this resolution so a sub-account's
// mail counts against its parent's quota rather than its own (the
// sub-principal's own quota_bytes/used_bytes columns are never touched).
func quotaPrincipalID(ctx context.Context, tx *sql.Tx, pid int64) (int64, error) {
	var parent sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT parent_principal_id FROM principals WHERE id = ?`, pid).Scan(&parent); err != nil {
		return 0, mapErr(err)
	}
	if parent.Valid {
		return parent.Int64, nil
	}
	return pid, nil
}

func (m *metadata) UpdatePrincipal(ctx context.Context, p store.Principal) error {
	defer m.s.epochs.BumpAccounts()
	ended := false
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var err error
		ended, err = m.endsSignIns(ctx, tx, p)
		if err != nil {
			return err
		}
		return m.updatePrincipalTx(ctx, tx, p)
	})
	if err == nil && ended {
		m.s.signIns.End(p.ID)
	}
	return err
}

// endsSignIns reports whether writing p ends the account's sign-ins.
func (m *metadata) endsSignIns(ctx context.Context, tx *sql.Tx, p store.Principal) (bool, error) {
	var before store.Principal
	var flags int64
	err := tx.QueryRowContext(ctx,
		`SELECT password_hash, flags FROM principals WHERE id = ?`,
		int64(p.ID)).Scan(&before.PasswordHash, &flags)
	if err != nil {
		return false, mapErr(err)
	}
	before.Flags = store.PrincipalFlags(flags)
	return store.EndsSignIns(before, p), nil
}

func (m *metadata) updatePrincipalTx(ctx context.Context, tx *sql.Tx, p store.Principal) error {
	if p.Kind == store.PrincipalKindSubAccount && (p.PasswordHash != "" || len(p.TOTPSecret) > 0) {
		return fmt.Errorf(
			"storesqlite: sub-principal cannot carry a credential: %w", store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	var avatarHash any
	if p.AvatarBlobHash != "" {
		avatarHash = p.AvatarBlobHash
	}
	var telemetry *int64
	if p.ClientlogTelemetryEnabled != nil {
		v := boolToInt(*p.ClientlogTelemetryEnabled)
		telemetry = &v
	}
	if p.Flags&store.SuperAdminMask != store.SuperAdminFlags {
		if err := keepASuperAdmin(ctx, tx, p.ID); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE principals
		   SET kind = ?, canonical_email = ?, display_name = ?, password_hash = ?,
		       totp_secret = ?, quota_bytes = ?, flags = ? | (flags & ?),
		       seen_addresses_enabled = ?,
		       avatar_blob_hash = ?, avatar_blob_size = ?, xface_enabled = ?,
		       clientlog_telemetry_enabled = ?,
		       updated_at_us = ?
		 WHERE id = ?`,
		int64(p.Kind), strings.ToLower(p.CanonicalEmail), p.DisplayName, p.PasswordHash,
		p.TOTPSecret, p.QuotaBytes, int64(p.Flags), int64(store.PrincipalFlagOperatorAccess), boolToInt(p.SeenAddressesEnabled),
		avatarHash, p.AvatarBlobSize, boolToInt(p.XFaceEnabled),
		nullable(telemetry),
		usMicros(now), int64(p.ID))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// -- sub-principals (REQ-SUBACCT-01..06) -------------------------------

func (m *metadata) InsertSubPrincipal(ctx context.Context, parentID store.PrincipalID, p store.Principal) (store.Principal, error) {
	defer m.s.epochs.BumpAccounts()
	if p.PasswordHash != "" || len(p.TOTPSecret) > 0 {
		return store.Principal{}, fmt.Errorf(
			"storesqlite: sub-principal cannot carry a credential: %w", store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	var id int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var parentKind int64
		var parentOfParent sql.NullInt64
		if err := tx.QueryRowContext(ctx,
			`SELECT kind, parent_principal_id FROM principals WHERE id = ?`,
			int64(parentID)).Scan(&parentKind, &parentOfParent); err != nil {
			return mapErr(err)
		}
		if store.PrincipalKind(parentKind) != store.PrincipalKindUser {
			return fmt.Errorf(
				"storesqlite: sub-principal parent must be an individual principal: %w", store.ErrInvalidArgument)
		}
		if parentOfParent.Valid {
			return fmt.Errorf(
				"storesqlite: sub-principals cannot nest: %w", store.ErrInvalidArgument)
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO principals (kind, canonical_email, display_name, password_hash,
			  totp_secret, quota_bytes, flags, used_bytes, created_at_us, updated_at_us,
			  parent_principal_id)
			VALUES (?, ?, ?, '', NULL, 0, ?, 0, ?, ?, ?)`,
			int64(store.PrincipalKindSubAccount), strings.ToLower(p.CanonicalEmail), p.DisplayName,
			int64(p.Flags), usMicros(now), usMicros(now), int64(parentID))
		if err != nil {
			return fmt.Errorf("sub-account %q: %w", strings.ToLower(p.CanonicalEmail), mapErr(err))
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.Principal{}, err
	}
	p.ID = store.PrincipalID(id)
	p.Kind = store.PrincipalKindSubAccount
	p.ParentPrincipalID = parentID
	p.PasswordHash = ""
	p.TOTPSecret = nil
	p.QuotaBytes = 0
	p.CreatedAt = now
	p.UpdatedAt = now
	p.SeenAddressesEnabled = true
	p.CanonicalEmail = strings.ToLower(p.CanonicalEmail)
	return p, nil
}

func (m *metadata) ListSubPrincipals(ctx context.Context, parentID store.PrincipalID) ([]store.Principal, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, kind, canonical_email, display_name, password_hash, totp_secret,
		       quota_bytes, flags, created_at_us, updated_at_us
		  FROM principals WHERE parent_principal_id = ? ORDER BY id ASC`,
		int64(parentID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Principal
	for rows.Next() {
		var p store.Principal
		var kind int64
		var flags int64
		var createdUs, updatedUs int64
		var totp []byte
		var id int64
		if err := rows.Scan(&id, &kind, &p.CanonicalEmail, &p.DisplayName, &p.PasswordHash,
			&totp, &p.QuotaBytes, &flags, &createdUs, &updatedUs); err != nil {
			return nil, mapErr(err)
		}
		p.ID = store.PrincipalID(id)
		p.Kind = store.PrincipalKind(kind)
		p.Flags = store.PrincipalFlags(flags)
		p.ParentPrincipalID = parentID
		p.CreatedAt = fromMicros(createdUs)
		p.UpdatedAt = fromMicros(updatedUs)
		if len(totp) > 0 {
			p.TOTPSecret = totp
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *metadata) GetSubPrincipalParent(ctx context.Context, subID store.PrincipalID) (store.Principal, error) {
	sub, err := m.GetPrincipalByID(ctx, subID)
	if err != nil {
		return store.Principal{}, err
	}
	if sub.Kind != store.PrincipalKindSubAccount || sub.ParentPrincipalID == 0 {
		return store.Principal{}, store.ErrNotFound
	}
	return m.GetPrincipalByID(ctx, sub.ParentPrincipalID)
}

// -- domains ----------------------------------------------------------

func (m *metadata) InsertDomain(ctx context.Context, d store.Domain) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO domains (name, is_local, created_at_us) VALUES (?, ?, ?)`,
			strings.ToLower(d.Name), boolToInt(d.IsLocal), usMicros(now))
		if err != nil {
			return fmt.Errorf("domain %q: %w", strings.ToLower(d.Name), mapErr(err))
		}
		return nil
	})
}

func (m *metadata) GetDomain(ctx context.Context, name string) (store.Domain, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT name, is_local, created_at_us FROM domains WHERE name = ?`,
		strings.ToLower(name))
	var d store.Domain
	var isLocal int64
	var createdUs int64
	err := row.Scan(&d.Name, &isLocal, &createdUs)
	if err != nil {
		return store.Domain{}, mapErr(err)
	}
	d.IsLocal = isLocal != 0
	d.CreatedAt = fromMicros(createdUs)
	return d, nil
}

func (m *metadata) ListLocalDomains(ctx context.Context) ([]store.Domain, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT name, is_local, created_at_us FROM domains
		 WHERE is_local = 1 ORDER BY name`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Domain
	for rows.Next() {
		var d store.Domain
		var isLocal int64
		var createdUs int64
		if err := rows.Scan(&d.Name, &isLocal, &createdUs); err != nil {
			return nil, mapErr(err)
		}
		d.IsLocal = isLocal != 0
		d.CreatedAt = fromMicros(createdUs)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (m *metadata) DeleteDomain(ctx context.Context, name string) (int, error) {
	dom := strings.ToLower(name)
	var removed int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM domains WHERE name = ?`, dom)
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		res, err = tx.ExecContext(ctx, `DELETE FROM aliases WHERE domain = ?`, dom)
		if err != nil {
			return mapErr(err)
		}
		if removed, err = res.RowsAffected(); err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		// The rights for the domain, the rules that confer them and its
		// signing keys end with it.
		for _, q := range []string{
			`DELETE FROM grants WHERE resource_kind = 'domain' AND lower(resource_id) = ?`,
			`DELETE FROM oidc_claim_mapping_rules WHERE resource_kind = 'domain' AND lower(resource_id) = ?`,
			`DELETE FROM dkim_keys WHERE lower(domain) = ?`,
		} {
			if _, err := tx.ExecContext(ctx, q, dom); err != nil {
				return mapErr(err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int(removed), nil
}

// GetCanonicalEmails implements store.Metadata.
func (m *metadata) GetCanonicalEmails(ctx context.Context, ids []store.PrincipalID) (map[store.PrincipalID]string, error) {
	out := make(map[store.PrincipalID]string, len(ids))
	// Batched to stay below SQLite's bound-parameter limit.
	const batch = 500
	for start := 0; start < len(ids); start += batch {
		chunk := ids[start:min(start+batch, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = int64(id)
		}
		rows, err := m.s.db.QueryContext(ctx, `SELECT id, canonical_email FROM principals WHERE id IN (?`+
			strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, mapErr(err)
		}
		for rows.Next() {
			var id int64
			var email string
			if err := rows.Scan(&id, &email); err != nil {
				_ = rows.Close()
				return nil, mapErr(err)
			}
			out[store.PrincipalID(id)] = email
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, mapErr(err)
		}
		if err := rows.Close(); err != nil {
			return nil, mapErr(err)
		}
	}
	return out, nil
}

// -- aliases ----------------------------------------------------------

func (m *metadata) InsertAlias(ctx context.Context, a store.Alias) (store.Alias, error) {
	// Exactly one of TargetPrincipal / TargetAddress (re #181). The
	// schema's CHECK constraint enforces this too (defence in depth for
	// direct-SQL access), but a store-level check gives callers a clear
	// ErrInvalidArgument instead of a generic constraint-violation error.
	hasPrincipal := a.TargetPrincipal != 0
	hasAddress := strings.TrimSpace(a.TargetAddress) != ""
	if hasPrincipal == hasAddress {
		return store.Alias{}, fmt.Errorf("%w: alias must set exactly one of target_principal / target_address", store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	var id int64
	var expiresUs *int64
	if a.ExpiresAt != nil {
		x := usMicros(*a.ExpiresAt)
		expiresUs = &x
	}
	var targetPrincipal *int64
	var targetAddress *string
	if hasPrincipal {
		v := int64(a.TargetPrincipal)
		targetPrincipal = &v
	} else {
		v := strings.ToLower(strings.TrimSpace(a.TargetAddress))
		targetAddress = &v
	}
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO aliases (local_part, domain, target_principal, target_address, expires_at_us, created_at_us)
			VALUES (?, ?, ?, ?, ?, ?)`,
			strings.ToLower(a.LocalPart), strings.ToLower(a.Domain),
			nullable(targetPrincipal), nullStringPtr(targetAddress), nullable(expiresUs), usMicros(now))
		if err != nil {
			return fmt.Errorf("alias %s@%s: %w", strings.ToLower(a.LocalPart), strings.ToLower(a.Domain), mapErr(err))
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.Alias{}, err
	}
	a.ID = store.AliasID(id)
	a.LocalPart = strings.ToLower(a.LocalPart)
	a.Domain = strings.ToLower(a.Domain)
	if hasAddress {
		a.TargetAddress = *targetAddress
	}
	a.CreatedAt = now
	return a, nil
}

func (m *metadata) ResolveAlias(ctx context.Context, localPart, domain string) (store.PrincipalID, error) {
	lp := strings.ToLower(localPart)
	dom := strings.ToLower(domain)
	now := m.s.clock.Now().UnixMicro()
	var target sql.NullInt64
	err := m.s.db.QueryRowContext(ctx, `
		SELECT target_principal FROM aliases
		 WHERE local_part = ? AND domain = ? AND target_principal IS NOT NULL
		   AND (expires_at_us IS NULL OR expires_at_us > ?)`,
		lp, dom, now).Scan(&target)
	if err == nil {
		return store.PrincipalID(target.Int64), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, mapErr(err)
	}
	// Canonical-address fallback: localPart@domain matches a principal's
	// canonical email.
	var pid int64
	err = m.s.db.QueryRowContext(ctx, `
		SELECT id FROM principals WHERE canonical_email = ?`,
		lp+"@"+dom).Scan(&pid)
	if err != nil {
		return 0, mapErr(err)
	}
	return store.PrincipalID(pid), nil
}

// ResolveAliasExternalTarget looks up localPart@domain among alias rows
// whose target is an external address (re #181). See the store.Metadata
// doc comment for the ErrNotFound / ResolveAlias interplay.
func (m *metadata) ResolveAliasExternalTarget(ctx context.Context, localPart, domain string) (string, error) {
	lp := strings.ToLower(localPart)
	dom := strings.ToLower(domain)
	now := m.s.clock.Now().UnixMicro()
	var target string
	err := m.s.db.QueryRowContext(ctx, `
		SELECT target_address FROM aliases
		 WHERE local_part = ? AND domain = ? AND target_address IS NOT NULL
		   AND (expires_at_us IS NULL OR expires_at_us > ?)`,
		lp, dom, now).Scan(&target)
	if err != nil {
		return "", mapErr(err)
	}
	return target, nil
}

func (m *metadata) ListAliases(ctx context.Context, domain string) ([]store.Alias, error) {
	dom := strings.ToLower(strings.TrimSpace(domain))
	var (
		rows *sql.Rows
		err  error
	)
	if dom == "" {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT id, local_part, domain, target_principal, target_address, expires_at_us, created_at_us
			  FROM aliases ORDER BY domain, local_part`)
	} else {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT id, local_part, domain, target_principal, target_address, expires_at_us, created_at_us
			  FROM aliases WHERE domain = ? ORDER BY local_part`, dom)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.Alias, 0)
	for rows.Next() {
		var a store.Alias
		var id int64
		var target sql.NullInt64
		var targetAddr sql.NullString
		var expires sql.NullInt64
		var createdUs int64
		if err := rows.Scan(&id, &a.LocalPart, &a.Domain, &target, &targetAddr, &expires, &createdUs); err != nil {
			return nil, mapErr(err)
		}
		a.ID = store.AliasID(id)
		if target.Valid {
			a.TargetPrincipal = store.PrincipalID(target.Int64)
		}
		if targetAddr.Valid {
			a.TargetAddress = targetAddr.String
		}
		if expires.Valid && expires.Int64 != 0 {
			t := fromMicros(expires.Int64)
			a.ExpiresAt = &t
		}
		a.CreatedAt = fromMicros(createdUs)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *metadata) UpdateAlias(ctx context.Context, a store.Alias) (store.Alias, error) {
	hasPrincipal := a.TargetPrincipal != 0
	address := strings.ToLower(strings.TrimSpace(a.TargetAddress))
	if hasPrincipal == (address != "") {
		return store.Alias{}, fmt.Errorf("%w: alias must set exactly one of target_principal / target_address", store.ErrInvalidArgument)
	}
	var targetPrincipal, expiresUs *int64
	var targetAddress *string
	if hasPrincipal {
		v := int64(a.TargetPrincipal)
		targetPrincipal = &v
	} else {
		targetAddress = &address
	}
	if a.ExpiresAt != nil {
		x := usMicros(*a.ExpiresAt)
		expiresUs = &x
	}
	var createdUs int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		return mapErr(tx.QueryRowContext(ctx, `
			UPDATE aliases SET target_principal = ?, target_address = ?, expires_at_us = ?
			 WHERE id = ? RETURNING local_part, domain, created_at_us`,
			nullable(targetPrincipal), nullStringPtr(targetAddress), nullable(expiresUs), int64(a.ID)).Scan(&a.LocalPart, &a.Domain, &createdUs))
	})
	if err != nil {
		return store.Alias{}, fmt.Errorf("alias %d: %w", a.ID, err)
	}
	a.TargetAddress = address
	a.CreatedAt = fromMicros(createdUs)
	return a, nil
}

func (m *metadata) DeleteAlias(ctx context.Context, id store.AliasID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM aliases WHERE id = ?`, int64(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) RetargetAliasesByAddress(ctx context.Context, localPart, domain string, newTargetPrincipal store.PrincipalID) error {
	lp := strings.ToLower(strings.TrimSpace(localPart))
	dom := strings.ToLower(strings.TrimSpace(domain))
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE aliases SET target_principal = ?
			 WHERE local_part = ? AND domain = ? AND target_principal IS NOT NULL`,
			int64(newTargetPrincipal), lp, dom)
		if err != nil {
			return mapErr(err)
		}
		return nil
	})
}

// -- OIDC -------------------------------------------------------------

func (m *metadata) InsertOIDCProvider(ctx context.Context, p store.OIDCProvider) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO oidc_providers (name, issuer_url, client_id, client_secret_ref,
			  scopes_csv, auto_provision, auto_provision_domain, authz_trusted,
			  second_factor, second_factor_amr, created_at_us)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			p.Name, p.IssuerURL, p.ClientID, p.ClientSecretRef,
			strings.Join(p.Scopes, ","), boolToInt(p.AutoProvision), p.AutoProvisionDomain,
			boolToInt(p.AuthzTrusted), boolToInt(p.SecondFactor),
			strings.Join(p.SecondFactorAMR, ","), usMicros(now))
		if err != nil {
			return fmt.Errorf("OIDC provider %q: %w", p.Name, mapErr(err))
		}
		return nil
	})
}

func (m *metadata) GetOIDCProvider(ctx context.Context, name string) (store.OIDCProvider, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT name, issuer_url, client_id, client_secret_ref, scopes_csv,
		       auto_provision, auto_provision_domain, authz_trusted,
		       second_factor, second_factor_amr, created_at_us
		  FROM oidc_providers WHERE name = ?`, name)
	var p store.OIDCProvider
	var scopes, amr string
	var auto, authzTrusted, secondFactor int64
	var createdUs int64
	err := row.Scan(&p.Name, &p.IssuerURL, &p.ClientID, &p.ClientSecretRef,
		&scopes, &auto, &p.AutoProvisionDomain, &authzTrusted,
		&secondFactor, &amr, &createdUs)
	if err != nil {
		return store.OIDCProvider{}, mapErr(err)
	}
	if scopes != "" {
		p.Scopes = strings.Split(scopes, ",")
	}
	p.AutoProvision = auto != 0
	p.AuthzTrusted = authzTrusted != 0
	p.SecondFactor = secondFactor != 0
	if amr != "" {
		p.SecondFactorAMR = strings.Split(amr, ",")
	}
	p.CreatedAt = fromMicros(createdUs)
	return p, nil
}

func (m *metadata) LinkOIDC(ctx context.Context, link store.OIDCLink) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO oidc_links (principal_id, provider_name, subject,
			  email_at_provider, linked_at_us)
			VALUES (?, ?, ?, ?, ?)`,
			int64(link.PrincipalID), link.ProviderName, link.Subject,
			link.EmailAtProvider, usMicros(now))
		if err != nil {
			return fmt.Errorf("OIDC link account %d provider %q subject %q: %w", link.PrincipalID, link.ProviderName, link.Subject, mapErr(err))
		}
		return nil
	})
}

func (m *metadata) LookupOIDCLink(ctx context.Context, provider, subject string) (store.OIDCLink, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT principal_id, provider_name, subject, email_at_provider, linked_at_us
		  FROM oidc_links WHERE provider_name = ? AND subject = ?`, provider, subject)
	var l store.OIDCLink
	var pid int64
	var linkedUs int64
	err := row.Scan(&pid, &l.ProviderName, &l.Subject, &l.EmailAtProvider, &linkedUs)
	if err != nil {
		return store.OIDCLink{}, mapErr(err)
	}
	l.PrincipalID = store.PrincipalID(pid)
	l.LinkedAt = fromMicros(linkedUs)
	return l, nil
}

// -- API keys ---------------------------------------------------------

func (m *metadata) InsertAPIKey(ctx context.Context, k store.APIKey) (store.APIKey, error) {
	now := m.s.clock.Now().UTC()
	var id int64
	scope := k.ScopeJSON
	if scope == "" {
		// Defence in depth: a caller that forgets to set ScopeJSON
		// gets the legacy-row backfill value ['admin']; protoadmin's
		// REST handler validates the input before reaching here, so
		// this path only fires on direct test fixtures that haven't
		// been updated.
		scope = `["admin"]`
	}
	addrJSON := encodeStringSliceJSON(k.AllowedFromAddresses)
	domJSON := encodeStringSliceJSON(k.AllowedFromDomains)
	oneShot := boolToInt(k.OneShot)
	var expiresUs any
	if !k.ExpiresAt.IsZero() {
		expiresUs = usMicros(k.ExpiresAt)
	}
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		if err := issuerExists(ctx, tx, k); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO api_keys (principal_id, hash, name, created_at_us, last_used_at_us,
			                      scope_json, allowed_from_addresses_json, allowed_from_domains_json,
			                      one_shot, expires_at_us, created_by)
			VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)`,
			int64(k.PrincipalID), k.Hash, k.Name, usMicros(now), scope, addrJSON, domJSON, oneShot, expiresUs, int64(k.CreatedBy))
		if err != nil {
			return fmt.Errorf("API key %q: %w", k.Name, mapErr(err))
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		return nil
	})
	if err != nil {
		return store.APIKey{}, err
	}
	k.ID = store.APIKeyID(id)
	k.CreatedAt = now
	k.ScopeJSON = scope
	return k, nil
}

func (m *metadata) GetAPIKeyByHash(ctx context.Context, hash string) (store.APIKey, error) {
	return m.getAPIKey(ctx, "hash", hash)
}

func (m *metadata) GetAPIKeyByID(ctx context.Context, id store.APIKeyID) (store.APIKey, error) {
	return m.getAPIKey(ctx, "id", int64(id))
}

// getAPIKey reads the row whose column, a fixed name, equals value.
func (m *metadata) getAPIKey(ctx context.Context, column string, value any) (store.APIKey, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, principal_id, hash, name, created_at_us, last_used_at_us,
		       scope_json, allowed_from_addresses_json, allowed_from_domains_json,
		       one_shot, expires_at_us, created_by
		  FROM api_keys WHERE `+column+` = ?`, value)
	var k store.APIKey
	var id, pid int64
	var createdUs, lastUs int64
	var addrJSON, domJSON string
	var oneShotInt, createdBy int64
	var expiresUs sql.NullInt64
	err := row.Scan(&id, &pid, &k.Hash, &k.Name, &createdUs, &lastUs,
		&k.ScopeJSON, &addrJSON, &domJSON, &oneShotInt, &expiresUs, &createdBy)
	if err != nil {
		return store.APIKey{}, mapErr(err)
	}
	k.ID = store.APIKeyID(id)
	k.PrincipalID = store.PrincipalID(pid)
	k.CreatedAt = fromMicros(createdUs)
	k.LastUsedAt = fromMicros(lastUs)
	k.AllowedFromAddresses = decodeStringSliceJSON(addrJSON)
	k.AllowedFromDomains = decodeStringSliceJSON(domJSON)
	k.OneShot = oneShotInt != 0
	k.CreatedBy = store.PrincipalID(createdBy)
	if expiresUs.Valid {
		k.ExpiresAt = fromMicros(expiresUs.Int64)
	}
	return k, nil
}

func (m *metadata) TouchAPIKey(ctx context.Context, id store.APIKeyID, at time.Time) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE api_keys SET last_used_at_us = ? WHERE id = ?`,
			usMicros(at), int64(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) ListAPIKeysByPrincipal(ctx context.Context, pid store.PrincipalID) ([]store.APIKey, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, principal_id, hash, name, created_at_us, last_used_at_us,
		       scope_json, allowed_from_addresses_json, allowed_from_domains_json,
		       one_shot, expires_at_us, created_by
		  FROM api_keys WHERE principal_id = ? ORDER BY id`, int64(pid))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.APIKey, 0)
	for rows.Next() {
		var k store.APIKey
		var id, ownerID int64
		var createdUs, lastUs int64
		var addrJSON, domJSON string
		var oneShotInt, createdBy int64
		var expiresUs sql.NullInt64
		if err := rows.Scan(&id, &ownerID, &k.Hash, &k.Name, &createdUs, &lastUs,
			&k.ScopeJSON, &addrJSON, &domJSON, &oneShotInt, &expiresUs, &createdBy); err != nil {
			return nil, mapErr(err)
		}
		k.ID = store.APIKeyID(id)
		k.PrincipalID = store.PrincipalID(ownerID)
		k.CreatedAt = fromMicros(createdUs)
		k.LastUsedAt = fromMicros(lastUs)
		k.AllowedFromAddresses = decodeStringSliceJSON(addrJSON)
		k.AllowedFromDomains = decodeStringSliceJSON(domJSON)
		k.OneShot = oneShotInt != 0
		k.CreatedBy = store.PrincipalID(createdBy)
		if expiresUs.Valid {
			k.ExpiresAt = fromMicros(expiresUs.Int64)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (m *metadata) DeleteOneShotAPIKeysByPrincipal(ctx context.Context, pid store.PrincipalID) (int64, error) {
	var n int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM api_keys WHERE principal_id = ? AND one_shot = 1`, int64(pid))
		if err != nil {
			return mapErr(err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		n = affected
		return nil
	})
	return n, err
}

func (m *metadata) DeleteAPIKey(ctx context.Context, id store.APIKeyID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM api_keys WHERE id = ?`, int64(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) ListOIDCLinksByPrincipal(ctx context.Context, pid store.PrincipalID) ([]store.OIDCLink, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT principal_id, provider_name, subject, email_at_provider, linked_at_us
		  FROM oidc_links WHERE principal_id = ? ORDER BY provider_name`, int64(pid))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.OIDCLink, 0)
	for rows.Next() {
		var l store.OIDCLink
		var ownerID int64
		var linkedUs int64
		if err := rows.Scan(&ownerID, &l.ProviderName, &l.Subject, &l.EmailAtProvider, &linkedUs); err != nil {
			return nil, mapErr(err)
		}
		l.PrincipalID = store.PrincipalID(ownerID)
		l.LinkedAt = fromMicros(linkedUs)
		out = append(out, l)
	}
	return out, rows.Err()
}

// -- mailboxes --------------------------------------------------------

func (m *metadata) InsertMailbox(ctx context.Context, mb store.Mailbox) (store.Mailbox, error) {
	now := m.s.clock.Now().UTC()
	if mb.UIDValidity == 0 {
		mb.UIDValidity = newUIDValidity(now, m.s.randReader)
	}
	if mb.Color != nil {
		if !validMailboxColor(*mb.Color) {
			return store.Mailbox{}, fmt.Errorf("color %q: %w", *mb.Color, store.ErrInvalidArgument)
		}
	}
	if mb.Disposition == "" {
		mb.Disposition = store.MailboxDispositionNone
	}
	if !store.ValidMailboxDisposition(mb.Disposition) {
		return store.Mailbox{}, fmt.Errorf("disposition %q: %w", mb.Disposition, store.ErrInvalidArgument)
	}
	var id int64
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var color any
		if mb.Color != nil {
			color = *mb.Color
		}
		var priority any
		if mb.Priority != nil {
			priority = int64(*mb.Priority)
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO mailboxes (principal_id, parent_id, name, attributes, uidvalidity,
			  uidnext, highest_modseq, created_at_us, updated_at_us, color_hex, sort_order,
			  disposition, priority)
			VALUES (?, ?, ?, ?, ?, 1, 0, ?, ?, ?, ?, ?, ?)`,
			int64(mb.PrincipalID), int64(mb.ParentID), mb.Name, int64(mb.Attributes),
			int64(mb.UIDValidity), usMicros(now), usMicros(now), color, int64(mb.SortOrder),
			string(mb.Disposition), priority)
		if err != nil {
			return fmt.Errorf("mailbox %q: %w", mb.Name, mapErr(err))
		}
		n, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		id = n
		_, err = tx.ExecContext(ctx, `
			INSERT INTO state_changes (principal_id, seq, entity_kind, entity_id,
			  parent_entity_id, op, produced_at_us)
			VALUES (?, (SELECT COALESCE(MAX(seq), 0)+1 FROM state_changes WHERE principal_id = ?), ?, ?, 0, ?, ?)`,
			int64(mb.PrincipalID), int64(mb.PrincipalID),
			string(store.EntityKindMailbox), id, int(store.ChangeOpCreated), usMicros(now))
		return mapErr(err)
	})
	if err != nil {
		return store.Mailbox{}, err
	}
	mb.ID = store.MailboxID(id)
	mb.UIDNext = 1
	mb.HighestModSeq = 0
	mb.CreatedAt = now
	mb.UpdatedAt = now
	return mb, nil
}

func (m *metadata) GetMailboxByID(ctx context.Context, id store.MailboxID) (store.Mailbox, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, principal_id, parent_id, name, attributes, uidvalidity, uidnext,
		       highest_modseq, created_at_us, updated_at_us, color_hex, sort_order,
		       disposition, priority
		  FROM mailboxes WHERE id = ?`, int64(id))
	return scanMailbox(row)
}

type rowLike interface {
	Scan(dest ...any) error
}

func scanMailbox(row rowLike) (store.Mailbox, error) {
	var mb store.Mailbox
	var id, pid, parent int64
	var attrs, uidv, uidn, hm int64
	var createdUs, updatedUs int64
	var color sql.NullString
	var sortOrder int64
	var disposition string
	var priority sql.NullInt64
	err := row.Scan(&id, &pid, &parent, &mb.Name, &attrs, &uidv, &uidn, &hm, &createdUs, &updatedUs,
		&color, &sortOrder, &disposition, &priority)
	if err != nil {
		return store.Mailbox{}, mapErr(err)
	}
	mb.ID = store.MailboxID(id)
	mb.PrincipalID = store.PrincipalID(pid)
	mb.ParentID = store.MailboxID(parent)
	mb.Attributes = store.MailboxAttributes(attrs)
	mb.UIDValidity = store.UIDValidity(uidv)
	mb.UIDNext = store.UID(uidn)
	mb.HighestModSeq = store.ModSeq(hm)
	mb.CreatedAt = fromMicros(createdUs)
	mb.UpdatedAt = fromMicros(updatedUs)
	mb.SortOrder = uint32(sortOrder)
	if color.Valid {
		v := color.String
		mb.Color = &v
	}
	mb.Disposition = store.MailboxDisposition(disposition)
	if priority.Valid {
		v := int(priority.Int64)
		mb.Priority = &v
	}
	return mb, nil
}

func (m *metadata) ListMailboxes(ctx context.Context, principalID store.PrincipalID) ([]store.Mailbox, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, principal_id, parent_id, name, attributes, uidvalidity, uidnext,
		       highest_modseq, created_at_us, updated_at_us, color_hex, sort_order,
		       disposition, priority
		  FROM mailboxes WHERE principal_id = ? ORDER BY name`, int64(principalID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Mailbox
	for rows.Next() {
		mb, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mb)
	}
	return out, rows.Err()
}

func (m *metadata) DeleteMailbox(ctx context.Context, id store.MailboxID) error {
	defer m.s.epochs.BumpAccounts()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		var curPriority sql.NullInt64
		err := tx.QueryRowContext(ctx,
			`SELECT principal_id, priority FROM mailboxes WHERE id = ?`, int64(id)).Scan(&pid, &curPriority)
		if err != nil {
			return mapErr(err)
		}
		qpid, err := quotaPrincipalID(ctx, tx, pid)
		if err != nil {
			return err
		}
		// Find messages whose ONLY membership is this mailbox — those
		// messages must have their blob refcounts decremented and their
		// messages rows removed.
		hashRows, err := tx.QueryContext(ctx, `
			SELECT m.blob_hash, m.size
			  FROM messages m
			  JOIN message_mailboxes mm ON mm.message_id = m.id
			 WHERE mm.mailbox_id = ?
			   AND (SELECT COUNT(*) FROM message_mailboxes mm2 WHERE mm2.message_id = m.id) = 1`,
			int64(id))
		if err != nil {
			return mapErr(err)
		}
		type blobInfo struct {
			hash string
			size int64
		}
		var soleBlobs []blobInfo
		for hashRows.Next() {
			var bi blobInfo
			if err := hashRows.Scan(&bi.hash, &bi.size); err != nil {
				hashRows.Close()
				return mapErr(err)
			}
			soleBlobs = append(soleBlobs, bi)
		}
		hashRows.Close()

		// For sole-membership messages: delete messages rows (message_mailboxes
		// rows cascade), decrement refcounts, and adjust principal used_bytes.
		for _, bi := range soleBlobs {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM messages
				 WHERE blob_hash = ?
				   AND id IN (SELECT message_id FROM message_mailboxes WHERE mailbox_id = ?)`,
				bi.hash, int64(id)); err != nil {
				return mapErr(err)
			}
			if err := decRef(ctx, tx, bi.hash, m.s.clock.Now()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE principals SET used_bytes = used_bytes - ?, updated_at_us = ? WHERE id = ?`,
				bi.size, usMicros(m.s.clock.Now()), qpid); err != nil {
				return mapErr(err)
			}
		}
		// For multi-membership messages: just remove the membership rows
		// for this mailbox (ON DELETE CASCADE on the FK would handle it, but
		// we want explicit control here for the used_bytes accounting above).
		memberRows, err := tx.QueryContext(ctx,
			`SELECT message_id FROM message_mailboxes WHERE mailbox_id = ?`, int64(id))
		if err != nil {
			return mapErr(err)
		}
		var memberMsgs []int64
		for memberRows.Next() {
			var mid int64
			if err := memberRows.Scan(&mid); err != nil {
				memberRows.Close()
				return mapErr(err)
			}
			memberMsgs = append(memberMsgs, mid)
		}
		memberRows.Close()
		if err := memberRows.Err(); err != nil {
			return mapErr(err)
		}
		for _, mid := range memberMsgs {
			if err := deleteMembershipTx(ctx, tx, m.s, m.s.clock.Now().UTC(), mid, int64(id), true); err != nil {
				return err
			}
		}
		// Now delete the mailbox itself.
		res, err := tx.ExecContext(ctx, `DELETE FROM mailboxes WHERE id = ?`, int64(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		now := m.s.clock.Now().UTC()
		if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindMailbox, uint64(id), 0, store.ChangeOpDestroyed, now); err != nil {
			return err
		}
		// A deleted ranked label leaves a gap in its principal's dense
		// priority sequence (issue #333, REQ-CAT-10); renumber the
		// survivors so ReorderMailboxPriority's dense invariant holds
		// after a destroy, not just after an insert or a move.
		if curPriority.Valid {
			others, err := rankedMailboxPriorities(ctx, tx, store.PrincipalID(pid), int64(id))
			if err != nil {
				return err
			}
			ids := make([]int64, len(others))
			oldOf := make(map[int64]*int64, len(others))
			for i, o := range others {
				ids[i] = o.id
				v := o.pri
				oldOf[o.id] = &v
			}
			if err := applyDenseMailboxPriorities(ctx, tx, store.PrincipalID(pid), ids, oldOf, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// -- messages ---------------------------------------------------------

// scanMessageRow scans the mailbox-independent message columns.
func scanMessageRow(row rowLike) (store.Message, error) {
	var msg store.Message
	var id, pid int64
	var idUs, rcvUs int64
	var blobSize int64
	var thread int64
	var envDateUs int64
	var pending int64
	var hasAttachment int64
	var bodyMetaComputed int64
	var failedImageCount int64
	var failedImageState string
	var retryableFailedImageCount int64
	var failedImageReason string
	var ingestSource string
	var snoozeWokeAtUs sql.NullInt64
	var snoozeWokeForUs sql.NullInt64
	err := row.Scan(&id, &pid, &msg.Blob.Hash, &blobSize, &idUs, &rcvUs,
		&msg.Size, &thread,
		&msg.Envelope.Subject, &msg.Envelope.From, &msg.Envelope.To,
		&msg.Envelope.Cc, &msg.Envelope.Bcc, &msg.Envelope.ReplyTo,
		&msg.Envelope.MessageID, &msg.Envelope.InReplyTo, &msg.Envelope.References, &envDateUs,
		&pending, &msg.Preview, &hasAttachment, &bodyMetaComputed,
		&failedImageCount, &failedImageState,
		&retryableFailedImageCount, &failedImageReason,
		&ingestSource, &msg.IngestSourceRef,
		&snoozeWokeAtUs, &snoozeWokeForUs)
	if err != nil {
		return store.Message{}, mapErr(err)
	}
	msg.ID = store.MessageID(id)
	msg.PrincipalID = store.PrincipalID(pid)
	msg.InternalDate = fromMicros(idUs)
	msg.ReceivedAt = fromMicros(rcvUs)
	msg.Blob.Size = blobSize
	msg.ThreadID = uint64(thread)
	msg.Envelope.Date = fromMicros(envDateUs)
	msg.InternalizePending = pending != 0
	msg.HasAttachment = hasAttachment != 0
	msg.BodyMetaComputed = bodyMetaComputed != 0
	msg.FailedImageCount = int(failedImageCount)
	msg.FailedImageState = failedImageState
	msg.RetryableFailedImageCount = int(retryableFailedImageCount)
	msg.FailedImageReason = failedImageReason
	msg.IngestSource = store.MessageIngestSource(ingestSource)
	if snoozeWokeAtUs.Valid {
		t := fromMicros(snoozeWokeAtUs.Int64)
		msg.SnoozeWokeAt = &t
	}
	if snoozeWokeForUs.Valid {
		t := fromMicros(snoozeWokeForUs.Int64)
		msg.SnoozeWokeFor = &t
	}
	return msg, nil
}

// scanMessageMailboxRow scans one message_mailboxes row.
func scanMessageMailboxRow(row rowLike) (store.MessageMailbox, error) {
	var mm store.MessageMailbox
	var mid, mbox, uid, modseq, flags int64
	var keywords string
	var snoozedUs sql.NullInt64
	var wakeMailboxID sql.NullInt64
	var receivedTo string
	err := row.Scan(&mid, &mbox, &uid, &modseq, &flags, &keywords, &snoozedUs, &wakeMailboxID, &receivedTo)
	if err != nil {
		return store.MessageMailbox{}, mapErr(err)
	}
	mm.MessageID = store.MessageID(mid)
	mm.MailboxID = store.MailboxID(mbox)
	mm.UID = store.UID(uid)
	mm.ModSeq = store.ModSeq(modseq)
	mm.Flags = store.MessageFlags(flags)
	if keywords != "" {
		mm.Keywords = strings.Split(keywords, ",")
	}
	if snoozedUs.Valid {
		t := fromMicros(snoozedUs.Int64)
		mm.SnoozedUntil = &t
	}
	if wakeMailboxID.Valid {
		w := store.MailboxID(wakeMailboxID.Int64)
		mm.WakeMailboxID = &w
	}
	mm.ReceivedTo = receivedTo
	return mm, nil
}

// loadMailboxes fetches all message_mailboxes rows for a message and
// populates the convenience fields on msg from the entry matching
// mailboxID (or the first entry when mailboxID == 0).
func (m *metadata) loadMailboxes(ctx context.Context, msg *store.Message, mailboxID store.MailboxID) error {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT message_id, mailbox_id, uid, modseq, flags, keywords_csv, snoozed_until_us, wake_mailbox_id, received_to
		  FROM message_mailboxes
		 WHERE message_id = ?
		 ORDER BY mailbox_id`,
		int64(msg.ID))
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		mm, err := scanMessageMailboxRow(rows)
		if err != nil {
			return err
		}
		msg.Mailboxes = append(msg.Mailboxes, mm)
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	// Populate convenience fields from the target mailbox entry or
	// the first entry (for single-mailbox or unscoped reads).
	for _, mm := range msg.Mailboxes {
		if mailboxID == 0 || mm.MailboxID == mailboxID {
			msg.MailboxID = mm.MailboxID
			msg.UID = mm.UID
			msg.ModSeq = mm.ModSeq
			msg.Flags = mm.Flags
			msg.Keywords = mm.Keywords
			msg.SnoozedUntil = mm.SnoozedUntil
			msg.ReceivedTo = mm.ReceivedTo
			break
		}
	}
	return nil
}

func (m *metadata) InsertMessage(ctx context.Context, msg store.Message, targets []store.MessageMailbox) (store.UID, store.ModSeq, error) {
	if len(targets) == 0 {
		return 0, 0, fmt.Errorf("storesqlite: InsertMessage: targets must not be empty")
	}
	now := m.s.clock.Now().UTC()
	var firstUID store.UID
	var firstModSeq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		_, uid, modseq, err := m.insertMessageTx(ctx, tx, msg, targets, now, false)
		if err != nil {
			return err
		}
		firstUID = uid
		firstModSeq = modseq
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	if msg.InternalizePending {
		m.s.fireInternalizeNotify()
	}
	return firstUID, firstModSeq, nil
}

// InsertMessages is the bulk path: one transaction wraps every item
// in items so the WAL fsync at COMMIT amortises across the batch. Per-
// item semantics match InsertMessage exactly (atomic per item, with
// quota/uidnext/modseq/state-change/blob-refcount bookkeeping). On any
// item-level failure the entire batch rolls back and the error is
// returned with no rows committed.
func (m *metadata) InsertMessages(ctx context.Context, items []store.InsertMessageItem, opts store.InsertMessagesOptions) ([]store.InsertMessageResult, error) {
	if len(items) == 0 {
		return nil, nil
	}
	for i, it := range items {
		if len(it.Targets) == 0 {
			return nil, fmt.Errorf("storesqlite: InsertMessages: item %d has no targets", i)
		}
	}
	now := m.s.clock.Now().UTC()
	results := make([]store.InsertMessageResult, len(items))
	anyPending := false
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		for i, it := range items {
			_, uid, modseq, err := m.insertMessageTx(ctx, tx, it.Message, it.Targets, now, opts.SkipThreading)
			if err != nil {
				return fmt.Errorf("storesqlite: InsertMessages item %d: %w", i, err)
			}
			results[i] = store.InsertMessageResult{UID: uid, ModSeq: modseq}
			if it.Message.InternalizePending {
				anyPending = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if anyPending {
		m.s.fireInternalizeNotify()
	}
	return results, nil
}

// RethreadPrincipal scans every message of pid in internal-date order
// and assigns thread_id from the principal's own message-id index. It
// runs in one transaction (skipped for a dry run); for a 200k-message
// principal the in-memory (env_message_id -> id) map is around 30 MB.
// See store.Metadata for the contract.
func (m *metadata) RethreadPrincipal(ctx context.Context, pid store.PrincipalID, opts store.RethreadOptions) (int, error) {
	type row struct {
		id        int64
		messageID string
		inReplyTo string
		refs      string
		subject   string
		threadID  int64
	}

	const selectQ = `
		SELECT id, env_message_id, env_in_reply_to, env_references, env_subject, thread_id
		  FROM messages
		 WHERE principal_id = ?
		 ORDER BY internal_date_us ASC, id ASC`

	rs, err := m.s.db.QueryContext(ctx, selectQ, int64(pid))
	if err != nil {
		return 0, fmt.Errorf("storesqlite: rethread select: %w", err)
	}
	rows := make([]row, 0, 1024)
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.id, &r.messageID, &r.inReplyTo, &r.refs, &r.subject, &r.threadID); err != nil {
			rs.Close()
			return 0, fmt.Errorf("storesqlite: rethread scan: %w", err)
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		rs.Close()
		return 0, fmt.Errorf("storesqlite: rethread rows: %w", err)
	}
	rs.Close()

	// Compute new thread ids in memory via the shared REQ-STORE-40
	// resolution algorithm (mailparse.ComputeRethread): same-Message-ID
	// convergence (re #88), then In-Reply-To/References resolution
	// gated on base-subject match (issue #437), else self-thread.
	// force=true recomputes rows that already carry a thread_id too,
	// which is what lets `diag rethread` (re #442) apply a
	// threading-rule change to mail already stored; the algorithm
	// converges in one pass regardless of whether an ancestor sorts
	// earlier or later than its descendant in internal-date order (see
	// ComputeRethread's doc comment).
	crRows := make([]mailparse.RethreadRow, len(rows))
	for i, r := range rows {
		crRows[i] = mailparse.RethreadRow{
			ID: r.id, MessageID: r.messageID, InReplyTo: r.inReplyTo,
			References: r.refs, Subject: r.subject, ThreadID: r.threadID,
		}
	}
	newThread := mailparse.ComputeRethread(crRows, opts.Force)

	// A dry run reports the same count a real run would apply (the
	// same computed newThread) but performs no write.
	if opts.DryRun {
		updated := 0
		for i, r := range rows {
			if newThread[i] != r.threadID {
				updated++
			}
		}
		return updated, nil
	}

	// Apply updates in a single tx. Skip rows whose thread_id is
	// unchanged.
	updated := 0
	err = m.runTx(ctx, func(tx *sql.Tx) error {
		stmt, err := tx.PrepareContext(ctx, `UPDATE messages SET thread_id = ? WHERE id = ?`)
		if err != nil {
			return fmt.Errorf("storesqlite: rethread prepare: %w", err)
		}
		defer stmt.Close()
		for i, r := range rows {
			if newThread[i] == r.threadID {
				continue
			}
			if _, err := stmt.ExecContext(ctx, newThread[i], r.id); err != nil {
				return fmt.Errorf("storesqlite: rethread update id=%d: %w", r.id, err)
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}

// insertMessageTx is the single-message body shared by InsertMessage
// and InsertMessages. It runs entirely under a caller-supplied tx;
// commit / rollback is the caller's responsibility.
//
// skipThreading bypasses the per-message thread-resolution lookup
// (used by the bulk gmail importer with InsertMessagesOptions.SkipThreading;
// the operator runs RethreadPrincipal afterwards to fill threads in
// one amortised pass).
func (m *metadata) insertMessageTx(
	ctx context.Context,
	tx *sql.Tx,
	msg store.Message,
	targets []store.MessageMailbox,
	now time.Time,
	skipThreading bool,
) (store.MessageID, store.UID, store.ModSeq, error) {
	var newID store.MessageID
	var firstUID store.UID
	var firstModSeq store.ModSeq
	err := func() error {
		// Principal from caller (required).
		pid := int64(msg.PrincipalID)
		if pid == 0 {
			// Fallback: derive from first target's mailbox.
			if err := tx.QueryRowContext(ctx, `SELECT principal_id FROM mailboxes WHERE id = ?`,
				int64(targets[0].MailboxID)).Scan(&pid); err != nil {
				return mapErr(err)
			}
		}
		// Quota check. A sub-account's mail counts against its parent's
		// quota (REQ-SUBACCT-05): resolve the quota-owning principal
		// before reading quota_bytes/used_bytes.
		qpid, err := quotaPrincipalID(ctx, tx, pid)
		if err != nil {
			return err
		}
		var quota, used int64
		if err := tx.QueryRowContext(ctx, `SELECT quota_bytes, used_bytes FROM principals WHERE id = ?`, qpid).Scan(&quota, &used); err != nil {
			return mapErr(err)
		}
		if quota > 0 && used+msg.Size > quota {
			return store.ErrQuotaExceeded
		}
		// Normalise env_message_id.
		if msg.Envelope.MessageID != "" {
			msg.Envelope.MessageID = mailparse.NormalizeMessageID(msg.Envelope.MessageID)
		}
		// Same-message-id convergence: if any existing row for this principal
		// already carries the same env_message_id, inherit its thread. This
		// joins duplicate copies (e.g. Sent + delivered) into one thread even
		// when In-Reply-To/References are absent. (re #88, REQ-STORE-40)
		if msg.ThreadID == 0 && !skipThreading && msg.Envelope.MessageID != "" {
			var existingID, existingThread int64
			sameErr := tx.QueryRowContext(ctx, `
				SELECT id, thread_id
				  FROM messages
				 WHERE principal_id = ?
				   AND env_message_id = ?
				 LIMIT 1`,
				pid, msg.Envelope.MessageID).Scan(&existingID, &existingThread)
			if sameErr == nil {
				if existingThread != 0 {
					msg.ThreadID = uint64(existingThread)
				} else {
					msg.ThreadID = uint64(existingID)
				}
			} else if sameErr != sql.ErrNoRows {
				return fmt.Errorf("storesqlite: same-message-id thread lookup: %w", sameErr)
			}
		}
		// The set of Message-IDs this message names as an ancestor, shared
		// by the forward ancestor-lookup below and by the message_references
		// rows written after insert (REQ-STORE-40, issue #485) so both
		// name exactly the same set.
		refs := mailparse.UnionReferences(msg.Envelope.InReplyTo, msg.Envelope.References)

		// Thread resolution against the principal's existing messages.
		// RFC 5256 sec 2.2 and RFC 8621 sec 8.1: check both In-Reply-To
		// and References headers. References lists the full ancestry chain
		// and is the authoritative source; In-Reply-To is a single-hop
		// shortcut that may be the only reference present in some clients.
		// We union them (In-Reply-To first for historical compat) and take
		// the first match found.
		if msg.ThreadID == 0 && !skipThreading {
			for _, ref := range refs {
				var ancestorID, ancestorThread int64
				var ancestorSubject string
				lookupErr := tx.QueryRowContext(ctx, `
					SELECT m.id, m.thread_id, m.env_subject
					  FROM messages m
					 WHERE m.principal_id = ?
					   AND m.env_message_id = ?
					 LIMIT 1`,
					pid, ref).Scan(&ancestorID, &ancestorThread, &ancestorSubject)
				if lookupErr == sql.ErrNoRows {
					continue
				}
				if lookupErr != nil {
					return fmt.Errorf("storesqlite: thread lookup: %w", lookupErr)
				}
				// A changed base subject starts a new thread instead of
				// inheriting the ancestor's (issue #437, REQ-STORE-40):
				// msg.ThreadID stays 0 and the message roots its own
				// thread. This does not affect the same-message-id
				// convergence above, which matches on Message-ID alone.
				if !mailparse.SubjectsThreadTogether(msg.Envelope.Subject, ancestorSubject) {
					break
				}
				if ancestorThread != 0 {
					msg.ThreadID = uint64(ancestorThread)
				} else {
					msg.ThreadID = uint64(ancestorID)
				}
				break
			}
		}
		// Insert the mailbox-independent messages row.
		res, err := tx.ExecContext(ctx, `
			INSERT INTO messages (principal_id, blob_hash, blob_size,
			  internal_date_us, received_at_us, size, thread_id,
			  env_subject, env_from, env_to, env_cc, env_bcc, env_reply_to,
			  env_message_id, env_in_reply_to, env_references, env_date_us,
			  internalize_pending, preview, has_attachment, body_meta_computed,
			  failed_image_count, failed_image_state, delivery_disposition,
			  retryable_failed_image_count, failed_image_reason,
			  ingest_source, ingest_source_ref)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			pid, msg.Blob.Hash, msg.Blob.Size,
			usMicros(msg.InternalDate), usMicros(msg.ReceivedAt), msg.Size, int64(msg.ThreadID),
			msg.Envelope.Subject, msg.Envelope.From, msg.Envelope.To,
			msg.Envelope.Cc, msg.Envelope.Bcc, msg.Envelope.ReplyTo,
			msg.Envelope.MessageID, msg.Envelope.InReplyTo, msg.Envelope.References, usMicros(msg.Envelope.Date),
			boolToInt64(msg.InternalizePending), msg.Preview,
			boolToInt64(msg.HasAttachment), boolToInt64(msg.BodyMetaComputed),
			msg.FailedImageCount, msg.FailedImageState, string(msg.DeliveryDisposition),
			msg.RetryableFailedImageCount, msg.FailedImageReason,
			string(msg.IngestSource), msg.IngestSourceRef)
		if err != nil {
			return mapErr(err)
		}
		mid, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("storesqlite: last insert id: %w", err)
		}
		newID = store.MessageID(mid)
		// Insert one message_mailboxes row per target.
		for i, t := range targets {
			// Inherit message-level flags/keywords if the target doesn't
			// specify its own. This lets callers set Flags/Keywords on the
			// Message struct alone (common in tests and SMTP deliver).
			if t.Flags == 0 && len(t.Keywords) == 0 {
				t.Flags = msg.Flags
				t.Keywords = msg.Keywords
			}
			var uidNext, highest int64
			if err := tx.QueryRowContext(ctx, `SELECT uidnext, highest_modseq FROM mailboxes WHERE id = ?`,
				int64(t.MailboxID)).Scan(&uidNext, &highest); err != nil {
				return mapErr(err)
			}
			allocUID := store.UID(uidNext)
			allocModSeq := store.ModSeq(highest + 1)
			var snoozedArg any
			if t.SnoozedUntil != nil {
				snoozedArg = usMicros(*t.SnoozedUntil)
			}
			var wakeArg any
			if t.SnoozedUntil != nil && t.WakeMailboxID != nil {
				wakeArg = int64(*t.WakeMailboxID)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO message_mailboxes
				  (message_id, mailbox_id, uid, modseq, flags, keywords_csv, snoozed_until_us, wake_mailbox_id, received_to)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				mid, int64(t.MailboxID), int64(allocUID), int64(allocModSeq),
				int64(t.Flags), strings.Join(t.Keywords, ","), snoozedArg, wakeArg, t.ReceivedTo); err != nil {
				return mapErr(err)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE mailboxes SET uidnext = uidnext + 1, highest_modseq = ?, updated_at_us = ?
				 WHERE id = ?`, int64(allocModSeq), usMicros(now), int64(t.MailboxID)); err != nil {
				return mapErr(err)
			}
			if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
				store.EntityKindEmail, uint64(mid), uint64(t.MailboxID), store.ChangeOpCreated, now); err != nil {
				return err
			}
			if i == 0 {
				firstUID = allocUID
				firstModSeq = allocModSeq
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE principals SET used_bytes = used_bytes + ?, updated_at_us = ? WHERE id = ?`,
			msg.Size, usMicros(now), qpid); err != nil {
			return mapErr(err)
		}
		if err := incRef(ctx, tx, msg.Blob.Hash, msg.Blob.Size, now); err != nil {
			return err
		}
		// Record this message's outgoing ancestor references (REQ-STORE-40,
		// issue #485) regardless of skipThreading: a bulk-imported message
		// (SkipThreading=true, RethreadPrincipal finishes its own threading
		// separately) can still be the pre-existing "child" a later,
		// individually-inserted message's late-arriving-ancestor merge
		// needs to find.
		if err := writeMessageReferences(ctx, tx, pid, newID, refs); err != nil {
			return err
		}
		if !skipThreading && msg.Envelope.MessageID != "" {
			if err := mergeLateAncestorThreads(ctx, tx, pid, newID, msg, now); err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		return 0, 0, 0, err
	}
	return newID, firstUID, firstModSeq, nil
}

// mergeLateAncestorThreads resolves REQ-STORE-40 for a message whose
// In-Reply-To/References ancestor had not yet been ingested when an
// earlier reply of the same principal arrived: the reply's own sent
// copy (external submission) and the original it answers (mirrored in
// by the periodic IMAP import poll) can race, and the forward-only
// ancestor lookup above only threads a message onto ancestors already
// present at its own insert time. If any already-stored message names
// the just-inserted msg (newID) as an ancestor, that message's entire
// thread is recomputed together with the new message via the shared
// REQ-STORE-40 rule (mailparse.ComputeRethread) and rewritten in place;
// each moved message gets an EntityKindEmail/ChangeOpUpdated
// state-change entry per mailbox membership so JMAP Email/changes and
// Thread/changes report the new threadId. Bounded to the connected
// component the new message touches (the size of the threads being
// merged), never a whole-principal scan.
func mergeLateAncestorThreads(
	ctx context.Context, tx *sql.Tx, pid int64,
	newID store.MessageID, msg store.Message, now time.Time,
) error {
	normalizedID := msg.Envelope.MessageID

	// Candidate rows: other messages of this principal whose own
	// message_references row names the new message's id as an ancestor
	// (REQ-STORE-40 reverse index, migration 0115). A single seek on
	// idx_message_references_principal_referenced(principal_id,
	// referenced_message_id) followed by a primary-key join, versus the
	// LOWER(...) LIKE '%...%' scan of every message row for the principal
	// this replaced (EXPLAIN QUERY PLAN showed a full linear evaluation
	// after the principal_id index seek).
	rows, err := tx.QueryContext(ctx, `
		SELECT m.id, m.env_message_id, m.env_in_reply_to, m.env_references, m.env_subject, m.thread_id
		  FROM message_references r
		  JOIN messages m ON m.id = r.message_id
		 WHERE r.principal_id = ?
		   AND r.referenced_message_id = ?
		   AND m.id != ?`,
		pid, normalizedID, int64(newID))
	if err != nil {
		return mapErr(err)
	}
	var candidates []mailparse.RethreadRow
	for rows.Next() {
		var r mailparse.RethreadRow
		if err := rows.Scan(&r.ID, &r.MessageID, &r.InReplyTo, &r.References, &r.Subject, &r.ThreadID); err != nil {
			rows.Close()
			return mapErr(err)
		}
		candidates = append(candidates, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return mapErr(err)
	}
	rows.Close()

	ownKey := mailparse.EffectiveThreadKey(int64(newID), int64(msg.ThreadID))
	keys := mailparse.LateAncestorMergeKeys(candidates, normalizedID, ownKey)
	if len(keys) == 0 {
		return nil
	}

	// Fetch the full membership of every pre-existing thread a genuine
	// child names -- the connected component this insert touches.
	args := make([]any, 0, 1+len(keys)*2)
	args = append(args, pid)
	threadPhs := make([]string, len(keys))
	idPhs := make([]string, len(keys))
	for i, k := range keys {
		threadPhs[i] = "?"
		idPhs[i] = "?"
		args = append(args, k)
	}
	for _, k := range keys {
		args = append(args, k)
	}
	compQ := `
		SELECT id, env_message_id, env_in_reply_to, env_references, env_subject, thread_id
		  FROM messages
		 WHERE principal_id = ?
		   AND ( thread_id IN (` + strings.Join(threadPhs, ",") + `)
		      OR (thread_id = 0 AND id IN (` + strings.Join(idPhs, ",") + `)) )
		 ORDER BY internal_date_us ASC, id ASC`
	compRows, err := tx.QueryContext(ctx, compQ, args...)
	if err != nil {
		return mapErr(err)
	}
	all := []mailparse.RethreadRow{{
		ID:         int64(newID),
		MessageID:  normalizedID,
		InReplyTo:  msg.Envelope.InReplyTo,
		References: msg.Envelope.References,
		Subject:    msg.Envelope.Subject,
		ThreadID:   int64(msg.ThreadID),
	}}
	for compRows.Next() {
		var r mailparse.RethreadRow
		if err := compRows.Scan(&r.ID, &r.MessageID, &r.InReplyTo, &r.References, &r.Subject, &r.ThreadID); err != nil {
			compRows.Close()
			return mapErr(err)
		}
		all = append(all, r)
	}
	if err := compRows.Err(); err != nil {
		compRows.Close()
		return mapErr(err)
	}
	compRows.Close()

	resolved := mailparse.ComputeRethread(all, true)
	updates := mailparse.ThreadMergeUpdates(all, resolved)
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET thread_id = ? WHERE id = ?`,
			u.NewThreadID, u.ID); err != nil {
			return mapErr(err)
		}
		if u.ID == int64(newID) {
			// The just-inserted row's own Created state-change already
			// announces it; every JMAP getter reads thread_id live, so no
			// extra event is needed for its own row.
			continue
		}
		mbRows, err := tx.QueryContext(ctx,
			`SELECT mailbox_id FROM message_mailboxes WHERE message_id = ?`, u.ID)
		if err != nil {
			return mapErr(err)
		}
		var mailboxIDs []int64
		for mbRows.Next() {
			var mb int64
			if err := mbRows.Scan(&mb); err != nil {
				mbRows.Close()
				return mapErr(err)
			}
			mailboxIDs = append(mailboxIDs, mb)
		}
		if err := mbRows.Err(); err != nil {
			mbRows.Close()
			return mapErr(err)
		}
		mbRows.Close()
		for _, mb := range mailboxIDs {
			if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
				store.EntityKindEmail, uint64(u.ID), uint64(mb), store.ChangeOpUpdated, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeMessageReferences records msgID's outgoing ancestor references
// (already deduplicated by mailparse.UnionReferences) in the
// message_references reverse index (REQ-STORE-40, issue #485), so a
// later insert of one of those ancestors can find msgID with a single
// indexed lookup instead of a per-principal scan. A no-op when refs is
// empty (most messages carry no In-Reply-To/References at all).
func writeMessageReferences(ctx context.Context, tx *sql.Tx, pid int64, msgID store.MessageID, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO message_references (principal_id, message_id, referenced_message_id)
		VALUES (?, ?, ?)`)
	if err != nil {
		return mapErr(err)
	}
	defer stmt.Close()
	for _, ref := range refs {
		if _, err := stmt.ExecContext(ctx, pid, int64(msgID), ref); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

func (m *metadata) ReplaceMessageBody(
	ctx context.Context,
	id store.MessageID,
	ref store.BlobRef,
	size int64,
	env store.Envelope,
) error {
	now := m.s.clock.Now().UTC()
	if env.MessageID != "" {
		env.MessageID = mailparse.NormalizeMessageID(env.MessageID)
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Load the current message row so we can compute the byte
		// delta and unref the old blob.
		var pid, oldSize int64
		var oldHash string
		err := tx.QueryRowContext(ctx, `
			SELECT principal_id, blob_hash, size FROM messages WHERE id = ?`,
			int64(id)).Scan(&pid, &oldHash, &oldSize)
		if err != nil {
			return mapErr(err)
		}
		// A sub-account's mail counts against its parent's quota
		// (REQ-SUBACCT-05): resolve the quota-owning principal once,
		// used for both the growth check and the used_bytes adjustment
		// below.
		qpid, err := quotaPrincipalID(ctx, tx, pid)
		if err != nil {
			return err
		}
		// Quota check on growth.
		if delta := size - oldSize; delta > 0 {
			var quota, used int64
			if err := tx.QueryRowContext(ctx,
				`SELECT quota_bytes, used_bytes FROM principals WHERE id = ?`, qpid).Scan(&quota, &used); err != nil {
				return mapErr(err)
			}
			if quota > 0 && used+delta > quota {
				return store.ErrQuotaExceeded
			}
		}
		// Update the messages row with the new blob + envelope. Clear
		// internalize_pending in the same statement so the on-demand
		// rewrite path (REQ-EXTIMG-93) doesn't need a follow-up
		// transaction; live-mail callers were already storing 0 here
		// so the explicit reset is a no-op for them. Also reset
		// body_meta_computed so the background sweep worker re-derives
		// preview / has_attachment from the new body.
		// failed_image_count / failed_image_state also reset: the body
		// just changed, so any previously-retained failed-fetch state
		// (issue #162) is stale. The worker and the JMAP retry handler
		// re-populate them via SetMessageFailedImages immediately after
		// this call when the rewrite still leaves images unresolved.
		// retryable_failed_image_count / failed_image_reason (issue
		// #271) are reset alongside them for the same reason.
		if _, err := tx.ExecContext(ctx, `
			UPDATE messages
			   SET blob_hash = ?, blob_size = ?, size = ?,
			       env_subject = ?, env_from = ?, env_to = ?, env_cc = ?, env_bcc = ?, env_reply_to = ?,
			       env_message_id = ?, env_in_reply_to = ?, env_references = ?, env_date_us = ?,
			       internalize_pending = 0, preview = '', has_attachment = 0, body_meta_computed = 0,
			       failed_image_count = 0, failed_image_state = '',
			       retryable_failed_image_count = 0, failed_image_reason = ''
			 WHERE id = ?`,
			ref.Hash, ref.Size, size,
			env.Subject, env.From, env.To, env.Cc, env.Bcc, env.ReplyTo,
			env.MessageID, env.InReplyTo, env.References, usMicros(env.Date),
			int64(id),
		); err != nil {
			return mapErr(err)
		}
		// The rewrite can change In-Reply-To/References (a draft's body
		// rebuild allows editing them, internal/protojmap/mail/email/set.go).
		// Refresh this row's message_references (REQ-STORE-40, issue #485)
		// so the reverse index used by the late-ancestor merge never goes
		// stale relative to the columns it derives from.
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM message_references WHERE message_id = ?`, int64(id)); err != nil {
			return mapErr(err)
		}
		if err := writeMessageReferences(ctx, tx, pid, id,
			mailparse.UnionReferences(env.InReplyTo, env.References)); err != nil {
			return err
		}
		// Adjust principal used_bytes.
		if _, err := tx.ExecContext(ctx, `
			UPDATE principals SET used_bytes = used_bytes + ?, updated_at_us = ? WHERE id = ?`,
			size-oldSize, usMicros(now), qpid); err != nil {
			return mapErr(err)
		}
		// Refcount: dec old, inc new (skip when identical hash, which
		// happens when the rewrite produces a byte-identical blob).
		if oldHash != ref.Hash {
			if err := decRef(ctx, tx, oldHash, now); err != nil {
				return err
			}
			if err := incRef(ctx, tx, ref.Hash, ref.Size, now); err != nil {
				return err
			}
		}
		// Bump every membership's modseq + mailbox highest_modseq, and
		// emit one EntityKindEmail/ChangeOpUpdated entry per mailbox.
		// The state-change row is tagged cause = 'background'
		// (REQ-EXTIMG-BG-INTERNAL-15): IMAP CONDSTORE / FETCH still
		// observe the rewrite via the modseq advance and via
		// ReadChangeFeedAll, but JMAP Email/changes and the EventSource
		// push loop suppress it so the SPA does not fan out one
		// /changes round-trip per worker rewrite. ReplaceMessageBody is
		// the only v1 background writer; live-mail callers route
		// through different paths and continue to write cause = 'user'.
		rows, err := tx.QueryContext(ctx,
			`SELECT mailbox_id FROM message_mailboxes WHERE message_id = ?`, int64(id))
		if err != nil {
			return mapErr(err)
		}
		var mailboxIDs []int64
		for rows.Next() {
			var mb int64
			if err := rows.Scan(&mb); err != nil {
				rows.Close()
				return mapErr(err)
			}
			mailboxIDs = append(mailboxIDs, mb)
		}
		rows.Close()
		for _, mb := range mailboxIDs {
			var highest int64
			if err := tx.QueryRowContext(ctx,
				`SELECT highest_modseq FROM mailboxes WHERE id = ?`, mb).Scan(&highest); err != nil {
				return mapErr(err)
			}
			newModSeq := highest + 1
			if _, err := tx.ExecContext(ctx, `
				UPDATE message_mailboxes SET modseq = ? WHERE message_id = ? AND mailbox_id = ?`,
				newModSeq, int64(id), mb); err != nil {
				return mapErr(err)
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
				newModSeq, usMicros(now), mb); err != nil {
				return mapErr(err)
			}
			if err := appendStateChangeBackground(ctx, tx, store.PrincipalID(pid),
				store.EntityKindEmail, uint64(id), uint64(mb),
				store.ChangeOpUpdated, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *metadata) GetMessage(ctx context.Context, id store.MessageID) (store.Message, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, principal_id, blob_hash, blob_size, internal_date_us,
		       received_at_us, size, thread_id,
		       env_subject, env_from, env_to, env_cc, env_bcc, env_reply_to,
		       env_message_id, env_in_reply_to, env_references, env_date_us,
		       internalize_pending, preview, has_attachment, body_meta_computed,
		       failed_image_count, failed_image_state,
		       retryable_failed_image_count, failed_image_reason,
		       ingest_source, ingest_source_ref,
		       snooze_woke_at_us, snooze_woke_for_us
		  FROM messages WHERE id = ?`, int64(id))
	msg, err := scanMessageRow(row)
	if err != nil {
		return store.Message{}, err
	}
	if err := m.loadMailboxes(ctx, &msg, 0); err != nil {
		return store.Message{}, err
	}
	return msg, nil
}

// scanMessage is a backward-compat shim that scans a joined
// (messages JOIN message_mailboxes) row. Used by ListMessages and
// ListDueSnoozedMessages where a specific mailbox context is known.
func scanMessage(row rowLike) (store.Message, error) {
	var msg store.Message
	var id, pid int64
	var idUs, rcvUs int64
	var blobSize int64
	var thread int64
	var envDateUs int64
	var pending int64
	var hasAttachment int64
	var bodyMetaComputed int64
	var ingestSource string
	// message_mailboxes fields
	var mbox, uid, modseq, flags int64
	var keywords string
	var snoozedUs sql.NullInt64
	var wakeMailboxID sql.NullInt64
	var receivedTo string
	err := row.Scan(
		&id, &pid, &msg.Blob.Hash, &blobSize, &idUs, &rcvUs,
		&msg.Size, &thread,
		&msg.Envelope.Subject, &msg.Envelope.From, &msg.Envelope.To,
		&msg.Envelope.Cc, &msg.Envelope.Bcc, &msg.Envelope.ReplyTo,
		&msg.Envelope.MessageID, &msg.Envelope.InReplyTo, &msg.Envelope.References, &envDateUs,
		&pending, &msg.Preview, &hasAttachment, &bodyMetaComputed,
		&ingestSource, &msg.IngestSourceRef,
		// message_mailboxes
		&mbox, &uid, &modseq, &flags, &keywords, &snoozedUs, &wakeMailboxID, &receivedTo,
	)
	if err != nil {
		return store.Message{}, mapErr(err)
	}
	msg.ID = store.MessageID(id)
	msg.PrincipalID = store.PrincipalID(pid)
	msg.InternalDate = fromMicros(idUs)
	msg.ReceivedAt = fromMicros(rcvUs)
	msg.Blob.Size = blobSize
	msg.ThreadID = uint64(thread)
	msg.Envelope.Date = fromMicros(envDateUs)
	msg.InternalizePending = pending != 0
	msg.HasAttachment = hasAttachment != 0
	msg.BodyMetaComputed = bodyMetaComputed != 0
	msg.IngestSource = store.MessageIngestSource(ingestSource)
	msg.MailboxID = store.MailboxID(mbox)
	msg.UID = store.UID(uid)
	msg.ModSeq = store.ModSeq(modseq)
	msg.Flags = store.MessageFlags(flags)
	if keywords != "" {
		msg.Keywords = strings.Split(keywords, ",")
	}
	if snoozedUs.Valid {
		t := fromMicros(snoozedUs.Int64)
		msg.SnoozedUntil = &t
	}
	var wakeMailboxIDPtr *store.MailboxID
	if wakeMailboxID.Valid {
		w := store.MailboxID(wakeMailboxID.Int64)
		wakeMailboxIDPtr = &w
	}
	msg.ReceivedTo = receivedTo
	mm := store.MessageMailbox{
		MessageID:     msg.ID,
		MailboxID:     msg.MailboxID,
		UID:           msg.UID,
		ModSeq:        msg.ModSeq,
		Flags:         msg.Flags,
		Keywords:      msg.Keywords,
		SnoozedUntil:  msg.SnoozedUntil,
		WakeMailboxID: wakeMailboxIDPtr,
		ReceivedTo:    msg.ReceivedTo,
	}
	msg.Mailboxes = []store.MessageMailbox{mm}
	return msg, nil
}

func (m *metadata) UpdateMessageThreadID(ctx context.Context, msgID store.MessageID, threadID uint64) error {
	_, err := m.s.db.ExecContext(ctx,
		`UPDATE messages SET thread_id = ? WHERE id = ?`,
		int64(threadID), int64(msgID))
	return mapErr(err)
}

func (m *metadata) MarkMessageInternalizePending(ctx context.Context, msgID store.MessageID) error {
	res, err := m.s.db.ExecContext(ctx,
		`UPDATE messages SET internalize_pending = 1 WHERE id = ?`,
		int64(msgID))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	m.s.fireInternalizeNotify()
	return nil
}

func (m *metadata) ClearMessageInternalizePending(ctx context.Context, msgID store.MessageID) error {
	res, err := m.s.db.ExecContext(ctx,
		`UPDATE messages SET internalize_pending = 0 WHERE id = ?`,
		int64(msgID))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m *metadata) SetMessageFailedImages(ctx context.Context, msgID store.MessageID, count int, stateJSON string, retryableCount int, reason string) error {
	res, err := m.s.db.ExecContext(ctx,
		`UPDATE messages SET failed_image_count = ?, failed_image_state = ?,
		   retryable_failed_image_count = ?, failed_image_reason = ? WHERE id = ?`,
		count, stateJSON, retryableCount, reason, int64(msgID))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m *metadata) SetMessageBodyMeta(ctx context.Context, id store.MessageID, preview string, hasAttachment bool) error {
	res, err := m.s.db.ExecContext(ctx,
		`UPDATE messages SET preview = ?, has_attachment = ?, body_meta_computed = 1 WHERE id = ?`,
		preview, boolToInt64(hasAttachment), int64(id))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m *metadata) BackfillMessageEnvelope(ctx context.Context, id store.MessageID, env store.Envelope) error {
	if env.MessageID != "" {
		env.MessageID = mailparse.NormalizeMessageID(env.MessageID)
	}
	res, err := m.s.db.ExecContext(ctx, `
		UPDATE messages
		   SET env_subject = ?, env_from = ?, env_to = ?, env_cc = ?, env_bcc = ?, env_reply_to = ?,
		       env_message_id = ?, env_in_reply_to = ?, env_references = ?, env_date_us = ?
		 WHERE id = ?`,
		env.Subject, env.From, env.To, env.Cc, env.Bcc, env.ReplyTo,
		env.MessageID, env.InReplyTo, env.References, usMicros(env.Date),
		int64(id))
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

func (m *metadata) ListMessagesNeedingBodyMeta(ctx context.Context, beforeID store.MessageID, limit int) ([]store.MessageID, error) {
	if limit <= 0 {
		return nil, nil
	}
	// beforeID = 0 means "no upper bound" — start from the newest
	// uncomputed message. SQLite's id column is INTEGER (64-bit), so
	// math.MaxInt64 covers every plausible row count.
	upper := int64(beforeID)
	if upper == 0 {
		upper = math.MaxInt64
	}
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE body_meta_computed = 0 AND id < ? ORDER BY id DESC LIMIT ?`,
		upper, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.MessageID, 0, limit)
	for rows.Next() {
		var mid int64
		if err := rows.Scan(&mid); err != nil {
			return nil, fmt.Errorf("storesqlite: list body meta pending: scan: %w", err)
		}
		out = append(out, store.MessageID(mid))
	}
	return out, rows.Err()
}

func (m *metadata) ListMessageIDsBefore(ctx context.Context, beforeID store.MessageID, limit int) ([]store.MessageID, error) {
	if limit <= 0 {
		return nil, nil
	}
	// beforeID = 0 means "no upper bound" — start from the newest
	// message. SQLite's id column is INTEGER (64-bit), so
	// math.MaxInt64 covers every plausible row count.
	upper := int64(beforeID)
	if upper == 0 {
		upper = math.MaxInt64
	}
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE id < ? ORDER BY id DESC LIMIT ?`,
		upper, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.MessageID, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storesqlite: list message ids: scan: %w", err)
		}
		out = append(out, store.MessageID(id))
	}
	return out, rows.Err()
}

func (m *metadata) ListMessagesWithInternalizePending(ctx context.Context, beforeID store.MessageID, limit int) ([]store.MessageID, error) {
	if limit <= 0 {
		return nil, nil
	}
	// beforeID = 0 means "no upper bound" — start from the newest
	// pending message. SQLite's id column is INTEGER (64-bit), so
	// math.MaxInt64 covers every plausible row count.
	upper := int64(beforeID)
	if upper == 0 {
		upper = math.MaxInt64
	}
	rows, err := m.s.db.QueryContext(ctx,
		`SELECT id FROM messages WHERE internalize_pending = 1 AND id < ? ORDER BY id DESC LIMIT ?`,
		upper, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.MessageID, 0, limit)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storesqlite: list pending: scan: %w", err)
		}
		out = append(out, store.MessageID(id))
	}
	return out, rows.Err()
}

// ListMessagesWithInternalizePendingByReceivedAt iterates the pending
// rows in descending (received_at_us, id) order. The lexicographic
// "less than" predicate is expanded manually rather than relying on
// SQLite's row-value comparison so the query plan stays obvious to
// future readers and the same SQL shape transports cleanly across
// both backends. Zero sentinels for the cursor map to math.MaxInt64
// so the first call (beforeReceivedAtUs=0, beforeMessageID=0) returns
// the most-recent pending row first.
//
// REQ-EXTIMG-BG-INTERNAL-81. The companion partial covering index
// idx_messages_internalize_pending_received_at (migration 0046)
// supplies the order without a sequential scan over messages.
func (m *metadata) ListMessagesWithInternalizePendingByReceivedAt(
	ctx context.Context,
	beforeReceivedAtUs int64,
	beforeMessageID store.MessageID,
	limit int,
) ([]store.PendingMessageRef, error) {
	if limit <= 0 {
		return nil, nil
	}
	upperReceived := beforeReceivedAtUs
	if upperReceived == 0 {
		upperReceived = math.MaxInt64
	}
	upperID := int64(beforeMessageID)
	if upperID == 0 {
		upperID = math.MaxInt64
	}
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, received_at_us
		FROM messages
		WHERE internalize_pending = 1
		  AND (received_at_us < ?
		       OR (received_at_us = ? AND id < ?))
		ORDER BY received_at_us DESC, id DESC
		LIMIT ?`,
		upperReceived, upperReceived, upperID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]store.PendingMessageRef, 0, limit)
	for rows.Next() {
		var id, receivedAt int64
		if err := rows.Scan(&id, &receivedAt); err != nil {
			return nil, fmt.Errorf("storesqlite: list pending by received_at: scan: %w", err)
		}
		out = append(out, store.PendingMessageRef{
			ID:           store.MessageID(id),
			ReceivedAtUs: receivedAt,
		})
	}
	return out, rows.Err()
}

func (m *metadata) CountInternalizePending(ctx context.Context, principalID store.PrincipalID) (uint64, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages WHERE internalize_pending = 1 AND principal_id = ?`,
		int64(principalID))
	var n int64
	if err := row.Scan(&n); err != nil {
		return 0, mapErr(err)
	}
	return uint64(n), nil
}

func (m *metadata) CountInternalizePendingTotal(ctx context.Context) (uint64, error) {
	row := m.s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages WHERE internalize_pending = 1`)
	var n int64
	if err := row.Scan(&n); err != nil {
		return 0, mapErr(err)
	}
	return uint64(n), nil
}

func (m *metadata) UpdateMessageFlags(
	ctx context.Context,
	id store.MessageID,
	mailboxID store.MailboxID,
	flagAdd, flagClear store.MessageFlags,
	keywordAdd, keywordClear []string,
	unchangedSince store.ModSeq,
) (store.ModSeq, error) {
	now := m.s.clock.Now().UTC()
	var modseq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var curFlags int64
		var curKeywords string
		var curModSeq int64
		err := tx.QueryRowContext(ctx, `
			SELECT flags, keywords_csv, modseq
			  FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(id), int64(mailboxID)).Scan(&curFlags, &curKeywords, &curModSeq)
		if err != nil {
			return mapErr(err)
		}
		if unchangedSince != 0 && store.ModSeq(curModSeq) > unchangedSince {
			return fmt.Errorf("%w: UNCHANGEDSINCE %d < current %d", store.ErrConflict, unchangedSince, curModSeq)
		}
		newFlags := (store.MessageFlags(curFlags) | flagAdd) &^ flagClear
		kwSet := map[string]struct{}{}
		if curKeywords != "" {
			for _, k := range strings.Split(curKeywords, ",") {
				kwSet[k] = struct{}{}
			}
		}
		for _, k := range keywordAdd {
			kwSet[strings.ToLower(k)] = struct{}{}
		}
		for _, k := range keywordClear {
			delete(kwSet, strings.ToLower(k))
		}
		kws := make([]string, 0, len(kwSet))
		for k := range kwSet {
			kws = append(kws, k)
		}
		sortStrings(kws)

		// Advance mailbox modseq.
		var pid, highest int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id, highest_modseq FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&pid, &highest); err != nil {
			return mapErr(err)
		}
		modseq = store.ModSeq(highest + 1)

		if _, err := tx.ExecContext(ctx, `
			UPDATE message_mailboxes SET flags = ?, keywords_csv = ?, modseq = ?
			 WHERE message_id = ? AND mailbox_id = ?`,
			int64(newFlags), strings.Join(kws, ","), int64(modseq),
			int64(id), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(modseq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if flagAdd&store.MessageFlagSeen != 0 {
			// The message gaining $seen ends the snooze wake indication
			// (issue #469) regardless of which path set the flag.
			if _, err := tx.ExecContext(ctx, `
				UPDATE messages SET snooze_woke_at_us = NULL, snooze_woke_for_us = NULL WHERE id = ?`,
				int64(id)); err != nil {
				return mapErr(err)
			}
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(id), uint64(mailboxID), store.ChangeOpUpdated, now)
	})
	if err != nil {
		return 0, err
	}
	return modseq, nil
}

func (m *metadata) ExpungeMessages(ctx context.Context, mailboxID store.MailboxID, ids []store.MessageID) error {
	if len(ids) == 0 {
		return nil
	}
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid, highest int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id, highest_modseq FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&pid, &highest); err != nil {
			return mapErr(err)
		}
		qpid, err := quotaPrincipalID(ctx, tx, pid)
		if err != nil {
			return err
		}
		var removed int
		for _, id := range ids {
			// Check the membership exists.
			var memberCount int64
			err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
				int64(id), int64(mailboxID)).Scan(&memberCount)
			if err != nil {
				return mapErr(err)
			}
			if memberCount == 0 {
				continue // silently skip
			}
			// Delete this membership; a reminder it holds passes to a
			// remaining membership.
			if err := deleteMembershipTx(ctx, tx, m.s, now, int64(id), int64(mailboxID), true); err != nil {
				return err
			}
			// Check remaining memberships.
			var remaining int64
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ?`, int64(id)).Scan(&remaining); err != nil {
				return mapErr(err)
			}
			if remaining == 0 {
				// Last membership gone: clean up messages row + blob refcount.
				var size int64
				var hash string
				if err := tx.QueryRowContext(ctx,
					`SELECT size, blob_hash FROM messages WHERE id = ?`, int64(id)).Scan(&size, &hash); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return mapErr(err)
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, int64(id)); err != nil {
					return mapErr(err)
				}
				if hash != "" {
					if err := decRef(ctx, tx, hash, now); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`UPDATE principals SET used_bytes = used_bytes - ?, updated_at_us = ? WHERE id = ?`,
						size, usMicros(now), qpid); err != nil {
						return mapErr(err)
					}
				}
			}
			highest++
			if _, err := tx.ExecContext(ctx,
				`UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
				highest, usMicros(now), int64(mailboxID)); err != nil {
				return mapErr(err)
			}
			if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
				store.EntityKindEmail, uint64(id), uint64(mailboxID), store.ChangeOpDestroyed, now); err != nil {
				return err
			}
			removed++
		}
		if removed == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) MoveMessage(ctx context.Context, msgID store.MessageID, fromMailboxID, targetMailboxID store.MailboxID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Verify source membership exists.
		var srcUID, srcModSeq, srcFlags int64
		var srcKeywords string
		var snoozedUs, wakeMB sql.NullInt64
		var srcReceivedTo string
		err := tx.QueryRowContext(ctx, `
			SELECT uid, modseq, flags, keywords_csv, snoozed_until_us, wake_mailbox_id, received_to
			  FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(fromMailboxID)).Scan(&srcUID, &srcModSeq, &srcFlags, &srcKeywords, &snoozedUs, &wakeMB, &srcReceivedTo)
		if errors.Is(err, sql.ErrNoRows) {
			return store.ErrNotFound
		}
		if err != nil {
			return mapErr(err)
		}

		// Get target mailbox info.
		var pid, tgtUIDNext, tgtHighest int64
		var tgtAttrs int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id, uidnext, highest_modseq, attributes FROM mailboxes WHERE id = ?`,
			int64(targetMailboxID)).Scan(&pid, &tgtUIDNext, &tgtHighest, &tgtAttrs); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrNotFound
			}
			return mapErr(err)
		}
		newUID := tgtUIDNext
		newModSeq := tgtHighest + 1

		// Snapshot pre-trash mailboxes if the target is Trash.
		isToTrash := store.MailboxAttributes(tgtAttrs)&store.MailboxAttrTrash != 0
		if isToTrash {
			if err := snapshotPretrashMailboxes(ctx, tx, int64(msgID), int64(targetMailboxID)); err != nil {
				return err
			}
		}

		// A snooze deadline active on the source membership must not
		// survive a move into Trash: leaving it live would let the
		// wake worker later add a second, non-Trash membership behind
		// the user's back (re #460). Clearing both the column and the
		// "$snoozed" keyword here keeps the (SnoozedUntil != nil) iff
		// (has "$snoozed") invariant intact on the new row.
		//
		// Outside that Trash case, moving a message is one of the
		// operations the reminder-ending rule (re #274) names
		// explicitly as NOT ending a reminder: a snooze set with a
		// chosen wake destination must carry both the deadline and the
		// destination across the move unchanged, not just the
		// deadline.
		if isToTrash {
			snoozedUs = sql.NullInt64{}
			wakeMB = sql.NullInt64{}
			srcKeywords = stripKeywordCSV(srcKeywords, "$snoozed")
		}
		var snoozedArg, wakeArg any
		if snoozedUs.Valid {
			snoozedArg = snoozedUs.Int64
		}
		if wakeMB.Valid {
			wakeArg = wakeMB.Int64
		}
		// Insert new membership in target. REQ-FLOW-33: preserve the
		// envelope received_to from the source membership so a move
		// keeps the per-recipient render annotation.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO message_mailboxes
			  (message_id, mailbox_id, uid, modseq, flags, keywords_csv, snoozed_until_us, wake_mailbox_id, received_to)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			int64(msgID), int64(targetMailboxID), newUID, newModSeq,
			srcFlags, srcKeywords, snoozedArg, wakeArg, srcReceivedTo); err != nil {
			return mapErr(err)
		}
		// Delete source membership. The reminder (when it survives) was
		// carried to the target row above, and a move into Trash ends
		// it, so nothing is handed over.
		if err := deleteMembershipTx(ctx, tx, m.s, now, int64(msgID), int64(fromMailboxID), false); err != nil {
			return err
		}

		// Replay pre-trash mailboxes if the source is Trash (i.e. restoring).
		var srcAttrs int64
		if err := tx.QueryRowContext(ctx, `SELECT attributes FROM mailboxes WHERE id = ?`,
			int64(fromMailboxID)).Scan(&srcAttrs); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		isFromTrash := store.MailboxAttributes(srcAttrs)&store.MailboxAttrTrash != 0
		if isFromTrash {
			if err := replayPretrashMailboxes(ctx, tx, int64(msgID), now); err != nil {
				return err
			}
		}

		// Advance target mailbox uidnext + highest_modseq.
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET uidnext = uidnext + 1, highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			newModSeq, usMicros(now), int64(targetMailboxID)); err != nil {
			return mapErr(err)
		}
		// Advance source mailbox highest_modseq.
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = highest_modseq + 1, updated_at_us = ? WHERE id = ?`,
			usMicros(now), int64(fromMailboxID)); err != nil {
			return mapErr(err)
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(targetMailboxID), store.ChangeOpUpdated, now)
	})
}

// AddMessageToMailbox adds an existing message to mailboxID.
//
// When mailboxID does not itself carry the Trash attribute, adding it
// un-trashes the message: every membership the message currently holds
// in a Trash-attributed mailbox is removed and the pre-trash snapshot
// replays, exactly as RemoveMessageFromMailbox already does when Trash
// is removed directly. This is the primitive-level half of re #460:
// every caller of this method -- the JMAP Email/set general path's
// single-key "mailboxIds/<id>: true" patch included -- converges here,
// so filing a trashed message anywhere (a specific mailbox or a label)
// always means "this message is no longer trash", matching what a user
// filing a message intends, rather than leaving it in both. Guarding
// only the JMAP layer would leave every other caller (admin tools,
// IMAP import, the snooze worker) able to reproduce the impossible
// Trash-plus-non-Trash state the ticket reported.
func (m *metadata) AddMessageToMailbox(ctx context.Context, msgID store.MessageID, mailboxID store.MailboxID) (store.UID, store.ModSeq, error) {
	now := m.s.clock.Now().UTC()
	var allocUID store.UID
	var allocModSeq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		// Verify message exists and get pid for state change.
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM messages WHERE id = ?`, int64(msgID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		// Check for duplicate membership.
		var existing int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(mailboxID)).Scan(&existing); err != nil {
			return mapErr(err)
		}
		if existing > 0 {
			return fmt.Errorf("message already in mailbox: %w", store.ErrConflict)
		}
		var uidNext, highest, attrs int64
		if err := tx.QueryRowContext(ctx,
			`SELECT uidnext, highest_modseq, attributes FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&uidNext, &highest, &attrs); err != nil {
			return mapErr(err)
		}
		isTargetTrash := store.MailboxAttributes(attrs)&store.MailboxAttrTrash != 0
		// Snapshot pre-trash mailboxes if the target is Trash.
		if isTargetTrash {
			if err := snapshotPretrashMailboxes(ctx, tx, int64(msgID), int64(mailboxID)); err != nil {
				return err
			}
		}
		allocUID = store.UID(uidNext)
		allocModSeq = store.ModSeq(highest + 1)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO message_mailboxes
			  (message_id, mailbox_id, uid, modseq, flags, keywords_csv)
			VALUES (?, ?, ?, ?, 0, '')`,
			int64(msgID), int64(mailboxID), int64(allocUID), int64(allocModSeq)); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET uidnext = uidnext + 1, highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(allocModSeq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(mailboxID), store.ChangeOpCreated, now); err != nil {
			return err
		}
		if isTargetTrash {
			return nil
		}
		return removeTrashMembershipsAndReplay(ctx, tx, m.s, int64(msgID), int64(mailboxID), pid, now)
	})
	if err != nil {
		return 0, 0, err
	}
	return allocUID, allocModSeq, nil
}

// removeTrashMembershipsAndReplay deletes every membership msgID holds
// in a Trash-attributed mailbox other than excludeMailboxID (the
// target just added), then replays the pre-trash snapshot -- the same
// pair RemoveMessageFromMailbox performs when Trash is removed
// directly. Called by AddMessageToMailbox so un-trashing is uniform
// regardless of which primitive removed the last Trash membership (re
// #460).
func removeTrashMembershipsAndReplay(
	ctx context.Context, tx *sql.Tx, st *Store, msgID, excludeMailboxID int64, pid int64, now time.Time,
) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT mm.mailbox_id FROM message_mailboxes mm
		  JOIN mailboxes mb ON mb.id = mm.mailbox_id
		 WHERE mm.message_id = ? AND mm.mailbox_id != ? AND (mb.attributes & ?) != 0`,
		msgID, excludeMailboxID, int64(store.MailboxAttrTrash))
	if err != nil {
		return err
	}
	var trashIDs []int64
	for rows.Next() {
		var mbID int64
		if err := rows.Scan(&mbID); err != nil {
			rows.Close()
			return err
		}
		trashIDs = append(trashIDs, mbID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(trashIDs) == 0 {
		return nil
	}
	for _, trashID := range trashIDs {
		if err := deleteMembershipTx(ctx, tx, st, now, msgID, trashID, true); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = highest_modseq + 1, updated_at_us = ? WHERE id = ?`,
			usMicros(now), trashID); err != nil {
			return err
		}
		if err := appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(trashID), store.ChangeOpDestroyed, now); err != nil {
			return err
		}
	}
	return replayPretrashMailboxes(ctx, tx, msgID, now)
}

// RemoveMessageFromMailbox removes the (msgID, mailboxID) membership.
// If no memberships remain, the messages row and blob refcount are
// cleaned up.
func (m *metadata) RemoveMessageFromMailbox(ctx context.Context, msgID store.MessageID, mailboxID store.MailboxID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Verify membership exists.
		var exists int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(mailboxID)).Scan(&exists); err != nil {
			return mapErr(err)
		}
		if exists == 0 {
			return store.ErrNotFound
		}
		// Get pid for state change.
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM messages WHERE id = ?`, int64(msgID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		// Check if we're removing from Trash — if so, replay pre-trash mailboxes.
		var attrs int64
		if err := tx.QueryRowContext(ctx, `SELECT attributes FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&attrs); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		isTrash := store.MailboxAttributes(attrs)&store.MailboxAttrTrash != 0
		if err := deleteMembershipTx(ctx, tx, m.s, now, int64(msgID), int64(mailboxID), true); err != nil {
			return err
		}
		if isTrash {
			if err := replayPretrashMailboxes(ctx, tx, int64(msgID), now); err != nil {
				return err
			}
		}
		// Bump mailbox modseq.
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = highest_modseq + 1, updated_at_us = ? WHERE id = ?`,
			usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		// Check remaining memberships.
		var remaining int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ?`, int64(msgID)).Scan(&remaining); err != nil {
			return mapErr(err)
		}
		if remaining == 0 {
			var size int64
			var hash string
			if err := tx.QueryRowContext(ctx,
				`SELECT size, blob_hash FROM messages WHERE id = ?`, int64(msgID)).Scan(&size, &hash); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return mapErr(err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, int64(msgID)); err != nil {
				return mapErr(err)
			}
			if hash != "" {
				if err := decRef(ctx, tx, hash, now); err != nil {
					return err
				}
				qpid, err := quotaPrincipalID(ctx, tx, pid)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx,
					`UPDATE principals SET used_bytes = used_bytes - ?, updated_at_us = ? WHERE id = ?`,
					size, usMicros(now), qpid); err != nil {
					return mapErr(err)
				}
			}
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(mailboxID), store.ChangeOpDestroyed, now)
	})
}

// stripKeywordCSV returns csv with every occurrence of kw removed,
// preserving the order of the rest. Used by MoveMessage to drop
// "$snoozed" from a membership's keywords_csv alongside clearing
// snoozed_until_us (re #460), keeping the two in the invariant lockstep
// SetSnooze maintains everywhere else.
func stripKeywordCSV(csv, kw string) string {
	if csv == "" {
		return csv
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" && p != kw {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// snapshotPretrashMailboxes records the current non-Trash mailbox memberships
// of msgID in email_pretrash_mailboxes, replacing any prior snapshot.
// trashMailboxID is the Trash mailbox being added; it is excluded from the
// snapshot so replay does not re-add Trash.
func snapshotPretrashMailboxes(ctx context.Context, tx *sql.Tx, msgID, trashMailboxID int64) error {
	// Clear any prior snapshot.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM email_pretrash_mailboxes WHERE email_id = ?`, msgID); err != nil {
		return err
	}
	// Insert current non-Trash memberships (exclude the Trash mailbox being added).
	rows, err := tx.QueryContext(ctx, `
		SELECT mm.mailbox_id
		  FROM message_mailboxes mm
		  JOIN mailboxes mb ON mb.id = mm.mailbox_id
		 WHERE mm.message_id = ?
		   AND (mb.attributes & ?) = 0
		   AND mm.mailbox_id != ?`,
		msgID, int64(store.MailboxAttrTrash), trashMailboxID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var mbID int64
		if err := rows.Scan(&mbID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO email_pretrash_mailboxes (email_id, mailbox_id) VALUES (?, ?)`,
			msgID, mbID); err != nil {
			return err
		}
	}
	return rows.Err()
}

// replayPretrashMailboxes restores the pre-trash mailbox memberships for msgID
// that were recorded by snapshotPretrashMailboxes. Each mailbox is re-added if
// the mailbox still exists and the message is not already a member. The snapshot
// is deleted after replay.
func replayPretrashMailboxes(ctx context.Context, tx *sql.Tx, msgID int64, now time.Time) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT mailbox_id FROM email_pretrash_mailboxes WHERE email_id = ?`, msgID)
	if err != nil {
		return err
	}
	var mailboxIDs []int64
	for rows.Next() {
		var mbID int64
		if err := rows.Scan(&mbID); err != nil {
			rows.Close()
			return err
		}
		mailboxIDs = append(mailboxIDs, mbID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, mbID := range mailboxIDs {
		// Check mailbox still exists and get uidnext/highest_modseq.
		var uidNext, highest int64
		err := tx.QueryRowContext(ctx,
			`SELECT uidnext, highest_modseq FROM mailboxes WHERE id = ?`, mbID).
			Scan(&uidNext, &highest)
		if errors.Is(err, sql.ErrNoRows) {
			continue // mailbox was deleted; skip
		}
		if err != nil {
			return err
		}
		// Check message is not already a member.
		var cnt int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			msgID, mbID).Scan(&cnt); err != nil {
			return err
		}
		if cnt > 0 {
			continue // already a member; skip
		}
		newUID := uidNext
		newModSeq := highest + 1
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO message_mailboxes (message_id, mailbox_id, uid, modseq, flags, keywords_csv)
			VALUES (?, ?, ?, ?, 0, '')`,
			msgID, mbID, newUID, newModSeq); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET uidnext = uidnext + 1, highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			newModSeq, usMicros(now), mbID); err != nil {
			return err
		}
	}
	// Clear the snapshot after replay.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM email_pretrash_mailboxes WHERE email_id = ?`, msgID); err != nil {
		return err
	}
	return nil
}

func (m *metadata) AppendStateChange(ctx context.Context, change store.StateChange) error {
	now := m.s.clock.Now().UTC()
	cause := change.Cause
	if cause == "" {
		cause = store.ChangeCauseUser
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := appendStateChangeSeqWithCause(ctx, tx, change.PrincipalID,
			change.Kind, change.EntityID, change.ParentEntityID, change.Op,
			cause, now)
		return err
	})
}

func (m *metadata) UpdateMailboxModseqAndAppendChange(
	ctx context.Context,
	mailboxID store.MailboxID,
	change store.StateChange,
) (store.ModSeq, store.ChangeSeq, error) {
	now := m.s.clock.Now().UTC()
	var newModseq store.ModSeq
	var newSeq store.ChangeSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var pid, highest int64
		err := tx.QueryRowContext(ctx, `SELECT principal_id, highest_modseq FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&pid, &highest)
		if err != nil {
			return mapErr(err)
		}
		newModseq = store.ModSeq(highest + 1)
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(newModseq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		// The caller's StateChange.PrincipalID is ignored — the per-mailbox
		// owner authoritatively scopes the seq. Caller-supplied EntityID and
		// ParentEntityID are honoured verbatim; ParentEntityID falls back to
		// the mailbox itself when the caller leaves it zero (the common case
		// where the change is a child entity of mailboxID).
		parentEntityID := change.ParentEntityID
		if parentEntityID == 0 {
			parentEntityID = uint64(mailboxID)
		}
		// Honour the caller-supplied Cause; default to user.
		cause := change.Cause
		if cause == "" {
			cause = store.ChangeCauseUser
		}
		seq, err := appendStateChangeSeqWithCause(ctx, tx, store.PrincipalID(pid), change.Kind,
			change.EntityID, parentEntityID, change.Op, cause, now)
		if err != nil {
			return err
		}
		newSeq = seq
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return newModseq, newSeq, nil
}

// -- change feed ------------------------------------------------------

func (m *metadata) ReadChangeFeed(
	ctx context.Context,
	principalID store.PrincipalID,
	fromSeq store.ChangeSeq,
	max int,
) ([]store.StateChange, error) {
	return m.readChangeFeed(ctx, principalID, fromSeq, max, true /* userOnly */)
}

func (m *metadata) ReadChangeFeedAll(
	ctx context.Context,
	principalID store.PrincipalID,
	fromSeq store.ChangeSeq,
	max int,
) ([]store.StateChange, error) {
	return m.readChangeFeed(ctx, principalID, fromSeq, max, false /* userOnly */)
}

func (m *metadata) readChangeFeed(
	ctx context.Context,
	principalID store.PrincipalID,
	fromSeq store.ChangeSeq,
	max int,
	userOnly bool,
) ([]store.StateChange, error) {
	if max <= 0 {
		max = 1000
	}
	// The default ReadChangeFeed path filters cause = 'user' so JMAP
	// /changes / EventSource consumers do not see the extimg
	// internalize-worker's background body rewrites
	// (REQ-EXTIMG-BG-INTERNAL-11). The partial index
	// idx_state_changes_principal_kind_seq_user from migration 0044
	// keeps that filter cheap. ReadChangeFeedAll skips the predicate
	// for IMAP IDLE / FTS / seen-address consumers that need every
	// cause.
	var rows *sql.Rows
	var err error
	if userOnly {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT seq, principal_id, entity_kind, entity_id, parent_entity_id, op, cause, produced_at_us
			  FROM state_changes
			 WHERE principal_id = ? AND seq > ? AND cause = 'user'
			 ORDER BY seq ASC LIMIT ?`, int64(principalID), int64(fromSeq), max)
	} else {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT seq, principal_id, entity_kind, entity_id, parent_entity_id, op, cause, produced_at_us
			  FROM state_changes
			 WHERE principal_id = ? AND seq > ?
			 ORDER BY seq ASC LIMIT ?`, int64(principalID), int64(fromSeq), max)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.StateChange
	for rows.Next() {
		var seq, pid, eid, peid, prodUs int64
		var kind, cause string
		var op int
		if err := rows.Scan(&seq, &pid, &kind, &eid, &peid, &op, &cause, &prodUs); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, store.StateChange{
			Seq:            store.ChangeSeq(seq),
			PrincipalID:    store.PrincipalID(pid),
			Kind:           store.EntityKind(kind),
			EntityID:       uint64(eid),
			ParentEntityID: uint64(peid),
			Op:             store.ChangeOp(op),
			Cause:          store.ChangeCause(cause),
			ProducedAt:     fromMicros(prodUs),
		})
	}
	return out, rows.Err()
}

func (m *metadata) GetMaxChangeSeqForKind(
	ctx context.Context,
	principalID store.PrincipalID,
	kind store.EntityKind,
) (store.ChangeSeq, error) {
	// User-cause filter (REQ-EXTIMG-BG-INTERNAL-10): a background
	// rewrite must not advance the JMAP-visible state for the affected
	// kind. The partial index idx_state_changes_principal_kind_seq_user
	// from migration 0044 makes the MAX cheap.
	var seq int64
	err := m.s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM state_changes
		 WHERE principal_id = ? AND entity_kind = ? AND cause = 'user'`,
		int64(principalID), string(kind)).Scan(&seq)
	if err != nil {
		return 0, mapErr(err)
	}
	return store.ChangeSeq(seq), nil
}

func (m *metadata) GetMaxChangeSeqForPrincipal(
	ctx context.Context,
	principalID store.PrincipalID,
) (store.ChangeSeq, error) {
	var seq int64
	err := m.s.db.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM state_changes WHERE principal_id = ?`,
		int64(principalID)).Scan(&seq)
	if err != nil {
		return 0, mapErr(err)
	}
	return store.ChangeSeq(seq), nil
}

// -- helpers ----------------------------------------------------------

// appendStateChange appends a user-cause state-change row. ~25 call
// sites use this directly; the variant appendStateChangeBackground
// exists for the extimg internalize-worker (the only v1 background
// producer; REQ-EXTIMG-BG-INTERNAL-15). Each writer site declares its
// cause explicitly -- there is no ambient inference.
func appendStateChange(
	ctx context.Context, tx *sql.Tx, principalID store.PrincipalID,
	kind store.EntityKind, entityID uint64, parentEntityID uint64,
	op store.ChangeOp, now time.Time,
) error {
	_, err := appendStateChangeSeqWithCause(ctx, tx, principalID, kind, entityID, parentEntityID, op, store.ChangeCauseUser, now)
	return err
}

// appendStateChangeBackground is the cause = 'background' variant used
// by the extimg internalize-worker (REQ-EXTIMG-BG-INTERNAL-03/-15). The
// row is invisible to the default ReadChangeFeed and to
// GetMaxChangeSeqForKind; IMAP IDLE / FTS / seen-address read it via
// ReadChangeFeedAll. Adding a new caller requires a follow-up REQ that
// justifies the classification.
func appendStateChangeBackground(
	ctx context.Context, tx *sql.Tx, principalID store.PrincipalID,
	kind store.EntityKind, entityID uint64, parentEntityID uint64,
	op store.ChangeOp, now time.Time,
) error {
	_, err := appendStateChangeSeqWithCause(ctx, tx, principalID, kind, entityID, parentEntityID, op, store.ChangeCauseBackground, now)
	return err
}

// appendStateChangeSeqWithCause writes one state-change row, assigning
// the next per-principal sequence atomically and returning it. The
// public surface is the cause-typed pair appendStateChange (user) and
// appendStateChangeBackground; UpdateMailboxModseqAndAppendChange uses
// this helper directly so it can honour the caller-supplied
// StateChange.Cause without re-shimming.
func appendStateChangeSeqWithCause(
	ctx context.Context, tx *sql.Tx, principalID store.PrincipalID,
	kind store.EntityKind, entityID uint64, parentEntityID uint64,
	op store.ChangeOp, cause store.ChangeCause, now time.Time,
) (store.ChangeSeq, error) {
	if cause == "" {
		cause = store.ChangeCauseUser
	}
	var next int64
	err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0)+1 FROM state_changes WHERE principal_id = ?`,
		int64(principalID)).Scan(&next)
	if err != nil {
		return 0, mapErr(err)
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO state_changes (principal_id, seq, entity_kind, entity_id,
		  parent_entity_id, op, cause, produced_at_us) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		int64(principalID), next, string(kind), int64(entityID),
		int64(parentEntityID), int(op), string(cause), usMicros(now))
	if err != nil {
		return 0, mapErr(err)
	}
	return store.ChangeSeq(next), nil
}

func incRef(ctx context.Context, tx *sql.Tx, hash string, size int64, now time.Time) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE blob_refs SET ref_count = ref_count + 1, last_change_us = ? WHERE hash = ?`,
		usMicros(now), hash)
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: rows affected: %w", err)
	}
	if n > 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO blob_refs (hash, size, ref_count, last_change_us) VALUES (?, ?, 1, ?)`,
		hash, size, usMicros(now))
	return mapErr(err)
}

// decRef decrements blob_refs.ref_count for hash, refusing to drive
// it below zero. Wave 2.9.9 audit (Track A): the WHERE ref_count > 0
// guard is the SQL-level enforcement that ref_count stays non-negative;
// without it a duplicate hard-delete or a
// retention pass that races a concurrent unref could underflow the
// column on SQLite (signed INTEGER, so wrap-around to a negative
// value) and confuse the orphan-blob sweeper into garbage-collecting
// a still-referenced blob. The rows-affected==0 path is graceful: the
// hash either was never registered, or was already at zero, both of
// which the caller treats as a no-op. Logged at WARN so an operator
// can spot a runaway double-unref without it surfacing as a hard
// error during a hard-delete batch.
func decRef(ctx context.Context, tx *sql.Tx, hash string, now time.Time) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE blob_refs SET ref_count = ref_count - 1, last_change_us = ? WHERE hash = ? AND ref_count > 0`,
		usMicros(now), hash)
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storesqlite: decRef rows affected: %w", err)
	}
	if n == 0 {
		slog.Warn("storesqlite: decRef no-op (already zero or unknown hash)", "hash", hash)
	}
	return nil
}

func (m *metadata) GetBlobRef(ctx context.Context, hash string) (int64, int64, error) {
	var size, refs int64
	err := m.s.db.QueryRowContext(ctx,
		`SELECT size, ref_count FROM blob_refs WHERE hash = ?`, hash).Scan(&size, &refs)
	if err != nil {
		return 0, 0, mapErr(err)
	}
	return size, refs, nil
}

// IncRefBlob increments (or inserts with count=1) the blob_refs row for
// hash. size is used only when inserting a new row (REQ-SET-03b).
func (m *metadata) IncRefBlob(ctx context.Context, hash string, size int64) error {
	if hash == "" {
		return nil
	}
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapErr(err)
	}
	defer tx.Rollback() //nolint:errcheck
	if err := incRef(ctx, tx, hash, size, m.s.clock.Now()); err != nil {
		return err
	}
	return mapErr(tx.Commit())
}

// DecRefBlob decrements the blob_refs row for hash, refusing to go below
// zero. No-op when hash is empty (REQ-SET-03b).
func (m *metadata) DecRefBlob(ctx context.Context, hash string) error {
	if hash == "" {
		return nil
	}
	tx, err := m.s.db.BeginTx(ctx, nil)
	if err != nil {
		return mapErr(err)
	}
	defer tx.Rollback() //nolint:errcheck
	if err := decRef(ctx, tx, hash, m.s.clock.Now()); err != nil {
		return err
	}
	return mapErr(tx.Commit())
}

func boolToInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func nullable(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// newUIDValidity returns a 32-bit UIDVALIDITY seeded from the given
// time. IMAP requires UIDVALIDITY to be strictly increasing across
// mailbox re-creations; using the clock's seconds-since-epoch satisfies
// that for any non-pathological clock, and adds a small random low bias
// so same-second creations still differ.
//
// rs is the entropy source for the low-byte salt. Production passes
// crypto/rand.Reader (set on the Store at Open time); tests pass a
// deterministic reader. UIDVALIDITY is opaque to clients but
// externally visible, so we prefer a non-guessable salt over math/rand
// — even though the security risk is low, the better posture costs
// nothing. On a Read failure we fall back to a zero salt so the
// timestamp alone remains usable.
func newUIDValidity(t time.Time, rs io.Reader) store.UIDValidity {
	sec := t.Unix()
	if sec <= 0 {
		sec = 1
	}
	var b [1]byte
	if rs != nil {
		_, _ = io.ReadFull(rs, b[:])
	}
	return store.UIDValidity(uint32(sec)) + store.UIDValidity(uint32(b[0]))
}

func sortStrings(s []string) {
	// Minimal insertion sort (keywords lists are short).
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}

// -- ListPrincipals ---------------------------------------------------

func (m *metadata) ListPrincipals(ctx context.Context, after store.PrincipalID, limit int) ([]store.Principal, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	// Sub-principals are not users: excluded from admin principal lists
	// and user counts (REQ-SUBACCT-06).
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, kind, canonical_email, display_name, password_hash, totp_secret,
		       quota_bytes, flags, created_at_us, updated_at_us
		  FROM principals WHERE id > ? AND kind != ? ORDER BY id ASC LIMIT ?`,
		int64(after), int64(store.PrincipalKindSubAccount), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Principal
	for rows.Next() {
		var p store.Principal
		var kind int64
		var flags int64
		var createdUs, updatedUs int64
		var totp []byte
		var id int64
		if err := rows.Scan(&id, &kind, &p.CanonicalEmail, &p.DisplayName, &p.PasswordHash,
			&totp, &p.QuotaBytes, &flags, &createdUs, &updatedUs); err != nil {
			return nil, mapErr(err)
		}
		p.ID = store.PrincipalID(id)
		p.Kind = store.PrincipalKind(kind)
		p.Flags = store.PrincipalFlags(flags)
		p.CreatedAt = fromMicros(createdUs)
		p.UpdatedAt = fromMicros(updatedUs)
		if len(totp) > 0 {
			p.TOTPSecret = totp
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// -- SearchPrincipalsByText --------------------------------------------

func (m *metadata) SearchPrincipalsByText(ctx context.Context, prefix string, limit int) ([]store.Principal, error) {
	if limit <= 0 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	lower := strings.ToLower(prefix)
	// Two groups: display-name matches (anywhere) and email prefix
	// matches (start of canonical_email). We fetch both groups in one
	// query using a computed priority column, then sort in Go to
	// guarantee determinism. The LIKE patterns use '%' to match anywhere
	// in display_name and prefix-match canonical_email from its start,
	// so a prefix containing '@' (e.g. "admin@" or "admin@exa") still
	// matches the full address "admin@example.local".
	// Sub-principals are excluded from this admin/directory-search
	// surface (REQ-SUBACCT-06).
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, kind, canonical_email, display_name, password_hash, totp_secret,
		       quota_bytes, flags, created_at_us, updated_at_us
		  FROM principals
		 WHERE (lower(display_name) LIKE ? OR lower(canonical_email) LIKE ?)
		   AND kind != ?
		 LIMIT ?`,
		"%"+lower+"%",
		lower+"%",
		int64(store.PrincipalKindSubAccount),
		limit*2, // over-fetch to ensure we can sort and trim to limit
	)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Principal
	for rows.Next() {
		var p store.Principal
		var kind int64
		var flags int64
		var createdUs, updatedUs int64
		var totp []byte
		var id int64
		if err := rows.Scan(&id, &kind, &p.CanonicalEmail, &p.DisplayName, &p.PasswordHash,
			&totp, &p.QuotaBytes, &flags, &createdUs, &updatedUs); err != nil {
			return nil, mapErr(err)
		}
		p.ID = store.PrincipalID(id)
		p.Kind = store.PrincipalKind(kind)
		p.Flags = store.PrincipalFlags(flags)
		p.CreatedAt = fromMicros(createdUs)
		p.UpdatedAt = fromMicros(updatedUs)
		if len(totp) > 0 {
			p.TOTPSecret = totp
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return store.SortPrincipalSearchResults(out, lower, limit), nil
}

// -- SearchPrincipalsByTextInDomain ------------------------------------

func (m *metadata) SearchPrincipalsByTextInDomain(ctx context.Context, prefix, domain string, limit int) ([]store.Principal, error) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return m.SearchPrincipalsByText(ctx, prefix, limit)
	}
	if limit <= 0 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	lower := strings.ToLower(prefix)
	lowerDomain := strings.ToLower(domain)
	// Sub-principals are excluded from this admin/directory-search
	// surface (REQ-SUBACCT-06).
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT id, kind, canonical_email, display_name, password_hash, totp_secret,
		       quota_bytes, flags, created_at_us, updated_at_us
		  FROM principals
		 WHERE (lower(display_name) LIKE ? OR lower(canonical_email) LIKE ?)
		   AND lower(canonical_email) LIKE ?
		   AND kind != ?
		 LIMIT ?`,
		"%"+lower+"%",
		lower+"%",
		"%@"+lowerDomain,
		int64(store.PrincipalKindSubAccount),
		limit*2, // over-fetch; Go-side sort trims to limit
	)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Principal
	for rows.Next() {
		var p store.Principal
		var kind int64
		var flags int64
		var createdUs, updatedUs int64
		var totp []byte
		var id int64
		if err := rows.Scan(&id, &kind, &p.CanonicalEmail, &p.DisplayName, &p.PasswordHash,
			&totp, &p.QuotaBytes, &flags, &createdUs, &updatedUs); err != nil {
			return nil, mapErr(err)
		}
		p.ID = store.PrincipalID(id)
		p.Kind = store.PrincipalKind(kind)
		p.Flags = store.PrincipalFlags(flags)
		p.CreatedAt = fromMicros(createdUs)
		p.UpdatedAt = fromMicros(updatedUs)
		if len(totp) > 0 {
			p.TOTPSecret = totp
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return store.SortPrincipalSearchResults(out, lower, limit), nil
}

// -- DeletePrincipal --------------------------------------------------

// cleanupOwnedMailData decrements blob refcounts for every message owned
// by pid and wipes the per-principal tables that lack ON DELETE CASCADE
// to principals (state_changes, audit_log, queue). Shared by
// DeletePrincipal for both the target principal and, when it owns
// sub-principals, each of those (REQ-SUBACCT-06: deleting the parent
// deletes its sub-accounts and their mail, not just their rows).
func cleanupOwnedMailData(ctx context.Context, tx *sql.Tx, pid int64, now time.Time) error {
	// Decrement refcounts for every blob still owned by this principal.
	// Blobs are refcounted per messages row (not per membership), so we
	// look at messages.principal_id directly.
	hashRows, err := tx.QueryContext(ctx, `
		SELECT blob_hash FROM messages WHERE principal_id = ?`,
		pid)
	if err != nil {
		return mapErr(err)
	}
	var hashes []string
	for hashRows.Next() {
		var h string
		if err := hashRows.Scan(&h); err != nil {
			hashRows.Close()
			return mapErr(err)
		}
		hashes = append(hashes, h)
	}
	hashRows.Close()
	for _, h := range hashes {
		if err := decRef(ctx, tx, h, now); err != nil {
			return err
		}
	}
	// Per-principal tables that lack ON DELETE CASCADE to principals:
	// state_changes and audit_log carry a principal_id column but are
	// not FK-bound (so the cascade does not reach them). Wipe them
	// explicitly within the same tx.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM state_changes WHERE principal_id = ?`, pid); err != nil {
		return mapErr(err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM audit_log WHERE principal_id = ?`, pid); err != nil {
		return mapErr(err)
	}
	// Phase 2 queue rows belonging to this principal: drop them and
	// decrement their body-blob refcounts so the GC reclaims bytes.
	// queue.principal_id has ON DELETE SET NULL so a forwarded row
	// (originally tied to this principal) survives, but we do want
	// to drop rows whose submitter is being removed. The migration
	// makes the FK SET NULL deliberately so Sieve-redirected rows
	// without a clear submitter context are not accidentally
	// orphaned by ON DELETE CASCADE on principal removal.
	queueRows, err := tx.QueryContext(ctx,
		`SELECT body_blob_hash FROM queue WHERE principal_id = ?`, pid)
	if err != nil {
		return mapErr(err)
	}
	var queueHashes []string
	for queueRows.Next() {
		var h string
		if err := queueRows.Scan(&h); err != nil {
			queueRows.Close()
			return mapErr(err)
		}
		queueHashes = append(queueHashes, h)
	}
	queueRows.Close()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM queue WHERE principal_id = ?`, pid); err != nil {
		return mapErr(err)
	}
	for _, h := range queueHashes {
		if h == "" {
			continue
		}
		if err := decRef(ctx, tx, h, now); err != nil {
			return err
		}
	}
	return nil
}

// checkNoOwnedMailingLists returns a store.ErrConflict-wrapping error
// naming every mailing list pid still owns, or nil when pid owns none.
// mailing_lists.owner_id is ON DELETE RESTRICT (issue #247): a list
// without an owner is not obviously valid, so DeletePrincipal refuses
// deterministically rather than either cascading the list away or
// surfacing the backend's raw constraint-violation error.
func checkNoOwnedMailingLists(ctx context.Context, tx *sql.Tx, pid int64, address string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT posting_address FROM mailing_list WHERE owner_id = ? ORDER BY posting_address`, pid)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	var addrs []string
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return mapErr(err)
		}
		addrs = append(addrs, addr)
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	if len(addrs) == 0 {
		return nil
	}
	return fmt.Errorf("account %s owns mailing list(s) %s; reassign or delete them first: %w",
		address, strings.Join(addrs, ", "), store.ErrConflict)
}

func (m *metadata) DeletePrincipal(ctx context.Context, pid store.PrincipalID) error {
	defer m.s.epochs.BumpAccounts()
	now := m.s.clock.Now().UTC()
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		// Confirm existence up-front so the caller can distinguish
		// "already gone" from "nothing to do".
		var address string
		err := tx.QueryRowContext(ctx,
			`SELECT canonical_email FROM principals WHERE id = ?`, int64(pid)).Scan(&address)
		if err != nil {
			return mapErr(err)
		}
		// Sub-principals owned by pid (REQ-SUBACCT-06): their mail and
		// per-principal bookkeeping are cleaned up here, before the
		// cascading delete below removes the sub-principal rows
		// themselves (and, via their own principal_id FKs, their
		// mailboxes/messages) -- FK cascade alone does not run blob
		// refcount / state_changes / audit_log / queue cleanup.
		subRows, err := tx.QueryContext(ctx,
			`SELECT id FROM principals WHERE parent_principal_id = ?`, int64(pid))
		if err != nil {
			return mapErr(err)
		}
		var subIDs []int64
		for subRows.Next() {
			var sid int64
			if err := subRows.Scan(&sid); err != nil {
				subRows.Close()
				return mapErr(err)
			}
			subIDs = append(subIDs, sid)
		}
		subRows.Close()
		// mailing_lists.owner_id has no cascade (ON DELETE RESTRICT, so
		// an unowned list is never left silently orphaned, issue #247):
		// pre-check for lists this principal still owns and refuse with
		// a named ErrConflict before the DELETE below would otherwise
		// hit the raw, backend-specific constraint violation.
		if err := checkNoOwnedMailingLists(ctx, tx, int64(pid), address); err != nil {
			return err
		}
		for _, sid := range subIDs {
			if err := cleanupOwnedMailData(ctx, tx, sid, now); err != nil {
				return err
			}
		}
		// A sub-principal's refused external accounts are reported on its
		// parent, which stays.
		if err := forgetSubPrincipalRefusalsTx(ctx, tx, pid, now); err != nil {
			return err
		}
		if err := cleanupOwnedMailData(ctx, tx, int64(pid), now); err != nil {
			return err
		}
		// An IMAP import of a surviving principal that is bound to one of the
		// removed identities goes with it.
		if err := forgetIdentityImportRefusalsTx(ctx, tx, now,
			`SELECT a.id FROM imapimport_account a
			   JOIN jmap_identities i ON i.id = a.identity_id
			  WHERE i.principal_id IN (SELECT id FROM principals WHERE id = ?1 OR parent_principal_id = ?1)
			    AND a.principal_id NOT IN (SELECT id FROM principals WHERE id = ?1 OR parent_principal_id = ?1)`,
			int64(pid)); err != nil {
			return err
		}
		// principals cascades to aliases, oidc_links, api_keys, mailboxes,
		// jmap_states, and sub-principals (parent_principal_id); mailboxes
		// cascades to messages. Blob refs stay (GC sweeps later). grants
		// rows referencing the deleted principal as subject (including
		// mailbox ACL grants, epic #210) are NOT cascaded -- subject_id
		// carries no FK by design (#182), so a grant naming a deleted
		// grantee simply becomes inert (principal ids are monotonic and
		// never reused); granted_by rows referencing this principal as
		// the granting actor are SET NULL, not deleted.
		if err := keepASuperAdmin(ctx, tx, pid); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx,
			`DELETE FROM principals WHERE id = ?`, int64(pid))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
	if err == nil {
		m.s.signIns.End(pid)
	}
	return err
}

// -- ListOIDCProviders / DeleteOIDCProvider / UnlinkOIDC --------------

func (m *metadata) ListOIDCProviders(ctx context.Context) ([]store.OIDCProvider, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT name, issuer_url, client_id, client_secret_ref, scopes_csv,
		       auto_provision, auto_provision_domain, authz_trusted,
		       second_factor, second_factor_amr, created_at_us
		  FROM oidc_providers ORDER BY name`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.OIDCProvider
	for rows.Next() {
		var p store.OIDCProvider
		var scopes, amr string
		var auto, authzTrusted, secondFactor int64
		var createdUs int64
		if err := rows.Scan(&p.Name, &p.IssuerURL, &p.ClientID, &p.ClientSecretRef,
			&scopes, &auto, &p.AutoProvisionDomain, &authzTrusted,
			&secondFactor, &amr, &createdUs); err != nil {
			return nil, mapErr(err)
		}
		if scopes != "" {
			p.Scopes = strings.Split(scopes, ",")
		}
		p.AutoProvision = auto != 0
		p.AuthzTrusted = authzTrusted != 0
		p.SecondFactor = secondFactor != 0
		if amr != "" {
			p.SecondFactorAMR = strings.Split(amr, ",")
		}
		p.CreatedAt = fromMicros(createdUs)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *metadata) SetOIDCProviderAuthzTrusted(ctx context.Context, providerName string, trusted bool) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE oidc_providers SET authz_trusted = ? WHERE name = ?`,
			boolToInt(trusted), providerName)
		if err != nil {
			return mapErr(err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetOIDCProviderSecondFactor(ctx context.Context, providerName string, enabled bool, amr []string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE oidc_providers SET second_factor = ?, second_factor_amr = ? WHERE name = ?`,
			boolToInt(enabled), strings.Join(amr, ","), providerName)
		if err != nil {
			return mapErr(err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) SetOIDCProviderAutoProvision(ctx context.Context, providerName string, enabled bool, domain string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE oidc_providers SET auto_provision = ?, auto_provision_domain = ? WHERE name = ?`,
			boolToInt(enabled), domain, providerName)
		if err != nil {
			return mapErr(err)
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) DeleteOIDCProvider(ctx context.Context, id store.OIDCProviderID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// oidc_links FK to oidc_providers cascades on delete — the two
		// rows land together.
		res, err := tx.ExecContext(ctx,
			`DELETE FROM oidc_providers WHERE name = ?`, string(id))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) UnlinkOIDC(ctx context.Context, pid store.PrincipalID, providerID store.OIDCProviderID) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM oidc_links WHERE principal_id = ? AND provider_name = ?`,
			int64(pid), string(providerID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// -- cursors ----------------------------------------------------------

func (m *metadata) GetFTSCursor(ctx context.Context, key string) (uint64, error) {
	var seq int64
	err := m.s.db.QueryRowContext(ctx,
		`SELECT seq FROM cursors WHERE key = ?`, key).Scan(&seq)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, mapErr(err)
	}
	return uint64(seq), nil
}

func (m *metadata) SetFTSCursor(ctx context.Context, key string, seq uint64) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO cursors (key, seq) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET seq = excluded.seq`,
			key, int64(seq))
		return mapErr(err)
	})
}

// -- audit log --------------------------------------------------------

// encodeAuditMetadata marshals the Metadata map to canonical JSON
// (keys sorted) so backup diffs are stable. Empty or nil input yields
// an empty string so the column stays compact for the common case.
func encodeAuditMetadata(meta map[string]string) (string, error) {
	if len(meta) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf strings.Builder
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return "", err
		}
		vb, err := json.Marshal(meta[k])
		if err != nil {
			return "", err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.String(), nil
}

func decodeAuditMetadata(s string) (map[string]string, error) {
	if s == "" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil, fmt.Errorf("storesqlite: decode audit metadata: %w", err)
	}
	return out, nil
}

// encodeStringSliceJSON serialises a (possibly nil) slice to a compact
// JSON array string for storage. nil and empty both produce "[]".
func encodeStringSliceJSON(v []string) string {
	if len(v) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// decodeStringSliceJSON deserialises a JSON array from the database.
// Empty / invalid strings return nil (no constraint).
func decodeStringSliceJSON(s string) []string {
	if s == "" || s == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		return nil
	}
	return out
}

// auditPrincipalID extracts the principal-id from a subject of the
// form "principal:<id>" for indexing; 0 if the subject refers to
// something else. Actions "upon" a principal and actions "by" a
// principal (ActorKind == ActorPrincipal) are both indexed to the same
// column so ListAuditLog(PrincipalID=...) returns either class.
func auditPrincipalID(e store.AuditLogEntry) int64 {
	if strings.HasPrefix(e.Subject, "principal:") {
		if id, err := strconv.ParseUint(strings.TrimPrefix(e.Subject, "principal:"), 10, 64); err == nil {
			return int64(id)
		}
	}
	if e.ActorKind == store.ActorPrincipal {
		if id, err := strconv.ParseUint(e.ActorID, 10, 64); err == nil {
			return int64(id)
		}
	}
	return 0
}

func (m *metadata) AppendAuditLog(ctx context.Context, entry store.AuditLogEntry) error {
	metaJSON, err := encodeAuditMetadata(entry.Metadata)
	if err != nil {
		return err
	}
	at := entry.At
	if at.IsZero() {
		at = m.s.clock.Now().UTC()
	}
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO audit_log (at_us, actor_kind, actor_id, action, subject,
			  remote_addr, outcome, message, metadata_json, principal_id, domain)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			usMicros(at), int64(entry.ActorKind), entry.ActorID, entry.Action, entry.Subject,
			entry.RemoteAddr, int64(entry.Outcome), entry.Message, metaJSON,
			auditPrincipalID(entry), entry.Domain)
		return mapErr(err)
	})
}

// -- GetMailboxByName / ListMessages / SetMailboxSubscribed / RenameMailbox --

func (m *metadata) GetMailboxByName(ctx context.Context, pid store.PrincipalID, name string) (store.Mailbox, error) {
	row := m.s.db.QueryRowContext(ctx, `
		SELECT id, principal_id, parent_id, name, attributes, uidvalidity, uidnext,
		       highest_modseq, created_at_us, updated_at_us, color_hex, sort_order,
		       disposition, priority
		  FROM mailboxes WHERE principal_id = ? AND name = ?`,
		int64(pid), name)
	return scanMailbox(row)
}

// CountMessages computes (total, unread) for a mailbox in one SQL
// aggregate. Hits idx_message_mailboxes_mailbox_uid; the row's flags
// column is read for the unread test (\Seen = MessageFlagSeen = 1).
// For a mailbox that does not itself carry MailboxAttrJunk or
// MailboxAttrTrash, a message that also holds a membership in a
// Junk- or Trash-attributed mailbox is excluded from both total and
// unread (issue #313); Junk's and Trash's own counts see every
// member message. A membership row with an active snooze
// (snoozed_until_us set -- non-null iff the row's keywords_csv holds
// "$snoozed", per the atomicity invariant enforced at the store
// boundary) is excluded from every mailbox's counts until it wakes
// (issue #494), matching the folder-view query's own "$snoozed"
// exclusion (issue #468); there is no dedicated Snoozed mailbox whose
// own counts need the row back. See store.Metadata for the contract.
func (m *metadata) CountMessages(ctx context.Context, mailboxID store.MailboxID) (int64, int64, error) {
	const q = `
		SELECT
			COUNT(*) AS total,
			COALESCE(SUM(CASE WHEN (mm.flags & 1) = 0 THEN 1 ELSE 0 END), 0) AS unread
		FROM message_mailboxes mm
		WHERE mm.mailbox_id = ?
		  AND mm.snoozed_until_us IS NULL
		  AND (
		    (SELECT attributes FROM mailboxes WHERE id = ?) & ? != 0
		    OR NOT EXISTS (
		      SELECT 1 FROM message_mailboxes mm2
		      JOIN mailboxes mb2 ON mb2.id = mm2.mailbox_id
		      WHERE mm2.message_id = mm.message_id AND (mb2.attributes & ?) != 0
		    )
		  )`
	mask := int64(store.MailboxAttrTrash | store.MailboxAttrJunk)
	var total, unread int64
	if err := m.s.db.QueryRowContext(ctx, q, int64(mailboxID), int64(mailboxID), mask, mask).Scan(&total, &unread); err != nil {
		return 0, 0, fmt.Errorf("storesqlite: count messages: %w", err)
	}
	return total, unread, nil
}

// CountThreads computes (totalThreads, unreadThreads) for a mailbox in
// one SQL aggregate, joining message_mailboxes to messages for the
// effective_thread key (thread_id, or the message's own id when
// thread_id is 0, per migration 0070). Hits idx_message_mailboxes_mailbox_uid
// for the mailbox_id filter and the messages primary key for the join;
// same access shape as ListMessages. Applies the same Junk/Trash
// membership exclusion (issue #313) and the same snooze exclusion
// (issue #494) as CountMessages. See store.Metadata for the contract.
func (m *metadata) CountThreads(ctx context.Context, mailboxID store.MailboxID) (int64, int64, error) {
	const q = `
		SELECT
			COUNT(DISTINCT (CASE WHEN m.thread_id = 0 THEN m.id ELSE m.thread_id END)) AS total_threads,
			COUNT(DISTINCT (CASE WHEN (mm.flags & 1) = 0
			                THEN (CASE WHEN m.thread_id = 0 THEN m.id ELSE m.thread_id END)
			                END)) AS unread_threads
		FROM message_mailboxes mm
		JOIN messages m ON m.id = mm.message_id
		WHERE mm.mailbox_id = ?
		  AND mm.snoozed_until_us IS NULL
		  AND (
		    (SELECT attributes FROM mailboxes WHERE id = ?) & ? != 0
		    OR NOT EXISTS (
		      SELECT 1 FROM message_mailboxes mm2
		      JOIN mailboxes mb2 ON mb2.id = mm2.mailbox_id
		      WHERE mm2.message_id = mm.message_id AND (mb2.attributes & ?) != 0
		    )
		  )`
	mask := int64(store.MailboxAttrTrash | store.MailboxAttrJunk)
	var total, unread int64
	if err := m.s.db.QueryRowContext(ctx, q, int64(mailboxID), int64(mailboxID), mask, mask).Scan(&total, &unread); err != nil {
		return 0, 0, fmt.Errorf("storesqlite: count threads: %w", err)
	}
	return total, unread, nil
}

func (m *metadata) ListMessages(ctx context.Context, mailboxID store.MailboxID, filter store.MessageFilter) ([]store.Message, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	// ReceivedBefore adds an optional time-range predicate. The column
	// internal_date_us is used (matches InternalDate on the Message type)
	// because it is always set and indexed alongside the mailbox_id foreign
	// key. 0 means "no constraint" — callers that do not set ReceivedBefore
	// get the previous behaviour.
	var receivedBeforeUs int64
	if filter.ReceivedBefore != nil {
		receivedBeforeUs = usMicros(*filter.ReceivedBefore)
	}
	var rows *sql.Rows
	var err error
	if receivedBeforeUs > 0 {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT m.id, m.principal_id, m.blob_hash, m.blob_size, m.internal_date_us,
			       m.received_at_us, m.size, m.thread_id,
			       m.env_subject, m.env_from, m.env_to, m.env_cc, m.env_bcc, m.env_reply_to,
			       m.env_message_id, m.env_in_reply_to, m.env_references, m.env_date_us,
			       m.internalize_pending, m.preview, m.has_attachment, m.body_meta_computed,
			       m.ingest_source, m.ingest_source_ref,
			       mm.mailbox_id, mm.uid, mm.modseq, mm.flags, mm.keywords_csv, mm.snoozed_until_us, mm.wake_mailbox_id, mm.received_to
			  FROM messages m
			  JOIN message_mailboxes mm ON mm.message_id = m.id
			 WHERE mm.mailbox_id = ? AND mm.uid > ? AND m.internal_date_us < ?
			 ORDER BY mm.uid ASC LIMIT ?`,
			int64(mailboxID), int64(filter.AfterUID), receivedBeforeUs, limit)
	} else {
		rows, err = m.s.db.QueryContext(ctx, `
			SELECT m.id, m.principal_id, m.blob_hash, m.blob_size, m.internal_date_us,
			       m.received_at_us, m.size, m.thread_id,
			       m.env_subject, m.env_from, m.env_to, m.env_cc, m.env_bcc, m.env_reply_to,
			       m.env_message_id, m.env_in_reply_to, m.env_references, m.env_date_us,
			       m.internalize_pending, m.preview, m.has_attachment, m.body_meta_computed,
			       m.ingest_source, m.ingest_source_ref,
			       mm.mailbox_id, mm.uid, mm.modseq, mm.flags, mm.keywords_csv, mm.snoozed_until_us, mm.wake_mailbox_id, mm.received_to
			  FROM messages m
			  JOIN message_mailboxes mm ON mm.message_id = m.id
			 WHERE mm.mailbox_id = ? AND mm.uid > ?
			 ORDER BY mm.uid ASC LIMIT ?`,
			int64(mailboxID), int64(filter.AfterUID), limit)
	}
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// queryEmailFastHardLimit is the per-call ceiling on returned rows when
// the caller passes Limit == 0. It is large enough to satisfy
// "give me every id" callers (collapseThreads over-fetch, full-account
// scans by power users) but small enough that a runaway client cannot
// pin a connection on a 10M-row result.
const queryEmailFastHardLimit = 200_000

func (m *metadata) QueryEmailFast(
	ctx context.Context,
	principalID store.PrincipalID,
	opts store.EmailQueryFastOpts,
) (store.EmailQueryFastResult, error) {
	if opts.Position < 0 {
		return store.EmailQueryFastResult{},
			fmt.Errorf("storesqlite: QueryEmailFast: negative position %d", opts.Position)
	}
	limit := opts.Limit
	if limit <= 0 || limit > queryEmailFastHardLimit {
		limit = queryEmailFastHardLimit
	}

	// Build a single WHERE clause that the SELECT id list and the
	// optional COUNT(*) share verbatim. The principal_id filter on
	// messages.m is the access-control fence: the JMAP layer must
	// translate ACL-shared mailbox lookups into a slow-path call,
	// since this fence excludes them.
	var (
		where []string
		args  []any
	)
	where = append(where, "m.principal_id = ?")
	args = append(args, int64(principalID))

	if opts.InMailbox != nil {
		where = append(where, "mm.mailbox_id = ?")
		args = append(args, int64(*opts.InMailbox))
	} else {
		// Without a mailbox to join on, join each message to its
		// canonical membership (the lowest mailbox_id, the row an
		// unscoped GetMessage reads its keywords from) so the result
		// lists every message once and keyword predicates see the
		// keywords Email/get reports.
		where = append(where, "mm.mailbox_id = (SELECT MIN(mm1.mailbox_id) "+
			"FROM message_mailboxes mm1 WHERE mm1.message_id = m.id)")
	}
	if len(opts.InMailboxOtherThan) > 0 {
		phs := make([]string, len(opts.InMailboxOtherThan))
		for i, id := range opts.InMailboxOtherThan {
			phs[i] = "?"
			args = append(args, int64(id))
		}
		// A message can sit in more than one mailbox (message_mailboxes has
		// one row per membership). Excluding it requires checking every row
		// for the message, not just the row the outer JOIN happened to pick
		// for this WHERE evaluation -- a per-joined-row "mm.mailbox_id NOT IN
		// (...)" is a no-op whenever InMailbox also restricts the join to a
		// different, non-excluded mailbox_id (issue #310: a label-mailbox
		// row always satisfies that per-row check even when the same
		// message also has a Junk membership row).
		where = append(where, "NOT EXISTS (SELECT 1 FROM message_mailboxes mm2 "+
			"WHERE mm2.message_id = m.id AND mm2.mailbox_id IN ("+strings.Join(phs, ",")+"))")
	}
	if len(opts.NotInMailbox) > 0 {
		phs := make([]string, len(opts.NotInMailbox))
		for i, id := range opts.NotInMailbox {
			phs[i] = "?"
			args = append(args, int64(id))
		}
		// notInMailbox (issue #467): reject the message when it holds a
		// membership in any listed mailbox, checked across every
		// message_mailboxes row for the message (not just the row the
		// outer JOIN happened to pick), same reasoning as
		// InMailboxOtherThan above.
		where = append(where, "NOT EXISTS (SELECT 1 FROM message_mailboxes mm3 "+
			"WHERE mm3.message_id = m.id AND mm3.mailbox_id IN ("+strings.Join(phs, ",")+"))")
	}
	if opts.Before != nil {
		where = append(where, "m.received_at_us < ?")
		args = append(args, usMicros(*opts.Before))
	}
	if opts.After != nil {
		where = append(where, "m.received_at_us > ?")
		args = append(args, usMicros(*opts.After))
	}
	if opts.MinSize != nil {
		where = append(where, "m.size >= ?")
		args = append(args, *opts.MinSize)
	}
	if opts.MaxSize != nil {
		where = append(where, "m.size <= ?")
		args = append(args, *opts.MaxSize)
	}
	// $snoozed is a message-level property: the reminder sits on exactly
	// one membership, which need not be the canonical row the join picks
	// (a lower-id Trash membership may be canonical), so it is probed
	// across every membership.
	const snoozedProbe = "EXISTS (SELECT 1 FROM message_mailboxes mm4 " +
		"WHERE mm4.message_id = m.id AND mm4.snoozed_until_us IS NOT NULL)"
	if strings.EqualFold(opts.HasKeyword, "$snoozed") {
		where = append(where, snoozedProbe)
	} else if opts.HasKeyword != "" {
		if bit, ok := store.SystemKeywordFlag(opts.HasKeyword); ok {
			where = append(where, "(mm.flags & ?) != 0")
			args = append(args, int64(bit))
		} else {
			// instr-with-comma-padding avoids a substring false match
			// (e.g. "$cat" matching "$category-foo"). keywords_csv is
			// stored lowercase (UpdateMessageFlags lowercases on insert);
			// lowercase the probe here so the JMAP layer can pass through
			// the wire-form keyword unchanged.
			where = append(where, "instr(',' || mm.keywords_csv || ',', ?) > 0")
			args = append(args, ","+strings.ToLower(opts.HasKeyword)+",")
		}
	}
	if strings.EqualFold(opts.NotKeyword, "$snoozed") {
		where = append(where, "NOT "+snoozedProbe)
	} else if opts.NotKeyword != "" {
		if bit, ok := store.SystemKeywordFlag(opts.NotKeyword); ok {
			where = append(where, "(mm.flags & ?) = 0")
			args = append(args, int64(bit))
		} else {
			where = append(where, "instr(',' || mm.keywords_csv || ',', ?) = 0")
			args = append(args, ","+strings.ToLower(opts.NotKeyword)+",")
		}
	}
	whereClause := strings.Join(where, " AND ")

	sortCol := "m.received_at_us"
	switch opts.SortBy {
	case store.EmailQueryFastSortSentAt:
		sortCol = "m.env_date_us"
	case store.EmailQueryFastSortSize:
		sortCol = "m.size"
	case store.EmailQueryFastSortID:
		sortCol = "m.id"
	case "", store.EmailQueryFastSortReceivedAt:
		sortCol = "m.received_at_us"
	default:
		return store.EmailQueryFastResult{},
			fmt.Errorf("storesqlite: QueryEmailFast: unsupported sort %q", opts.SortBy)
	}
	dir := "DESC"
	if opts.SortAscending {
		dir = "ASC"
	}

	listSQL := "SELECT m.id, m.thread_id FROM messages m " +
		"JOIN message_mailboxes mm ON mm.message_id = m.id " +
		"WHERE " + whereClause +
		" ORDER BY " + sortCol + " " + dir + ", m.id " + dir +
		" LIMIT ? OFFSET ?"
	listArgs := append(append([]any{}, args...), int64(limit), int64(opts.Position))

	rows, err := m.s.db.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return store.EmailQueryFastResult{}, mapErr(err)
	}
	defer rows.Close()
	out := store.EmailQueryFastResult{
		IDs:       make([]store.MessageID, 0, 64),
		ThreadIDs: make([]uint64, 0, 64),
	}
	for rows.Next() {
		var id, tid int64
		if err := rows.Scan(&id, &tid); err != nil {
			return store.EmailQueryFastResult{}, fmt.Errorf("storesqlite: QueryEmailFast scan: %w", err)
		}
		out.IDs = append(out.IDs, store.MessageID(id))
		out.ThreadIDs = append(out.ThreadIDs, uint64(tid))
	}
	if err := rows.Err(); err != nil {
		return store.EmailQueryFastResult{}, mapErr(err)
	}

	if opts.CalculateTotal {
		countSQL := "SELECT COUNT(*) FROM messages m " +
			"JOIN message_mailboxes mm ON mm.message_id = m.id " +
			"WHERE " + whereClause
		var n int64
		if err := m.s.db.QueryRowContext(ctx, countSQL, args...).Scan(&n); err != nil {
			return store.EmailQueryFastResult{}, mapErr(err)
		}
		out.Total = int(n)
	}
	return out, nil
}

func (m *metadata) ListThreadsByKeys(
	ctx context.Context,
	principalID store.PrincipalID,
	keys []uint64,
) (map[uint64][]store.ThreadMessageRow, error) {
	if len(keys) == 0 {
		return map[uint64][]store.ThreadMessageRow{}, nil
	}
	args := make([]any, 0, 1+len(keys)*2)
	args = append(args, int64(principalID))
	threadPhs := make([]string, len(keys))
	idPhs := make([]string, len(keys))
	for i, k := range keys {
		threadPhs[i] = "?"
		idPhs[i] = "?"
		args = append(args, int64(k))
	}
	for _, k := range keys {
		args = append(args, int64(k))
	}
	q := "SELECT " +
		"  CASE WHEN thread_id = 0 THEN id ELSE thread_id END AS k, " +
		"  id, received_at_us " +
		"FROM messages " +
		"WHERE principal_id = ? " +
		"  AND ( thread_id IN (" + strings.Join(threadPhs, ",") + ") " +
		"     OR (thread_id = 0 AND id IN (" + strings.Join(idPhs, ",") + ")) )"
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make(map[uint64][]store.ThreadMessageRow, len(keys))
	for rows.Next() {
		var k, id, recUs int64
		if err := rows.Scan(&k, &id, &recUs); err != nil {
			return nil, fmt.Errorf("storesqlite: ListThreadsByKeys scan: %w", err)
		}
		key := uint64(k)
		out[key] = append(out[key], store.ThreadMessageRow{
			Key:        key,
			MessageID:  store.MessageID(id),
			ReceivedAt: fromMicros(recUs),
		})
	}
	return out, rows.Err()
}

func (m *metadata) SetMailboxSubscribed(ctx context.Context, mailboxID store.MailboxID, subscribed bool) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var attrs int64
		if err := tx.QueryRowContext(ctx,
			`SELECT attributes FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&attrs); err != nil {
			return mapErr(err)
		}
		bit := int64(store.MailboxAttrSubscribed)
		if subscribed {
			attrs |= bit
		} else {
			attrs &^= bit
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET attributes = ?, updated_at_us = ? WHERE id = ?`,
			attrs, usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

func (m *metadata) RenameMailbox(ctx context.Context, mailboxID store.MailboxID, newName string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Fetch principal_id to scope the conflict check.
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		// Collision check within the owning principal.
		var other int64
		err := tx.QueryRowContext(ctx,
			`SELECT id FROM mailboxes WHERE principal_id = ? AND name = ? AND id != ?`,
			pid, newName, int64(mailboxID)).Scan(&other)
		if err == nil {
			return fmt.Errorf("mailbox %q: %w", newName, store.ErrConflict)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET name = ?, updated_at_us = ? WHERE id = ?`,
			newName, usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindMailbox, uint64(mailboxID), 0, store.ChangeOpUpdated, now)
	})
}

// MoveMailbox implements store.Metadata.MoveMailbox: updates the
// parent_id column and appends a change-feed entry.
func (m *metadata) MoveMailbox(ctx context.Context, mailboxID store.MailboxID, newParentID store.MailboxID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET parent_id = ?, updated_at_us = ? WHERE id = ?`,
			int64(newParentID), usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindMailbox, uint64(mailboxID), 0, store.ChangeOpUpdated, now)
	})
}

// SetMailboxSortOrder implements store.Metadata.SetMailboxSortOrder:
// updates sort_order and appends a change-feed entry.
func (m *metadata) SetMailboxSortOrder(ctx context.Context, mailboxID store.MailboxID, sortOrder uint32) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET sort_order = ?, updated_at_us = ? WHERE id = ?`,
			int64(sortOrder), usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindMailbox, uint64(mailboxID), 0, store.ChangeOpUpdated, now)
	})
}

// SetMailboxColor implements REQ-PROTO-56 / REQ-STORE-34. The colour is
// validated against the "#RRGGBB" hex literal grammar before any SQL is
// emitted; nil clears the column so the JMAP "color is unset" semantic
// (clients render their own default) round-trips.
func (m *metadata) SetMailboxColor(ctx context.Context, mailboxID store.MailboxID, color *string) error {
	if color != nil && !validMailboxColor(*color) {
		return fmt.Errorf("color %q: %w", *color, store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var v any
		if color != nil {
			v = *color
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET color_hex = ?, updated_at_us = ? WHERE id = ?`,
			v, usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return nil
	})
}

// SetMailboxDisposition implements store.Metadata.SetMailboxDisposition
// (issue #333, ADR-0004): validates the enum, updates the column, and
// appends an (EntityKindMailbox, ChangeOpUpdated) change-feed entry so
// Mailbox/changes reports the new disposition.
func (m *metadata) SetMailboxDisposition(ctx context.Context, mailboxID store.MailboxID, disposition store.MailboxDisposition) error {
	if !store.ValidMailboxDisposition(disposition) {
		return fmt.Errorf("disposition %q: %w", disposition, store.ErrInvalidArgument)
	}
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET disposition = ?, updated_at_us = ? WHERE id = ?`,
			string(disposition), usMicros(now), int64(mailboxID))
		if err != nil {
			return mapErr(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("storesqlite: rows affected: %w", err)
		}
		if n == 0 {
			return store.ErrNotFound
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindMailbox, uint64(mailboxID), 0, store.ChangeOpUpdated, now)
	})
}

// mailboxPriorityEntry is one row of the principal's ranked-label list
// as tracked by ReorderMailboxPriority: an id and its priority (old or
// intended new value, depending on context).
type mailboxPriorityEntry struct {
	id  int64
	pri int64
}

// rankedMailboxPriorities returns principalID's ranked mailboxes
// (priority IS NOT NULL), excluding excludeID (0 to exclude none),
// ordered by priority ascending then id ascending -- the input order
// ReorderMailboxPriority and DeleteMailbox's post-delete renumbering
// both build their target dense ordering from.
func rankedMailboxPriorities(ctx context.Context, tx *sql.Tx, principalID store.PrincipalID, excludeID int64) ([]mailboxPriorityEntry, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, priority FROM mailboxes
		   WHERE principal_id = ? AND priority IS NOT NULL AND id != ?
		  ORDER BY priority ASC, id ASC`,
		int64(principalID), excludeID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []mailboxPriorityEntry
	for rows.Next() {
		var e mailboxPriorityEntry
		if err := rows.Scan(&e.id, &e.pri); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err)
	}
	return out, nil
}

// applyDenseMailboxPriorities writes ids[i] -> priority i for every
// mailbox in ids whose current value (looked up in oldOf) differs, and
// appends an (EntityKindMailbox, ChangeOpUpdated) change-feed entry for
// each write, so JMAP Mailbox/changes reports every relabelled rank.
// Shared by ReorderMailboxPriority and DeleteMailbox's renumbering of
// the survivors after a ranked label is removed.
func applyDenseMailboxPriorities(ctx context.Context, tx *sql.Tx, principalID store.PrincipalID, ids []int64, oldOf map[int64]*int64, now time.Time) error {
	for i, id := range ids {
		np := int64(i)
		old := oldOf[id]
		if old != nil && *old == np {
			continue
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE mailboxes SET priority = ?, updated_at_us = ? WHERE id = ?`,
			np, usMicros(now), id); err != nil {
			return mapErr(err)
		}
		if err := appendStateChange(ctx, tx, principalID,
			store.EntityKindMailbox, uint64(id), 0, store.ChangeOpUpdated, now); err != nil {
			return err
		}
	}
	return nil
}

// ReorderMailboxPriority implements store.Metadata.ReorderMailboxPriority
// (issue #333, REQ-CAT-10). It reads the principal's current ranked
// labels (priority IS NOT NULL, excluding mailboxID), computes the
// target dense ordering, and writes back only the rows whose priority
// value actually changes -- each such write appends an
// (EntityKindMailbox, ChangeOpUpdated) change-feed entry in the same
// transaction, so JMAP Mailbox/changes reports every mailbox whose rank
// moved.
func (m *metadata) ReorderMailboxPriority(ctx context.Context, principalID store.PrincipalID, mailboxID store.MailboxID, newRank *int) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		var curPriority sql.NullInt64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id, priority FROM mailboxes WHERE id = ?`, int64(mailboxID)).
			Scan(&pid, &curPriority); err != nil {
			return mapErr(err)
		}
		if store.PrincipalID(pid) != principalID {
			return store.ErrNotFound
		}

		others, err := rankedMailboxPriorities(ctx, tx, principalID, int64(mailboxID))
		if err != nil {
			return err
		}

		var curPtr *int64
		if curPriority.Valid {
			v := curPriority.Int64
			curPtr = &v
		}

		otherIDs := make([]int64, len(others))
		for i, o := range others {
			otherIDs[i] = o.id
		}

		// idsFinal is the target dense ordering: others with mailboxID
		// inserted at the clamped position, or omitted entirely when
		// unranking. Every entry (including the untouched ones) is
		// walked below so a removal from the middle renumbers the
		// labels that shift down, not just an insertion.
		var idsFinal []int64
		if newRank == nil {
			idsFinal = otherIDs
		} else {
			pos := *newRank
			if pos < 0 {
				pos = 0
			}
			if pos > len(others) {
				pos = len(others)
			}
			idsFinal = make([]int64, 0, len(others)+1)
			idsFinal = append(idsFinal, otherIDs[:pos]...)
			idsFinal = append(idsFinal, int64(mailboxID))
			idsFinal = append(idsFinal, otherIDs[pos:]...)
		}

		oldOf := make(map[int64]*int64, len(others)+1)
		for _, o := range others {
			v := o.pri
			oldOf[o.id] = &v
		}
		oldOf[int64(mailboxID)] = curPtr

		if err := applyDenseMailboxPriorities(ctx, tx, principalID, idsFinal, oldOf, now); err != nil {
			return err
		}
		if newRank == nil && curPtr != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE mailboxes SET priority = NULL, updated_at_us = ? WHERE id = ?`,
				usMicros(now), int64(mailboxID)); err != nil {
				return mapErr(err)
			}
			if err := appendStateChange(ctx, tx, principalID,
				store.EntityKindMailbox, uint64(mailboxID), 0, store.ChangeOpUpdated, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// CountPinnedMailboxes implements store.Metadata.CountPinnedMailboxes
// (REQ-CAT-11): the count of principalID's mailboxes whose disposition
// is MailboxDispositionPinned.
func (m *metadata) CountPinnedMailboxes(ctx context.Context, principalID store.PrincipalID) (int, error) {
	var n int
	err := m.s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mailboxes WHERE principal_id = ? AND disposition = ?`,
		int64(principalID), string(store.MailboxDispositionPinned)).Scan(&n)
	if err != nil {
		return 0, mapErr(err)
	}
	return n, nil
}

// validMailboxColor reports whether s matches the JMAP Mailbox.color
// grammar "#RRGGBB" (six hex digits, leading '#'). Lowercase + uppercase
// hex are both accepted; the value is stored verbatim so clients see
// what they wrote.
func validMailboxColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
		case c >= 'a' && c <= 'f':
		case c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// -- Sieve scripts ----------------------------------------------------

func (m *metadata) GetSieveScript(ctx context.Context, pid store.PrincipalID) (string, error) {
	var script string
	err := m.s.db.QueryRowContext(ctx,
		`SELECT script FROM sieve_scripts WHERE principal_id = ?`, int64(pid)).Scan(&script)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", mapErr(err)
	}
	return script, nil
}

func (m *metadata) SetSieveScript(ctx context.Context, pid store.PrincipalID, text string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		if text == "" {
			_, err := tx.ExecContext(ctx,
				`DELETE FROM sieve_scripts WHERE principal_id = ?`, int64(pid))
			return mapErr(err)
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sieve_scripts (principal_id, script, updated_at_us)
			VALUES (?, ?, ?)
			ON CONFLICT(principal_id) DO UPDATE SET script = excluded.script, updated_at_us = excluded.updated_at_us`,
			int64(pid), text, usMicros(now))
		return mapErr(err)
	})
}

func (m *metadata) GetUserSieveScript(ctx context.Context, pid store.PrincipalID) (string, error) {
	var script string
	err := m.s.db.QueryRowContext(ctx,
		`SELECT COALESCE(user_script, '') FROM sieve_scripts WHERE principal_id = ?`, int64(pid)).Scan(&script)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", mapErr(err)
	}
	return script, nil
}

func (m *metadata) SetUserSieveScript(ctx context.Context, pid store.PrincipalID, text string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Upsert the row. On insert we set user_script; on conflict we only
		// update user_script (the effective script column is managed
		// separately by recompileAndPersist via SetSieveScript).
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sieve_scripts (principal_id, script, user_script, updated_at_us)
			VALUES (?, '', ?, ?)
			ON CONFLICT(principal_id) DO UPDATE
			  SET user_script = excluded.user_script,
			      updated_at_us = excluded.updated_at_us`,
			int64(pid), text, usMicros(now))
		return mapErr(err)
	})
}

// -- ManageSieve named scripts (RFC 5804) ----------------------------

func (m *metadata) ListSieveScripts(ctx context.Context, pid store.PrincipalID) ([]store.NamedSieveScript, error) {
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT name, is_active, updated_at_us
		  FROM sieve_named_scripts
		 WHERE principal_id = ?
		 ORDER BY name ASC`, int64(pid))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.NamedSieveScript
	for rows.Next() {
		var name string
		var active int64
		var updUs int64
		if err := rows.Scan(&name, &active, &updUs); err != nil {
			return nil, mapErr(err)
		}
		out = append(out, store.NamedSieveScript{
			Name:      name,
			IsActive:  active != 0,
			UpdatedAt: fromMicros(updUs),
		})
	}
	return out, mapErr(rows.Err())
}

func (m *metadata) GetSieveScriptByName(ctx context.Context, pid store.PrincipalID, name string) (string, error) {
	var script string
	err := m.s.db.QueryRowContext(ctx,
		`SELECT script FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
		int64(pid), name).Scan(&script)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", store.ErrNotFound
		}
		return "", mapErr(err)
	}
	return script, nil
}

func (m *metadata) PutSieveScriptByName(ctx context.Context, pid store.PrincipalID, name, text string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sieve_named_scripts (principal_id, name, script, is_active, updated_at_us)
			VALUES (?, ?, ?, 0, ?)
			ON CONFLICT(principal_id, name) DO UPDATE
			  SET script = excluded.script,
			      updated_at_us = excluded.updated_at_us`,
			int64(pid), name, text, usMicros(now))
		if err != nil {
			return mapErr(err)
		}
		// If the upserted row is the active one, sync the legacy slot
		// so the runtime delivery path picks up the new text on the
		// next GetSieveScript.
		var isActive int64
		if err := tx.QueryRowContext(ctx,
			`SELECT is_active FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), name).Scan(&isActive); err != nil {
			return mapErr(err)
		}
		if isActive != 0 {
			return upsertLegacySieveScriptTx(ctx, tx, pid, text, now)
		}
		return nil
	})
}

func (m *metadata) DeleteSieveScriptByName(ctx context.Context, pid store.PrincipalID, name string) error {
	return m.runTx(ctx, func(tx *sql.Tx) error {
		var isActive int64
		err := tx.QueryRowContext(ctx,
			`SELECT is_active FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), name).Scan(&isActive)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrNotFound
			}
			return mapErr(err)
		}
		if isActive != 0 {
			// RFC 5804 §2.10: cannot delete the active script.
			return store.ErrConflict
		}
		_, err = tx.ExecContext(ctx,
			`DELETE FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), name)
		return mapErr(err)
	})
}

func (m *metadata) RenameSieveScript(ctx context.Context, pid store.PrincipalID, oldName, newName string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Source must exist.
		var srcActive int64
		if err := tx.QueryRowContext(ctx,
			`SELECT is_active FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), oldName).Scan(&srcActive); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrNotFound
			}
			return mapErr(err)
		}
		// Target must not exist.
		var dstCount int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), newName).Scan(&dstCount); err != nil {
			return mapErr(err)
		}
		if dstCount > 0 {
			return store.ErrConflict
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE sieve_named_scripts
			   SET name = ?, updated_at_us = ?
			 WHERE principal_id = ? AND name = ?`,
			newName, usMicros(now), int64(pid), oldName)
		return mapErr(err)
	})
}

func (m *metadata) SetActiveSieveScript(ctx context.Context, pid store.PrincipalID, name string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		// Clear current active flag for this principal.
		if _, err := tx.ExecContext(ctx,
			`UPDATE sieve_named_scripts SET is_active = 0 WHERE principal_id = ? AND is_active = 1`,
			int64(pid)); err != nil {
			return mapErr(err)
		}
		if name == "" {
			// SETACTIVE "" clears the active script (RFC 5804 §2.8).
			// Also drop the legacy slot so the runtime sees no script.
			_, err := tx.ExecContext(ctx,
				`DELETE FROM sieve_scripts WHERE principal_id = ?`, int64(pid))
			return mapErr(err)
		}
		// Verify the named row exists, then mark active and copy text
		// into the legacy slot.
		var script string
		if err := tx.QueryRowContext(ctx,
			`SELECT script FROM sieve_named_scripts WHERE principal_id = ? AND name = ?`,
			int64(pid), name).Scan(&script); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return store.ErrNotFound
			}
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sieve_named_scripts
			   SET is_active = 1, updated_at_us = ?
			 WHERE principal_id = ? AND name = ?`,
			usMicros(now), int64(pid), name); err != nil {
			return mapErr(err)
		}
		return upsertLegacySieveScriptTx(ctx, tx, pid, script, now)
	})
}

func (m *metadata) GetActiveSieveScriptName(ctx context.Context, pid store.PrincipalID) (string, bool, error) {
	var name string
	err := m.s.db.QueryRowContext(ctx,
		`SELECT name FROM sieve_named_scripts WHERE principal_id = ? AND is_active = 1`,
		int64(pid)).Scan(&name)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, mapErr(err)
	}
	return name, true, nil
}

// upsertLegacySieveScriptTx writes text into the legacy single-script
// sieve_scripts table inside an open tx. Used by the named-script
// methods to keep the runtime delivery path in sync with the active
// script. An empty text deletes the legacy row.
func upsertLegacySieveScriptTx(ctx context.Context, tx *sql.Tx, pid store.PrincipalID, text string, now time.Time) error {
	if text == "" {
		_, err := tx.ExecContext(ctx,
			`DELETE FROM sieve_scripts WHERE principal_id = ?`, int64(pid))
		return mapErr(err)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO sieve_scripts (principal_id, script, updated_at_us)
		VALUES (?, ?, ?)
		ON CONFLICT(principal_id) DO UPDATE
		  SET script = excluded.script, updated_at_us = excluded.updated_at_us`,
		int64(pid), text, usMicros(now))
	return mapErr(err)
}

// -- JMAP snooze (REQ-PROTO-49) --------------------------------------

func (m *metadata) ListDueSnoozedMessages(ctx context.Context, now time.Time, limit int) ([]store.Message, error) {
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	// Join message_mailboxes to find snoozed rows. The $snoozed keyword
	// check enforces the atomicity invariant.
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT m.id, m.principal_id, m.blob_hash, m.blob_size, m.internal_date_us,
		       m.received_at_us, m.size, m.thread_id,
		       m.env_subject, m.env_from, m.env_to, m.env_cc, m.env_bcc, m.env_reply_to,
		       m.env_message_id, m.env_in_reply_to, m.env_references, m.env_date_us,
		       m.internalize_pending, m.preview, m.has_attachment, m.body_meta_computed,
		       m.ingest_source, m.ingest_source_ref,
		       mm.mailbox_id, mm.uid, mm.modseq, mm.flags, mm.keywords_csv, mm.snoozed_until_us, mm.wake_mailbox_id, mm.received_to
		  FROM messages m
		  JOIN message_mailboxes mm ON mm.message_id = m.id
		 WHERE mm.snoozed_until_us IS NOT NULL
		   AND mm.snoozed_until_us <= ?
		   AND (',' || mm.keywords_csv || ',') LIKE '%,$snoozed,%'
		 ORDER BY mm.snoozed_until_us ASC LIMIT ?`,
		usMicros(now.UTC()), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (m *metadata) ListMessagesFromCandidates(ctx context.Context, pid store.PrincipalID, needle string, afterID store.MessageID, limit int) ([]store.Message, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	if needle == "" {
		return nil, nil
	}
	mask := int64(store.MailboxAttrTrash | store.MailboxAttrJunk)
	rows, err := m.s.db.QueryContext(ctx, `
		SELECT m.id, m.principal_id, m.blob_hash, m.blob_size, m.internal_date_us,
		       m.received_at_us, m.size, m.thread_id,
		       m.env_subject, m.env_from, m.env_to, m.env_cc, m.env_bcc, m.env_reply_to,
		       m.env_message_id, m.env_in_reply_to, m.env_references, m.env_date_us,
		       m.internalize_pending, m.preview, m.has_attachment, m.body_meta_computed,
		       m.ingest_source, m.ingest_source_ref,
		       mm.mailbox_id, mm.uid, mm.modseq, mm.flags, mm.keywords_csv, mm.snoozed_until_us, mm.wake_mailbox_id, mm.received_to
		  FROM messages m
		  JOIN message_mailboxes mm ON mm.message_id = m.id
		  JOIN mailboxes mb ON mb.id = mm.mailbox_id
		 WHERE m.id IN (
		         SELECT id FROM messages
		          WHERE principal_id = ? AND id > ?
		            AND instr(lower(env_from), lower(?)) > 0
		          ORDER BY id LIMIT ?)
		   AND (mb.attributes & ?) = 0
		 ORDER BY m.id ASC, mm.mailbox_id ASC`,
		int64(pid), int64(afterID), needle, limit, mask)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

func (m *metadata) SetSnooze(ctx context.Context, msgID store.MessageID, mailboxID store.MailboxID, when *time.Time, wake *store.MailboxID) (store.ModSeq, error) {
	now := m.s.clock.Now().UTC()
	var modseq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var err error
		modseq, err = setSnoozeTx(ctx, tx, now, msgID, mailboxID, when, wake)
		return err
	})
	if err != nil {
		return 0, err
	}
	return modseq, nil
}

// setSnoozeTx is SetSnooze inside a caller-owned transaction, so
// RemoveMessageFromMailbox and ConsolidateSnooze move a reminder in the
// same transaction as the membership change (issue #553).
func setSnoozeTx(ctx context.Context, tx *sql.Tx, now time.Time, msgID store.MessageID, mailboxID store.MailboxID, when *time.Time, wake *store.MailboxID) (store.ModSeq, error) {
	var modseq store.ModSeq
	err := func() error {
		var curFlags int64
		var curKeywords string
		err := tx.QueryRowContext(ctx, `
			SELECT flags, keywords_csv
			  FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(mailboxID)).Scan(&curFlags, &curKeywords)
		if err != nil {
			return mapErr(err)
		}
		kwSet := map[string]struct{}{}
		if curKeywords != "" {
			for _, k := range strings.Split(curKeywords, ",") {
				if k != "" {
					kwSet[k] = struct{}{}
				}
			}
		}
		if when != nil {
			kwSet["$snoozed"] = struct{}{}
		} else {
			delete(kwSet, "$snoozed")
		}
		kws := make([]string, 0, len(kwSet))
		for k := range kwSet {
			kws = append(kws, k)
		}
		sortStrings(kws)

		var pid, highest int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id, highest_modseq FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&pid, &highest); err != nil {
			return mapErr(err)
		}
		modseq = store.ModSeq(highest + 1)

		var snoozedArg any
		var wakeArg any
		if when != nil {
			snoozedArg = usMicros(when.UTC())
			if wake != nil {
				wakeArg = int64(*wake)
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE message_mailboxes
			   SET keywords_csv = ?, modseq = ?, snoozed_until_us = ?, wake_mailbox_id = ?
			 WHERE message_id = ? AND mailbox_id = ?`,
			strings.Join(kws, ","), int64(modseq), snoozedArg, wakeArg,
			int64(msgID), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(modseq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if when != nil {
			// A fresh reminder retires any earlier one's wake marker
			// (issue #469): the "why is this back" indication from a
			// previous wake no longer applies once the message is
			// snoozed again.
			if _, err := tx.ExecContext(ctx, `
				UPDATE messages SET snooze_woke_at_us = NULL, snooze_woke_for_us = NULL WHERE id = ?`,
				int64(msgID)); err != nil {
				return mapErr(err)
			}
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(mailboxID), store.ChangeOpUpdated, now)
	}()
	if err != nil {
		return 0, err
	}
	return modseq, nil
}

// deleteMembershipTx deletes the (msgID, mailboxID) membership row and
// is the only place the store removes a membership. When handOver is
// set and the row held a snooze reminder, the "$snoozed" keyword,
// deadline and wake destination pass to the lowest-id remaining
// membership in the same transaction (issue #553); a message with no
// remaining membership is gone and the reminder with it. Callers that
// carry the pair to a target membership themselves (a move) or end it
// on purpose (a move into Trash) pass handOver=false.
func deleteMembershipTx(ctx context.Context, tx *sql.Tx, st *Store, now time.Time, msgID, mailboxID int64, handOver bool) error {
	var heldUs, heldWake sql.NullInt64
	err := tx.QueryRowContext(ctx,
		`SELECT snoozed_until_us, wake_mailbox_id FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
		msgID, mailboxID).Scan(&heldUs, &heldWake)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return mapErr(err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
		msgID, mailboxID); err != nil {
		return mapErr(err)
	}
	if !handOver || !heldUs.Valid {
		return nil
	}
	until := fromMicros(heldUs.Int64)
	var wake *store.MailboxID
	if heldWake.Valid && heldWake.Int64 != mailboxID {
		w := store.MailboxID(heldWake.Int64)
		wake = &w
	}
	return transferSnoozeTx(ctx, tx, st, now, store.MessageID(msgID), &until, wake, true)
}

// transferSnoozeTx moves the reminder of msgID onto its canonical
// (lowest mailbox_id non-Trash) membership inside tx. until/wake describe the
// reminder to place when no remaining membership holds one (a removed
// holder's pair); when a membership other than the canonical one holds
// the pair, that pair is moved instead. A canonical membership that
// already holds a reminder, or a message without one, is left alone.
func transferSnoozeTx(ctx context.Context, tx *sql.Tx, st *Store, now time.Time, msgID store.MessageID, until *time.Time, wake *store.MailboxID, placeOnly bool) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT mm.mailbox_id, mm.snoozed_until_us, mm.wake_mailbox_id, (mb.attributes & ?) != 0
		  FROM message_mailboxes mm JOIN mailboxes mb ON mb.id = mm.mailbox_id
		 WHERE mm.message_id = ? ORDER BY mm.mailbox_id`, int64(store.MailboxAttrTrash), int64(msgID))
	if err != nil {
		return mapErr(err)
	}
	type row struct {
		mb    store.MailboxID
		until *time.Time
		wake  *store.MailboxID
		trash bool
	}
	var mms []row
	for rows.Next() {
		var mb int64
		var u, w sql.NullInt64
		var isTrash bool
		if err := rows.Scan(&mb, &u, &w, &isTrash); err != nil {
			_ = rows.Close()
			return mapErr(err)
		}
		r := row{mb: store.MailboxID(mb), trash: isTrash}
		if u.Valid {
			t := fromMicros(u.Int64)
			r.until = &t
		}
		if w.Valid {
			id := store.MailboxID(w.Int64)
			r.wake = &id
		}
		mms = append(mms, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return mapErr(err)
	}
	_ = rows.Close()
	// The reminder only ever lives on a non-Trash membership: the target is
	// the lowest-id non-Trash one. With only Trash left the reminder ends
	// (keyword and deadline together), the same outcome as moving the
	// message into Trash (#549).
	if len(mms) == 0 {
		return nil
	}
	target := -1
	for i := range mms {
		if !mms[i].trash {
			target = i
			break
		}
	}
	if target < 0 {
		for i := range mms {
			if mms[i].until != nil {
				if _, err := setSnoozeTx(ctx, tx, now, msgID, mms[i].mb, nil, nil); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if mms[target].until != nil {
		return nil
	}
	var holder *row
	for i := range mms {
		if i != target && mms[i].until != nil {
			holder = &mms[i]
			break
		}
	}
	if placeOnly && holder != nil {
		// A remaining membership already holds the reminder.
		return nil
	}
	if holder != nil {
		until, wake = holder.until, holder.wake
	}
	if until == nil {
		return nil
	}
	if _, err := setSnoozeTx(ctx, tx, now, msgID, mms[target].mb, until, wake); err != nil {
		return err
	}
	if holder != nil {
		if hk := st.consolidateHook.Load(); hk != nil {
			(*hk)(ctx)
		}
		if _, err := setSnoozeTx(ctx, tx, now, msgID, holder.mb, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// ConsolidateSnooze implements store.Metadata.ConsolidateSnooze.
func (m *metadata) ConsolidateSnooze(ctx context.Context, msgID store.MessageID) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		return transferSnoozeTx(ctx, tx, m.s, now, msgID, nil, nil, false)
	})
}

// ReleaseSnooze clears a due snooze and records the wake marker. See
// the store.Store doc comment for the full contract (issue #469).
func (m *metadata) ReleaseSnooze(ctx context.Context, msgID store.MessageID, mailboxID store.MailboxID) (store.ModSeq, error) {
	now := m.s.clock.Now().UTC()
	var modseq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var curKeywords string
		var snoozedUs sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT keywords_csv, snoozed_until_us
			  FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(mailboxID)).Scan(&curKeywords, &snoozedUs)
		if err != nil {
			return mapErr(err)
		}
		kwSet := map[string]struct{}{}
		if curKeywords != "" {
			for _, k := range strings.Split(curKeywords, ",") {
				if k != "" {
					kwSet[k] = struct{}{}
				}
			}
		}
		delete(kwSet, "$snoozed")
		kws := make([]string, 0, len(kwSet))
		for k := range kwSet {
			kws = append(kws, k)
		}
		sortStrings(kws)

		var pid, highest int64
		if err := tx.QueryRowContext(ctx, `SELECT principal_id, highest_modseq FROM mailboxes WHERE id = ?`,
			int64(mailboxID)).Scan(&pid, &highest); err != nil {
			return mapErr(err)
		}
		modseq = store.ModSeq(highest + 1)

		if _, err := tx.ExecContext(ctx, `
			UPDATE message_mailboxes
			   SET keywords_csv = ?, modseq = ?, snoozed_until_us = NULL, wake_mailbox_id = NULL
			 WHERE message_id = ? AND mailbox_id = ?`,
			strings.Join(kws, ","), int64(modseq), int64(msgID), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(modseq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if snoozedUs.Valid {
			if _, err := tx.ExecContext(ctx, `
				UPDATE messages SET snooze_woke_at_us = ?, snooze_woke_for_us = ? WHERE id = ?`,
				usMicros(now), snoozedUs.Int64, int64(msgID)); err != nil {
				return mapErr(err)
			}
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(mailboxID), store.ChangeOpUpdated, now)
	})
	if err != nil {
		return 0, err
	}
	return modseq, nil
}

// RecordMailboxArrival appends a ChangeOpCreated Email state-change for
// the existing (msgID, mailboxID) membership without touching its
// contents beyond bumping ModSeq / HighestModSeq. See the store.Store
// doc comment (re #349).
func (m *metadata) RecordMailboxArrival(ctx context.Context, msgID store.MessageID, mailboxID store.MailboxID) (store.ModSeq, error) {
	now := m.s.clock.Now().UTC()
	var modseq store.ModSeq
	err := m.runTx(ctx, func(tx *sql.Tx) error {
		var pid int64
		if err := tx.QueryRowContext(ctx,
			`SELECT principal_id FROM messages WHERE id = ?`, int64(msgID)).Scan(&pid); err != nil {
			return mapErr(err)
		}
		var existing int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM message_mailboxes WHERE message_id = ? AND mailbox_id = ?`,
			int64(msgID), int64(mailboxID)).Scan(&existing); err != nil {
			return mapErr(err)
		}
		if existing == 0 {
			return store.ErrNotFound
		}
		var highest int64
		if err := tx.QueryRowContext(ctx,
			`SELECT highest_modseq FROM mailboxes WHERE id = ?`, int64(mailboxID)).Scan(&highest); err != nil {
			return mapErr(err)
		}
		modseq = store.ModSeq(highest + 1)
		if _, err := tx.ExecContext(ctx, `
			UPDATE message_mailboxes SET modseq = ? WHERE message_id = ? AND mailbox_id = ?`,
			int64(modseq), int64(msgID), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE mailboxes SET highest_modseq = ?, updated_at_us = ? WHERE id = ?`,
			int64(modseq), usMicros(now), int64(mailboxID)); err != nil {
			return mapErr(err)
		}
		return appendStateChange(ctx, tx, store.PrincipalID(pid),
			store.EntityKindEmail, uint64(msgID), uint64(mailboxID), store.ChangeOpCreated, now)
	})
	if err != nil {
		return 0, err
	}
	return modseq, nil
}

func (m *metadata) ListAuditLog(ctx context.Context, filter store.AuditLogFilter) ([]store.AuditLogEntry, error) {
	// Fail closed: non-nil empty Domains means no access (REQ-ADM-307).
	if filter.Domains != nil && len(filter.Domains) == 0 {
		return nil, nil
	}

	limit := filter.Limit
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var where []string
	var args []any
	if filter.BeforeID != 0 {
		where = append(where, "id < ?")
		args = append(args, int64(filter.BeforeID))
	}
	if filter.PrincipalID != 0 {
		where = append(where, "principal_id = ?")
		args = append(args, int64(filter.PrincipalID))
	}
	if filter.Action != "" {
		where = append(where, "action = ?")
		args = append(args, filter.Action)
	}
	for _, action := range filter.ExcludeActions {
		where = append(where, "action <> ?")
		args = append(args, action)
	}
	if !filter.Since.IsZero() {
		where = append(where, "at_us >= ?")
		args = append(args, usMicros(filter.Since))
	}
	if !filter.Until.IsZero() {
		where = append(where, "at_us < ?")
		args = append(args, usMicros(filter.Until))
	}
	if len(filter.Domains) > 0 {
		placeholders := make([]string, len(filter.Domains))
		for i, d := range filter.Domains {
			placeholders[i] = "?"
			args = append(args, d)
		}
		where = append(where, "domain IN ("+strings.Join(placeholders, ",")+")")
	}
	q := `SELECT id, at_us, actor_kind, actor_id, action, subject,
	             remote_addr, outcome, message, metadata_json, domain
	        FROM audit_log`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := m.s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var out []store.AuditLogEntry
	for rows.Next() {
		var e store.AuditLogEntry
		var id, atUs int64
		var actorKind, outcome int64
		var metaJSON string
		if err := rows.Scan(&id, &atUs, &actorKind, &e.ActorID, &e.Action, &e.Subject,
			&e.RemoteAddr, &outcome, &e.Message, &metaJSON, &e.Domain); err != nil {
			return nil, mapErr(err)
		}
		e.ID = store.AuditLogID(id)
		e.At = fromMicros(atUs)
		e.ActorKind = store.ActorKind(actorKind)
		e.Outcome = store.AuditOutcome(outcome)
		md, err := decodeAuditMetadata(metaJSON)
		if err != nil {
			return nil, err
		}
		e.Metadata = md
		out = append(out, e)
	}
	return out, rows.Err()
}

// keepASuperAdmin refuses to take the super-admin right from pid when no
// other account that can sign in holds it.
func keepASuperAdmin(ctx context.Context, tx *sql.Tx, pid store.PrincipalID) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM principals WHERE (flags & ?) = ? ORDER BY id`,
		int64(store.SuperAdminMask), int64(store.SuperAdminFlags))
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	holds, others := false, false
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return mapErr(err)
		}
		if store.PrincipalID(id) == pid {
			holds = true
		} else {
			others = true
		}
	}
	if err := rows.Err(); err != nil {
		return mapErr(err)
	}
	if holds && !others {
		return store.ErrLastSuperAdmin
	}
	return nil
}
