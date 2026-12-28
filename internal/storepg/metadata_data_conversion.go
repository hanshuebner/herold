package storepg

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func (m *metadata) DataConversionDone(ctx context.Context, name string) (bool, error) {
	var done bool
	if err := m.s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM data_conversions WHERE name = $1)`, name).Scan(&done); err != nil {
		return false, mapErr(err)
	}
	return done, nil
}

func (m *metadata) MarkDataConversionDone(ctx context.Context, name string) error {
	now := m.s.clock.Now().UTC()
	return m.runTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO data_conversions (name, completed_at_us) VALUES ($1, $2)
			ON CONFLICT (name) DO NOTHING`, name, usMicros(now))
		return mapErr(err)
	})
}
