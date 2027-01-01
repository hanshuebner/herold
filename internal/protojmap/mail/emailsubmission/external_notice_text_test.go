package emailsubmission

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// noticeText returns the decoded human-readable part of the only notice in the
// Inbox.
func (f *abandonFixture) noticeText(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	msgs, err := f.st.Meta().ListMessages(ctx, f.inbox.ID, store.MessageFilter{Limit: 100})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("notices = %d (%v), want 1", len(msgs), err)
	}
	rc, err := f.st.Blobs().Get(ctx, msgs[0].Blob.Hash)
	if err != nil {
		t.Fatalf("Blobs.Get: %v", err)
	}
	defer rc.Close()
	msg, err := mail.ReadMessage(rc)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("Content-Type: %v", err)
	}
	// NextPart decodes quoted-printable.
	part, err := multipart.NewReader(msg.Body, params["boundary"]).NextPart()
	if err != nil {
		t.Fatalf("NextPart: %v", err)
	}
	text, err := io.ReadAll(part)
	if err != nil {
		t.Fatalf("read part: %v", err)
	}
	return string(text)
}

func testNoticeText(t *testing.T, open func(*testing.T) store.Store) {
	const sent = "Sent: Thu, 01 Jan 2026 00:00:00 +0000\r\n"
	check := func(t *testing.T, f *abandonFixture, wants ...string) {
		t.Helper()
		f.tick(73 * time.Hour)
		text := f.noticeText(t)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("notice lacks %q:\n%s", want, text)
			}
		}
	}

	t.Run("stored subject", func(t *testing.T) {
		check(t, park(t, open(t), nil), "Subject: hi\r\n", sent)
	})

	t.Run("non-ASCII subject with line breaks", func(t *testing.T) {
		f := park(t, open(t), nil)
		f.meta.subject = "Gr\u00fc\u00dfe\r\nBcc: eve@example.test\u202e " + strings.Repeat("\u00e4", 400)
		check(t, f, "Subject: Gr\u00fc\u00dfe Bcc: eve@example.test \u00e4", "...\r\n"+sent)
	})

	t.Run("message gone", func(t *testing.T) {
		f := park(t, open(t), nil)
		ctx := context.Background()
		rows, err := f.st.Meta().ListEmailSubmissionsHeldForReauth(ctx, abandonIdentityID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("parked rows = %d (%v)", len(rows), err)
		}
		msg, err := f.st.Meta().GetMessage(ctx, rows[0].EmailID)
		if err != nil || len(msg.Mailboxes) == 0 {
			t.Fatalf("GetMessage: %v", err)
		}
		if err := f.st.Meta().ExpungeMessages(ctx, msg.Mailboxes[0].MailboxID, []store.MessageID{msg.ID}); err != nil {
			t.Fatalf("ExpungeMessages: %v", err)
		}
		check(t, f, "Subject: not available, the message no longer exists\r\n", sent)
	})
}

func TestEmailSubmission_External_NoticeText_SQLite(t *testing.T) {
	testNoticeText(t, openSQLiteStore)
}

func TestEmailSubmission_External_NoticeText_Postgres(t *testing.T) {
	testNoticeText(t, openPostgresStore)
}
