package imip_test

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"

	"github.com/hanshuebner/herold/internal/store"
)

// cteICS is a REQUEST whose summary the caller controls, so the
// transfer encoding and the charset both matter.
func cteICS(uid, summary string, seq int) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\n" +
		"BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\n" +
		"DTSTART:20260315T100000Z\r\nDTEND:20260315T110000Z\r\n" +
		"SUMMARY:" + summary + "\r\nSEQUENCE:" + strconv.Itoa(seq) + "\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
}

func b64Wrapped(s string) string {
	enc := base64.StdEncoding.EncodeToString([]byte(s))
	var b strings.Builder
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.String()
}

const cteHeader = "From: organizer@example.test\r\nTo: alice@example.test\r\nSubject: Invite\r\nMIME-Version: 1.0\r\n"

func eventSummaries(t *testing.T, f *fixture) []string {
	t.Helper()
	rows, err := f.store.Meta().ListCalendarEvents(context.Background(), store.CalendarEventFilter{PrincipalID: &f.pid})
	if err != nil {
		t.Fatalf("ListCalendarEvents: %v", err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Summary)
	}
	return out
}

func TestIMIP_Base64TopLevelCalendar(t *testing.T) {
	f := newFixture(t)
	deliverRaw(t, f, []byte(cteHeader+
		"Content-Type: text/calendar; method=REQUEST; charset=utf-8\r\n"+
		"Content-Transfer-Encoding: base64\r\n\r\n"+
		b64Wrapped(cteICS("b64-top@example.test", "Planung über Café", 0))))
	runIntakeOnce(t, f)
	if got := eventSummaries(t, f); len(got) != 1 || got[0] != "Planung über Café" {
		t.Fatalf("summaries = %q", got)
	}
}

func TestIMIP_QuotedPrintableTopLevelCalendar(t *testing.T) {
	f := newFixture(t)
	deliverRaw(t, f, []byte(cteHeader+
		"Content-Type: text/calendar; method=REQUEST; charset=iso-8859-1\r\n"+
		"Content-Transfer-Encoding: quoted-printable\r\n\r\n"+
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\n"+
		"BEGIN:VEVENT\r\nUID:qp-top@example.test\r\nDTSTAMP:20260101T000000Z\r\n"+
		"DTSTART:20260315T100000Z\r\nDTEND:20260315T110000Z\r\n"+
		"SUMMARY:Caf=E9 mit =\r\nKuchen\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"))
	runIntakeOnce(t, f)
	if got := eventSummaries(t, f); len(got) != 1 || got[0] != "Café mit Kuchen" {
		t.Fatalf("summaries = %q", got)
	}
}

func TestIMIP_Base64CalendarInMultipart(t *testing.T) {
	f := newFixture(t)
	deliverRaw(t, f, []byte(cteHeader+
		"Content-Type: multipart/alternative; boundary=\"BND\"\r\n\r\n"+
		"--BND\r\nContent-Type: text/plain\r\n\r\nSee invite.\r\n"+
		"--BND\r\nContent-Type: text/calendar; method=REQUEST; charset=utf-8\r\n"+
		"Content-Transfer-Encoding: base64\r\n\r\n"+
		b64Wrapped(cteICS("b64-mp@example.test", "Kickoff Übung", 0))+
		"--BND--\r\n"))
	runIntakeOnce(t, f)
	if got := eventSummaries(t, f); len(got) != 1 || got[0] != "Kickoff Übung" {
		t.Fatalf("summaries = %q", got)
	}
}

func TestIMIP_QuotedPrintableCalendarInMultipart(t *testing.T) {
	f := newFixture(t)
	deliverRaw(t, f, []byte(cteHeader+
		"Content-Type: multipart/mixed; boundary=\"BND\"\r\n\r\n"+
		"--BND\r\nContent-Type: text/plain\r\n\r\nSee invite.\r\n"+
		"--BND\r\nContent-Type: text/calendar; method=REQUEST; charset=windows-1252\r\n"+
		"Content-Transfer-Encoding: quoted-printable\r\n\r\n"+
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\n"+
		"BEGIN:VEVENT\r\nUID:qp-mp@example.test\r\nDTSTAMP:20260101T000000Z\r\n"+
		"DTSTART:20260315T100000Z\r\nDTEND:20260315T110000Z\r\n"+
		"SUMMARY:Caf=E9\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"+
		"--BND--\r\n"))
	runIntakeOnce(t, f)
	if got := eventSummaries(t, f); len(got) != 1 || got[0] != "Café" {
		t.Fatalf("summaries = %q", got)
	}
}

// The duplicate pair some senders emit: an unnamed text/calendar part
// plus the same invitation as invite.ics. The worker applies it once.
func TestIMIP_DuplicateCalendarPartAppliedOnce(t *testing.T) {
	f := newFixture(t)
	ics := cteICS("dup@example.test", "Standup", 0)
	deliverRaw(t, f, []byte(cteHeader+
		"Content-Type: multipart/mixed; boundary=\"BND\"\r\n\r\n"+
		"--BND\r\nContent-Type: text/plain\r\n\r\nSee invite.\r\n"+
		"--BND\r\nContent-Type: text/calendar; method=REQUEST; charset=utf-8\r\n"+
		"Content-Transfer-Encoding: base64\r\n\r\n"+b64Wrapped(ics)+
		"--BND\r\nContent-Type: application/ics; name=\"invite.ics\"\r\n"+
		"Content-Disposition: attachment; filename=\"invite.ics\"\r\n"+
		"Content-Transfer-Encoding: base64\r\n\r\n"+b64Wrapped(ics)+
		"--BND--\r\n"))
	before, err := f.store.Meta().GetJMAPStates(context.Background(), f.pid)
	if err != nil {
		t.Fatal(err)
	}
	runIntakeOnce(t, f)
	if got := eventSummaries(t, f); len(got) != 1 || got[0] != "Standup" {
		t.Fatalf("summaries = %q", got)
	}
	after, err := f.store.Meta().GetJMAPStates(context.Background(), f.pid)
	if err != nil {
		t.Fatal(err)
	}
	if d := after.CalendarEvent - before.CalendarEvent; d != 1 {
		t.Fatalf("calendar-event state advanced %d times, want 1 (applied once)", d)
	}
}
