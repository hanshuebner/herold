import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/svelte';
import { i18n } from '../i18n/i18n.svelte';
import { parseIcs } from './ics';
import type { Email } from '../mail/types';
import type { CalendarEntry } from './jscalendar';

const hasCalendars = vi.fn<() => boolean>(() => false);
const findEntry = vi.fn<(uid: string) => Promise<CalendarEntry | null>>(async () => null);

vi.mock('./calendar', () => ({
  hasCalendars: () => hasCalendars(),
  findEntry: (uid: string) => findEntry(uid),
  addToCalendar: vi.fn(),
  removeFromCalendar: vi.fn(),
  recordOwnPartstat: vi.fn(),
  heroldCalendarTarget: { id: 'herold', labelKey: 'invite.action.add', available: () => hasCalendars() },
}));

vi.mock('../mail/store.svelte', () => ({
  mail: {
    identities: new Map([
      ['i1', { id: 'i1', name: 'Alice', email: 'alice@example.local', aliases: [] }],
    ]),
    primaryIdentity: { id: 'i1', name: 'Alice', email: 'alice@example.local' },
    mailAccountId: 'a1',
    drafts: { id: 'd1' },
    sent: { id: 's1' },
  },
}));

import InvitationCard from './InvitationCard.svelte';

const ics = (method: string, extra = ''): string =>
  [
    'BEGIN:VCALENDAR',
    `METHOD:${method}`,
    'BEGIN:VEVENT',
    'UID:u1',
    'DTSTART:20261215T130000Z',
    'DTEND:20261215T140000Z',
    'SUMMARY:Roadmap review',
    'LOCATION:Room 4',
    'ORGANIZER;CN=Bob:mailto:bob@example.local',
    'ATTENDEE;CN=Alice;PARTSTAT=NEEDS-ACTION:mailto:alice@example.local',
    extra,
    'END:VEVENT',
    'END:VCALENDAR',
  ]
    .filter(Boolean)
    .join('\r\n');

const email = { id: 'e1', to: [{ name: null, email: 'alice@example.local' }] } as unknown as Email;

describe('InvitationCard', () => {
  beforeEach(() => {
    i18n.locale = 'en';
    hasCalendars.mockReset();
    hasCalendars.mockReturnValue(false);
    findEntry.mockReset();
    findEntry.mockResolvedValue(null);
  });

  it('shows the details and RSVP buttons, plus the footer note without a calendar (REQ-CAL-31)', () => {
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')) });
    expect(screen.getByTestId('invite-heading')).toHaveTextContent("You're invited");
    expect(screen.getByText('Roadmap review')).toBeInTheDocument();
    expect(screen.getByTestId('invite-location')).toHaveTextContent('Room 4');
    expect(screen.getByTestId('invite-accepted')).toBeInTheDocument();
    expect(screen.getByTestId('invite-tentative')).toBeInTheDocument();
    expect(screen.getByTestId('invite-declined')).toBeInTheDocument();
    expect(screen.queryByTestId('invite-add-herold')).not.toBeInTheDocument();
    expect(screen.getByTestId('invite-no-calendar')).toBeInTheDocument();
  });

  it('offers Add to calendar when the calendar capability is present and the event is not stored', async () => {
    hasCalendars.mockReturnValue(true);
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')) });
    expect(await screen.findByTestId('invite-add-herold')).toBeInTheDocument();
    expect(screen.queryByTestId('invite-no-calendar')).not.toBeInTheDocument();
  });

  it('reflects an event the server already stored', async () => {
    hasCalendars.mockReturnValue(true);
    findEntry.mockResolvedValue({
      id: '1',
      calendarId: '1',
      status: 'confirmed',
      sequence: 0,
      participants: [],
      rawParticipants: {},
    });
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')) });
    expect(await screen.findByTestId('invite-on-calendar')).toBeInTheDocument();
    expect(screen.queryByTestId('invite-add-herold')).not.toBeInTheDocument();
  });

  it('renders a CANCEL struck through with Remove from calendar when the event is stored', async () => {
    hasCalendars.mockReturnValue(true);
    findEntry.mockResolvedValue({
      id: '1',
      calendarId: '1',
      status: 'confirmed',
      sequence: 0,
      participants: [],
      rawParticipants: {},
    });
    render(InvitationCard, { email, invite: parseIcs(ics('CANCEL')) });
    expect(screen.getByTestId('invite-heading')).toHaveTextContent('This event was cancelled');
    expect(screen.getByTestId('invite-card')).toHaveClass('cancelled');
    expect(screen.queryByTestId('invite-accepted')).not.toBeInTheDocument();
    expect(await screen.findByTestId('invite-remove')).toBeInTheDocument();
  });

  it('collapses attendees behind a count and expands on click (REQ-CAL-14)', async () => {
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')) });
    expect(screen.queryByTestId('invite-attendee-list')).not.toBeInTheDocument();
    const toggle = screen.getByTestId('invite-attendees-toggle');
    expect(toggle).toHaveTextContent('1 attendee');
    toggle.click();
    expect(await screen.findByTestId('invite-attendee-list')).toBeInTheDocument();
  });

  it('says the RSVP applies to the series for a recurring event (REQ-CAL-51)', () => {
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST', 'RRULE:FREQ=WEEKLY;BYDAY=TU')) });
    expect(screen.getByText('RSVP applies to the entire series')).toBeInTheDocument();
    expect(screen.getByTestId('invite-rrule')).toHaveTextContent('Weekly on Tuesdays');
  });

  it('hides RSVP buttons for a REPLY', () => {
    render(InvitationCard, { email, invite: parseIcs(ics('REPLY')) });
    expect(screen.queryByTestId('invite-accepted')).not.toBeInTheDocument();
  });
});
