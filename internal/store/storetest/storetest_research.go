package storetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/store"
)

// testMessageResearchSent covers the reads behind the "sent" entries of
// message research (REQ-ADM-306).
func testMessageResearchSent(t *testing.T, s store.Store) {
	ctx := context.Background()
	alice := mustInsertPrincipal(t, s, "research-a@example.test")
	bob := mustInsertPrincipal(t, s, "research-b@example.test")
	sentBox := mustInsertMailbox(t, s, alice.ID, "Sent")
	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	for _, c := range []struct {
		id     string
		source store.MessageIngestSource
	}{{"copy@x", store.IngestSourceJMAPImport}, {"delivered@x", store.IngestSourceSMTP}} {
		ref, err := s.Blobs().Put(ctx, strings.NewReader(c.id))
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		if _, _, err := s.Meta().InsertMessage(ctx, store.Message{
			PrincipalID: alice.ID, Blob: ref, Size: ref.Size, ReceivedAt: base, InternalDate: base,
			IngestSource: c.source, Envelope: store.Envelope{MessageID: c.id},
		}, []store.MessageMailbox{{MailboxID: sentBox.ID}}); err != nil {
			t.Fatalf("InsertMessage: %v", err)
		}
	}
	all, err := s.Meta().SearchAdminMessages(ctx, store.AdminMessageFilter{})
	if err != nil || len(all) != 2 {
		t.Fatalf("SearchAdminMessages: %d %v", len(all), err)
	}
	for i, h := range all {
		who := alice.ID
		env := store.EnvelopeID("env-" + h.Envelope.MessageID)
		if err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
			ID: string(env), EnvelopeID: env, PrincipalID: who, EmailID: h.MessageID,
			CreatedAtUs: base.Add(time.Duration(i) * time.Minute).UnixMicro(), UndoStatus: "final",
		}); err != nil {
			t.Fatalf("InsertEmailSubmission: %v", err)
		}
	}
	// A third submission of another principal, sharing an instant.
	if err := s.Meta().InsertEmailSubmission(ctx, store.EmailSubmissionRow{
		ID: "env-z", EnvelopeID: "env-z", PrincipalID: bob.ID,
		CreatedAtUs: base.Add(time.Minute).UnixMicro(), UndoStatus: "final",
	}); err != nil {
		t.Fatalf("InsertEmailSubmission: %v", err)
	}

	// Both messages share an instant; the keyset separates them.
	got, err := s.Meta().SearchAdminMessages(ctx, store.AdminMessageFilter{
		BeforeReceivedUs: all[0].ReceivedAt.UnixMicro(), BeforeID: all[0].MessageID,
	})
	if err != nil || len(got) != 1 || got[0].MessageID != all[1].MessageID {
		t.Fatalf("message keyset: %+v %v", got, err)
	}
	named, err := s.Meta().ListAdminSubmissions(ctx, store.AdminSubmissionFilter{EmailIDs: []store.MessageID{all[0].MessageID}})
	if err != nil || len(named) != 1 || named[0].EmailID != all[0].MessageID {
		t.Fatalf("EmailIDs: %+v %v", named, err)
	}
	for range 3 {
		if err := s.Meta().AppendSystemEvent(ctx, store.SystemEvent{At: base, Action: "smtp.accept"}); err != nil {
			t.Fatalf("AppendSystemEvent: %v", err)
		}
	}
	walkedEvents := map[store.SystemEventID]bool{}
	ef := store.SystemEventFilter{ByTime: true, Limit: 1}
	for {
		evts, err := s.Meta().ListSystemEvents(ctx, ef)
		if err != nil {
			t.Fatalf("ListSystemEvents: %v", err)
		}
		if len(evts) == 0 || walkedEvents[evts[0].ID] {
			break
		}
		walkedEvents[evts[0].ID] = true
		ef.CursorAt, ef.CursorID = evts[0].At, evts[0].ID
	}
	if len(walkedEvents) != 3 {
		t.Fatalf("event keyset walk: %v", walkedEvents)
	}
	got, err = s.Meta().SearchAdminMessages(ctx, store.AdminMessageFilter{IDs: []store.MessageID{all[0].MessageID}})
	if err != nil || len(got) != 1 || got[0].MessageID != all[0].MessageID {
		t.Fatalf("IDs: %+v %v", got, err)
	}

	var walked []string
	f := store.AdminSubmissionFilter{Limit: 1}
	for {
		rows, err := s.Meta().ListAdminSubmissions(ctx, f)
		if err != nil {
			t.Fatalf("ListAdminSubmissions: %v", err)
		}
		if len(rows) == 0 {
			break
		}
		walked = append(walked, rows[0].ID)
		f.BeforeUs, f.BeforeID = rows[0].CreatedAtUs, rows[0].ID
	}
	if len(walked) != 3 || walked[2] == "env-z" {
		t.Fatalf("keyset walk: %v", walked)
	}
	rows, err := s.Meta().ListAdminSubmissions(ctx, store.AdminSubmissionFilter{
		DateFrom: base.Add(time.Minute), DateTo: base.Add(2 * time.Minute),
	})
	if err != nil || len(rows) != 2 {
		t.Fatalf("date range: %d %v", len(rows), err)
	}
	rows, err = s.Meta().ListAdminSubmissions(ctx, store.AdminSubmissionFilter{BeforeUs: base.Add(time.Minute).UnixMicro()})
	if err != nil || len(rows) != 1 {
		t.Fatalf("before: %d %v", len(rows), err)
	}

	ref, err := s.Blobs().Put(ctx, strings.NewReader("queued"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	for i, env := range []store.EnvelopeID{"env-z", "relay-1", "relay-2"} {
		at := base.Add(time.Duration(i) * time.Minute)
		if _, err := s.Meta().EnqueueMessage(ctx, store.QueueItem{
			MailFrom: "a@example.test", RcptTo: "r@remote.test", EnvelopeID: env,
			BodyBlobHash: ref.Hash, CreatedAt: at, NextAttemptAt: at,
		}); err != nil {
			t.Fatalf("EnqueueMessage: %v", err)
		}
	}
	var walkedQueue []string
	qf := store.QueueFilter{ByCreated: true, Limit: 1}
	for len(walkedQueue) < 5 {
		items, err := s.Meta().ListQueueItems(ctx, qf)
		if err != nil {
			t.Fatalf("ListQueueItems: %v", err)
		}
		if len(items) == 0 {
			break
		}
		walkedQueue = append(walkedQueue, string(items[0].EnvelopeID))
		qf.CursorCreated, qf.CursorID = items[0].CreatedAt, items[0].ID
	}
	if got := strings.Join(walkedQueue, ","); got != "relay-2,relay-1,env-z" {
		t.Fatalf("queue keyset walk: %s", got)
	}
	envs := func(f store.QueueFilter) string {
		items, err := s.Meta().ListQueueItems(ctx, f)
		if err != nil {
			t.Fatalf("ListQueueItems: %v", err)
		}
		var out []string
		for _, it := range items {
			out = append(out, string(it.EnvelopeID))
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		filter store.QueueFilter
		want   string
	}{
		{store.QueueFilter{ByCreated: true, ExcludeSubmitted: true}, "relay-2,relay-1"},
		{store.QueueFilter{ByCreated: true, CreatedFrom: base.Add(time.Minute), CreatedBefore: base.Add(2 * time.Minute)}, "relay-1"},
		{store.QueueFilter{EnvelopeIDs: []store.EnvelopeID{"env-z", "relay-2"}}, "env-z,relay-2"},
	} {
		if got := envs(c.filter); got != c.want {
			t.Errorf("filter %+v: %s, want %s", c.filter, got, c.want)
		}
	}
}
