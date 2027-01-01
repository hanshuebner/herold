/**
 * external-accounts.spec.ts (re #602)
 *
 * The refused sign-in notice against the instance's fakes: it appears without
 * a reload, its button repairs the account, and it goes. Covers the calendar
 * grant, external SMTP with a password and with OAuth, an IMAP import with a
 * password and with OAuth, several accounts at once, and a temporary failure
 * that raises nothing.
 *
 * Requires an instance started with HEROLD_DEV_EXTERNAL_SUBMISSION=1 and, in
 * the environment, SUITE_URL, STATE_DIR, FAKEGCAL_URL, FAKESMTP_HTTP_ADDR,
 * FAKEIMAP_ADDR, FAKEIMAP_USER, FAKEIMAP_PASSWORD and FAKEIMAP_CONTROL_URL
 * as scripts/dev-instance.sh prints them. The instance seeds two external
 * identities whose sign-in is refused; this spec repairs both.
 */

import { readFileSync } from 'node:fs';
import { test, expect, type Page } from '@playwright/test';
import { login, jmapSession, jmapCall } from './live-helpers';

function env(name: string): string {
  const value = process.env[name];
  if (!value) throw new Error(`${name} is not set`);
  return value;
}

const IMAP_USING = ['urn:ietf:params:jmap:core', 'https://netzhansa.com/jmap/imap-import'];
/** The seeded identity whose submission works; it carries the IMAP import. */
const IMPORT_IDENTITY = '800002';

const notice = (page: Page) => page.getByTestId('external-account-notice');
const entry = (page: Page, kind: string) => page.getByTestId(`external-account-${kind}`);

/** With EXTERNAL_ACCOUNTS_SHOTS set, write screenshots at both widths. */
async function shot(page: Page, name: string): Promise<void> {
  const dir = process.env.EXTERNAL_ACCOUNTS_SHOTS;
  if (!dir) return;
  await page.screenshot({ path: `${dir}/${name}-desktop.png` });
  await page.setViewportSize({ width: 390, height: 760 });
  await page.screenshot({ path: `${dir}/${name}-phone.png` });
  await page.setViewportSize({ width: 1280, height: 720 });
}

/** With EXTERNAL_ACCOUNTS_SHOTS set, write a screenshot of the page as it is. */
async function shotAsIs(page: Page, name: string): Promise<void> {
  const dir = process.env.EXTERNAL_ACCOUNTS_SHOTS;
  if (dir) await page.screenshot({ path: `${dir}/${name}.png` });
}

async function control(page: Page, url: string): Promise<void> {
  const res = await page.request.post(url);
  expect(res.ok(), url).toBeTruthy();
}

async function accounts(
  page: Page,
): Promise<Array<{ kind: string; id: string; account: string; state: string }>> {
  const res = await page.request.get('/api/v1/me/external-accounts');
  return (await res.json()).items;
}

/** A refresh token of the fake identity provider, by its consent flow. */
async function refreshToken(page: Page): Promise<string> {
  const report = Object.fromEntries(
    readFileSync(`${env('STATE_DIR')}/fakeidp.report`, 'utf8')
      .split('\n')
      .filter((l) => l.includes('='))
      .map((l) => [l.slice(0, l.indexOf('=')), l.slice(l.indexOf('=') + 1)]),
  );
  const redirect = 'http://127.0.0.1:1/callback';
  const consent = await page.request.get(
    `${report.auth_url}?response_type=code&client_id=${report.client_id}` +
      `&redirect_uri=${encodeURIComponent(redirect)}&access_type=offline`,
    { maxRedirects: 0 },
  );
  const code = new URL(consent.headers()['location']!).searchParams.get('code')!;
  const res = await page.request.post(report.token_url!, {
    form: {
      grant_type: 'authorization_code',
      code,
      redirect_uri: redirect,
      client_id: report.client_id!,
      client_secret: report.client_secret!,
    },
  });
  return (await res.json()).refresh_token;
}

function idpRevoke(): string {
  const report = readFileSync(`${env('STATE_DIR')}/fakeidp.report`, 'utf8');
  const token = /^token_url=(.*)$/m.exec(report)![1]!;
  return token.replace(/\/token$/, '/_revoke');
}

async function imapSet(page: Page, args: Record<string, unknown>): Promise<void> {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, page.request);
  const body = await jmapCall(page.request, apiUrl, cookieHeader, IMAP_USING, [
    ['IMAPImport/set', { accountId: mailAccountId, ...args }, 's'],
  ]);
  const [, result] = (body.methodResponses as [string, Record<string, unknown>, string][])[0]!;
  expect(result.notCreated ?? result.notUpdated ?? null, JSON.stringify(result)).toBeNull();
}

async function importId(page: Page): Promise<string> {
  // The instance may hold further imports of alice's; this is the spec's own.
  const user = env('FAKEIMAP_USER');
  return (await accounts(page)).find((a) => a.kind === 'imap' && a.account === user)!.id;
}

/**
 * Makes the import's worker sign in anew. A connected worker rereads its state
 * every 30 s, so the import stays disabled for longer than that.
 */
async function reconnectImport(page: Page): Promise<void> {
  const id = await importId(page);
  await imapSet(page, { update: { [id]: { state: 'disabled' } } });
  await page.waitForTimeout(35_000);
  await imapSet(page, { update: { [id]: { state: 'enabled' } } });
}

/** Marks the document, to tell that no reload happened. */
const mark = (page: Page) =>
  page.evaluate(() => ((window as unknown as { marked: boolean }).marked = true));
const marked = (page: Page) =>
  page.evaluate(() => (window as unknown as { marked?: boolean }).marked === true);

test('refused sign-ins: notice, repair from it, notice gone', async ({ page }) => {
  // The calendar and import workers notice a change on their next pass.
  test.setTimeout(900_000);
  const slow = { timeout: 150_000 };

  await login(page);

  await test.step('several at once, above a usable message list', async () => {
    await expect(entry(page, 'smtp')).toHaveCount(2);
    await expect(page.locator('main .content-body')).toBeInViewport();
    await shot(page, '01-several');
    await page.setViewportSize({ width: 390, height: 760 });
    const box = await page.locator('main .content-body').boundingBox();
    expect(box!.height).toBeGreaterThan(300);
    await page.setViewportSize({ width: 1280, height: 720 });
    for (const route of ['chat', 'calendar', 'contacts']) {
      await page.goto(`/#/${route}`);
      await expect(notice(page)).toBeVisible();
      await shot(page, `02-${route}`);
    }
    await page.goto('/#/mail');
  });

  await test.step('SMTP password: from the keyboard to the password field', async () => {
    const button = page.getByRole('button', { name: /Enter new password: alice-broken/ });
    await button.focus();
    await page.keyboard.press('Enter');
    const password = page.locator('input[id^="sub-password-"]');
    await expect(password).toBeFocused();
    await shot(page, '03-smtp-password-form');
    await password.fill('a-new-password');
    await page.getByRole('button', { name: 'Save and test' }).click();
    await expect(entry(page, 'smtp')).toHaveCount(1);
  });

  await test.step('SMTP OAuth: consent from the notice', async () => {
    await page.goto('/#/mail');
    await page.getByRole('button', { name: /Reconnect: alice-oauth/ }).click();
    await expect(page.getByTestId('external-account-repair')).toHaveCount(0, slow);
    await expect(page).toHaveURL(/#\/mail/);
    await shot(page, '04-none');
  });

  await test.step('SMTP password refused while the page is open', async () => {
    await mark(page);
    await control(page, `http://${env('FAKESMTP_HTTP_ADDR')}/_reject?on=true`);
    const csrf = (await page.context().cookies()).find((c) => c.name === 'herold_public_csrf');
    await page.request.post(`/api/v1/identities/${IMPORT_IDENTITY}/submission/test`, {
      headers: { 'X-CSRF-Token': csrf!.value },
    });
    await expect(entry(page, 'smtp')).toContainText('alice-work@foreign.example');
    expect(await marked(page)).toBe(true);
    await shot(page, '05-smtp-refused-live');
    await page.getByRole('button', { name: /Enter new password: alice-work/ }).click();
    const password = page.locator('input[id^="sub-password-"]');
    await expect(password).toBeFocused();
    await control(page, `http://${env('FAKESMTP_HTTP_ADDR')}/_reject?on=false`);
    await password.fill('a-new-password');
    await page.getByRole('button', { name: 'Save and test' }).click();
    await expect(notice(page)).toHaveCount(0);
  });

  await test.step('IMAP: a temporary failure raises nothing', async () => {
    const port = Number(env('FAKEIMAP_ADDR').split(':')[1]);
    await imapSet(page, {
      create: {
        n: {
          identityId: IMPORT_IDENTITY,
          accountName: env('FAKEIMAP_USER'),
          host: '127.0.0.1',
          port,
          tlsMode: 'implicit',
          username: env('FAKEIMAP_USER'),
          authMethod: 'password',
          backfillHorizon: 'all',
          credential: env('FAKEIMAP_PASSWORD'),
        },
      },
    });
    const status = async () =>
      JSON.stringify(await (await page.request.get('/api/v1/me/imap-imports/status')).json());
    await control(page, `${env('FAKEIMAP_CONTROL_URL')}/mode?set=unavailable`);
    await reconnectImport(page);
    await expect.poll(status, slow).toContain('UNAVAILABLE');
    await page.goto('/#/mail');
    expect((await accounts(page)).filter((a) => a.state === 'refused')).toEqual([]);
    await expect(notice(page)).toHaveCount(0);
  });

  await test.step('IMAP password', async () => {
    await mark(page);
    await control(page, `${env('FAKEIMAP_CONTROL_URL')}/mode?set=refused`);
    await reconnectImport(page);
    await expect(entry(page, 'imap')).toBeVisible(slow);
    expect(await marked(page)).toBe(true);
    await shot(page, '06-imap-password-refused');
    // At phone width the field the button leads to is in view.
    await page.setViewportSize({ width: 390, height: 760 });
    await page.getByRole('button', { name: /Enter new password: import@/ }).click();
    const field = page.getByTestId('import-field-credential');
    await expect(field).toBeFocused();
    await expect(field).toBeInViewport();
    await shotAsIs(page, '07-imap-password-form-phone');
    await page.setViewportSize({ width: 1280, height: 720 });
    await control(page, `${env('FAKEIMAP_CONTROL_URL')}/mode?set=ok`);
    await field.fill(env('FAKEIMAP_PASSWORD'));
    await page.getByTestId('import-save-btn').click();
    await expect(notice(page)).toHaveCount(0, slow);
  });

  await test.step('IMAP OAuth', async () => {
    const id = await importId(page);
    await imapSet(page, {
      update: { [id]: { authMethod: 'xoauth2', credential: await refreshToken(page) } },
    });
    await page.goto('/#/mail');
    await mark(page);
    await control(page, idpRevoke());
    await reconnectImport(page);
    await expect(entry(page, 'imap')).toBeVisible(slow);
    expect(await marked(page)).toBe(true);
    await shot(page, '08-imap-oauth-refused');
    await page.getByRole('button', { name: /Enter new token: import@/ }).click();
    const field = page.getByTestId('import-field-credential');
    await expect(field).toBeFocused();
    await shot(page, '09-imap-token-form');
    await field.fill(await refreshToken(page));
    await page.getByTestId('import-save-btn').click();
    await expect(entry(page, 'imap')).toHaveCount(0, slow);
  });

  await test.step('calendar: consent from the notice', async () => {
    await page.goto('/#/settings/calendar');
    await page.getByTestId('calendar-connect').click();
    await expect(page.getByTestId('calendar-account')).toContainText('user@gmail.example', slow);
    await page.goto('/#/calendar');
    await mark(page);
    await control(page, `${env('FAKEGCAL_URL')}/_revoke`);
    await expect(entry(page, 'calendar')).toContainText('user@gmail.example', slow);
    expect(await marked(page)).toBe(true);
    await shot(page, '10-calendar-refused');
    await page.getByRole('button', { name: /Reconnect: Google Calendar/ }).click();
    await expect(page.getByTestId('external-account-repair')).toHaveCount(0, slow);
    await expect(page).toHaveURL(/#\/calendar$/);
    await shot(page, '11-calendar-repaired');
  });

  await test.step('leave the account as it was', async () => {
    await page.goto('/#/settings/calendar');
    await page.getByTestId('calendar-disconnect').click();
    await page.getByRole('alertdialog').getByRole('button', { name: 'Disconnect' }).click();
    await expect(page.getByTestId('calendar-connect')).toBeVisible();
    const id = await importId(page);
    await imapSet(page, { destroy: [id] });
  });
});
