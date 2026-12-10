package recomputebodymeta_test

// Pins the backfill path for issue #589: a row persisted with entity text
// ("&zwnj; ...") in its preview has BodyMetaComputed=true, which the
// bodymeta worker never revisits (it has no version stamp for the preview
// column); `herold diag recompute-bodymeta` repairs it.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/recomputebodymeta"
	"github.com/hanshuebner/herold/internal/store"
)

func rawPromo589() string {
	pad := strings.Repeat("&zwnj;&nbsp;", 20)
	return "From: Shop <shop589@example.test>\r\n" +
		"To: Dave <dave@example.test>\r\n" +
		"Subject: 8 EUR Rabatt\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"alt\"\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Shop " + pad + "\r\n" +
		"--alt\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<div>Shop " + pad + "</div>\r\n" +
		"--alt--\r\n"
}

func TestRecomputeBodyMeta_RepairsEntityPreview_SQLite(t *testing.T) {
	testRecomputeEntityPreview(t, openSQLite(t))
}

func TestRecomputeBodyMeta_RepairsEntityPreview_Postgres(t *testing.T) {
	testRecomputeEntityPreview(t, openPostgres(t))
}

func testRecomputeEntityPreview(t *testing.T, st store.Store) {
	ctx := context.Background()
	p, err := st.Meta().InsertPrincipal(ctx, store.Principal{
		Kind:           store.PrincipalKindUser,
		CanonicalEmail: "owner-589@example.test",
	})
	if err != nil {
		t.Fatalf("InsertPrincipal: %v", err)
	}
	mb, err := st.Meta().InsertMailbox(ctx, store.Mailbox{
		PrincipalID: p.ID, Name: "INBOX", Attributes: store.MailboxAttrInbox,
	})
	if err != nil {
		t.Fatalf("InsertMailbox: %v", err)
	}
	ref, err := st.Blobs().Put(ctx, strings.NewReader(rawPromo589()))
	if err != nil {
		t.Fatalf("Blobs.Put: %v", err)
	}
	if _, _, err := st.Meta().InsertMessage(ctx, store.Message{
		PrincipalID:  p.ID,
		InternalDate: time.Now(),
		ReceivedAt:   time.Now(),
		Size:         ref.Size,
		Blob:         ref,
		Envelope:     store.Envelope{Subject: "8 EUR Rabatt", From: "Shop <shop589@example.test>"},
	}, []store.MessageMailbox{{MailboxID: mb.ID}}); err != nil {
		t.Fatalf("InsertMessage: %v", err)
	}
	id := findMessageByFrom(t, st, mb.ID, "Shop <shop589@example.test>")

	stale := "Shop " + strings.Repeat("&zwnj; &nbsp; ", 20)
	if err := st.Meta().SetMessageBodyMeta(ctx, id, stale, false); err != nil {
		t.Fatalf("SetMessageBodyMeta: %v", err)
	}
	res, err := recomputebodymeta.Run(ctx, st, recomputebodymeta.Options{Apply: true})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Changed != 1 || res.Applied != 1 {
		t.Fatalf("Changed=%d Applied=%d, want 1/1", res.Changed, res.Applied)
	}
	post, err := st.Meta().GetMessage(ctx, id)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if post.Preview != "Shop" {
		t.Fatalf("Preview after apply = %q, want %q", post.Preview, "Shop")
	}
}
