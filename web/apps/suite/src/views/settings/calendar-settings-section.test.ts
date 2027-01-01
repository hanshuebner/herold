import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, waitFor, fireEvent } from '@testing-library/svelte';

const load = vi.fn();
const setEnabled = vi.fn();
const disconnect = vi.fn();
vi.mock('../../lib/calendar/grants', () => ({
  loadGoogleGrant: () => load(),
  setCalendarEnabled: (id: string, on: boolean) => setEnabled(id, on),
  disconnectGoogleCalendar: () => disconnect(),
}));
vi.mock('../../lib/invite/google', () => ({ connectGoogle: vi.fn() }));
const push = vi.hoisted(() => new Map<string, () => void>());
vi.mock('../../lib/jmap/sync.svelte', () => ({
  sync: {
    on: (type: string, handler: () => void) => {
      push.set(type, handler);
      return () => push.delete(type);
    },
  },
}));
const ask = vi.fn();
vi.mock('../../lib/dialog/confirm.svelte', () => ({ confirm: { ask: () => ask() } }));

import CalendarSettingsSection from './CalendarSettingsSection.svelte';

const connected = () => ({
  kind: 'connected',
  grant: {
    provider: 'google',
    status: 'active',
    account_email: 'user@gmail.example',
    last_error: 'The calendar list could not be read.',
    calendars: [
      {
        id: '2',
        name: 'Team',
        enabled: true,
        last_sync_at: '2026-12-28T10:00:00Z',
        last_error: 'Google asked to slow down.',
      },
    ],
  },
});

describe('CalendarSettingsSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    load.mockImplementation(async () => connected());
  });

  it('shows a grant revoked while the page is open (ExternalAccount push)', async () => {
    render(CalendarSettingsSection);
    await screen.findByRole('switch', { name: 'Import Team' });
    expect(screen.queryByTestId('calendar-reconnect')).not.toBeInTheDocument();
    const revoked = connected();
    revoked.grant.status = 'needs-consent';
    load.mockResolvedValue(revoked);
    push.get('ExternalAccount')?.();
    expect(await screen.findByTestId('calendar-reconnect')).toBeInTheDocument();
  });

  it('shows the account, the calendars, both errors and switches one off', async () => {
    setEnabled.mockResolvedValue({});
    render(CalendarSettingsSection);
    const toggle = await screen.findByRole('switch', { name: 'Import Team' });
    expect(screen.getByTestId('calendar-account')).toHaveTextContent('user@gmail.example');
    expect(screen.getByTestId('calendar-grant-error')).toHaveTextContent('calendar list');
    expect(screen.getByText('Google asked to slow down.')).toBeInTheDocument();
    await fireEvent.click(toggle);
    expect(setEnabled).toHaveBeenCalledWith('2', false);
    expect(screen.getByText('Switched off')).toBeInTheDocument();
  });

  it("shows a calendar's error only when it differs from the grant's", async () => {
    const view = connected();
    view.grant.calendars[0]!.last_error = view.grant.last_error;
    load.mockResolvedValue(view);
    render(CalendarSettingsSection);
    await screen.findByRole('switch', { name: 'Import Team' });
    expect(screen.getAllByText(view.grant.last_error)).toHaveLength(1);
  });

  it('restores the switch when the server refuses', async () => {
    setEnabled.mockRejectedValue(new Error('imported calendar not found'));
    render(CalendarSettingsSection);
    const toggle = await screen.findByRole('switch', { name: 'Import Team' });
    await fireEvent.click(toggle);
    await screen.findByText('imported calendar not found');
    expect(toggle).toBeChecked();
  });

  it('disconnects after confirmation', async () => {
    ask.mockResolvedValue(true);
    disconnect.mockResolvedValue(undefined);
    render(CalendarSettingsSection);
    const button = await screen.findByTestId('calendar-disconnect');
    load.mockResolvedValue({ kind: 'disconnected' });
    await fireEvent.click(button);
    await waitFor(() => expect(screen.getByTestId('calendar-connect')).toBeInTheDocument());
    expect(disconnect).toHaveBeenCalled();
  });

  it('offers reconnect for needs-consent', async () => {
    const view = connected();
    view.grant.status = 'needs-consent';
    load.mockResolvedValue(view);
    render(CalendarSettingsSection);
    expect(await screen.findByTestId('calendar-reconnect')).toBeInTheDocument();
  });

  it('shows the server sentence when Google is not available', async () => {
    load.mockResolvedValue({ kind: 'unavailable', message: 'no calendar plugin is configured' });
    render(CalendarSettingsSection);
    expect(await screen.findByTestId('calendar-unavailable')).toHaveTextContent('no calendar plugin');
    expect(screen.queryByTestId('calendar-connect')).toBeNull();
  });
});
