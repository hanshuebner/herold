package extsubmit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// DefaultHoldWindow is the maximum time a parked submission is kept before
// the Retryer abandons it. 72 hours covers a full weekend so users who
// re-authenticate Monday morning still get delivery for messages sent Friday
// afternoon.
const DefaultHoldWindow = 72 * time.Hour

// ConfigRemovedReason is the diagnostic wording for a submission that has no
// external SMTP configuration left to go through.
const ConfigRemovedReason = "the external SMTP configuration of this identity was removed"

// RetryMetaStore is the metadata surface the Retryer uses. It is a narrow
// subset of store.Metadata; tests inject a stub.
type RetryMetaStore interface {
	// ListIdentitiesWithHeldSubmissions returns the identities that have at
	// least one parked submission.
	ListIdentitiesWithHeldSubmissions(ctx context.Context) ([]string, error)
	// GetIdentitySubmission returns the identity's external submission
	// config, or store.ErrNotFound when it has none.
	GetIdentitySubmission(ctx context.Context, identityID string) (store.IdentitySubmission, error)
	// ListEmailSubmissionsHeldForReauth returns submissions parked for the
	// given identity (re #70, REQ-AUTH-EXT-SUBMIT-05).
	ListEmailSubmissionsHeldForReauth(ctx context.Context, identityID string) ([]store.EmailSubmissionRow, error)
	// GetMessage returns the full message row so the Retryer can locate the
	// body blob.
	GetMessage(ctx context.Context, id store.MessageID) (store.Message, error)
	// UpdateEmailSubmissionHeld clears or re-sets the held flag and updates
	// the outcome fields.
	UpdateEmailSubmissionHeld(ctx context.Context, id string, heldForReauth bool, undoStatus string, properties []byte) error
	// IncrementJMAPState bumps the per-principal EmailSubmission state
	// counter so JMAP push clients observe the transition.
	IncrementJMAPState(ctx context.Context, pid store.PrincipalID, kind store.JMAPStateKind) (int64, error)
}

// RetryBlobGetter reads body blobs from the blob store.
type RetryBlobGetter interface {
	// Get opens a ReadCloser for the blob identified by hash.
	Get(ctx context.Context, hash string) (io.ReadCloser, error)
}

// RetrySubmitter is the narrow submission interface the Retryer uses to
// re-attempt an external send. Production wires *Submitter; tests inject a
// stub.
type RetrySubmitter interface {
	Submit(ctx context.Context, sub store.IdentitySubmission, env Envelope) Outcome
}

// retrySubmissionProperties is the JSON shape the Retryer reads/writes in
// EmailSubmissionRow.Properties. It mirrors the emailsubmission package's
// externalSubmissionProperties type; kept local to avoid a circular import.
type retrySubmissionProperties struct {
	RcptTo   []string `json:"rcptTo,omitempty"`
	ExtState string   `json:"extState,omitempty"`
	ExtDiag  string   `json:"extDiag,omitempty"`
	MailFrom string   `json:"mailFrom,omitempty"`
	// DSNBlobIDs lists the delivery status notifications generated for the
	// submission (RFC 8621 7.1).
	DSNBlobIDs []string `json:"dsnBlobIds,omitempty"`
	// RecipientOutcomes holds each recipient's own result, keyed by address.
	RecipientOutcomes map[string]retryRecipientOutcome `json:"recipientOutcomes,omitempty"`
}

// retryRecipientOutcome mirrors the emailsubmission package's
// externalRecipientOutcome.
type retryRecipientOutcome struct {
	Accepted bool   `json:"accepted"`
	Reply    string `json:"reply,omitempty"`
}

// Retryer retries parked external submissions when an identity's auth state
// transitions from auth-failed to ok (re #70, REQ-AUTH-EXT-SUBMIT-05).
//
// Call RetryForIdentity from:
//   - the Sweeper's refreshRow success path (sweeper-driven token refresh)
//   - the OAuth callback handler after a successful code exchange
//     (user-driven re-authentication)
//
// Parked submissions whose HoldDeadlineUs has elapsed, or whose identity no
// longer has a submission config, are abandoned: they are marked
// final/delivered=no with a diagnostic, the JMAP state is bumped so push
// clients see the transition, and Notify tells the sender.
type Retryer struct {
	// Meta is the metadata store surface. Required.
	Meta RetryMetaStore
	// Blobs provides body blob access. Required.
	Blobs RetryBlobGetter
	// Submit re-attempts the external send. Required.
	Submit RetrySubmitter
	// Notify sends the sender a delivery status notification for every
	// recipient of a failed submission and returns the blob ids of the
	// notifications. A repeated call for the same submission and recipient
	// delivers nothing new. On error the submission stays parked and the
	// next pass calls it again. Optional.
	Notify func(ctx context.Context, pid store.PrincipalID, mailFrom, submissionID string, failed []RecipientOutcome) ([]string, error)
	// Now is a clock function for deterministic testing.
	// Defaults to time.Now when nil.
	Now func() time.Time
	// HoldWindow is the maximum duration a submission is held.
	// Defaults to DefaultHoldWindow when zero.
	HoldWindow time.Duration
	// Logger is the structured logger.
	// Defaults to slog.Default when nil.
	Logger *slog.Logger

	// identityLocks holds one *sync.Mutex per identity id, so that the
	// retry loop and the OAuth callback handle a parked row one at a time.
	identityLocks sync.Map
}

func (r *Retryer) lockIdentity(identityID string) (unlock func()) {
	v, _ := r.identityLocks.LoadOrStore(identityID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (r *Retryer) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Retryer) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

func (r *Retryer) holdWindow() time.Duration {
	if r.HoldWindow > 0 {
		return r.HoldWindow
	}
	return DefaultHoldWindow
}

// RetryHeld runs one pass over every identity with parked submissions and
// retries them with the identity's current config. The server calls it on a
// fixed interval (re #131).
func (r *Retryer) RetryHeld(ctx context.Context) {
	ids, err := r.Meta.ListIdentitiesWithHeldSubmissions(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: list identities",
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
	for _, identityID := range ids {
		r.retryHeldIdentity(ctx, identityID)
	}
}

// retryHeldIdentity reads the identity's config under its lock and acts on it.
func (r *Retryer) retryHeldIdentity(ctx context.Context, identityID string) {
	defer r.lockIdentity(identityID)()
	sub, err := r.Meta.GetIdentitySubmission(ctx, identityID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		r.abandonUnconfigured(ctx, identityID)
	case err != nil:
		// The config may well exist: the rows stay parked for the next pass.
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: get submission",
			slog.String("identity_id", identityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	default:
		r.retryIdentity(ctx, identityID, sub)
	}
}

// RetryForIdentity attempts redelivery for every submission parked under
// identityID. sub is the freshly-recovered IdentitySubmission row (state=ok)
// used to authenticate the re-attempt. The call is best-effort: individual
// row failures are logged and skipped; the function always returns.
func (r *Retryer) RetryForIdentity(ctx context.Context, identityID string, sub store.IdentitySubmission) {
	defer r.lockIdentity(identityID)()
	r.retryIdentity(ctx, identityID, sub)
}

// retryIdentity is RetryForIdentity for a caller holding the identity's lock.
func (r *Retryer) retryIdentity(ctx context.Context, identityID string, sub store.IdentitySubmission) {
	rows, err := r.Meta.ListEmailSubmissionsHeldForReauth(ctx, identityID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: list held submissions",
			slog.String("identity_id", identityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return
	}
	if len(rows) == 0 {
		return
	}
	r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: retrying parked submissions",
		slog.String("identity_id", identityID),
		slog.String("activity", observe.ActivityUser),
		slog.Int("count", len(rows)))

	for _, row := range rows {
		r.retryRow(ctx, row, sub)
	}
}

// abandonUnconfigured fails every submission parked under an identity that has
// no submission config: there is no server left to deliver it through.
func (r *Retryer) abandonUnconfigured(ctx context.Context, identityID string) {
	rows, err := r.Meta.ListEmailSubmissionsHeldForReauth(ctx, identityID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: list held submissions",
			slog.String("identity_id", identityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return
	}
	for _, row := range rows {
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: submission config removed; abandoning",
			slog.String("identity_id", row.IdentityID),
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityUser))
		var props retrySubmissionProperties
		if len(row.Properties) > 0 {
			_ = json.Unmarshal(row.Properties, &props)
		}
		r.abandon(ctx, row, OutcomePermanent,
			"delivery abandoned: "+ConfigRemovedReason, props)
	}
}

// abandon ends a parked submission as failed for every recipient.
func (r *Retryer) abandon(ctx context.Context, row store.EmailSubmissionRow, state OutcomeState, diag string, props retrySubmissionProperties) {
	r.conclude(ctx, row, Outcome{State: state, Diagnostic: diag}, props)
}

// conclude ends a parked submission with outcome and tells the sender about
// every recipient that is refused. The row stays parked while a notice is
// missing.
func (r *Retryer) conclude(ctx context.Context, row store.EmailSubmissionRow, outcome Outcome, props retrySubmissionProperties) {
	props.ExtState = string(outcome.State)
	props.ExtDiag = outcome.Diagnostic

	recipients := outcome.Recipients
	if len(recipients) == 0 && outcome.State != OutcomeOK {
		// Nothing reached RCPT TO: the failure applies to every recipient.
		for _, rcpt := range props.RcptTo {
			recipients = append(recipients, RecipientOutcome{Rcpt: rcpt, Category: outcome.State, Reply: outcome.Diagnostic})
		}
	}
	var failed []RecipientOutcome
	if len(recipients) > 0 {
		props.RecipientOutcomes = make(map[string]retryRecipientOutcome, len(recipients))
		for _, ro := range recipients {
			props.RecipientOutcomes[ro.Rcpt] = retryRecipientOutcome{Accepted: ro.Accepted, Reply: ro.Reply}
			if !ro.Accepted {
				failed = append(failed, ro)
			}
		}
	}
	if r.Notify != nil && len(failed) > 0 {
		ids, err := r.Notify(ctx, row.PrincipalID, props.MailFrom, row.ID, failed)
		if err != nil {
			r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: notify sender; staying parked",
				slog.String("submission_id", row.ID),
				slog.String("activity", observe.ActivityInternal),
				slog.String("err", err.Error()))
			return
		}
		props.DSNBlobIDs = ids
	}
	r.finalise(ctx, row, false, "final", props)
}

// retryRow attempts one redelivery. On hold-window expiry it abandons the
// row immediately. On OutcomeOK it clears the parked state. On OutcomeAuthFailed
// it leaves the row parked for the next held-submission retry loop cycle
// (re #131). On OutcomePermanent it abandons immediately. On
// transient/unreachable within the hold window it stays parked for the next
// retry cycle.
func (r *Retryer) retryRow(ctx context.Context, row store.EmailSubmissionRow, sub store.IdentitySubmission) {
	now := r.now()

	// Decode current properties so we can update ExtState/ExtDiag while
	// preserving RcptTo/MailFrom.
	var props retrySubmissionProperties
	if len(row.Properties) > 0 {
		_ = json.Unmarshal(row.Properties, &props)
	}

	// Hold-window expiry: abandon without re-attempting.
	if row.HoldDeadlineUs > 0 && now.UnixMicro() >= row.HoldDeadlineUs {
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: hold window expired; abandoning",
			slog.String("identity_id", row.IdentityID),
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityUser))
		r.abandon(ctx, row, OutcomeAuthFailed,
			fmt.Sprintf("delivery abandoned: hold window of %s expired without successful re-authentication", r.holdWindow()), props)
		return
	}

	// Read message body for re-submission.
	msg, err := r.Meta.GetMessage(ctx, row.EmailID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: get message",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		// Leave parked; will retry on next sweep.
		return
	}
	if msg.Blob.Hash == "" {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: message has empty blob hash",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal))
		return
	}

	body, err := r.Blobs.Get(ctx, msg.Blob.Hash)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: open blob",
			slog.String("submission_id", row.ID),
			slog.String("blob_hash", msg.Blob.Hash),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		// Leave parked; transient blob read failure.
		return
	}
	defer body.Close()

	// Buffer the body so the Submitter receives a fresh reader per attempt.
	bodyBytes, err := io.ReadAll(body)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: read blob",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return
	}

	env := Envelope{
		MailFrom:      props.MailFrom,
		RcptTo:        props.RcptTo,
		Body:          bytes.NewReader(bodyBytes),
		CorrelationID: row.ID,
	}

	outcome := r.Submit.Submit(ctx, sub, env)

	switch outcome.State {
	case OutcomeOK:
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: redelivery succeeded",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("mta_id", outcome.MTAID))
		r.conclude(ctx, row, outcome, props)

	case OutcomeAuthFailed:
		// Auth is still failing. Leave the submission parked; the held-submission
		// retry loop will attempt again on the next scan cycle (re #131).
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: redelivery auth-failed; staying parked",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("diagnostic", outcome.Diagnostic))

	case OutcomePermanent:
		// 5xx from the upstream MTA; abandon immediately regardless of hold window.
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: redelivery permanent failure; abandoning",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("diagnostic", outcome.Diagnostic))
		r.conclude(ctx, row, outcome, props)

	default:
		// Transient or unreachable within the hold window: leave parked.
		r.logger().LogAttrs(ctx, slog.LevelDebug, "extsubmit.retryer: redelivery transient failure; staying parked",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("state", string(outcome.State)),
			slog.String("diagnostic", outcome.Diagnostic))
	}
}

// finalise writes the resolved outcome to the store and bumps the JMAP
// EmailSubmission state so push clients observe the change.
func (r *Retryer) finalise(ctx context.Context, row store.EmailSubmissionRow, heldForReauth bool, undoStatus string, props retrySubmissionProperties) {
	propsJSON, _ := json.Marshal(props)
	if err := r.Meta.UpdateEmailSubmissionHeld(ctx, row.ID, heldForReauth, undoStatus, propsJSON); err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: update held status",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return
	}
	if _, err := r.Meta.IncrementJMAPState(ctx, row.PrincipalID, store.JMAPStateKindEmailSubmission); err != nil {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: bump jmap state",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
}
