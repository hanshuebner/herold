/**
 * e2e-live: the sign-in page redirects to the only OIDC provider
 * (REQ-AUTH-59).
 *
 * Requires the dev instance to have been started with
 * HEROLD_DEV_OIDC_AUTOPROVISION=1 HEROLD_DEV_OIDC_AUTO_REDIRECT=1: the
 * fake provider "fakeoidc" approves every authorization request at once.
 * Skips itself otherwise.
 *
 * Two states the instance does not offer (a second provider, the option
 * off) are produced by rewriting the provider list in the browser; the
 * server side of the option is covered by the protoadmin Go tests.
 *
 * Pass SCREENSHOT_DIR to keep screenshots.
 */

import { test, expect, type Page } from '@playwright/test';
import { FILIP, login } from './live-helpers';

const PROVIDER = 'fakeoidc';
// The instance creates a local account for an unlinked fake identity
// (auto_provision), so the identity is linked to filip before the first
// sign-in through the provider.
const SCREENSHOT_DIR = process.env.SCREENSHOT_DIR;
const PROVIDERS = '**/api/v1/auth/oidc/providers';
const BEGIN = '**/api/v1/auth/oidc/begin';
const DEEP = '/#/settings/security';

async function shot(page: Page, name: string): Promise<void> {
  if (SCREENSHOT_DIR) await page.screenshot({ path: `${SCREENSHOT_DIR}/${name}.png` });
}

const passwordField = (page: Page) => page.locator('#password');
const providerButton = (page: Page) => page.getByRole('button', { name: `Sign in with ${PROVIDER}` });
const appShell = (page: Page) => page.locator('button.compose').first();

/** Count the begin requests, that is, the departures for the provider. */
function countBegins(page: Page): () => number {
  let n = 0;
  page.on('request', (r) => {
    if (r.url().endsWith('/api/v1/auth/oidc/begin')) n++;
  });
  return () => n;
}

/** Forget this tab's last attempt, as if the loop window had passed. */
async function letAttemptWindowPass(page: Page): Promise<void> {
  await page.evaluate(() => sessionStorage.removeItem('herold.suite.oidc.autoRedirectAttempt'));
}

/** The form stays: the page neither leaves nor shows the app. */
async function expectFormStays(page: Page, begins: () => number): Promise<void> {
  await expect(passwordField(page)).toBeVisible();
  await page.waitForTimeout(750);
  await expect(passwordField(page)).toBeVisible();
  expect(begins()).toBe(0);
}

async function setLink(page: Page, linked: boolean): Promise<void> {
  await login(page, FILIP);
  await page.goto(DEEP);
  const list = page.getByTestId('oidc-provider-list');
  await expect(list).toContainText(/Linked as|Not linked/);
  const has = await list.getByRole('button', { name: 'Unlink' }).count();
  if (linked && !has) {
    await list.getByRole('button', { name: 'Link' }).click();
    await expect(list).toContainText('Linked as');
  } else if (!linked && has) {
    await list.getByRole('button', { name: 'Unlink' }).click();
    await page.getByRole('button', { name: 'Unlink' }).last().click();
    await expect(list).toContainText('Not linked');
  }
}

test.describe.serial('OIDC automatic redirect', () => {
  test.beforeEach(async ({ request, baseURL }) => {
    const body = await (await request.get(`${baseURL}/api/v1/auth/oidc/providers`)).json();
    test.skip(
      body.auto_redirect !== true ||
        body.items.length !== 1 ||
        body.items[0].id !== PROVIDER,
      'requires HEROLD_DEV_OIDC_AUTOPROVISION=1 HEROLD_DEV_OIDC_AUTO_REDIRECT=1',
    );
  });

  test.afterAll(async ({ browser, baseURL }) => {
    const context = await browser.newContext({ baseURL });
    const page = await context.newPage();
    const body = await (await page.request.get('/api/v1/auth/oidc/providers')).json();
    if (body.auto_redirect === true) await setLink(page, false);
    await context.close();
  });

  test('a refused sign-in shows the form with the error and keeps the page', async ({ page, baseURL }) => {
    // The provider refuses: it sends the browser to the callback with an
    // error in place of a code.
    await page.route(BEGIN, async (route) => {
      const res = await route.fetch();
      const state = new URL((await res.json()).auth_url).searchParams.get('state')!;
      await route.fulfill({
        response: res,
        json: { auth_url: `${baseURL}/api/v1/oidc/callback?state=${state}&error=access_denied` },
      });
    });
    const begins = countBegins(page);
    await page.goto(DEEP);
    await expect(page.getByRole('alert')).toContainText('cancelled');
    await expect(passwordField(page)).toBeVisible();
    await expect(page).toHaveURL(/\/#\/settings\/security$/);
    await shot(page, 'oidc-auto-error');
    expect(begins()).toBe(1);

    // A reload right after does not leave again.
    await page.reload();
    await page.waitForTimeout(750);
    await expect(passwordField(page)).toBeVisible();
    expect(begins()).toBe(1);
  });

  test('a deep link ends signed in on the same page, also after the session expired', async ({ page, browser, baseURL }) => {
    const other = await (await browser.newContext({ baseURL })).newPage();
    await setLink(other, true);
    await other.context().close();

    const begins = countBegins(page);
    await page.addInitScript(() => {
      new MutationObserver(() => {
        if (document.querySelector('#password')) sessionStorage.setItem('test.sawForm', '1');
      }).observe(document, { childList: true, subtree: true });
    });
    await page.goto(DEEP);
    await expect(page.getByTestId('oidc-provider-list')).toContainText('Linked as');
    await expect(page).toHaveURL(/\/#\/settings\/security$/);
    expect(begins()).toBe(1);
    expect(await page.evaluate(() => sessionStorage.getItem('test.sawForm'))).toBeNull();

    // The session ends without a sign-out.
    await letAttemptWindowPass(page);
    await page.context().clearCookies();
    await page.reload();
    await expect(page.getByTestId('oidc-provider-list')).toContainText('Linked as');
    expect(begins()).toBe(2);
    expect(await page.evaluate(() => sessionStorage.getItem('test.sawForm'))).toBeNull();
  });

  test('signing out stays signed out, also after a reload and in a new tab, until the button is clicked', async ({ page }) => {
    await page.goto(DEEP);
    await expect(page.getByTestId('oidc-provider-list')).toBeVisible();
    await letAttemptWindowPass(page);

    await page.goto('/#/settings/account');
    await page.getByRole('button', { name: 'Sign out' }).click();
    const begins = countBegins(page);
    await expectFormStays(page, begins);
    await shot(page, 'oidc-auto-signed-out');

    await page.reload();
    await expectFormStays(page, begins);

    const tab = await page.context().newPage();
    const tabBegins = countBegins(tab);
    await tab.goto('/#/mail');
    await expectFormStays(tab, tabBegins);

    await providerButton(tab).click();
    await appShell(tab).waitFor();
    await expect(tab).toHaveURL(/\/#\/mail$/);
    const me = await tab.evaluate(async () => (await fetch('/api/v1/auth/me')).json());
    expect(me.email).toBe(FILIP);

    // The click released the hold: an expired session redirects again.
    await letAttemptWindowPass(tab);
    await tab.context().clearCookies();
    await tab.reload();
    await appShell(tab).waitFor();
    expect(tabBegins()).toBe(2);
  });

  test('a session revoked from elsewhere shows the form, also after a reload', async ({ page, browser, baseURL }) => {
    await page.goto('/#/mail');
    await appShell(page).waitFor();
    await letAttemptWindowPass(page);

    const admin = await (await browser.newContext({ baseURL })).newPage();
    await login(admin, FILIP);
    const revoked = await admin.evaluate(async () => {
      const csrf = /herold_public_csrf=([^;]+)/.exec(document.cookie)![1]!;
      const list = await (await fetch('/api/v1/auth/sessions')).json();
      const others = list.items.filter((s: { is_current: boolean }) => !s.is_current);
      for (const s of others) {
        await fetch(`/api/v1/auth/sessions/${encodeURIComponent(s.session_id)}`, {
          method: 'DELETE',
          headers: { 'X-CSRF-Token': decodeURIComponent(csrf) },
        });
      }
      return others.length;
    });
    expect(revoked).toBeGreaterThan(0);
    await admin.context().close();

    const begins = countBegins(page);
    await page.reload();
    await expect(page.getByText('signed out from another device')).toBeVisible();
    await expectFormStays(page, begins);
    await shot(page, 'oidc-auto-revoked');

    await page.reload();
    await expectFormStays(page, begins);
  });

  test('a provider that returns at once without a session is tried once', async ({ page, baseURL }) => {
    const begins = countBegins(page);
    await page.route(BEGIN, (route) => route.fulfill({ json: { auth_url: `${baseURL}/` } }));
    await page.goto('/');
    await expect(passwordField(page)).toBeVisible();
    await page.waitForTimeout(750);
    await expect(passwordField(page)).toBeVisible();
    expect(begins()).toBe(1);
  });

  test('a sign-in that cannot start shows the form with the error', async ({ page }) => {
    const begins = countBegins(page);
    await page.route(BEGIN, (route) =>
      route.fulfill({ status: 503, json: { title: 'unavailable', detail: 'provider unavailable' } }),
    );
    await page.goto('/#/mail');
    await expect(page.getByRole('alert')).toContainText('provider unavailable');
    await expect(passwordField(page)).toBeVisible();
    await page.reload();
    await expect(passwordField(page)).toBeVisible();
    await page.waitForTimeout(750);
    expect(begins()).toBe(1);
  });

  test('a slow provider list shows the form in bounded time', async ({ page }) => {
    const begins = countBegins(page);
    await page.route(PROVIDERS, () => {
      /* never answered */
    });
    await page.goto('/#/mail');
    await expect(passwordField(page)).toBeVisible({ timeout: 8_000 });
    expect(begins()).toBe(0);
  });

  test('two providers: no redirect', async ({ page }) => {
    const begins = countBegins(page);
    await page.route(PROVIDERS, async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      body.items.push({ id: 'second', name: 'second' });
      await route.fulfill({ response: res, json: body });
    });
    await page.goto('/#/mail');
    await expectFormStays(page, begins);
    await expect(page.getByTestId('oidc-providers').getByRole('button')).toHaveCount(2);
  });

  test('option off: no redirect', async ({ page }) => {
    const begins = countBegins(page);
    await page.route(PROVIDERS, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), auto_redirect: false } });
    });
    await page.goto('/#/mail');
    await expectFormStays(page, begins);
    await expect(providerButton(page)).toBeVisible();
  });

  test('the password address shows the form, keeps the page and survives a reload', async ({ page }) => {
    const begins = countBegins(page);
    await page.goto('/?signin=password#/settings/security');
    await expectFormStays(page, begins);
    await shot(page, 'oidc-auto-password-address');
    await page.reload();
    await expectFormStays(page, begins);

    await page.locator('#email').fill(FILIP);
    await passwordField(page).fill('testpass123...');
    await page.locator('.submit-btn').click();
    await expect(page.getByTestId('oidc-provider-list')).toBeVisible();
    await expect(page).toHaveURL(/^[^?]*\/#\/settings\/security$/);
  });

  test('the redirect screen links to the password form', async ({ page }) => {
    await page.route(BEGIN, () => {
      /* never answered */
    });
    await page.goto(DEEP);
    const link = page.getByRole('link', { name: 'Sign in with a password instead' });
    await expect(link).toBeVisible();
    await expect(page.getByRole('status')).toContainText(`Redirecting to ${PROVIDER}`);
    await shot(page, 'oidc-auto-redirecting');
    await link.click();
    await expect(page).toHaveURL(/\?signin=password#\/settings\/security$/);
    await expect(passwordField(page)).toBeVisible();
  });
});
