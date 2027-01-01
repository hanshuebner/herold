package storesqlite_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"math/rand/v2"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

// cancelInStep holds the cancel function that the SQL function
// herold_test_cancel calls while its statement is being stepped.
var cancelInStep atomic.Pointer[context.CancelFunc]

func init() {
	sqlite.MustRegisterScalarFunction("herold_test_cancel", 0,
		func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			if cancel := cancelInStep.Load(); cancel != nil {
				(*cancel)()
				// Let the driver's watcher observe the cancellation before
				// the step returns its row.
				time.Sleep(100 * time.Millisecond)
			}
			return int64(1), nil
		})
}

func openCancelStore(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	st, err := storesqlite.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), nil, clock.NewReal())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	db := st.(*storesqlite.Store).DB()
	for _, q := range []string{
		`CREATE TABLE cancel_probe (id INTEGER PRIMARY KEY, v INTEGER NOT NULL)`,
		`INSERT INTO cancel_probe (id, v) VALUES (1, 0), (2, 0), (3, 0)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return db
}

// checkConnections writes a new value and requires that every connection
// the pool hands out reads it and can write, and that no connection, pooled
// or discarded, still holds a read transaction on the WAL.
func checkConnections(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	const want = 1_000_000
	if _, err := db.ExecContext(ctx, `UPDATE cancel_probe SET v = ?`, want); err != nil {
		t.Errorf("write after cancellations: %v", err)
	}

	// Held together, so that every idle connection is among them.
	conns := make([]*sql.Conn, 12)
	for i := range conns {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
		defer c.Close()
		conns[i] = c
	}
	for i, c := range conns {
		var got int
		if err := c.QueryRowContext(ctx, `SELECT v FROM cancel_probe WHERE id = 1`).Scan(&got); err != nil {
			t.Errorf("conn %d: read: %v", i, err)
		} else if got != want {
			t.Errorf("conn %d: read v=%d, want %d", i, got, want)
		}
		tx, err := c.BeginTx(ctx, nil)
		if err != nil {
			t.Errorf("conn %d: begin: %v", i, err)
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE cancel_probe SET v = v`); err != nil {
			t.Errorf("conn %d: update: %v", i, err)
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("conn %d: commit: %v", i, err)
		}
	}

	// A truncating checkpoint reports busy while any connection reads an
	// earlier state of the database.
	if _, err := conns[0].ExecContext(ctx, `PRAGMA busy_timeout = 200`); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}
	if _, err := conns[0].ExecContext(ctx, `UPDATE cancel_probe SET v = v + 1`); err != nil {
		t.Errorf("write before checkpoint: %v", err)
	}
	var busy, logFrames, done int
	if err := conns[0].QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &done); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if busy != 0 {
		t.Errorf("checkpoint is blocked by a read transaction that outlived its query (log=%d, checkpointed=%d)", logFrames, done)
	}
	if _, err := conns[0].ExecContext(ctx, `PRAGMA busy_timeout = 30000`); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}
}

// A query cancelled after its statement has produced a row leaves no read
// transaction behind.
func TestCancelledQuery_CancelWhileSteppingReleasesSnapshot(t *testing.T) {
	db := openCancelStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelInStep.Store(&cancel)
	defer cancelInStep.Store(nil)

	rows, err := db.QueryContext(ctx, `SELECT v, herold_test_cancel() FROM cancel_probe`)
	if err == nil {
		rows.Close()
	}
	checkConnections(t, db)
}

// Queries cancelled at arbitrary moments beside a writer leave every
// connection reading current rows and able to write.
func TestCancelledQuery_ConcurrentCancellations(t *testing.T) {
	db := openCancelStore(t)
	deadline := time.Now().Add(3 * time.Second)
	var wg sync.WaitGroup
	wg.Add(1)
	var writeErr error
	go func() {
		defer wg.Done()
		for time.Now().Before(deadline) {
			if _, err := db.ExecContext(context.Background(), `UPDATE cancel_probe SET v = v + 1`); err != nil {
				writeErr = err
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				ctx, cancel := context.WithCancel(context.Background())
				timer := time.AfterFunc(rand.N(300*time.Microsecond), cancel)
				var v int
				_ = db.QueryRowContext(ctx, `SELECT v FROM cancel_probe WHERE id = 1`).Scan(&v)
				timer.Stop()
				cancel()
			}
		}()
	}
	wg.Wait()
	if writeErr != nil {
		t.Errorf("concurrent writer: %v", writeErr)
	}
	checkConnections(t, db)
}
