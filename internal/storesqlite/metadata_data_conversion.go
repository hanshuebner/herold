package storesqlite

import (
	"context"
	"database/sql"
)

func (m *metadata) DataConversionDone(ctx context.Context, name string) (bool, error) {
	var n int
	if err := m.s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM data_conversions WHERE name = ?`, name).Scan(&n); err != nil {
		return false, mapErr(err)
	}
	return n > 0, nil
}

func (m *metadata) MarkDataConversionDone(ctx context.Context, name string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO data_conversions (name, completed_at_us) VALUES (?, ?)
			ON CONFLICT (name) DO NOTHING`, name, usMicros(now))
		return mapErr(err)
	})
}
