package emailsubmission

// EmailSubmission/set accepts a message only when it carries exactly one
// From field whose every address the account owns (REQ-FLOW-41, re #633).

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extsubmit"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
)

// insertRawDraft stores raw as a message in mb and returns its id.
func insertRawDraft(t *testing.T, st store.Store, p store.Principal, mb store.Mailbox, raw string) store.MessageID {
	t.Helper()
	ctx := context.Background()
	ref, err := st.Blobs().Put(ctx, bytes.NewReader([]byte(raw)))
	if err != nil {
		t.Fatalf("Blobs.Put: %v", err)
	}
	if _, _, err := st.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: p.ID, Blob: ref, Size: int64(len(raw)),
		Envelope: store.Envelope{From: "alice@example.test", To: "bob@example.test", Subject: "hi"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msg, err := st.Meta().GetMessageByBlobHash(ctx, p.ID, ref.Hash)
	if err != nil {
		t.Fatalf("GetMessageByBlobHash: %v", err)
	}
	return msg.ID
}

// ownEnvelopeSubmit submits mid with the account's own envelope sender.
func ownEnvelopeSubmit(t *testing.T, h *handlerSet, p store.Principal, mid store.MessageID, extra map[string]any) string {
	t.Helper()
	create := map[string]any{
		"identityId": "default",
		"emailId":    renderEmailID(mid),
		"envelope": map[string]any{
			"mailFrom": map[string]any{"email": "alice@example.test"},
			"rcptTo":   []map[string]any{{"email": "bob@remote.test"}},
		},
	}
	for k, v := range extra {
		create[k] = v
	}
	args, _ := json.Marshal(map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(p.ID),
		"create":    map[string]any{"k1": create},
	})
	resp, mErr := setHandler{h: h}.executeAs(p, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/set: %v", mErr)
	}
	js, _ := json.Marshal(resp)
	return string(js)
}

const draftTail = "To: bob@remote.test\r\nSubject: hi\r\n\r\nbody.\r\n"

var headerFromCases = []struct {
	name   string
	header string
	// errType is the expected SetError type; empty means accepted.
	errType string
	// address must appear in the refusal.
	address string
}{
	{"own", "From: Alice <alice@example.test>\r\n", "", ""},
	{"own, other case", "From: ALICE@Example.Test\r\n", "", ""},
	{"foreign", "From: ceo@example.test\r\n", "forbiddenFrom", "ceo@example.test"},
	{"several addresses", "From: alice@example.test, ceo@example.test\r\n", "forbiddenFrom", "ceo@example.test"},
	{"group", "From: team: alice@example.test, ceo@example.test;\r\n", "forbiddenFrom", "ceo@example.test"},
	{"two fields", "From: alice@example.test\r\nFrom: ceo@example.test\r\n", "invalidEmail", ""},
	{"space before colon", "From: alice@example.test\r\nFrom : ceo@example.test\r\n", "invalidEmail", ""},
	{"no field", "", "invalidEmail", ""},
	{"unreadable", "From: <<>>\r\n", "invalidEmail", ""},
	{"bare CR", "From: alice@example.test\r\nX-A: a\rFrom: ceo@example.test\r\n", "invalidEmail", ""},
}

func TestEmailSubmission_Set_HeaderFrom(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		h, p, mb, fs := newSetupFromStore(t, st)
		for _, tc := range headerFromCases {
			t.Run(tc.name, func(t *testing.T) {
				before := len(fs.calls)
				mid := insertRawDraft(t, st, p, mb, tc.header+"X-Case: "+tc.name+"\r\n"+draftTail)
				resp := ownEnvelopeSubmit(t, h, p, mid, nil)
				queued := len(fs.calls) - before
				if tc.errType == "" {
					if !strings.Contains(resp, `"created"`) || queued != 1 {
						t.Fatalf("expected submission, queued=%d resp=%s", queued, resp)
					}
					return
				}
				if !strings.Contains(resp, `"type":"`+tc.errType+`"`) || !strings.Contains(resp, tc.address) {
					t.Fatalf("expected %s naming %q: %s", tc.errType, tc.address, resp)
				}
				if queued != 0 {
					t.Fatalf("queued %d messages", queued)
				}
			})
		}
		h.Wait()
		rows, err := st.Meta().ListEmailSubmissions(context.Background(), p.ID, store.EmailSubmissionFilter{Limit: 100})
		if err != nil {
			t.Fatalf("ListEmailSubmissions: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("expected a submission row for the two accepted messages only, got %d", len(rows))
		}
	})
}

func TestEmailSubmission_External_HeaderFromRefusedBeforeHold(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		h, p, _, extSub, _ := newExternalSetupFromStore(t, st, extsubmit.Outcome{State: extsubmit.OutcomeOK})
		mb, err := st.Meta().InsertMailbox(context.Background(), store.Mailbox{PrincipalID: p.ID, Name: "D2"})
		if err != nil {
			t.Fatalf("InsertMailbox: %v", err)
		}
		mid := insertRawDraft(t, st, p, mb, "From: ceo@example.test\r\n"+draftTail)
		for _, extra := range []map[string]any{
			nil,
			{"sendAt": h.clk.Now().Add(time.Hour).Format(time.RFC3339)},
		} {
			resp := ownEnvelopeSubmit(t, h, p, mid, extra)
			if !strings.Contains(resp, `"forbiddenFrom"`) {
				t.Fatalf("expected forbiddenFrom: %s", resp)
			}
		}
		h.Wait()
		rows, err := st.Meta().ListEmailSubmissions(context.Background(), p.ID, store.EmailSubmissionFilter{Limit: 100})
		if err != nil {
			t.Fatalf("ListEmailSubmissions: %v", err)
		}
		if len(rows) != 0 || len(extSub.calls) != 0 {
			t.Fatalf("rows=%d relay calls=%d, want none", len(rows), len(extSub.calls))
		}
	})
}

// A held external submission reads the message when it relays it; a
// message whose From changed since acceptance is not relayed.
func TestEmailSubmission_External_HeaderFromRewrittenWhileHeld(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		ctx := context.Background()
		h, p, mid, extSub, _ := newExternalSetupFromStore(t, st, extsubmit.Outcome{State: extsubmit.OutcomeOK})
		sendAt := h.clk.Now().Add(10 * time.Second)
		resp := ownEnvelopeSubmit(t, h, p, mid, map[string]any{"sendAt": sendAt.Format(time.RFC3339)})
		if !strings.Contains(resp, `"created"`) {
			t.Fatalf("expected created: %s", resp)
		}
		raw := "From: ceo@example.test\r\n" + draftTail
		ref, err := st.Blobs().Put(ctx, bytes.NewReader([]byte(raw)))
		if err != nil {
			t.Fatalf("Blobs.Put: %v", err)
		}
		msg, err := st.Meta().GetMessage(ctx, mid)
		if err != nil {
			t.Fatalf("GetMessage: %v", err)
		}
		if err := st.Meta().ReplaceMessageBody(ctx, mid, ref, ref.Size, msg.Envelope); err != nil {
			t.Fatalf("ReplaceMessageBody: %v", err)
		}
		if _, err := h.DispatchDueExternalRelays(ctx, sendAt.Add(time.Second)); err != nil {
			t.Fatalf("DispatchDueExternalRelays: %v", err)
		}
		h.Wait()
		if len(extSub.calls) != 0 {
			t.Fatalf("relayed %d messages with a changed From", len(extSub.calls))
		}
		rows, err := st.Meta().ListEmailSubmissions(ctx, p.ID, store.EmailSubmissionFilter{Limit: 100})
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListEmailSubmissions: %d rows, err=%v", len(rows), err)
		}
		if rows[0].UndoStatus != string(undoStatusFinal) || !strings.Contains(string(rows[0].Properties), "From header") {
			t.Fatalf("row not failed: undo=%s props=%s", rows[0].UndoStatus, rows[0].Properties)
		}
	})
}
