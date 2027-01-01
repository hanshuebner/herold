package emailsubmission

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/store"
)

// jmapID is the wire form of a JMAP id.
type jmapID = string

// jmapAddress is the JMAP "Address" object inside Envelope (RFC 8621 §5.1).
type jmapAddress struct {
	Email      string         `json:"email"`
	Parameters map[string]any `json:"parameters,omitempty"`
}

// jmapEnvelope is the SMTP envelope override (RFC 8621 §5.1).
type jmapEnvelope struct {
	MailFrom jmapAddress   `json:"mailFrom"`
	RcptTo   []jmapAddress `json:"rcptTo"`
}

// undoStatus maps the queue lifecycle to the JMAP undoStatus vocabulary
// (RFC 8621 §5.1.1: pending / final / canceled).
type undoStatus string

const (
	undoStatusPending  undoStatus = "pending"
	undoStatusFinal    undoStatus = "final"
	undoStatusCanceled undoStatus = "canceled"
)

// jmapDeliveryStatus is the per-recipient delivery summary (RFC 8621
// §5.1.1 deliveryStatus).
type jmapDeliveryStatus struct {
	SMTPReply string `json:"smtpReply"`
	Delivered string `json:"delivered"` // queued / yes / no / unknown
	Displayed string `json:"displayed"` // unknown / yes
}

// jmapEmailSubmission is the wire-form EmailSubmission object.
type jmapEmailSubmission struct {
	ID             jmapID                        `json:"id"`
	IdentityID     jmapID                        `json:"identityId"`
	EmailID        jmapID                        `json:"emailId"`
	ThreadID       jmapID                        `json:"threadId,omitempty"`
	Envelope       *jmapEnvelope                 `json:"envelope,omitempty"`
	SendAt         string                        `json:"sendAt"`
	UndoStatus     undoStatus                    `json:"undoStatus"`
	DeliveryStatus map[string]jmapDeliveryStatus `json:"deliveryStatus,omitempty"`
	DSNBlobIDs     []jmapID                      `json:"dsnBlobIds"`
	MDNBlobIDs     []jmapID                      `json:"mdnBlobIds"`
}

// rowToJMAP folds a list of QueueItems sharing one EnvelopeID into a
// single jmapEmailSubmission. The SendAt is the earliest CreatedAt;
// undoStatus is "final" when every row reached a terminal state and
// "pending" otherwise. deliveryStatus reflects the per-recipient
// QueueState.
func rowToJMAP(rows []store.QueueItem, identityID jmapID, emailID jmapID, threadID jmapID) jmapEmailSubmission {
	if len(rows) == 0 {
		return jmapEmailSubmission{}
	}
	sub := jmapEmailSubmission{
		ID:             renderSubmissionID(rows[0].EnvelopeID),
		IdentityID:     identityID,
		EmailID:        emailID,
		ThreadID:       threadID,
		SendAt:         rows[0].CreatedAt.UTC().Format(time.RFC3339),
		DeliveryStatus: map[string]jmapDeliveryStatus{},
		DSNBlobIDs:     []jmapID{},
		MDNBlobIDs:     []jmapID{},
	}
	envelope := jmapEnvelope{
		MailFrom: jmapAddress{Email: rows[0].MailFrom},
	}
	allFinal := true
	anyDeferred := false
	for _, r := range rows {
		if r.CreatedAt.Before(rows[0].CreatedAt) {
			sub.SendAt = r.CreatedAt.UTC().Format(time.RFC3339)
		}
		envelope.RcptTo = append(envelope.RcptTo, jmapAddress{Email: r.RcptTo})
		ds := jmapDeliveryStatus{Displayed: "unknown"}
		switch r.State {
		case store.QueueStateDone:
			ds.Delivered = "yes"
			ds.SMTPReply = "250 ok"
		case store.QueueStateFailed:
			ds.Delivered = "no"
			ds.SMTPReply = r.LastError
			if ds.SMTPReply == "" {
				ds.SMTPReply = "550 failed"
			}
		case store.QueueStateHeld:
			ds.Delivered = "queued"
			ds.SMTPReply = "held"
			allFinal = false
		case store.QueueStateInflight, store.QueueStateQueued:
			ds.Delivered = "queued"
			ds.SMTPReply = "queued"
			allFinal = false
		case store.QueueStateDeferred:
			ds.Delivered = "queued"
			ds.SMTPReply = r.LastError
			if ds.SMTPReply == "" {
				ds.SMTPReply = "deferred"
			}
			allFinal = false
			anyDeferred = true
		default:
			ds.Delivered = "unknown"
			ds.SMTPReply = "unknown"
			allFinal = false
		}
		sub.DeliveryStatus[r.RcptTo] = ds
	}
	sub.Envelope = &envelope
	switch {
	case allFinal:
		sub.UndoStatus = undoStatusFinal
	case anyDeferred:
		sub.UndoStatus = undoStatusPending
	default:
		sub.UndoStatus = undoStatusPending
	}
	return sub
}

// externalRecipientOutcome is the JSON shape of one entry in
// externalSubmissionProperties.RecipientOutcomes (re #511).
type externalRecipientOutcome struct {
	Accepted bool                   `json:"accepted"`
	Reply    string                 `json:"reply,omitempty"`
	Category extsubmit.OutcomeState `json:"category,omitempty"`
}

// externalSubmissionProperties is the JSON shape stored in
// EmailSubmissionRow.Properties for external-submission rows. It carries the
// per-recipient list and the diagnostic returned by extsubmit.Submitter so the
// /get path can reconstruct deliveryStatus without touching the queue.
type externalSubmissionProperties struct {
	RcptTo   []string `json:"rcptTo,omitempty"`
	ExtState string   `json:"extState,omitempty"`
	ExtDiag  string   `json:"extDiag,omitempty"`
	MailFrom string   `json:"mailFrom,omitempty"`
	// RecipientOutcomes carries the per-recipient Accepted/Reply result
	// (re #511), keyed by the RCPT TO address exactly as sent. Populated
	// once the relay goroutine completes with per-recipient detail
	// (extsubmit.Outcome.Recipients, or a uniform synthesis of a
	// pre-RCPT failure across every recipient). Nil for rows written
	// before this fix or while the relay is still in flight; /get falls
	// back to the uniform ExtState-based rendering in that case.
	RecipientOutcomes map[string]externalRecipientOutcome `json:"recipientOutcomes,omitempty"`
	// DSNBlobIDs holds the blob hash of every delivery-status
	// notification message injected into the Inbox for a rejected
	// recipient (re #511, RFC 8621 7.1 dsnBlobIds).
	DSNBlobIDs []string `json:"dsnBlobIds,omitempty"`
	// NoticePending marks a recorded result whose delivery status
	// notification is not stored yet; the row stays held_for_reauth so the
	// retry loop delivers it. Attempting marks a redelivery in progress.
	NoticePending bool `json:"noticePending,omitempty"`
	Attempting    bool `json:"attempting,omitempty"`
	// FromAddrs are the From addresses checked when the submission was
	// accepted; the relayed message names no other.
	FromAddrs []string `json:"fromAddrs,omitempty"`
}

// externalRowToJMAP converts an External=true EmailSubmissionRow into the
// wire-form jmapEmailSubmission without consulting the queue. The
// deliveryStatus for every recipient is synthesised from the stored outcome:
//   - ok           → delivered=yes, smtpReply="250 ok"
//   - held-for-reauth → delivered=queued, smtpReply="pending re-authentication";
//     undoStatus=pending (re #70, REQ-AUTH-EXT-SUBMIT-05)
//   - all others   → delivered=no, smtpReply=diagnostic or ExtState
func externalRowToJMAP(r store.EmailSubmissionRow) jmapEmailSubmission {
	var props externalSubmissionProperties
	if len(r.Properties) > 0 {
		_ = json.Unmarshal(r.Properties, &props)
	}
	sendAt := time.UnixMicro(r.SendAtUs).UTC().Format(time.RFC3339)

	sub := jmapEmailSubmission{
		ID:         renderSubmissionID(r.EnvelopeID),
		IdentityID: r.IdentityID,
		EmailID:    renderEmailID(r.EmailID),
		ThreadID:   r.ThreadID,
		SendAt:     sendAt,
		UndoStatus: undoStatus(r.UndoStatus),
		DSNBlobIDs: []jmapID{},
		MDNBlobIDs: []jmapID{},
	}
	if len(props.RcptTo) > 0 || props.MailFrom != "" {
		env := jmapEnvelope{
			MailFrom: jmapAddress{Email: props.MailFrom},
		}
		for _, rcpt := range props.RcptTo {
			env.RcptTo = append(env.RcptTo, jmapAddress{Email: rcpt})
		}
		sub.Envelope = &env
	}
	if len(props.RcptTo) > 0 {
		sub.DeliveryStatus = make(map[string]jmapDeliveryStatus, len(props.RcptTo))
		for _, rcpt := range props.RcptTo {
			var ds jmapDeliveryStatus
			ds.Displayed = "unknown"
			switch {
			case r.HeldForReauth && !props.NoticePending && (!props.Attempting || props.ExtState != ""):
				// Submission is parked waiting for the identity to recover.
				// Expose queued/pending so clients know delivery is in progress
				// rather than silently failed (re #70).
				ds.Delivered = "queued"
				ds.SMTPReply = "pending re-authentication"
			case props.ExtState == "":
				// Relay goroutine has not yet reported an outcome (re #108):
				// the row was inserted by processCreateExternal before the
				// background Submit call completes. Show "queued" so the client
				// knows delivery is in progress and does not treat the
				// submission as failed.
				ds.Delivered = "queued"
				ds.SMTPReply = "queued"
			case props.RecipientOutcomes != nil:
				// Per-recipient detail is available (re #511): a mixed
				// outcome (one recipient delivered, another rejected)
				// renders each recipient's own result rather than the
				// whole-submission ExtState.
				if ro, ok := props.RecipientOutcomes[rcpt]; ok {
					if ro.Accepted {
						ds.Delivered = "yes"
						ds.SMTPReply = ro.Reply
						if ds.SMTPReply == "" {
							ds.SMTPReply = "250 ok"
						}
					} else {
						ds.Delivered = "no"
						ds.SMTPReply = ro.Reply
						if ds.SMTPReply == "" {
							ds.SMTPReply = props.ExtState
						}
					}
				} else {
					ds.Delivered = "unknown"
					ds.SMTPReply = "unknown"
				}
			case props.ExtState == "ok":
				ds.Delivered = "yes"
				ds.SMTPReply = "250 ok"
			default:
				ds.Delivered = "no"
				ds.SMTPReply = props.ExtDiag
				if ds.SMTPReply == "" {
					ds.SMTPReply = props.ExtState
				}
			}
			sub.DeliveryStatus[rcpt] = ds
		}
	}
	sub.DSNBlobIDs = append(sub.DSNBlobIDs, props.DSNBlobIDs...)
	return sub
}

// renderSubmissionID stringifies an EnvelopeID for the JMAP wire.
// EnvelopeIDs are already opaque hex strings; we surface them
// verbatim.
func renderSubmissionID(env store.EnvelopeID) jmapID {
	if env == "" {
		return ""
	}
	return string(env)
}

// parseSubmissionID inverts renderSubmissionID.
func parseSubmissionID(id jmapID) (store.EnvelopeID, bool) {
	if id == "" {
		return "", false
	}
	return store.EnvelopeID(id), true
}

// renderEmailID stringifies a MessageID.
func renderEmailID(id store.MessageID) jmapID {
	return strconv.FormatUint(uint64(id), 10)
}

// parseEmailID inverts renderEmailID.
func parseEmailID(id jmapID) (store.MessageID, bool) {
	if id == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(id, 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return store.MessageID(v), true
}
