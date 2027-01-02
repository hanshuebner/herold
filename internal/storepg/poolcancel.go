package storepg

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

// cancelledKey names the per-connection flag in pgconn's CustomData.
const cancelledKey = "herold.cancelled"

// checkCancelledConns makes the pool ping a connection on its next use when a
// context was cancelled while the connection watched it.
//
// pgx cancels by setting a deadline on the socket. Its background reader, which
// a slow write starts, can still be blocked on that socket and then holds the
// timeout until the next read, while the connection looks idle and healthy. The
// ping reads that timeout, and the pool replaces the connection, so the failure
// stays with the cancelled request.
func checkCancelledConns(cfg *pgxpool.Config) {
	cfg.ConnConfig.BuildContextWatcherHandler = func(pc *pgconn.PgConn) ctxwatch.Handler {
		h := &cancelMarker{DeadlineContextWatcherHandler: pgconn.DeadlineContextWatcherHandler{Conn: pc.Conn()}}
		pc.CustomData()[cancelledKey] = &h.cancelled
		return h
	}
	cfg.ShouldPing = func(_ context.Context, p pgxpool.ShouldPingParams) bool {
		flag, ok := p.Conn.PgConn().CustomData()[cancelledKey].(*atomic.Bool)
		// A connection idle for more than a second is pinged as by default.
		return (ok && flag.Swap(false)) || p.IdleDuration > time.Second
	}
}

// cancelMarker is pgx's deadline handler, recording that it ran.
type cancelMarker struct {
	pgconn.DeadlineContextWatcherHandler
	cancelled atomic.Bool
}

// HandleCancel implements ctxwatch.Handler.
func (h *cancelMarker) HandleCancel(ctx context.Context) {
	h.cancelled.Store(true)
	h.DeadlineContextWatcherHandler.HandleCancel(ctx)
}
