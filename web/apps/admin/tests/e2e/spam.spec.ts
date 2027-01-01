/**
 * spam.spec.ts (re #626)
 *
 * Covers the spam filter page with records and without: figures, chart,
 * top lists, the log filtered through the address, back navigation, paging
 * and the dashboard link.
 */

import { test, expect, type Page } from '@playwright/test';
import { installAdminSession } from './fixtures/auth';

const NONE = {
  classified: 0,
  refused: 0,
  junk: 0,
  delivered: 0,
  delivered_spam: 0,
  forwarded: 0,
  discarded: 0,
  not_classified: 0,
};

function dates(days: number): string[] {
  return Array.from({ length: days }, (_, i) =>
    new Date(Date.UTC(2027, 0, 31 - (days - 1 - i))).toISOString().slice(0, 10),
  );
}

function stats(days: number, withData: boolean) {
  const perDay = dates(days).map((date, i) => {
    // The records start on the fourth day from the end.
    const on = withData && i >= days - 4;
    return on
      ? {
          date,
          ...NONE,
          classified: 11,
          refused: 6,
          junk: 2,
          delivered: 1,
          delivered_spam: 1,
          not_classified: 1,
        }
      : { date, ...NONE };
  });
  return {
    days,
    timezone: 'UTC',
    since: perDay[0]!.date + 'T00:00:00Z',
    retention_days: 90,
    recording_since: withData ? '2027-01-28T09:00:00Z' : null,
    totals: withData
      ? {
          ...NONE,
          classified: 44,
          refused: 24,
          junk: 8,
          delivered: 4,
          delivered_spam: 4,
          not_classified: 4,
        }
      : NONE,
    refused_share: withData ? 0.6 : 0,
    per_day: perDay,
    top_sender_domains: withData ? [{ domain: 'spam.example', count: 20 }] : [],
    top_recipients: withData ? [{ address: 'info@example.com', count: 12 }] : [],
    score_distribution: withData
      ? [
          { score: 0.9, count: 5 },
          { score: 0.91, count: 0 },
          { score: 0.92, count: 20 },
        ]
      : [],
  };
}

function item(id: string, subject: string, outcome = 'refused', cause?: string) {
  return {
    id,
    at: '2027-01-31T10:00:00Z',
    source: 'relay',
    verdict: 'spam',
    score: 0.92,
    outcome,
    delivery_cause: cause,
    reason: 'unsolicited advertising',
    sender: 'offer@spam.example',
    sender_domain: 'spam.example',
    recipients: ['info@example.com'],
    subject,
    message_id: `<${id}@spam.example>`,
  };
}

async function mock(page: Page, withData: boolean): Promise<URL[]> {
  installAdminSession(page);
  const logRequests: URL[] = [];
  await page.route('/api/v1/principals/1', (route) =>
    route.fulfill({ json: { flags: ['super_admin'] } }),
  );
  await page.route('**/api/v1/admin/spam-log/stats*', (route) => {
    const days = Number(new URL(route.request().url()).searchParams.get('days'));
    return route.fulfill({ json: stats(days, withData) });
  });
  await page.route('**/api/v1/admin/spam-log?*', (route) => {
    const url = new URL(route.request().url());
    logRequests.push(url);
    if (!withData) return route.fulfill({ json: { items: [], next: null } });
    if (url.searchParams.get('cursor')) {
      const third = { ...item('3', 'Third offer', 'delivered'), verdict: 'suspect' };
      return route.fulfill({ json: { items: [third], next: null } });
    }
    const filtered = url.searchParams.has('sender_domain');
    return route.fulfill({
      json: filtered
        ? { items: [item('1', 'First offer')], next: null }
        : {
            items: [
              item('1', 'First offer'),
              item('2', 'Hello', 'delivered_spam', 'mailing_list'),
            ],
            next: '5-2',
          },
    });
  });
  return logRequests;
}

// The mocks answer at the network layer. In WebKit, requests of a page that
// the app's service worker controls pass them by, so the spec runs without
// the worker.
test.use({ serviceWorkers: 'block' });

test.describe('spam filter page', () => {
  test('shows figures, chart, top lists and log', async ({ page }) => {
    await mock(page, true);
    await page.goto('/admin/#/spam');

    await expect(page.getByRole('heading', { name: 'Spam filter' })).toBeVisible();
    await expect(page.getByText('refused (60%)')).toBeVisible();
    await expect(page.getByTestId('records-note')).toContainText('Records since 28/01/2027.');
    await expect(page.locator('.figures')).toContainText('delivered despite spam verdict');
    await expect(page.locator('.legend')).toContainText('delivered despite spam verdict');
    await expect(page.getByRole('row', { name: /Hello/ })).toContainText(
      'delivered despite spam verdict',
    );
    await expect(page.getByRole('row', { name: /Hello/ })).toContainText(
      'recipient is a mailing list',
    );
    await expect(
      page.getByRole('button', { name: /31\/01\/2027: 11 messages\. not spam: 1, delivered despite spam verdict: 1, marked as spam: 2/ }),
    ).toBeVisible();
    // Forwarded and discarded never occurred.
    await expect(page.locator('.legend')).not.toContainText('forwarded');

    // Bars of the score distribution follow the counts.
    const bars = page.locator('.scores .bar');
    await expect(bars).toHaveCount(2);
    const [low, high] = await Promise.all([bars.nth(0).boundingBox(), bars.nth(1).boundingBox()]);
    expect(high!.width / low!.width).toBeCloseTo(4, 0);

    await expect(page.getByRole('cell', { name: 'First offer' })).toBeVisible();
    await page.getByRole('button', { name: 'Load more' }).click();
    await expect(page.getByRole('cell', { name: 'Third offer' })).toBeVisible();
    await expect(page.getByRole('row', { name: /Third offer/ })).toContainText('suspect, delivered');
  });

  test('a top list link opens the filtered log and back returns', async ({ page }) => {
    const requests = await mock(page, true);
    await page.goto('/admin/#/spam');
    await page.getByRole('button', { name: '7 days' }).click();
    await expect(page).toHaveURL(/#\/spam\?days=7$/);
    // The address changes before the page does; wait for the 7-day figures.
    await expect(page.locator('.column')).toHaveCount(7);

    await page.getByRole('link', { name: 'spam.example' }).press('Enter');
    await expect(page).toHaveURL(/#\/spam\?days=7&verdict=spam&sender_domain=spam\.example$/);
    await expect(page.getByRole('heading', { name: 'Log' })).toBeFocused();
    await expect(page.getByRole('textbox', { name: 'Sender domain' })).toHaveValue('spam.example');
    await expect(page.getByRole('cell', { name: 'Hello' })).toHaveCount(0);
    expect(requests.at(-1)!.searchParams.get('verdict')).toBe('spam');
    expect(requests.at(-1)!.searchParams.get('days')).toBe('7');

    await page.goBack();
    await expect(page).toHaveURL(/#\/spam\?days=7$/);
    await expect(page.getByRole('textbox', { name: 'Sender domain' })).toHaveValue('');
    await expect(page.getByRole('cell', { name: 'Hello' })).toBeVisible();
  });

  test('the filter form writes the address', async ({ page }) => {
    await mock(page, true);
    await page.goto('/admin/#/spam');
    await page.getByRole('combobox', { name: 'Outcome' }).selectOption('junk');
    await page.getByRole('textbox', { name: 'Recipient' }).fill('@example.com');
    await page.getByRole('textbox', { name: 'Recipient' }).press('Enter');
    await expect(page).toHaveURL(/#\/spam\?days=30&outcome=junk&recipient=%40example\.com$/);
    await page.getByRole('link', { name: 'Clear filters' }).click();
    await expect(page).toHaveURL(/#\/spam\?days=30$/);
  });

  test('says so when there are no records', async ({ page }) => {
    await mock(page, false);
    await page.goto('/admin/#/spam');
    await expect(page.getByTestId('records-note')).toContainText(
      'There are no records yet.',
    );
    await expect(page.getByTestId('records-note')).toContainText('Records are kept for 90 days.');
    await expect(page.getByText('No records in this period.')).toBeVisible();
    await expect(page.getByRole('heading', { name: 'Messages per day' })).toHaveCount(0);
  });

  test('is reached from the dashboard and fits a phone', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await mock(page, true);
    await page.route('/api/v1/spam/status', (route) =>
      route.fulfill({ json: { enabled: true, plugin: 'classify' } }),
    );
    await page.goto('/admin/#/dashboard');
    await page.getByRole('button', { name: 'Statistics and log' }).click();
    await expect(page.getByRole('cell', { name: 'First offer' })).toBeVisible();
    const overflow = await page
      .locator('main')
      .evaluate((el) => el.scrollWidth - el.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
  });
});
