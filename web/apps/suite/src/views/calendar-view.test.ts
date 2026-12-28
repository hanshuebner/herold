import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';

const load = vi.fn();
vi.mock('../lib/calendar/events', async (original) => ({
  ...(await original<typeof import('../lib/calendar/events')>()),
  loadAgenda: () => load(),
}));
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
});
