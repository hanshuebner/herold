// Package submissionstate interprets stored EmailSubmission rows. The JMAP
// EmailSubmission methods and admin message research share it.
package submissionstate

import (
	"encoding/json"
	"strings"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/store"
)

// RecipientOutcome is the JSON shape of one entry in
// Properties.RecipientOutcomes (re #511).
type RecipientOutcome struct {
	Accepted bool                   `json:"accepted"`
	Reply    string                 `json:"reply,omitempty"`
	Category extsubmit.OutcomeState `json:"category,omitempty"`
}

// Properties is the JSON shape stored in
// EmailSubmissionRow.Properties for external-submission rows. It carries the
// per-recipient list and the diagnostic returned by extsubmit.Submitter so the
// /get path can reconstruct deliveryStatus without touching the queue.
type Properties struct {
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
	RecipientOutcomes map[string]RecipientOutcome `json:"recipientOutcomes,omitempty"`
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
	// SubmitHost is the external server of the latest relay attempt and
	// MessageID the Message-ID of the submitted message; message research
	// reads both (REQ-ADM-306).
	SubmitHost string `json:"submitHost,omitempty"`
	MessageID  string `json:"messageId,omitempty"`
}

// Per-recipient status values of a submission, as message research reports
// them (REQ-ADM-306).
const (
	StatusWaiting  = "waiting"
	StatusAccepted = "accepted"
	StatusRefused  = "refused"
	StatusCanceled = "canceled"
	StatusUnknown  = "unknown"
)

// ReplyReauth is the reply External gives for a submission parked until
// its identity recovers.
const ReplyReauth = "pending re-authentication"

// Recipient is the state of one envelope recipient.
type Recipient struct {
	Address string
	Status  string
	// Reply is the answer of the server, empty where none is known.
	Reply string
	// QueueItem is the queue row of the recipient, nil for an external
	// submission and for a purged row.
	QueueItem *store.QueueItem
}

// Detail is what a stored submission and its queue rows say about
// the send.
type Detail struct {
	MailFrom  string
	MessageID string
	// Host is the external server used, empty when not recorded.
	Host       string
	Recipients []Recipient
}

// External interprets the stored outcome of an external submission
// for one recipient. It serves EmailSubmission/get and message research.
func External(r store.EmailSubmissionRow, props Properties, rcpt string) (status, reply string) {
	switch {
	case r.HeldForReauth && !props.NoticePending && (!props.Attempting || props.ExtState != ""):
		// Parked until the identity recovers (re #70).
		return StatusWaiting, ReplyReauth
	case props.ExtState == "":
		// The relay has not reported an outcome yet (re #108).
		return StatusWaiting, ""
	case props.RecipientOutcomes != nil:
		// Each recipient's own result (re #511).
		ro, ok := props.RecipientOutcomes[rcpt]
		switch {
		case !ok:
			return StatusUnknown, ""
		case ro.Accepted:
			return StatusAccepted, ro.Reply
		case ro.Reply == "":
			return StatusRefused, props.ExtState
		}
		return StatusRefused, ro.Reply
	case props.ExtState == "ok":
		return StatusAccepted, ""
	case props.ExtDiag == "":
		return StatusRefused, props.ExtState
	}
	return StatusRefused, props.ExtDiag
}

// Describe interprets row. items are the queue rows of its
// envelope in id order, empty for an external submission or once purged.
func Describe(row store.EmailSubmissionRow, items []store.QueueItem) Detail {
	var props Properties
	if len(row.Properties) > 0 {
		_ = json.Unmarshal(row.Properties, &props)
	}
	d := Detail{MailFrom: props.MailFrom, MessageID: props.MessageID, Host: props.SubmitHost}
	canceled := row.UndoStatus == "canceled"

	if row.External {
		for _, rcpt := range props.RcptTo {
			sr := Recipient{Address: rcpt}
			sr.Status, sr.Reply = External(row, props, rcpt)
			if sr.Reply == ReplyReauth {
				sr.Reply = ""
			}
			if canceled {
				sr.Status, sr.Reply = StatusCanceled, ""
			}
			d.Recipients = append(d.Recipients, sr)
		}
		return d
	}

	for _, it := range items {
		if d.MailFrom == "" {
			d.MailFrom = it.MailFrom
		}
		if d.MessageID == "" {
			d.MessageID = it.MessageID
		}
	}
	used := make([]bool, len(items))
	fromItem := func(address string, i int) Recipient {
		used[i] = true
		it := items[i]
		sr := Recipient{Address: address, QueueItem: &it, Reply: it.LastError}
		switch it.State {
		case store.QueueStateDone:
			sr.Status, sr.Reply = StatusAccepted, ""
		case store.QueueStateFailed:
			sr.Status = StatusRefused
		case store.QueueStateHeld:
			sr.Status = StatusWaiting
			if canceled {
				sr.Status = StatusCanceled
			}
		case store.QueueStateQueued, store.QueueStateDeferred, store.QueueStateInflight:
			sr.Status = StatusWaiting
		default:
			sr.Status = StatusUnknown
		}
		return sr
	}
	for _, rcpt := range props.RcptTo {
		sr := Recipient{Address: rcpt, Status: StatusUnknown}
		if canceled {
			sr.Status = StatusCanceled
		}
		for i := range items {
			if !used[i] && strings.EqualFold(items[i].RcptTo, rcpt) {
				sr = fromItem(rcpt, i)
				break
			}
		}
		d.Recipients = append(d.Recipients, sr)
	}
	for i := range items {
		if !used[i] {
			d.Recipients = append(d.Recipients, fromItem(items[i].RcptTo, i))
		}
	}
	return d
}
