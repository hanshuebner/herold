package protosmtp_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/store"
)

func TestDeliverInternalizeLargeBody_SQLite(t *testing.T) {
	testDeliverInternalizeLargeBody(t, newSQLiteStoreFactory(t))
}

func TestDeliverInternalizeLargeBody_Postgres(t *testing.T) {
	testDeliverInternalizeLargeBody(t, newPGStoreFactory(t))
}

// testDeliverInternalizeLargeBody delivers text and HTML bodies larger
// than the parser's default per-part text cap through image
// internalization and compares their ends in the stored message
// (re #629).
func testDeliverInternalizeLargeBody(t *testing.T, st store.Store) {
	filler := strings.Repeat(strings.Repeat("x", 70)+"\r\n", mailparse.DefaultMaxTextPartBytes/64)
	// RequireHTTPS refuses the fetch, so the image is placeholdered and
	// the message rewritten without any network access.
	f := newExtSpamFixture(t, st, fixtureOpts{
		mode:           protosmtp.RelayIn,
		maxMessageSize: 8 << 20,
		extImg:         extimg.Config{Mode: extimg.ModeInternalize, RequireHTTPS: true, MaxPerMessageImages: 10},
	}, `{"verdict":"ham","score":0.0}`, nil)
	code, text := f.relay(t, []string{"alice@example.test"},
		"From: a@sender.test\r\nTo: alice@example.test\r\nMIME-Version: 1.0\r\n"+
			"Content-Type: multipart/alternative; boundary=b\r\n\r\n"+
			"--b\r\nContent-Type: text/plain\r\n\r\n"+filler+"PLAIN-END\r\n"+
			"--b\r\nContent-Type: text/html\r\n\r\n<img src=\"http://images.example/p.png\">\r\n"+filler+"HTML-END\r\n"+
			"--b--\r\n")
	if code != 250 {
		t.Fatalf("DATA reply = %d %q", code, text)
	}
	ctx := context.Background()
	mb, err := f.ha.Store.Meta().GetMailboxByName(ctx, f.principal, "INBOX")
	if err != nil {
		t.Fatalf("GetMailboxByName: %v", err)
	}
	msgs, err := f.ha.Store.Meta().ListMessages(ctx, mb.ID, store.MessageFilter{Limit: 5})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListMessages: %d %v", len(msgs), err)
	}
	rc, err := f.ha.Store.Blobs().Get(ctx, msgs[0].Blob.Hash)
	if err != nil {
		t.Fatalf("Blobs.Get: %v", err)
	}
	defer rc.Close()
	stored, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Contains(stored, []byte("X-Herold-Body-Modified")) {
		t.Fatalf("message was not rewritten")
	}
	for _, end := range []string{"PLAIN-END", "HTML-END"} {
		if !bytes.Contains(stored, []byte(end)) {
			t.Errorf("%s missing from the stored message (%d bytes)", end, len(stored))
		}
	}
}
