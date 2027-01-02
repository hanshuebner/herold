package storepg

import (
	"context"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// slowWrite delays the return of a write while armed, as a loaded host does.
type slowWrite struct {
	net.Conn
	armed *atomic.Bool
}

func (c slowWrite) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if c.armed.Load() {
		time.Sleep(200 * time.Millisecond)
	}
	return n, err
}

// A query cancelled after its response arrived leaves the next query on the
// same pool working (re #644).
func TestCancelledQueryDoesNotFailTheNext(t *testing.T) {
	dsn := os.Getenv("HEROLD_PG_DSN")
	if dsn == "" {
		t.Skip("HEROLD_PG_DSN not set")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	cfg.MaxConns = 1
	var armed atomic.Bool
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return slowWrite{c, &armed}, nil
	}
	checkCancelledConns(cfg)
	bg := context.Background()
	pool, err := pgxpool.NewWithConfig(bg, cfg)
	if err != nil {
		t.Fatalf("NewWithConfig: %v", err)
	}
	defer pool.Close()
	var n int
	const query = "SELECT $1::int"
	// The statement is prepared before the delay applies.
	if err := pool.QueryRow(bg, query, 1).Scan(&n); err != nil {
		t.Fatalf("first query: %v", err)
	}

	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	armed.Store(true)
	rows, err := pool.Query(ctx, query, 2)
	armed.Store(false)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	rows.Close()

	if err := pool.QueryRow(bg, query, 3).Scan(&n); err != nil {
		t.Fatalf("query after a cancelled one: %v", err)
	}
}
