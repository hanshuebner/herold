package emailsubmission

// A sub-account whose address no verified Identity proves does not own
// that address as an envelope sender (re #615).

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/protojmap"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/storesqlite"
)

func TestEmailSubmission_Set_UnverifiedSubAccountAddress_Refused(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "store.db"), nil,
			clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		testUnverifiedSubAccountSender(t, st)
	})
	t.Run("postgres", func(t *testing.T) { testUnverifiedSubAccountSender(t, openPostgresStore(t)) })
}

func testUnverifiedSubAccountSender(t *testing.T, st store.Store) {
	const foreign = "victim@outside.test"
	ctx := context.Background()
	h, parent, _, fs := newSetupFromStore(t, st)
	sub, err := st.Meta().InsertSubPrincipal(ctx, parent.ID, store.Principal{CanonicalEmail: foreign})
	if err != nil {
		t.Fatalf("InsertSubPrincipal: %v", err)
	}
	drafts, err := st.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: sub.ID, Name: "Drafts", Attributes: store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	body := "From: " + foreign + "\r\nTo: bob@example.test\r\nSubject: hi\r\n\r\nbody.\r\n"
	ref, err := st.Blobs().Put(ctx, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("Blobs().Put: %v", err)
	}
	if _, _, err := st.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: sub.ID, Blob: ref, Size: int64(len(body)),
		Envelope: store.Envelope{From: foreign, To: "bob@example.test", Subject: "hi"},
	}, []store.MessageMailbox{{MailboxID: drafts.ID}}); err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msg, err := st.Meta().GetMessageByBlobHash(ctx, sub.ID, ref.Hash)
	if err != nil {
		t.Fatalf("GetMessageByBlobHash: %v", err)
	}
	h.identity = stubResolver{email: foreign}
	t.Cleanup(h.Wait)

	args, _ := json.Marshal(map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(sub.ID),
		"create": map[string]any{
			"k1": map[string]any{"identityId": "default", "emailId": renderEmailID(msg.ID)},
		},
	})
	resp, mErr := setHandler{h: h}.executeAs(parent, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/set: %v", mErr)
	}
	js, _ := json.Marshal(resp)
	if !strings.Contains(string(js), `"forbiddenFrom"`) {
		t.Fatalf("expected forbiddenFrom: %s", js)
	}
	if len(fs.calls) != 0 {
		t.Fatalf("queue submitted %d messages", len(fs.calls))
	}
}
