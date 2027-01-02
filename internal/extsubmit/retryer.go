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
	"sync/atomic"
	"time"

	"github.com/hanshuebner/herold/internal/observe"
	"github.com/hanshuebner/herold/internal/store"
)

// DefaultHoldWindow is the maximum time a parked submission is kept before
// the Retryer abandons it. 72 hours covers a full weekend so users who
// re-authenticate Monday morning still get delivery for messages sent Friday
// afternoon.
const DefaultHoldWindow = 72 * time.Hour

// MaxConcurrentRedeliveries is the number of identities the retry loop
// delivers for at the same time, each over one SMTP session.
const MaxConcurrentRedeliveries = 8

// interruptedReason is the diagnostic of an attempt that left no result.
const interruptedReason = "delivery abandoned: an earlier attempt was interrupted; the message may have been delivered and is not sent again"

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
	OutcomeStore
	// ListEmailSubmissionsHeldForReauth returns submissions parked for the
	// given identity (re #70, REQ-AUTH-EXT-SUBMIT-05).
	ListEmailSubmissionsHeldForReauth(ctx context.Context, identityID string) ([]store.EmailSubmissionRow, error)
	// GetEmailSubmission returns one submission.
	GetEmailSubmission(ctx context.Context, id string) (store.EmailSubmissionRow, error)
	// ListUnmarkedExternalRelays returns the pending external submissions
	// that are neither held for the send window nor parked.
	ListUnmarkedExternalRelays(ctx context.Context) ([]store.EmailSubmissionRow, error)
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
	// NoticePending marks a recorded result whose notification is not stored
	// yet. Such a row is never submitted again.
	NoticePending bool `json:"noticePending,omitempty"`
	// Attempting is set ahead of a redelivery and cleared with its result.
	Attempting bool `json:"attempting,omitempty"`
	// FromAddrs are the From addresses checked when the submission was
	// accepted.
	FromAddrs []string `json:"fromAddrs,omitempty"`
	// SubmitHost is the external server of the latest relay attempt and
	// MessageID the Message-ID of the submitted message.
	SubmitHost string `json:"submitHost,omitempty"`
	MessageID  string `json:"messageId,omitempty"`
}

// retryRecipientOutcome mirrors the emailsubmission package's
// externalRecipientOutcome.
type retryRecipientOutcome struct {
	Accepted bool         `json:"accepted"`
	Reply    string       `json:"reply,omitempty"`
	Category OutcomeState `json:"category,omitempty"`
}

// Retryer retries parked external submissions when an identity's auth state
// transitions from auth-failed to ok (re #70, REQ-AUTH-EXT-SUBMIT-05).
//
// Call RetryForIdentity from:
//   - the Sweeper's refreshRow success path (sweeper-driven token refresh)
//   - the OAuth callback handler after a successful code exchange
//     (user-driven re-authentication)
//
// A submission is handed to the relay at most once per recorded attempt: the
// row is marked before Submit, and a mark left without a result and without a
// running attempt ends the submission. The first attempt, made by the relay
// paths, is marked the same way. A result is recorded before its notification is delivered, and
// later passes only complete it.
//
// Parked submissions whose Deadline has passed, or whose identity no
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
	// delivers nothing new. On error the next pass calls it again, until the
	// submission's Deadline, when the notification is dropped. Optional.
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
	// Attempts is shared with the relay paths that make first attempts. When
	// nil the Retryer tracks its own attempts only.
	Attempts *Attempts

	// identityLocks holds one *sync.Mutex per identity id, so that the
	// retry loop and the OAuth callback handle a parked row one at a time.
	identityLocks sync.Map
	own           Attempts
	// slots bounds the redeliveries of all passes together.
	slots     chan struct{}
	slotsOnce sync.Once
	// dispatching is held by the one pass that hands identities to slots.
	dispatching sync.Mutex
	// resume holds, per identity id, the sendKey of the row whose attempt
	// lost its connection; the next turn starts after it.
	resume sync.Map
	// unmarkedDone is set once no pending row without a mark is left.
	unmarkedDone atomic.Bool
}

func (r *Retryer) attempts() *Attempts {
	if r.Attempts != nil {
		return r.Attempts
	}
	return &r.own
}

// keep holds w until the store takes it.
func (r *Retryer) keep(id string, w rowWrite) {
	props, _ := json.Marshal(w.props)
	r.attempts().Keep(id, Record{Held: w.held, UndoStatus: w.undo, Properties: props})
}

// rowWrite is the state an UpdateEmailSubmissionHeld call stores.
type rowWrite struct {
	held  bool
	undo  string
	props retrySubmissionProperties
}

// Deadline is the instant by which a parked or due submission ends: window
// after sendAt, or the row's hold deadline when that is later.
func Deadline(row store.EmailSubmissionRow, window time.Duration) time.Time {
	us := row.HoldDeadlineUs
	if row.SendAtUs > 0 {
		us = max(us, row.SendAtUs+window.Microseconds())
	}
	return time.UnixMicro(us)
}

// tryLockIdentity reports false while another caller works on the identity.
// The caller then leaves it alone: the holder, or the next pass, covers its
// rows.
func (r *Retryer) tryLockIdentity(identityID string) (unlock func(), ok bool) {
	v, _ := r.identityLocks.LoadOrStore(identityID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return nil, false
	}
	return mu.Unlock, true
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

// RetryHeld runs one pass over every identity with parked submissions. The
// server calls it on a fixed interval (re #131), and passes may overlap.
//
// A pass first settles what needs no connection: recorded results,
// notifications, interrupted attempts, expired and unconfigured rows. It then
// redelivers for at most MaxConcurrentRedeliveries identities at a time, a
// limit all passes share. One pass at a time waits for free slots, so the
// others end after settling and deadlines are met while every slot is taken.
func (r *Retryer) RetryHeld(ctx context.Context) {
	r.endUnmarked(ctx)
	ids, err := r.Meta.ListIdentitiesWithHeldSubmissions(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: list identities",
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
	var waiting []string
	for _, identityID := range ids {
		if r.settleIdentity(ctx, identityID) {
			waiting = append(waiting, identityID)
		}
	}
	r.deliver(ctx, waiting)
}

// deliver redelivers for each identity as slots become free, and returns when
// the ones it started have ended.
func (r *Retryer) deliver(ctx context.Context, identityIDs []string) {
	if len(identityIDs) == 0 || !r.dispatching.TryLock() {
		return
	}
	r.slotsOnce.Do(func() { r.slots = make(chan struct{}, MaxConcurrentRedeliveries) })
	var wg sync.WaitGroup
dispatch:
	for _, identityID := range identityIDs {
		select {
		case r.slots <- struct{}{}:
		case <-ctx.Done():
			break dispatch
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-r.slots }()
			r.retryHeldIdentity(ctx, identityID)
		}()
	}
	// A later pass may dispatch while these run.
	r.dispatching.Unlock()
	wg.Wait()
}

// settleIdentity completes what can be completed without a connection and
// reports whether rows are left to be delivered.
func (r *Retryer) settleIdentity(ctx context.Context, identityID string) bool {
	unlock, ok := r.tryLockIdentity(identityID)
	if !ok {
		return false
	}
	defer unlock()
	return len(r.deliverable(ctx, identityID)) > 0
}

// retryHeldIdentity is the turn of one identity in a slot.
func (r *Retryer) retryHeldIdentity(ctx context.Context, identityID string) {
	unlock, ok := r.tryLockIdentity(identityID)
	if !ok {
		return
	}
	defer unlock()
	r.redeliver(ctx, identityID, r.deliverable(ctx, identityID))
}

// deliverable settles the identity's rows and returns the ones that are to be
// delivered through its configuration. Called with the lock held.
func (r *Retryer) deliverable(ctx context.Context, identityID string) []store.EmailSubmissionRow {
	rows := r.settleHeld(ctx, identityID)
	if len(rows) == 0 {
		return nil
	}
	_, err := r.Meta.GetIdentitySubmission(ctx, identityID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		r.abandonUnconfigured(ctx, rows)
	case err != nil:
		// The config may well exist: the rows stay parked for the next pass.
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: get submission",
			slog.String("identity_id", identityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	default:
		return rows
	}
	return nil
}

// endUnmarked ends the submissions that are pending with neither a mark nor a
// send window: rows of versions that marked no first attempt, whose result is
// unknown. Every later attempt is marked, so the list only shrinks and is not
// read again once it is empty.
func (r *Retryer) endUnmarked(ctx context.Context) {
	if r.unmarkedDone.Load() {
		return
	}
	rows, err := r.Meta.ListUnmarkedExternalRelays(ctx)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: list interrupted submissions",
				slog.String("activity", observe.ActivityInternal),
				slog.String("err", err.Error()))
		}
		return
	}
	if len(rows) == 0 {
		r.unmarkedDone.Store(true)
		return
	}
	for _, row := range rows {
		r.endUnmarkedRow(ctx, row.IdentityID, row.ID)
	}
}

func (r *Retryer) endUnmarkedRow(ctx context.Context, identityID, id string) {
	unlock, ok := r.tryLockIdentity(identityID)
	if !ok {
		return
	}
	defer unlock()
	// A concurrent pass may have ended it since the list was read.
	row, err := r.Meta.GetEmailSubmission(ctx, id)
	if err != nil || row.HeldForReauth || row.RelayHeld || row.UndoStatus != "pending" || r.attempts().Running(id) {
		return
	}
	r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: interrupted submission; abandoning",
		slog.String("identity_id", identityID),
		slog.String("submission_id", id),
		slog.String("activity", observe.ActivityUser))
	r.abandon(ctx, row, OutcomePermanent, interruptedReason, decodeProps(row))
}

// RetryForIdentity attempts redelivery for every submission parked under
// identityID. The call is best-effort: individual row failures are logged and
// skipped, and it returns at once when the retry loop is working on the
// identity.
func (r *Retryer) RetryForIdentity(ctx context.Context, identityID string) {
	unlock, ok := r.tryLockIdentity(identityID)
	if !ok {
		return
	}
	defer unlock()
	r.redeliver(ctx, identityID, r.settleHeld(ctx, identityID))
}

// settleHeld handles the identity's rows that must not be submitted (result
// not yet stored, notification pending, interrupted attempt, deadline passed)
// and returns the ones that are to be delivered. Called with the lock held.
func (r *Retryer) settleHeld(ctx context.Context, identityID string) []store.EmailSubmissionRow {
	rows, err := r.Meta.ListEmailSubmissionsHeldForReauth(ctx, identityID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: list held submissions",
			slog.String("identity_id", identityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return nil
	}
	var deliver []store.EmailSubmissionRow
	for _, listed := range rows {
		// An attempt leaves the registry after its result is stored or kept,
		// so the row and the record read after this check are current.
		if r.attempts().Running(listed.ID) {
			continue
		}
		if rec, ok := r.attempts().Kept(listed.ID); ok {
			var props retrySubmissionProperties
			_ = json.Unmarshal(rec.Properties, &props)
			if r.write(ctx, listed, rowWrite{held: rec.Held, undo: rec.UndoStatus, props: props}) {
				r.attempts().Forget(listed.ID)
			}
			continue
		}
		row, err := r.Meta.GetEmailSubmission(ctx, listed.ID)
		if err != nil || !row.HeldForReauth {
			continue
		}
		props := decodeProps(row)
		switch {
		case props.NoticePending:
			r.finishNotice(ctx, row, props)
		case props.Attempting:
			r.abandon(ctx, row, OutcomePermanent, interruptedReason, props)
		case !r.now().Before(Deadline(row, r.holdWindow())):
			r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: hold window expired; abandoning",
				slog.String("identity_id", row.IdentityID),
				slog.String("submission_id", row.ID),
				slog.String("activity", observe.ActivityUser))
			r.abandon(ctx, row, OutcomeAuthFailed,
				fmt.Sprintf("delivery abandoned: hold window of %s expired without successful re-authentication", r.holdWindow()), props)
		default:
			deliver = append(deliver, row)
		}
	}
	return deliver
}

func decodeProps(row store.EmailSubmissionRow) retrySubmissionProperties {
	var props retrySubmissionProperties
	if len(row.Properties) > 0 {
		_ = json.Unmarshal(row.Properties, &props)
	}
	return props
}

func (r *Retryer) redeliver(ctx context.Context, identityID string, rows []store.EmailSubmissionRow) {
	if len(rows) == 0 {
		return
	}
	r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: retrying parked submissions",
		slog.String("identity_id", identityID),
		slog.String("activity", observe.ActivityUser),
		slog.Int("count", len(rows)))
	// A lost connection ends the turn, so that a server that does not answer
	// holds its slot for one attempt. The next turn starts with the row that
	// follows, which keeps one failing message from holding back the others.
	if last, ok := r.resume.LoadAndDelete(identityID); ok {
		rows = after(rows, last.(sendKey))
	}
	for _, row := range rows {
		if r.retryRow(ctx, row) {
			r.resume.Store(identityID, sendKey{row.SendAtUs, row.ID})
			return
		}
	}
}

// sendKey is the order in which the store lists parked rows.
type sendKey struct {
	sendAtUs int64
	id       string
}

// after rotates rows so that the first one behind k leads.
func after(rows []store.EmailSubmissionRow, k sendKey) []store.EmailSubmissionRow {
	for i, row := range rows {
		if row.SendAtUs > k.sendAtUs || (row.SendAtUs == k.sendAtUs && row.ID > k.id) {
			return append(rows[i:len(rows):len(rows)], rows[:i]...)
		}
	}
	return rows
}

// abandonUnconfigured fails submissions parked under an identity that has no
// submission config: there is no server left to deliver them through.
func (r *Retryer) abandonUnconfigured(ctx context.Context, rows []store.EmailSubmissionRow) {
	for _, row := range rows {
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: submission config removed; abandoning",
			slog.String("identity_id", row.IdentityID),
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityUser))
		r.abandon(ctx, row, OutcomePermanent,
			"delivery abandoned: "+ConfigRemovedReason, decodeProps(row))
	}
}

// abandon ends a parked submission as failed for every recipient.
func (r *Retryer) abandon(ctx context.Context, row store.EmailSubmissionRow, state OutcomeState, diag string, props retrySubmissionProperties) {
	r.conclude(ctx, row, Outcome{State: state, Diagnostic: diag}, props, false)
}

// conclude records the final outcome of a parked submission and then tells the
// sender about every refused recipient. attempted says that outcome comes from
// a Submit call, whose result is kept until the store takes it.
func (r *Retryer) conclude(ctx context.Context, row store.EmailSubmissionRow, outcome Outcome, props retrySubmissionProperties, attempted bool) {
	props.ExtState = string(outcome.State)
	props.ExtDiag = outcome.Diagnostic
	props.Attempting = false

	recipients := outcome.Recipients
	if len(recipients) == 0 && outcome.State != OutcomeOK {
		// Nothing reached RCPT TO: the failure applies to every recipient.
		for _, rcpt := range props.RcptTo {
			recipients = append(recipients, RecipientOutcome{Rcpt: rcpt, Category: outcome.State, Reply: outcome.Diagnostic})
		}
	}
	if len(recipients) > 0 {
		props.RecipientOutcomes = make(map[string]retryRecipientOutcome, len(recipients))
		for _, ro := range recipients {
			props.RecipientOutcomes[ro.Rcpt] = retryRecipientOutcome{Accepted: ro.Accepted, Reply: ro.Reply, Category: ro.Category}
			if !ro.Accepted && r.Notify != nil {
				props.NoticePending = true
			}
		}
	}
	w := rowWrite{held: props.NoticePending, undo: "final", props: props}
	if !r.write(ctx, row, w) {
		if attempted {
			r.keep(row.ID, w)
		}
		return
	}
	if props.NoticePending {
		r.finishNotice(ctx, row, props)
	}
}

// finishNotice delivers the notification of a recorded result and releases the
// row. Past the deadline a notification that cannot be stored is dropped.
func (r *Retryer) finishNotice(ctx context.Context, row store.EmailSubmissionRow, props retrySubmissionProperties) {
	var failed []RecipientOutcome
	for _, rcpt := range props.RcptTo {
		if ro, ok := props.RecipientOutcomes[rcpt]; ok && !ro.Accepted {
			failed = append(failed, RecipientOutcome{Rcpt: rcpt, Category: ro.Category, Reply: ro.Reply})
		}
	}
	var dropped error
	if r.Notify != nil && len(failed) > 0 {
		ids, err := r.Notify(ctx, row.PrincipalID, props.MailFrom, row.ID, failed)
		switch {
		case err == nil:
			props.DSNBlobIDs = ids
		case ctx.Err() != nil || r.now().Before(Deadline(row, r.holdWindow())):
			r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: notify sender; will retry",
				slog.String("submission_id", row.ID),
				slog.String("activity", observe.ActivityInternal),
				slog.String("err", err.Error()))
			return
		default:
			dropped = err
		}
	}
	props.NoticePending = false
	if r.write(ctx, row, rowWrite{undo: "final", props: props}) && dropped != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: deadline passed; notification dropped",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityUser),
			slog.String("err", dropped.Error()))
	}
}

// retryRow attempts one redelivery of a row within its hold window. On an
// accepted or permanently refused attempt the row is concluded; otherwise it
// stays parked for the next held-submission retry loop cycle (re #131). It
// reports whether the attempt lost its connection to the server.
func (r *Retryer) retryRow(ctx context.Context, row store.EmailSubmissionRow) (lost bool) {
	props := decodeProps(row)

	// Read message body for re-submission.
	msg, err := r.Meta.GetMessage(ctx, row.EmailID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: get message",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		// Leave parked; will retry on next sweep.
		return false
	}
	if msg.Blob.Hash == "" {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: message has empty blob hash",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal))
		return false
	}

	body, err := r.Blobs.Get(ctx, msg.Blob.Hash)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: open blob",
			slog.String("submission_id", row.ID),
			slog.String("blob_hash", msg.Blob.Hash),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		// Leave parked; transient blob read failure.
		return false
	}
	defer body.Close()

	// Buffer the body so the Submitter receives a fresh reader per attempt.
	bodyBytes, err := io.ReadAll(body)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: read blob",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return false
	}

	if refused, ok := CheckRelayFrom(bodyBytes, props.FromAddrs); !ok {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: From header changed; abandoning",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityUser))
		r.conclude(ctx, row, refused, props, false)
		return false
	}

	env := Envelope{
		MailFrom:      props.MailFrom,
		RcptTo:        props.RcptTo,
		Body:          bytes.NewReader(bodyBytes),
		CorrelationID: row.ID,
	}

	// During shutdown the row stays parked for the next process.
	attempt, done, ok := r.attempts().Begin(ctx, row.ID)
	if !ok {
		return false
	}
	defer done()

	// Each attempt reads the configuration itself: an earlier one may have
	// refreshed the access token or moved the state. A read that fails leaves
	// the row parked; the next pass settles it.
	sub, err := r.Meta.GetIdentitySubmission(ctx, row.IdentityID)
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: get submission",
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return false
	}

	// Mark the attempt ahead of it; without the mark nothing is sent.
	props.Attempting = true
	props.SubmitHost = sub.SubmitHost
	if !r.write(ctx, row, rowWrite{held: true, undo: row.UndoStatus, props: props}) {
		return false
	}
	outcome := r.Submit.Submit(attempt, sub, env)
	lost = outcome.State == OutcomeUnreachable || outcome.Uncertain
	props.Attempting = false
	// The result is stored even when the caller has gone away meanwhile.
	ctx = context.WithoutCancel(ctx)
	r.recordOutcome(ctx, row, sub, outcome)

	switch outcome.State {
	case OutcomeOK:
		r.logger().LogAttrs(ctx, slog.LevelInfo, "extsubmit.retryer: redelivery succeeded",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("mta_id", outcome.MTAID))
		r.conclude(ctx, row, outcome, props, true)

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
		r.conclude(ctx, row, outcome, props, true)

	default:
		// Transient or unreachable within the hold window: leave parked.
		r.logger().LogAttrs(ctx, slog.LevelDebug, "extsubmit.retryer: redelivery transient failure; staying parked",
			slog.String("submission_id", row.ID),
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityUser),
			slog.String("state", string(outcome.State)),
			slog.String("diagnostic", outcome.Diagnostic))
	}

	if outcome.State != OutcomeOK && outcome.State != OutcomePermanent {
		w := rowWrite{held: true, undo: row.UndoStatus, props: props}
		if !r.write(ctx, row, w) {
			r.keep(row.ID, w)
		}
	}
	return lost
}

// recordOutcome writes what the attempt says about the credentials of the
// configuration it was made with and announces a changed identity state. An
// accepted delivery marks the identity ok (re #131, REQ-AUTH-EXT-SUBMIT-07).
func (r *Retryer) recordOutcome(ctx context.Context, row store.EmailSubmissionRow, attempted store.IdentitySubmission, o Outcome) {
	changed, err := RecordOutcome(ctx, r.Meta, attempted, o, r.now())
	if err != nil {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: record outcome",
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
	if !changed {
		return
	}
	if _, err := r.Meta.IncrementJMAPState(ctx, row.PrincipalID, store.JMAPStateKindIdentity); err != nil {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: bump identity state",
			slog.String("identity_id", row.IdentityID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
}

// write stores w and bumps the JMAP EmailSubmission state so push clients
// observe the change. It reports whether the row was stored.
func (r *Retryer) write(ctx context.Context, row store.EmailSubmissionRow, w rowWrite) bool {
	propsJSON, _ := json.Marshal(w.props)
	if err := r.Meta.UpdateEmailSubmissionHeld(ctx, row.ID, w.held, w.undo, propsJSON); err != nil {
		r.logger().LogAttrs(ctx, slog.LevelError, "extsubmit.retryer: update held status",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
		return false
	}
	if w.held && !w.props.NoticePending {
		// Still parked: nothing a client sees has changed.
		return true
	}
	if _, err := r.Meta.IncrementJMAPState(ctx, row.PrincipalID, store.JMAPStateKindEmailSubmission); err != nil {
		r.logger().LogAttrs(ctx, slog.LevelWarn, "extsubmit.retryer: bump jmap state",
			slog.String("submission_id", row.ID),
			slog.String("activity", observe.ActivityInternal),
			slog.String("err", err.Error()))
	}
	return true
}
