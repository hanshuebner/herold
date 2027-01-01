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

const { loadGoogleGrantState, rsvpToGoogle, connectGoogle, NeedsConsentError, NotConfiguredError } = vi.hoisted(() => ({
  loadGoogleGrantState: vi.fn<() => Promise<string>>(async () => 'unavailable'),
  rsvpToGoogle: vi.fn<(e: string, p: string, s: string) => Promise<string>>(async () => 'r1'),
  connectGoogle: vi.fn<() => Promise<void>>(async () => undefined),
  NeedsConsentError: class NeedsConsentError extends Error {},
  NotConfiguredError: class NotConfiguredError extends Error {},
}));

vi.mock('./google', () => ({
  loadGoogleGrantState: () => loadGoogleGrantState(),
  rsvpToGoogle: (e: string, p: string, st: string) => rsvpToGoogle(e, p, st),
  connectGoogle: () => connectGoogle(),
  NeedsConsentError,
  NotConfiguredError,
}));

const { sendReply } = vi.hoisted(() => ({ sendReply: vi.fn<() => Promise<void>>(async () => undefined) }));
vi.mock('./reply', async (orig) => ({
  ...(await orig<typeof import('./reply')>()),
  sendReply: () => sendReply(),
}));

const push = vi.hoisted(() => new Map<string, () => void>());
vi.mock('../jmap/sync.svelte', () => ({
  sync: {
    on: (type: string, handler: () => void) => {
      push.set(type, handler);
      return () => push.delete(type);
    },
  },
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
import { router } from '../router/router.svelte';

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
    loadGoogleGrantState.mockReset();
    loadGoogleGrantState.mockResolvedValue('unavailable');
    rsvpToGoogle.mockReset();
    rsvpToGoogle.mockResolvedValue('r1');
    sendReply.mockReset();
    sendReply.mockResolvedValue(undefined);
    connectGoogle.mockReset();
  });

  it('offers the reconnect when the grant is revoked while the card is open', async () => {
    hasCalendars.mockReturnValue(true);
    loadGoogleGrantState.mockResolvedValue('active');
    render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')), partId: '2' });
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument();
    loadGoogleGrantState.mockResolvedValue('needs-consent');
    push.get('ExternalAccount')?.();
    expect(await screen.findByTestId('invite-connect-google')).toBeInTheDocument();
  });

  describe('consent outcome on return', () => {
    const renderReq = () =>
      render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')), partId: '2' });
    const land = (outcome: string) => router.replace(`/mail/thread/t4?calendar_grant=${outcome}`);

    it.each([
      ['failed', /could not be connected/],
      ['cancelled', /cancelled/],
      ['no_refresh_token', /lasting access/],
      ['no_account_email', /did not share the account's email address.*connect again and allow it/],
      ['something_new', /\(something_new\)/],
    ])('shows an error for %s and strips the parameter', async (outcome, re) => {
      land(outcome);
      renderReq();
      expect(await screen.findByTestId('invite-error')).toHaveTextContent(re);
      expect(router.current).toBe('/mail/thread/t4');
      expect(router.getParam('calendar_grant')).toBeNull();
    });

    it('shows German text', async () => {
      i18n.locale = 'de';
      land('no_account_email');
      renderReq();
      expect(await screen.findByTestId('invite-error')).toHaveTextContent(/E-Mail-Adresse/);
    });

    it('shows nothing for connected and strips the parameter', async () => {
      land('connected');
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByTestId('invite-error')).not.toBeInTheDocument();
      expect(router.current).toBe('/mail/thread/t4');
    });

    it('keeps other hash parameters', async () => {
      router.replace('/mail/thread/t4?x=1&calendar_grant=failed');
      renderReq();
      await screen.findByTestId('invite-error');
      expect(router.current).toBe('/mail/thread/t4?x=1');
    });
  });

  describe('Google target', () => {
    const renderReq = () =>
      render(InvitationCard, { email, invite: parseIcs(ics('REQUEST')), partId: '2' });

    it('is hidden when the server has no Google client configured', async () => {
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByTestId('invite-add-google')).not.toBeInTheDocument();
      expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument();
    });

    it('offers Connect Google Calendar when there is no active grant', async () => {
      loadGoogleGrantState.mockResolvedValue('needs-consent');
      renderReq();
      (await screen.findByTestId('invite-connect-google')).click();
      await vi.waitFor(() => expect(connectGoogle).toHaveBeenCalledOnce());
    });

    it('hides the target without an error line when Connect reports not configured', async () => {
      loadGoogleGrantState.mockResolvedValue('needs-consent');
      connectGoogle.mockRejectedValue(new NotConfiguredError('HTTP 503'));
      renderReq();
      (await screen.findByTestId('invite-connect-google')).click();
      await vi.waitFor(() => expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument());
      expect(screen.queryByTestId('invite-error')).not.toBeInTheDocument();
    });

    it('has no separate Add to Google button, even with an active grant', async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByTestId('invite-add-google')).not.toBeInTheDocument();
      expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument();
    });

    it.each([
      ['invite-accepted', 'accepted', /updated with your answer/],
      ['invite-tentative', 'tentative', /updated with your answer/],
      ['invite-declined', 'declined', /Removed from Google Calendar/],
    ])('%s sends the REPLY, then the %s status to Google', async (testid, status, text) => {
      loadGoogleGrantState.mockResolvedValue('active');
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId(testid)).click();
      expect(await screen.findByTestId('invite-google-synced')).toHaveTextContent(text);
      expect(sendReply).toHaveBeenCalledOnce();
      expect(rsvpToGoogle).toHaveBeenCalledWith('e1', '2', status);
      expect(sendReply.mock.invocationCallOrder[0]!).toBeLessThan(rsvpToGoogle.mock.invocationCallOrder[0]!);
      expect(screen.queryByTestId('invite-error')).not.toBeInTheDocument();
    });

    it('does not call Google without an active grant', async () => {
      loadGoogleGrantState.mockResolvedValue('needs-consent');
      renderReq();
      (await screen.findByTestId('invite-accepted')).click();
      expect(await screen.findByTestId('invite-sent')).toBeInTheDocument();
      expect(sendReply).toHaveBeenCalledOnce();
      expect(rsvpToGoogle).not.toHaveBeenCalled();
      expect(screen.getByTestId('invite-connect-google')).toBeInTheDocument();
    });

    it('does not call Google when the REPLY fails', async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      sendReply.mockRejectedValue(new Error('smtp down'));
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId('invite-accepted')).click();
      expect(await screen.findByTestId('invite-error')).toHaveTextContent('smtp down');
      expect(rsvpToGoogle).not.toHaveBeenCalled();
    });

    it('switches to Connect on needs_consent and keeps the RSVP', async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      rsvpToGoogle.mockRejectedValue(new NeedsConsentError('needs_consent'));
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId('invite-accepted')).click();
      expect(await screen.findByTestId('invite-connect-google')).toBeInTheDocument();
      expect(screen.getByTestId('invite-sent')).toBeInTheDocument();
      expect(screen.queryByTestId('invite-error')).not.toBeInTheDocument();
    });

    it('hides the target when Google reports calendar_not_configured', async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      rsvpToGoogle.mockRejectedValue(new NotConfiguredError('x'));
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId('invite-accepted')).click();
      expect(await screen.findByTestId('invite-sent')).toBeInTheDocument();
      expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument();
      expect(screen.queryByTestId('invite-error')).not.toBeInTheDocument();
    });

    it("shows Google's message after the REPLY and keeps the RSVP state", async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      rsvpToGoogle.mockRejectedValue(new Error('Google refused: quota'));
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId('invite-tentative')).click();
      expect(await screen.findByTestId('invite-error')).toHaveTextContent('Google refused: quota');
      expect(screen.getByTestId('invite-sent')).toBeInTheDocument();
      expect(screen.getByTestId('invite-my-status')).toHaveTextContent('Tentative');
    });

    it('shows German text for the Google failure', async () => {
      i18n.locale = 'de';
      loadGoogleGrantState.mockResolvedValue('active');
      rsvpToGoogle.mockRejectedValue(new Error('boom'));
      renderReq();
      await new Promise((r) => setTimeout(r, 0));
      (await screen.findByTestId('invite-accepted')).click();
      expect(await screen.findByTestId('invite-error')).toHaveTextContent(/Google Kalender.*boom/);
    });

    it('is not offered for a cancellation', async () => {
      loadGoogleGrantState.mockResolvedValue('active');
      render(InvitationCard, { email, invite: parseIcs(ics('CANCEL')), partId: '2' });
      await new Promise((r) => setTimeout(r, 0));
      expect(screen.queryByTestId('invite-connect-google')).not.toBeInTheDocument();
    });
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
