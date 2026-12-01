package protoadmin_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
)

// recordingCalendarPlugin records the calls the events endpoint makes.
type recordingCalendarPlugin struct {
	mu      sync.Mutex
	upserts []plugin.CalendarUpsertEventParams
	deletes []plugin.CalendarDeleteEventParams
	delErr  error
}

func (p *recordingCalendarPlugin) UpsertEvent(_ context.Context, in plugin.CalendarUpsertEventParams) (plugin.CalendarUpsertEventResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upserts = append(p.upserts, in)
	return plugin.CalendarUpsertEventResult{RemoteEventID: "remote-1"}, nil
}

func (p *recordingCalendarPlugin) DeleteEvent(_ context.Context, in plugin.CalendarDeleteEventParams) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deletes = append(p.deletes, in)
	return p.delErr
}

func (p *recordingCalendarPlugin) counts() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.upserts), len(p.deletes)
}

const rsvpInvitation = "From: bob@example.org\r\nTo: sa@example.com\r\nSubject: Roadmap review\r\n" +
	"MIME-Version: 1.0\r\nContent-Type: text/calendar; method=REQUEST; charset=utf-8\r\n\r\n" +
	"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\n" +
	"UID:rsvp-1@example.org\r\nSEQUENCE:0\r\nSUMMARY:Roadmap review\r\n" +
	"DTSTART:20261215T130000Z\r\nDTEND:20261215T140000Z\r\n" +
	"ORGANIZER:mailto:bob@example.org\r\nATTENDEE:mailto:sa@example.com\r\n" +
	"END:VEVENT\r\nEND:VCALENDAR\r\n"

// rsvpEnv is a connected grant plus one invitation message in the
// principal's mailbox.
func newRSVPEnv(t *testing.T) (*calendarConsentEnv, *recordingCalendarPlugin, map[string]any) {
	t.Helper()
	rec := &recordingCalendarPlugin{}
	e := newCalendarConsentEnvWith(t, "", rec)
	*e.idToken = fakeIDToken(t, map[string]any{"email": "me@gmail.example.test"})
	if loc, _ := e.consent(t); !strings.Contains(loc, "calendar_grant=connected") {
		t.Fatalf("consent landing = %s", loc)
	}
	ctx := t.Context()
	pid := store.PrincipalID(e.pid)
	mbs, err := e.h.Store().ListMailboxes(ctx, pid)
	if err != nil {
		t.Fatal(err)
	}
	var inbox store.Mailbox
	for _, mb := range mbs {
		if mb.Name == "INBOX" {
			inbox = mb
		}
	}
	if inbox.ID == 0 {
		if inbox, err = e.h.Store().InsertMailbox(ctx, store.Mailbox{PrincipalID: pid, Name: "INBOX"}); err != nil {
			t.Fatal(err)
		}
	}
	ref, err := e.h.h.Store.Blobs().Put(ctx, strings.NewReader(rsvpInvitation))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	_, _, err = e.h.Store().InsertMessage(ctx, store.Message{
		PrincipalID: pid, Blob: ref, Size: ref.Size, ReceivedAt: now, InternalDate: now,
		Envelope: store.Envelope{Subject: "Roadmap review", From: "bob@example.org", To: "sa@example.com"},
	}, []store.MessageMailbox{{MailboxID: inbox.ID}})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := e.h.Store().ListMessages(ctx, inbox.ID, store.MessageFilter{Limit: 1})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListMessages = %d %v", len(msgs), err)
	}
	body := map[string]any{"email_id": strconv.FormatUint(uint64(msgs[0].ID), 10), "part_id": "1"}
	return e, rec, body
}

func (e *calendarConsentEnv) postEvent(t *testing.T, body map[string]any) (int, string) {
	t.Helper()
	res, buf := e.h.doRequest("POST", "/api/v1/principals/"+pidStr(e.pid)+"/calendar-grants/google/events", e.key, body)
	return res.StatusCode, string(buf)
}

func (e *calendarConsentEnv) link(t *testing.T) (store.CalendarEventLink, error) {
	t.Helper()
	return e.h.Store().GetCalendarEventLink(t.Context(), store.PrincipalID(e.pid), "google", "rsvp-1@example.org")
}

// Accept and Tentative upsert with the owner status and store it on the
// link; Decline deletes the linked copy and the link.
func TestCalendarEvents_RSVPStatusLifecycle(t *testing.T) {
	e, rec, body := newRSVPEnv(t)

	body["response_status"] = "accepted"
	if st, out := e.postEvent(t, body); st != http.StatusOK || !strings.Contains(out, `"remote_event_id":"remote-1"`) {
		t.Fatalf("accepted = %d: %s", st, out)
	}
	rec.mu.Lock()
	first := rec.upserts[0]
	rec.mu.Unlock()
	if first.ResponseStatus != "accepted" || first.OwnerEmail != "me@gmail.example.test" || first.RemoteEventID != "" {
		t.Fatalf("first upsert = %+v", first)
	}
	if l, err := e.link(t); err != nil || l.ResponseStatus != "accepted" || l.RemoteEventID != "remote-1" {
		t.Fatalf("link after accepted = %+v %v", l, err)
	}

	body["response_status"] = "tentative"
	if st, out := e.postEvent(t, body); st != http.StatusOK {
		t.Fatalf("tentative = %d: %s", st, out)
	}
	rec.mu.Lock()
	second := rec.upserts[1]
	rec.mu.Unlock()
	if second.ResponseStatus != "tentative" || second.RemoteEventID != "remote-1" {
		t.Fatalf("second upsert (update of the linked copy) = %+v", second)
	}
	if l, _ := e.link(t); l.ResponseStatus != "tentative" {
		t.Fatalf("link after tentative = %+v", l)
	}

	// Omitted status keeps the link's answer.
	delete(body, "response_status")
	if st, out := e.postEvent(t, body); st != http.StatusOK {
		t.Fatalf("omitted = %d: %s", st, out)
	}
	rec.mu.Lock()
	third := rec.upserts[2]
	rec.mu.Unlock()
	if third.ResponseStatus != "tentative" {
		t.Fatalf("omitted status upsert = %+v", third)
	}

	body["response_status"] = "declined"
	if st, out := e.postEvent(t, body); st != http.StatusOK || strings.TrimSpace(out) != "{}" {
		t.Fatalf("declined = %d: %s", st, out)
	}
	rec.mu.Lock()
	dels := append([]plugin.CalendarDeleteEventParams(nil), rec.deletes...)
	rec.mu.Unlock()
	if len(dels) != 1 || dels[0].RemoteEventID != "remote-1" || dels[0].AccessToken == "" {
		t.Fatalf("deletes = %+v", dels)
	}
	if _, err := e.link(t); err == nil {
		t.Fatal("link survived the decline")
	}
	audit, err := e.h.Store().ListAuditLog(t.Context(), store.AuditLogFilter{Action: "calendar.event.remove"})
	if err != nil || len(audit) != 1 {
		t.Fatalf("remove audit = %d %v", len(audit), err)
	}
}

// Decline with no link answers {} and does not call the plugin, also when the
// principal has no grant.
func TestCalendarEvents_DeclineWithoutLinkIsNoOp(t *testing.T) {
	e, rec, body := newRSVPEnv(t)
	body["response_status"] = "declined"
	if st, out := e.postEvent(t, body); st != http.StatusOK || strings.TrimSpace(out) != "{}" {
		t.Fatalf("declined = %d: %s", st, out)
	}
	if u, d := rec.counts(); u != 0 || d != 0 {
		t.Fatalf("plugin calls = %d upserts, %d deletes", u, d)
	}
	if err := e.h.Store().DeleteCalendarGrant(t.Context(), store.PrincipalID(e.pid), "google"); err != nil {
		t.Fatal(err)
	}
	if st, out := e.postEvent(t, body); st != http.StatusOK || strings.TrimSpace(out) != "{}" {
		t.Fatalf("declined without grant = %d: %s", st, out)
	}
}

// A refused delete behaves like any plugin refusal: 422 with the service's
// message and the link stays.
func TestCalendarEvents_DeclineErrorsAndValidation(t *testing.T) {
	e, rec, body := newRSVPEnv(t)
	body["response_status"] = "accepted"
	if st, out := e.postEvent(t, body); st != http.StatusOK {
		t.Fatalf("accepted = %d: %s", st, out)
	}
	rec.mu.Lock()
	rec.delErr = &plugin.CalendarError{Kind: plugin.CalendarKindInvalid, Message: "google says no"}
	rec.mu.Unlock()
	body["response_status"] = "declined"
	if st, out := e.postEvent(t, body); st != http.StatusUnprocessableEntity || !strings.Contains(out, "google says no") {
		t.Fatalf("refused decline = %d: %s", st, out)
	}
	if _, err := e.link(t); err != nil {
		t.Fatalf("link dropped after a refused delete: %v", err)
	}

	body["response_status"] = "maybe"
	if st, out := e.postEvent(t, body); st != http.StatusBadRequest {
		t.Fatalf("bad status = %d: %s", st, out)
	}
	body["response_status"] = "needsAction"
	if st, _ := e.postEvent(t, body); st != http.StatusBadRequest {
		t.Fatalf("needsAction = %d", st)
	}
}

var _ protoadmin.CalendarPlugin = (*recordingCalendarPlugin)(nil)
