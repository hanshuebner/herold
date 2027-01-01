package protosmtp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hanshuebner/herold/internal/maillist"
	"github.com/hanshuebner/herold/internal/protosmtp"
	"github.com/hanshuebner/herold/internal/srs"
	"github.com/hanshuebner/herold/internal/store"
)

// Tests for re #597: envelope kinds and forwarding paths next to the
// external-alias spam refusal, and the refusal's log line.

// logBuffer collects the server's JSON log lines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// records returns the log records carrying msg.
func (b *logBuffer) records(t *testing.T, msg string) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}
	return out
}

// queuedRecipients returns the sorted recipients of every queued
// submission.
func (f *extSpamFixture) queuedRecipients() []string {
	var out []string
	for _, c := range f.q.Calls() {
		out = append(out, c.Recipients...)
	}
	slices.Sort(out)
	return out
}

func TestAliasExternalSpamPaths_SQLite(t *testing.T) {
	testAliasExternalSpamPaths(t, newSQLiteStoreFactory)
}

func TestAliasExternalSpamPaths_Postgres(t *testing.T) {
	testAliasExternalSpamPaths(t, newPGStoreFactory)
}

func testAliasExternalSpamPaths(t *testing.T, factory func(*testing.T) store.Store) {
	relayIn := fixtureOpts{mode: protosmtp.RelayIn}

	t.Run("Sieve redirect of spam is queued", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		if err := f.ha.Store.Meta().SetSieveScript(context.Background(), f.principal,
			`redirect "external@example.com";`); err != nil {
			t.Fatalf("SetSieveScript: %v", err)
		}
		code, text := f.relay(t, []string{"alice@example.test"},
			"From: customer@sender.test\r\nTo: alice@example.test\r\n")
		if code != 250 {
			t.Fatalf("DATA reply = %q, want 250", text)
		}
		if got := f.queuedRecipients(); !slices.Equal(got, []string{"external@example.com"}) {
			t.Errorf("queued recipients = %v, want [external@example.com]", got)
		}
	})

	t.Run("spam to alias and mailing list is accepted", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		ml := mustInsertTestMailingList(t, f.ha.Store, "announce@example.test")
		mustAddTestListMember(t, f.ha.Store, ml.ID, "member@example.net")
		f.srv.SetMailingListExpander(maillist.NewExpander(
			f.ha.Store.Meta(), f.q, nil, f.ha.Clock, f.ha.Logger))
		code, text := f.relay(t, []string{"sales@example.test", "announce@example.test"}, salesHeaders())
		if code != 250 {
			t.Fatalf("DATA reply = %q, want 250", text)
		}
		want := []string{"member@example.net", "sales@external.example"}
		if got := f.queuedRecipients(); !slices.Equal(got, want) {
			t.Errorf("queued recipients = %v, want %v", got, want)
		}
	})

	t.Run("spam to alias and SRS bounce address is accepted", func(t *testing.T) {
		f := newExtSpamFixture(t, factory(t), relayIn, spamVerdictJSON, nil)
		secret, _, err := srs.Secrets(context.Background(), f.ha.Store.Meta(),
			strings.NewReader(strings.Repeat("k", 64)))
		if err != nil {
			t.Fatalf("srs.Secrets: %v", err)
		}
		bounce := srs.Wrap(secret, f.ha.Clock.Now(), "bob", "sender.test") + "@example.test"
		cli, closeFn := f.dial(t)
		defer closeFn()
		mustOK(t, cli, 220)
		cli.send(t, "EHLO client.example.test")
		mustOK(t, cli, 250)
		code, text := transact(t, cli, "", []string{"sales@example.test", bounce}, salesHeaders())
		if code != 250 {
			t.Fatalf("DATA reply = %q, want 250", text)
		}
		want := []string{"bob@sender.test", "sales@external.example"}
		if got := f.queuedRecipients(); !slices.Equal(got, want) {
			t.Errorf("queued recipients = %v, want %v", got, want)
		}
	})

	t.Run("refusal is logged", func(t *testing.T) {
		logs := &logBuffer{}
		fo := relayIn
		fo.logger = slog.New(slog.NewJSONHandler(logs, nil))
		f := newExtSpamFixture(t, factory(t), fo, spamVerdictJSON, nil)
		code, text := f.relay(t, []string{"sales@example.test"}, salesHeaders())
		f.assertRefused(t, code, text)
		recs := logs.records(t, "smtp data: spam for external-target alias refused")
		if len(recs) != 1 {
			t.Fatalf("refusal log records = %d, want 1", len(recs))
		}
		for key, want := range map[string]any{
			"level":      "INFO",
			"message_id": "<ext-spam-1@sender.test>",
			"mail_from":  "customer@sender.test",
			"rcpt_to":    "sales@example.test",
			"score":      0.97,
		} {
			if got := recs[0][key]; got != want {
				t.Errorf("log %s = %v, want %v", key, got, want)
			}
		}
	})
}
