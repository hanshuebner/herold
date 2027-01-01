/**
 * domain-detail.spec.ts (re #624)
 *
 * The domain page with long addresses against mocked API answers: one-line
 * address and type at desktop width, no internal ids, one delete control for
 * the domain, keyboard access to row actions and tabs, the alias edit dialog,
 * and the layout at phone width. Screenshots are written when
 * DOMAIN_SHOTS names a directory.
 */
import { test, expect, type Page } from '@playwright/test';
import { installAdminSession } from './fixtures/auth';

const NOW = '2026-06-01T00:00:00Z';
const DOMAIN = 'classic-computing.example';

const ALIASES = [
  {
    id: '1',
    local: 'mitgliederverwaltung-und-beitraege',
    domain: DOMAIN,
    target_principal_id: 1,
    target_email: 'schatzmeisterin.stellvertretung@classic-computing.example',
    created_at: NOW,
  },
  {
    id: '2',
    local: 'veranstaltungen',
    domain: DOMAIN,
    target_address: 'organisationsteam.veranstaltungen.nordwest@mail.example.net',
    expires_at: '2030-03-04T05:06:00Z',
    created_at: NOW,
  },
  { id: '3', local: 'info', domain: DOMAIN, target_principal_id: 3, created_at: NOW },
];

async function open(page: Page, patches: unknown[] = []): Promise<void> {
  installAdminSession(page);
  await page.route('/api/v1/domains*', (route) =>
    route.fulfill({ json: { items: [{ name: DOMAIN, local: true, created_at: NOW }], next: null } }),
  );
  await page.route(/\/api\/v1\/aliases/, (route) => {
    if (route.request().method() === 'PATCH') {
      patches.push(route.request().postDataJSON());
      const id = route.request().url().split('/').pop();
      return route.fulfill({ json: ALIASES.find((a) => a.id === id) });
    }
    return route.fulfill({ json: { items: ALIASES, next: null } });
  });
  await page.goto(`/admin/#/domains/${DOMAIN}`);
  await expect(page.getByRole('heading', { level: 1, name: DOMAIN })).toBeVisible();
  await expect(page.getByText(`info@${DOMAIN}`)).toBeVisible();
}

async function shot(page: Page, name: string): Promise<void> {
  const dir = process.env.DOMAIN_SHOTS;
  if (dir) await page.screenshot({ path: `${dir}/${name}.png`, animations: 'disabled' });
}

/** Number of rendered text lines in each element. */
function lineCounts(page: Page, selector: string): Promise<number[]> {
  return page.locator(selector).evaluateAll((els) =>
    els.map((el) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      return new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size;
    }),
  );
}

test.describe('domain page, desktop', () => {
  test.use({ viewport: { width: 1280, height: 800 }, locale: 'de-DE' });

  test('one-line address and type, no ids, one delete control', async ({ page }) => {
    await open(page);
    expect(await lineCounts(page, 'tbody .alias-address')).toEqual([1, 1, 1]);
    expect(await lineCounts(page, 'tbody .type-badge')).toEqual([1, 1, 1]);
    await expect(page.locator('body')).not.toContainText(/#\d/);
    await expect(page.getByRole('button', { name: /Domain löschen/ })).toHaveCount(0);
    const wrapper = page.locator('.table-wrapper');
    expect(await wrapper.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    await shot(page, 'domain-desktop');

    await page.getByRole('tab', { name: 'Aliase' }).focus();
    await page.keyboard.press('ArrowRight');
    await expect(page.getByRole('tab', { name: 'Domain' })).toHaveAttribute('aria-selected', 'true');
    await expect(page.getByRole('heading', { name: 'Diese Domain löschen' })).toBeVisible();
    await expect(page.getByRole('button', { name: /löschen|Löschen/ })).toHaveCount(1);
    await shot(page, 'domain-desktop-tab');
  });

  test('row actions: hidden at rest, shown on hover and keyboard focus', async ({ page }) => {
    await open(page);
    const row = page.locator('tbody tr').first();
    const actions = row.locator('.row-actions');
    await page.mouse.move(0, 0);
    await expect(actions).toHaveCSS('opacity', '0');
    await row.hover();
    await expect(actions).toHaveCSS('opacity', '1');
    await shot(page, 'domain-desktop-hover');
    await page.mouse.move(0, 0);

    await page.getByRole('tab', { name: 'Aliase' }).focus();
    const edit = row.getByRole('button', { name: 'Bearbeiten' });
    for (let i = 0; i < 6 && !(await edit.evaluate((el) => el === document.activeElement)); i++) {
      await page.keyboard.press('Tab');
    }
    await expect(edit).toBeFocused();
    await expect(actions).toHaveCSS('opacity', '1');

    await page.keyboard.press('Tab');
    await page.keyboard.press('Enter');
    await expect(row.getByRole('button', { name: 'Bestätigen' })).toBeFocused();
    await row.getByRole('button', { name: 'Abbrechen' }).press('Enter');
    await expect(row.getByRole('button', { name: 'Löschen' })).toBeFocused();
  });

  test('edit dialog is filled in and sends the changed fields', async ({ page }) => {
    const patches: unknown[] = [];
    await open(page, patches);
    await page.locator('tbody tr').nth(1).getByRole('button', { name: 'Bearbeiten' }).click();
    const dialog = page.getByRole('dialog', { name: 'Alias bearbeiten' });
    await expect(dialog.locator('#ca-external')).toHaveValue(ALIASES[1]!.target_address!);
    await shot(page, 'domain-desktop-edit');
    await dialog.locator('#ca-expires').fill('');
    await dialog.getByRole('button', { name: 'Speichern' }).click();
    await expect(dialog).toBeHidden();
    expect(patches).toEqual([{ expires_at: null }]);
  });
});

test.describe('domain page, phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, locale: 'de-DE', hasTouch: true, isMobile: true });

  test('row actions are visible and the table fits', async ({ page }) => {
    await open(page);
    await expect(page.locator('tbody .row-actions').first()).toHaveCSS('opacity', '1');
    const wrapper = page.locator('.table-wrapper');
    expect(await wrapper.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    const edit = page.locator('tbody tr').first().getByRole('button', { name: 'Bearbeiten' });
    await expect(edit).toBeInViewport();
    await shot(page, 'domain-390');
  });
});
