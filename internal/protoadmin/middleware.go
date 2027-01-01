package protoadmin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// ctxKey is a private type to namespace context keys.
type ctxKey int

const (
	ctxKeyRequestID ctxKey = iota + 1
	ctxKeyLogger
	ctxKeyPrincipal
	// ctxKeyListener carries the listener tag ("public" | "admin") set by
	// the routing layer so clientlog handlers can tag emitted events correctly
	// without inspecting the URL (REQ-OPS-203).
	ctxKeyListener ctxKey = 10
	// ctxKeyAuthAPIKeyID carries the store.APIKeyID of the api_keys row
	// that authenticated a Bearer-authenticated request (device token or
	// OAuth2 access token). Absent on cookie-authenticated requests --
	// use authAPIKeyIDFrom, not a bare context.Value, so callers get an
	// explicit ok bool rather than a zero-value ambiguity (issue #356).
	ctxKeyAuthAPIKeyID ctxKey = 11
)

// WithListenerTag returns an http.Handler that stamps tag into the request
// context under ctxKeyListener before calling next. The routing layer in
// admin/server.go uses this to mark requests arriving on the "public" listener
// so clientlog handlers emit the correct Listener field in slog / OTLP records
// (REQ-OPS-203, REQ-OPS-204).
//
// Usage:
//
//	selfServiceHandler := selfServiceSrv.SelfServiceHandler()
//	publicMux.Handle("/api/v1/clientlog/", protoadmin.WithListenerTag("public", selfServiceHandler))
func WithListenerTag(tag string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), ctxKeyListener, tag)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requestID returns the request ID attached to ctx, or "" if none.
func requestID(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyRequestID).(string); ok {
		return v
	}
	return ""
}

// loggerFrom returns the request-scoped logger, or the server default.
func (s *Server) loggerFrom(ctx context.Context) *slog.Logger {
	if v, ok := ctx.Value(ctxKeyLogger).(*slog.Logger); ok {
		return v
	}
	return s.logger
}

// principalFrom returns the authenticated principal attached to ctx, or
// zero-value Principal + false.
func principalFrom(ctx context.Context) (store.Principal, bool) {
	if v, ok := ctx.Value(ctxKeyPrincipal).(store.Principal); ok {
		return v, true
	}
	return store.Principal{}, false
}

// authAPIKeyIDFrom returns the api_keys row id that authenticated the
// current request via Bearer token, or false when the request was
// cookie-authenticated (or unauthenticated).
func authAPIKeyIDFrom(ctx context.Context) (store.APIKeyID, bool) {
	if v, ok := ctx.Value(ctxKeyAuthAPIKeyID).(store.APIKeyID); ok {
		return v, true
	}
	return 0, false
}

// newRequestID produces a 32-character hex token.
func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// withRequestLog attaches a request ID and scoped slog.Logger to every
// request's context. Log lines emit on request start and finish with
// standard attrs (request_id, method, path, status, principal_id,
// remote_addr). Tagged activity=access at debug (REQ-OPS-86d).
func (s *Server) withRequestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := r.Header.Get("X-Request-ID")
		if rid == "" {
			rid = newRequestID()
		}
		w.Header().Set("X-Request-ID", rid)
		remote := r.RemoteAddr
		lg := s.logger.With(
			slog.String("subsystem", "protoadmin"),
			slog.String("activity", observe.ActivityAccess),
			slog.String("request_id", rid),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.String("remote_addr", remote),
		)
		ctx := context.WithValue(r.Context(), ctxKeyRequestID, rid)
		ctx = context.WithValue(ctx, ctxKeyLogger, lg)
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r.WithContext(ctx))
		attrs := []slog.Attr{slog.Int("status", rec.status)}
		if p, ok := principalFrom(ctx); ok {
			attrs = append(attrs, slog.Uint64("principal_id", uint64(p.ID)))
		}
		lg.LogAttrs(ctx, slog.LevelDebug, "protoadmin.request", attrs...)
	})
}

// withPanicRecover catches panics in downstream handlers, logs them
// with a stack trace, and returns a 500 problem response. One rogue
// handler does not crash the server (STANDARDS.md §6).
// Tagged activity=internal at error (REQ-OPS-86).
func (s *Server) withPanicRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.loggerFrom(r.Context()).Error("protoadmin.panic",
					"activity", observe.ActivityInternal,
					"err", fmt.Sprintf("%v", rec),
					"stack", string(debug.Stack()))
				writeProblem(w, r, http.StatusInternalServerError,
					"internal_error", "internal server error", "")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusRecorder captures the response status so the request log line
// can report it after the downstream handler returns.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.wroteHeader = true
	}
	return r.ResponseWriter.Write(b)
}

// withAuditActor returns ctx carrying actor as the principal that audit records
// name. It serves the callbacks that authenticate by a state token, and its
// result is for appendAudit alone: it holds the principal's id only.
func withAuditActor(ctx context.Context, actor store.PrincipalID) context.Context {
	return context.WithValue(ctx, ctxKeyPrincipal, store.Principal{ID: actor})
}

// appendAudit writes an audit log entry describing a successful or
// failed mutation, with an empty Domain. Call sites that act on a
// specific mail domain (aliases, domain management, DKIM, per-domain
// attachment policy, queue items, webhooks, mailing lists) MUST use
// appendAuditDomain instead so a domain-scoped operator's audit page
// (REQ-ADM-307) actually shows their own actions.
func (s *Server) appendAudit(
	ctx context.Context,
	action, subject string,
	outcome store.AuditOutcome,
	message string,
	metadata map[string]string,
) {
	s.appendAuditDomain(ctx, action, subject, outcome, message, metadata, "")
}

// appendAuditDomain is appendAudit with an explicit domain tag. domain
// records which mail domain the action pertains to (e.g. "example.com");
// pass "" for actions that are not domain-scoped by nature (server-wide
// settings, principal/API-key management, auth events) so those entries
// stay visible to super-admins only -- ListAuditLog's fail-closed IN-list
// filter on a non-empty operator Domains scope never matches an empty
// Domain, so an unscoped action never becomes visible to a domain
// operator by accident.
//
// The store is the durable sink; a slog line tagged activity=user at info
// (success mutations) or activity=audit at warn (auth events) lets log
// tailers see the event in real time (REQ-OPS-86).
//
// Auth-related actions (auth.login, auth.logout) are tagged audit;
// all other mutations are tagged user.
func (s *Server) appendAuditDomain(
	ctx context.Context,
	action, subject string,
	outcome store.AuditOutcome,
	message string,
	metadata map[string]string,
	domain string,
) {
	actorKind := store.ActorSystem
	actorID := "system"
	if p, ok := principalFrom(ctx); ok {
		actorKind = store.ActorPrincipal
		actorID = fmt.Sprintf("%d", p.ID)
	}
	remote := ""
	if rid := requestID(ctx); rid != "" {
		// request_id is not remote_addr; put the remote on the entry via
		// metadata instead. The request_id is recorded for cross-ref with
		// slog.
		if metadata == nil {
			metadata = make(map[string]string, 1)
		}
		metadata["request_id"] = rid
	}
	if v, ok := ctx.Value(ctxKeyRemoteAddr).(string); ok {
		remote = v
	}
	entry := store.AuditLogEntry{
		At:         s.clk.Now(),
		ActorKind:  actorKind,
		ActorID:    actorID,
		Action:     action,
		Subject:    subject,
		RemoteAddr: remote,
		Outcome:    outcome,
		Message:    message,
		Metadata:   metadata,
		Domain:     domain,
	}
	auditTimer := observe.StartStoreOp("append_audit")
	err := s.store.Meta().AppendAuditLog(ctx, entry)
	auditTimer.Done()
	if err != nil {
		s.loggerFrom(ctx).Warn("protoadmin.audit.append_failed",
			"activity", observe.ActivityInternal,
			"err", err, "action", action, "subject", subject)
	}
	// Emit a real-time slog line. Auth events (login/logout/device-token
	// issuance) are already logged separately with activity=audit;
	// suppress the duplicate here to avoid double-counting those
	// records. All other mutations that land in the audit log are
	// operator-visible state changes and carry activity=user at info.
	if action != "auth.login" && action != "auth.logout" && action != "auth.device_token.issue" {
		lvl := slog.LevelInfo
		activity := observe.ActivityUser
		if outcome == store.OutcomeFailure {
			// Failed mutations (e.g. forbidden-from in send) → audit/warn.
			lvl = slog.LevelWarn
			activity = observe.ActivityAudit
		}
		s.loggerFrom(ctx).LogAttrs(ctx, lvl, "protoadmin.audit",
			slog.String("activity", activity),
			slog.String("action", action),
			slog.String("subject", subject),
			slog.String("actor_id", actorID),
			slog.String("outcome", string(outcome)),
		)
	}
}

const ctxKeyRemoteAddr ctxKey = 99
