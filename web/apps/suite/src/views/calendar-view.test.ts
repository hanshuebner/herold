import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';

const load = vi.fn();
vi.mock('../lib/calendar/events', async (original) => ({
  ...(await original<typeof import('../lib/calendar/events')>()),
  loadAgenda: () => load(),
}));
const grant = vi.fn(async (): Promise<unknown> => ({ kind: 'disconnected' }));
vi.mock('../lib/calendar/grants', () => ({ loadGoogleGrant: () => grant() }));
vi.mock('../lib/jmap/sync.svelte', () => ({ sync: { on: () => () => {} } }));

import CalendarView from './CalendarView.svelte';

describe('CalendarView', () => {
  it('marks an imported event and opens it read-only', async () => {
    const start = new Date();
    start.setHours(12, 0, 0, 0);
    load.mockResolvedValue({
      calendars: [
        {
          id: '2',
          name: 'Team',
          color: '#f4511e',
          isVisible: true,
          source: { provider: 'google', account: 'user@gmail.example', remoteId: 'team' },
        },
      ],
      events: [
        {
          id: '9',
          calendarId: '2',
          title: 'Release planning',
          start,
          end: new Date(start.getTime() + 3600_000),
          allDay: false,
          recurring: false,
          cancelled: false,
          location: '',
          description: '',
        },
      ],
    });
    render(CalendarView);
    const row = await screen.findByTestId('calendar-event');
    expect(row).toHaveTextContent('Google Calendar');
    await fireEvent.click(row);
    expect(screen.getByTestId('calendar-readonly')).toHaveTextContent('user@gmail.example');
    const detail = screen.getByTestId('calendar-detail');
    const buttons = [...detail.querySelectorAll('button')].map((b) => b.textContent?.trim());
    expect(buttons).toEqual(['Close']);
    expect(detail.querySelector('input, textarea, select')).toBeNull();
  });

  it('leaves a switched-off calendar out of the legend and returns focus on Close', async () => {
    const start = new Date();
    start.setHours(12, 0, 0, 0);
    const calendar = (id: string, name: string) => ({
      id,
      name,
      color: null,
      isVisible: true,
      source: { provider: 'google', account: 'user@gmail.example', remoteId: id },
    });
    grant.mockResolvedValue({
      kind: 'connected',
      grant: { calendars: [{ id: '3', enabled: false }] },
    });
    load.mockResolvedValue({
      calendars: [calendar('2', 'Primary'), calendar('3', 'Team')],
      events: [
        {
          id: '9',
          calendarId: '2',
          title: 'Dentist',
          start,
          end: start,
          allDay: false,
          recurring: false,
          cancelled: false,
          location: '',
          description: '',
        },
      ],
    });
    render(CalendarView);
    const row = await screen.findByTestId('calendar-event');
    expect(screen.getAllByTestId('calendar-legend').map((l) => l.textContent)).toEqual([
      expect.stringContaining('Primary'),
    ]);
    await fireEvent.click(row);
    const close = screen.getByRole('button', { name: 'Close' });
    await vi.waitFor(() => expect(close).toHaveFocus());
    await fireEvent.click(close);
    await vi.waitFor(() => expect(row).toHaveFocus());
    expect(screen.queryByTestId('calendar-detail')).toBeNull();
  });
});
