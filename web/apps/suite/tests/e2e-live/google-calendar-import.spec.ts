/**
 * google-calendar-import.spec.ts (re #595)
 *
 * Connects alice's Google calendar against the instance's fakegcal, opens an
 * imported event read-only, switches one calendar off and sees its events
 * leave the calendar view, then disconnects.
 *
 * Requires a live herold instance (scripts/dev-instance.sh) and SUITE_URL.
 */

import { test, expect } from '@playwright/test';
import { login } from './live-helpers';

test('Google calendar import: connect, switch off, read-only, disconnect', async ({ page }) => {
  // The import and a switch take effect on the worker's passes.
  test.setTimeout(240_000);
  await login(page);
  await page.goto('/#/settings/calendar');
  await page.getByTestId('calendar-connect').click();

  await expect(page.getByTestId('calendar-account')).toContainText('user@gmail.example', {
    timeout: 30_000,
  });
  await expect(page.getByTestId('imported-calendar')).toHaveCount(2, { timeout: 60_000 });

  await page.goto('/#/calendar');
  const events = page.getByTestId('calendar-event');
  const standup = events.filter({ hasText: 'Team standup' });
  await expect(standup.first()).toContainText('Google Calendar', { timeout: 60_000 });
  await standup.first().click();
  await expect(page.getByTestId('calendar-readonly')).toContainText('user@gmail.example');
  await expect(page.getByTestId('calendar-detail').locator('button')).toHaveText(['Close']);

  await page.goto('/#/settings/calendar');
  await page.getByRole('switch', { name: 'Import Team' }).uncheck();
  await page.goto('/#/calendar');
  await expect(events.filter({ hasText: 'Dentist' })).toHaveCount(1);
  await expect(standup).toHaveCount(0, { timeout: 90_000 });

  await page.goto('/#/settings/calendar');
  await page.getByTestId('calendar-disconnect').click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByTestId('calendar-connect')).toBeVisible();
  await page.goto('/#/calendar');
  await expect(page.getByRole('heading', { name: 'Calendar', level: 1 })).toBeVisible();
  await expect(events.filter({ hasText: 'Google Calendar' })).toHaveCount(0, { timeout: 30_000 });
});

test('phone width: an event opens in view and Close returns to the place in the list', async ({
  page,
}) => {
  test.setTimeout(180_000);
  // The login helper waits for the sidebar, which a phone width hides.
  await login(page);
  await page.setViewportSize({ width: 390, height: 760 });
  await page.goto('/#/settings/calendar');
  await page.getByTestId('calendar-connect').click();
  await expect(page.getByTestId('imported-calendar')).toHaveCount(2, { timeout: 60_000 });

  await page.goto('/#/calendar');
  const events = page.getByTestId('calendar-event');
  await expect(events.filter({ hasText: 'Team standup' }).first()).toBeVisible({
    timeout: 60_000,
  });
  const last = events.last();
  await last.scrollIntoViewIfNeeded();
  const before = await last.boundingBox();
  await last.click();

  const detail = page.getByTestId('calendar-detail');
  await expect(detail).toBeInViewport({ ratio: 0.9 });
  const close = detail.getByRole('button', { name: 'Close' });
  await expect(close).toBeInViewport();
  await expect(close).toBeFocused();
  await close.click();

  await expect(detail).toHaveCount(0);
  await expect(last).toBeFocused();
  expect((await last.boundingBox())?.y).toBeCloseTo(before!.y, 0);

  await page.goto('/#/settings/calendar');
  await page.getByTestId('calendar-disconnect').click();
  await page.getByRole('alertdialog').getByRole('button', { name: 'Disconnect' }).click();
  await expect(page.getByTestId('calendar-connect')).toBeVisible();
});
