/**
 * e2e-live: confirm a step-up at an external OpenID Connect provider that
 * counts as a second factor, in the admin app and the suite
 * (REQ-AS-28, REQ-AS-29, server REQ-AUTH-83).
 *
 * Requires the dev instance to have been started with
 * HEROLD_DEV_OIDC_AUTOPROVISION=1 and a binary that embeds the built SPAs
 * (`make build`): the admin app is served by the binary under /admin/ and
 * reached through the suite's dev-server proxy. Pass ADMIN_TOTP_SECRET from
 * the instance's start output. The provider (127.0.0.1) is another site than
 * the apps (localhost), so the callback page runs after a cross-site
 * redirect and has to read the SameSite=Strict CSRF cookie.
 *
 * A sign-in with `amr=otp`, added to the authorization request, starts a
 * session without elevation.
 *
 * Pass SCREENSHOT_DIR to keep screenshots.
 */

import { createHmac } from 'node:crypto';
import { test, expect, type BrowserContext, type Page } from '@playwright/test';
import { ALICE_PASSWORD as PASSWORD } from './live-helpers';

const PROVIDER = 'fakeoidc';
const BOB = 'bob@example.local';
const ADMIN = 'admin@example.local';
const TOTP_SECRET = process.env.ADMIN_TOTP_SECRET ?? '';
const SCREENSHOT_DIR = process.env.SCREENSHOT_DIR;

const confirmButton = `Confirm with ${PROVIDER}`;

async function shot(page: Page, name: string): Promise<void> {
  if (SCREENSHOT_DIR) await page.screenshot({ path: `${SCREENSHOT_DIR}/${name}.png` });
}

function totpCode(secret: string): string {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of secret.replace(/=+$/, '').toUpperCase()) {
    bits += alphabet.indexOf(c).toString(2).padStart(5, '0');
  }
  const key = Buffer.from((bits.match(/.{8}/g) ?? []).map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000)));
  const mac = createHmac('sha1', key).update(counter).digest();
  const at = mac[mac.length - 1]! & 0x0f;
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

async function csrfHeaders(context: BrowserContext): Promise<Record<string, string>> {
  const c = (await context.cookies()).find((x) => x.name === 'herold_public_csrf');
  return c ? { 'X-CSRF-Token': c.value } : {};
}

async function me(page: Page): Promise<{ principal_id: string; elevation_expires_at?: string }> {
  return (await page.request.get('/api/v1/auth/me')).json();
}

/** Makes the fake provider report a one-time code for every authorization. */
async function oneTimeCode(context: BrowserContext): Promise<void> {
  await context.route('**/authorize?*', (route) =>
    route.continue({ url: `${route.request().url()}&amr=otp` }),
  );
}

async function passkey(context: BrowserContext): Promise<void> {
  await context.unroute('**/authorize?*');
}

/** Signs bob in through the provider without elevation. */
async function signInAtProvider(page: Page): Promise<void> {
  await oneTimeCode(page.context());
  await page.context().clearCookies();
  await page.goto('/?signin=password#/mail');
  await page.getByRole('button', { name: `Sign in with ${PROVIDER}` }).click();
  await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
  expect((await me(page)).elevation_expires_at ?? null).toBeNull();
  await passkey(page.context());
}

/** Opens the API key form and submits it with `label`. */
async function createKey(page: Page, label: string): Promise<void> {
  await page.goto('/#/settings/api-keys');
  await page.getByRole('button', { name: 'Create new key' }).click();
  await page.locator('#key-label').fill(label);
  await page.locator('#key-label').press('Enter');
}

test('confirm at the provider in the suite and the admin app', async ({ page, browser, baseURL }) => {
  test.setTimeout(180_000);
  const providers = await (await page.request.get('/api/v1/auth/oidc/providers')).json();
  test.skip(
    !TOTP_SECRET || !providers.items?.some((p: { id: string }) => p.id === PROVIDER),
    'needs HEROLD_DEV_OIDC_AUTOPROVISION=1 and ADMIN_TOTP_SECRET',
  );

  const root = await browser.newContext({ baseURL, viewport: { width: 1280, height: 800 } });
  const adminPage = await root.newPage();
  const signedIn = await adminPage.request.post('/api/v1/auth/login', {
    data: { email: ADMIN, password: PASSWORD, totp_code: totpCode(TOTP_SECRET) },
  });
  expect(signedIn.ok()).toBe(true);

  let bobId = '';
  const run = Date.now();
  const domain = `stepup-${run}.test`;
  const account = `new@${domain}`;
  const inPopup = `kept-in-popup-${run}`;
  const overRedirect = `kept-over-redirect-${run}`;
  try {
    // The setting, on the provider's page in the admin app.
    await adminPage.goto(`/admin/#/oidc-providers/${PROVIDER}`);
    await adminPage.locator('#second-factor-enabled').check();
    await adminPage.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(adminPage.getByText('Saved.')).toBeVisible();
    await adminPage.locator('#second-factor-enabled').scrollIntoViewIfNeeded();
    await shot(adminPage, '01-admin-provider-setting');

    // Bob links the provider; without a second factor that needs no step-up.
    await page.goto('/?signin=password#/mail');
    await page.locator('#email').fill(BOB);
    await page.locator('#password').fill(PASSWORD);
    await page.locator('.submit-btn').click();
    await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
    bobId = (await me(page)).principal_id;
    await page.goto('/#/settings/security');
    const list = page.getByTestId('oidc-provider-list');
    await list.getByRole('button', { name: 'Link' }).click();
    await expect(list).toContainText('Linked as');

    // Suite, popup: refusal, closed window, then success with the input kept.
    await signInAtProvider(page);
    await createKey(page, inPopup);
    const dialog = page.getByRole('dialog');
    const button = dialog.getByRole('button', { name: confirmButton });
    await expect(button).toBeFocused();
    await shot(page, '02-suite-dialog');

    await oneTimeCode(page.context());
    await page.keyboard.press('Enter');
    await expect(dialog.getByRole('alert')).toContainText('passkey');
    await expect(button).toBeFocused();
    await shot(page, '03-suite-weak-method');
    await passkey(page.context());

    await page.context().route('**/authorize?*', (route) =>
      route.fulfill({ contentType: 'text/html', body: '<p>waiting for the security key</p>' }),
    );
    const held = page.waitForEvent('popup');
    await page.keyboard.press('Enter');
    const heldPopup = await held;
    await heldPopup.waitForLoadState();
    await heldPopup.close();
    await expect(dialog.getByRole('alert')).toContainText('window was closed');
    await shot(page, '04-suite-window-closed');
    await passkey(page.context());

    const popup = page.waitForEvent('popup');
    await page.keyboard.press('Enter');
    await (await popup).waitForEvent('close');
    await expect(dialog).toHaveCount(0);
    await expect(page.getByText(inPopup)).toBeVisible();
    expect((await me(page)).elevation_expires_at).toBeTruthy();
    await shot(page, '05-suite-saved');

    // Suite, full page: the popup is blocked.
    await signInAtProvider(page);
    await page.addInitScript(() => {
      window.open = () => null;
    });
    await page.reload();
    await createKey(page, overRedirect);
    await oneTimeCode(page.context());
    await button.click();
    await expect(dialog.getByRole('alert')).toContainText('passkey');
    await expect(page).toHaveURL(/#\/settings\/api-keys/);
    await passkey(page.context());
    await button.click();
    await expect(page.getByText('Confirmed. Please save again.')).toBeVisible();
    await shot(page, '05b-suite-back-from-full-page');
    await expect(page).toHaveURL(/#\/settings\/api-keys/);
    expect((await me(page)).elevation_expires_at).toBeTruthy();
    // The form is closed after the reload; opening it brings the label back.
    await page.getByRole('button', { name: 'Create new key' }).click();
    await expect(page.locator('#key-label')).toHaveValue(overRedirect);
    await page.locator('#key-label').press('Enter');
    await expect(page.getByText(overRedirect)).toBeVisible();

    // Admin app. The role is granted to an account whose second factor is the link.
    const granted = await adminPage.request.patch(`/api/v1/principals/${bobId}`, {
      data: { flags: ['admin'] },
      headers: await csrfHeaders(root),
    });
    expect(granted.ok()).toBe(true);
    // An admin creates accounts in the domains they manage (re #634).
    for (const [path, data] of [
      ['/api/v1/domains', { name: domain }],
      [`/api/v1/principals/${bobId}/managed-domains`, { domain }],
    ] as const) {
      const res = await adminPage.request.post(path, { data, headers: await csrfHeaders(root) });
      expect(res.ok(), path).toBe(true);
    }

    // Entry without elevation, full page: the browser returns to the place.
    await signInAtProvider(page);
    await page.goto('/admin/#/domains');
    const entry = page.getByRole('dialog').getByRole('button', { name: confirmButton });
    await expect(entry).toBeFocused();
    await expect(page.getByTestId('su-code-0')).toHaveCount(0);
    await shot(page, '06-admin-entry');
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL(/\/admin\/#\/domains/);
    await expect(page.getByRole('button', { name: 'New domain' })).toBeVisible();

    // Entry without elevation, popup.
    const plain = await page.context().newPage();
    await signInAtProvider(plain);
    await plain.goto('/admin/#/principals');
    const plainEntry = plain.getByRole('dialog').getByRole('button', { name: confirmButton });
    await expect(plainEntry).toBeFocused();
    const entryPopup = plain.waitForEvent('popup');
    await plain.keyboard.press('Enter');
    await (await entryPopup).waitForEvent('close');
    await expect(plain.getByRole('button', { name: 'New account' })).toBeVisible();

    // A save that is refused while its dialog holds input. The refusal is
    // injected: the session's elevation is fresh at this point.
    await plain.getByRole('button', { name: 'New account' }).click();
    await plain.locator('#cp-email').fill(account);
    await plain.locator('#cp-password').fill(PASSWORD);
    let refused = false;
    await plain.route('**/api/v1/principals', async (route) => {
      if (refused || route.request().method() !== 'POST') return route.continue();
      refused = true;
      await route.fulfill({
        status: 403,
        contentType: 'application/problem+json',
        body: JSON.stringify({
          step_up_required: true,
          step_up_methods: { totp: false, providers: [{ id: PROVIDER, name: PROVIDER }] },
        }),
      });
    });
    await plain.locator('#cp-email').press('Enter');
    const over = plain.locator('[data-stepup-dialog]').getByRole('button', { name: confirmButton });
    await expect(over).toBeFocused();
    await expect(plain.locator('#cp-email')).toHaveValue(account);
    await shot(plain, '07-admin-over-dialog');
    const savePopup = plain.waitForEvent('popup');
    await over.click();
    await (await savePopup).waitForEvent('close');
    await expect(plain.getByRole('cell', { name: account })).toBeVisible();
    await shot(plain, '08-admin-saved');
  } finally {
    const headers = await csrfHeaders(root);
    await adminPage.request.delete(`/api/v1/domains/${domain}`, { headers });
    if (bobId) {
      await adminPage.request.delete(`/api/v1/principals/${bobId}/oidc-links/${PROVIDER}`, { headers });
      await adminPage.request.patch(`/api/v1/principals/${bobId}`, { data: { flags: [] }, headers });
    }
    await adminPage.request.patch(`/api/v1/oidc/providers/${PROVIDER}`, {
      data: { second_factor: false },
      headers,
    });
    await root.close();
  }
});
