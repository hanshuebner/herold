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

func subAccountSenderBackends(t *testing.T, fn func(t *testing.T, st store.Store)) {
	t.Run("sqlite", func(t *testing.T) {
		st, err := storesqlite.Open(context.Background(), filepath.Join(t.TempDir(), "store.db"), nil,
			clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)))
		if err != nil {
			t.Fatalf("storesqlite.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
	t.Run("postgres", func(t *testing.T) { fn(t, openPostgresStore(t)) })
}

// subAccountSend is one EmailSubmission/set, addressed by the parent to a
// sub-account whose canonical address is address.
type subAccountSend struct {
	address string
	// identities are the sub-account's Identity rows.
	identities []store.JMAPIdentity
	// identityID and identityEmail name the Identity submitted with.
	identityID    string
	identityEmail string
	// mailFrom, when set, is sent as envelope.mailFrom.
	mailFrom string
}

// submitFromSubAccount performs in and returns the response and the
// number of messages handed to the queue.
func submitFromSubAccount(t *testing.T, st store.Store, in subAccountSend) (string, int) {
	t.Helper()
	ctx := context.Background()
	h, parent, _, fs := newSetupFromStore(t, st)
	sub, err := st.Meta().InsertSubPrincipal(ctx, parent.ID, store.Principal{CanonicalEmail: in.address})
	if err != nil {
		t.Fatalf("InsertSubPrincipal: %v", err)
	}
	for _, id := range in.identities {
		id.PrincipalID = sub.ID
		id.MayDelete = true
		if err := st.Meta().InsertJMAPIdentity(ctx, id); err != nil {
			t.Fatalf("InsertJMAPIdentity: %v", err)
		}
	}
	drafts, err := st.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: sub.ID, Name: "Drafts", Attributes: store.MailboxAttrDrafts,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	body := "From: " + in.address + "\r\nTo: bob@example.test\r\nSubject: hi\r\n\r\nbody.\r\n"
	ref, err := st.Blobs().Put(ctx, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("Blobs().Put: %v", err)
	}
	if _, _, err := st.Meta().InsertMessage(ctx, store.Message{
		PrincipalID: sub.ID, Blob: ref, Size: int64(len(body)),
		Envelope: store.Envelope{From: in.address, To: "bob@example.test", Subject: "hi"},
	}, []store.MessageMailbox{{MailboxID: drafts.ID}}); err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	msg, err := st.Meta().GetMessageByBlobHash(ctx, sub.ID, ref.Hash)
	if err != nil {
		t.Fatalf("GetMessageByBlobHash: %v", err)
	}
	h.identity = stubResolver{email: in.identityEmail}
	t.Cleanup(h.Wait)

	create := map[string]any{"identityId": in.identityID, "emailId": renderEmailID(msg.ID)}
	if in.mailFrom != "" {
		create["envelope"] = map[string]any{
			"mailFrom": map[string]any{"email": in.mailFrom},
			"rcptTo":   []map[string]any{{"email": "bob@example.test"}},
		}
	}
	args, _ := json.Marshal(map[string]any{
		"accountId": protojmap.AccountIDForPrincipal(sub.ID),
		"create":    map[string]any{"k1": create},
	})
	resp, mErr := setHandler{h: h}.executeAs(parent, args)
	if mErr != nil {
		t.Fatalf("EmailSubmission/set: %v", mErr)
	}
	js, _ := json.Marshal(resp)
	return string(js), len(fs.calls)
}

func assertNotOwned(t *testing.T, resp string, queued int) {
	t.Helper()
	if !strings.Contains(resp, `"forbiddenFrom"`) || !strings.Contains(resp, "is not owned by the authenticated principal") {
		t.Fatalf("expected forbiddenFrom for an address that is not owned: %s", resp)
	}
	if queued != 0 {
		t.Fatalf("queue submitted %d messages", queued)
	}
}

// A local-domain address whose unverified Identity has been purged, sent
// with the synthesised default identity.
func TestEmailSubmission_Set_SubAccountPurgedIdentity_Refused(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		const address = "legacy@example.test"
		resp, queued := submitFromSubAccount(t, st, subAccountSend{
			address: address, identityID: "default", identityEmail: address,
		})
		assertNotOwned(t, resp, queued)
	})
}

// An unverified Identity for the address, with the address as envelope
// sender of a submission through a second, verified Identity.
func TestEmailSubmission_Set_SubAccountUnverifiedMailFrom_Refused(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		const address = "victim@outside.test"
		const second = "second@example.test"
		resp, queued := submitFromSubAccount(t, st, subAccountSend{
			address: address,
			identities: []store.JMAPIdentity{
				{ID: "6151", Email: address},
				{ID: "6152", Email: second, VerifiedAtUs: 1},
			},
			identityID: "6152", identityEmail: second, mailFrom: address,
		})
		assertNotOwned(t, resp, queued)
	})
}

func TestEmailSubmission_Set_VerifiedSubAccount_Sends(t *testing.T) {
	subAccountSenderBackends(t, func(t *testing.T, st store.Store) {
		const address = "board@example.test"
		resp, queued := submitFromSubAccount(t, st, subAccountSend{
			address:    address,
			identities: []store.JMAPIdentity{{ID: "6153", Email: address, VerifiedAtUs: 1}},
			identityID: "6153", identityEmail: address,
		})
		if !strings.Contains(resp, `"created"`) || queued != 1 {
			t.Fatalf("verified sub-account: queued=%d resp=%s", queued, resp)
		}
	})
}
