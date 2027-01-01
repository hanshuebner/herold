/**
 * sub-account-refused-sign-in.spec.ts (re #636)
 *
 * The external accounts of a separated identity, signed in as the parent: a
 * refused sign-in raises a notice that names the sub-account, its button leads
 * to the settings of the sub-account, the repair there takes the notice away.
 * Covers external SMTP and the IMAP import with a password and with OAuth,
 * the repair route on a cold load, the live import status, and last sync and
 * pause in Settings, Accounts. It leaves the import paused and the sub-account
 * without messages.
 *
 * Requires an instance started with HEROLD_DEV_SUB_ACCOUNTS=1 and
 * HEROLD_DEV_EXTERNAL_SUBMISSION=1 and, in the environment, SUITE_URL,
 * STATE_DIR, FAKESMTP_HTTP_ADDR, FAKEIMAP_ADDR, FAKEIMAP_USER, FAKEIMAP_PASSWORD and
 * FAKEIMAP_CONTROL_URL as scripts/dev-instance.sh prints them. It uses the
 * seeded separable identity 800101 and separates it unless an earlier spec
 * has; the file name sorts after sub-account-external-submission.spec.ts,
 * which expects to do the separating.
 */

import { test, expect, type Locator, type Page } from '@playwright/test';
import { login, jmapSession, jmapCall, idpTokens, idpRevokeUrl } from './live-helpers';

function env(name: string): string {
  const value = process.env[name];
  if (!value) throw new Error(`${name} is not set`);
  return value;
}

test.skip(
  !process.env.FAKESMTP_HTTP_ADDR || !process.env.FAKEIMAP_ADDR,
  'requires the dev instance started with HEROLD_DEV_SUB_ACCOUNTS=1 HEROLD_DEV_EXTERNAL_SUBMISSION=1',
);

const IDENTITY = '800101';
const NAME = 'vorsitz@classic-computing.example';
const IMAP_USING = ['urn:ietf:params:jmap:core', 'https://netzhansa.com/jmap/imap-import'];

const notice = (page: Page) => page.getByTestId('external-account-notice');
/** The notice's entry of one kind for the separated identity. */
const entry = (page: Page, kind: string) =>
  page.getByTestId(`external-account-${kind}`).filter({ hasText: `Separate account ${NAME}` });

/**
 * With EXTERNAL_ACCOUNTS_SHOTS set, write screenshots at both widths in the
 * light and the dark scheme, with `target` scrolled into view at each width.
 */
async function shot(page: Page, name: string, target?: Locator): Promise<void> {
  const dir = process.env.EXTERNAL_ACCOUNTS_SHOTS;
  if (!dir) return;
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await target?.scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${dir}/${name}-desktop-${scheme}.png` });
    await page.setViewportSize({ width: 390, height: 760 });
    await target?.scrollIntoViewIfNeeded();
    await page.screenshot({ path: `${dir}/${name}-phone-${scheme}.png` });
    await page.setViewportSize({ width: 1280, height: 720 });
  }
  await page.emulateMedia({ colorScheme: null });
}

async function control(page: Page, url: string): Promise<void> {
  const res = await page.request.post(url);
  expect(res.ok(), url).toBeTruthy();
}

interface Listed {
  kind: string;
  id: string;
  state: string;
  sub_account?: { id: string; name: string };
}

/**
 * Destroys every message of the sub-account. The primary Inbox lists the
 * Inbox of each sub-account (REQ-MAIL-SUB-03), so what stays there shows up
 * in the message lists of the specs that follow.
 */
async function emptySubAccount(page: Page, accountId: string): Promise<void> {
  const { cookieHeader, apiUrl } = await jmapSession(page, page.request);
  const call = async (method: string, args: Record<string, unknown>) => {
    const body = await jmapCall(
      page.request,
      apiUrl,
      cookieHeader,
      ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
      [[method, { accountId, ...args }, 'c']],
    );
    const [name, result] = (body.methodResponses as [string, Record<string, unknown>, string][])[0]!;
    expect(name, JSON.stringify(result)).toBe(method);
    return result;
  };
  const ids = (await call('Email/query', { limit: 1000 })).ids as string[];
  if (ids.length > 0) await call('Email/set', { destroy: ids });
  expect((await call('Email/query', { limit: 1000 })).ids).toEqual([]);
}

/** The external account list; a read over the request limit waits. */
async function accounts(page: Page): Promise<Listed[]> {
  for (let attempt = 0; ; attempt += 1) {
    const res = await page.request.get('/api/v1/me/external-accounts');
    if (res.status() === 429 && attempt < 3) {
      await page.waitForTimeout((Number(res.headers()['retry-after'] ?? 1) + 1) * 1000);
      continue;
    }
    expect(res.status()).toBe(200);
    return (await res.json()).items;
  }
}

/** The sub-account of the separated identity, or '' while it has none. */
async function subAccountId(page: Page): Promise<string> {
  const cookies = await page.context().cookies();
  const cookie = cookies.map((c) => `${c.name}=${c.value}`).join('; ');
  const res = await page.request.get('/.well-known/jmap', { headers: { cookie } });
  const session = (await res.json()) as { accounts: Record<string, { name: string }> };
  return Object.entries(session.accounts).find(([, a]) => a.name === NAME)?.[0] ?? '';
}

async function separate(page: Page): Promise<string> {
  if (!(await subAccountId(page))) {
    await page.goto(`/#/settings/identities/${IDENTITY}`);
    await page.getByTestId('identity-edit-separate-btn').click();
    await page.getByRole('button', { name: 'Separate identity' }).click();
    await expect.poll(() => subAccountId(page), { timeout: 15_000 }).not.toBe('');
  }
  return subAccountId(page);
}

async function imapSet(page: Page, accountId: string, args: Record<string, unknown>) {
  const { cookieHeader, apiUrl } = await jmapSession(page, page.request);
  const body = await jmapCall(page.request, apiUrl, cookieHeader, IMAP_USING, [
    ['IMAPImport/set', { accountId, ...args }, 's'],
  ]);
  const [name, result] = (body.methodResponses as [string, Record<string, unknown>, string][])[0]!;
  expect(name, JSON.stringify(result)).toBe('IMAPImport/set');
  expect(result.notUpdated ?? null, JSON.stringify(result)).toBeNull();
}

async function csrfHeaders(page: Page): Promise<Record<string, string>> {
  const csrf = (await page.context().cookies()).find((c) => c.name === 'herold_public_csrf');
  return { 'X-CSRF-Token': csrf!.value };
}

/** Sends the on-demand submission test, waiting out the request limit. */
async function testSubmission(page: Page): Promise<void> {
  await expect(async () => {
    const res = await page.request.post(`/api/v1/identities/${IDENTITY}/submission/test`, {
      headers: await csrfHeaders(page),
    });
    expect(res.status()).toBe(200);
  }).toPass({ timeout: 90_000, intervals: [5_000] });
}

/** Whether the import has a live worker. */
async function hasWorker(page: Page, importId: string): Promise<boolean | undefined> {
  const res = await page.request.get('/api/v1/me/imap-imports/status');
  if (res.status() !== 200) return undefined;
  const items = (await res.json()).items as { account_id: string }[];
  return items.some((w) => w.account_id === importId);
}

/**
 * Makes the import's worker sign in anew: a disabled import's worker exits,
 * and enabling the import then starts one.
 */
async function reconnectImport(page: Page, sub: string, importId: string): Promise<void> {
  await imapSet(page, sub, { update: { [importId]: { state: 'disabled' } } });
  await expect
    .poll(() => hasWorker(page, importId), { timeout: 150_000, intervals: [3_000] })
    .toBe(false);
  await imapSet(page, sub, { update: { [importId]: { state: 'enabled' } } });
}

test('separated identity: refusal, notice naming the sub-account, repair, notice gone', async ({
  page,
}) => {
  // The import worker notices a change on its next pass.
  test.setTimeout(600_000);
  const slow = { timeout: 150_000 };
  const sink = `http://${env('FAKESMTP_HTTP_ADDR')}`;
  const fakeimap = env('FAKEIMAP_CONTROL_URL');

  await login(page);
  const sub = await separate(page);
  const subPage = new RegExp(`#/settings/accounts/${sub}$`);

  await test.step('SMTP password', async () => {
    await page.goto('/#/mail');
    await control(page, `${sink}/_reject?on=true`);
    await testSubmission(page);
    await expect(entry(page, 'smtp')).toBeVisible(slow);
    await shot(page, 'sub-01-smtp-refused');
    await control(page, `${sink}/_reject?on=false`);
    await entry(page, 'smtp').getByRole('button').click();
    await expect(page).toHaveURL(subPage);
    const password = page.locator('input[id^="sub-password-"]');
    await expect(password).toBeFocused();
    await shot(page, 'sub-02-smtp-repair');
    await password.fill('a-new-password');
    await page.getByRole('button', { name: 'Save and test' }).click();
    await expect(entry(page, 'smtp')).toHaveCount(0, slow);
  });

  const listed = (await accounts(page)).find((a) => a.kind === 'imap' && a.sub_account?.id === sub);
  expect(listed, 'the list holds the import of the sub-account').toBeTruthy();
  const importId = listed!.id;

  await test.step('IMAP password', async () => {
    await page.goto('/#/mail');
    await control(page, `${fakeimap}/mode?set=refused`);
    // The seeded import names a host that does not exist; point it at the
    // fake. A worker waiting to retry takes saved settings up within 30 s.
    await imapSet(page, sub, {
      update: {
        [importId]: {
          host: '127.0.0.1',
          port: Number(env('FAKEIMAP_ADDR').split(':')[1]),
          tlsMode: 'implicit',
          username: env('FAKEIMAP_USER'),
          authMethod: 'password',
          credential: env('FAKEIMAP_PASSWORD'),
          state: 'enabled',
        },
      },
    });
    await expect(entry(page, 'imap')).toBeVisible(slow);
    await shot(page, 'sub-03-imap-refused');

    // The route, on a cold load, as the push notification opens it.
    await page.goto('about:blank');
    await page.goto(`/#/settings/external-accounts/imap/${encodeURIComponent(importId)}`);
    const field = page.getByTestId('import-field-credential');
    await expect(field).toBeFocused(slow);
    await expect(page).toHaveURL(subPage);
    await shot(page, 'sub-04-imap-route');

    await page.goto('/#/mail');
    await entry(page, 'imap').getByRole('button').click();
    await expect(field).toBeFocused();
    await control(page, `${fakeimap}/mode?set=ok`);
    await field.fill(env('FAKEIMAP_PASSWORD'));
    await page.getByTestId('import-save-btn').click();
    await expect(entry(page, 'imap')).toHaveCount(0, slow);
    await expect(notice(page).getByText(NAME)).toHaveCount(0);
    await shot(page, 'sub-05-repaired');
  });

  await test.step('SMTP OAuth: consent from the sub-account page', async () => {
    const configured = await (
      await page.request.get(`/api/v1/identities/${IDENTITY}/submission`)
    ).json();
    const endpoint = {
      submit_host: configured.submit_host,
      submit_port: configured.submit_port,
      submit_security: configured.submit_security,
    };
    const tokens = await idpTokens(page, env('STATE_DIR'));
    const put = await page.request.put(`/api/v1/identities/${IDENTITY}/submission`, {
      headers: await csrfHeaders(page),
      data: {
        ...endpoint,
        submit_auth_method: 'oauth2',
        oauth_access_token: tokens.access_token,
        oauth_refresh_token: tokens.refresh_token,
        oauth_token_endpoint: tokens.token_endpoint,
        oauth_client_id: NAME,
      },
    });
    expect(put.ok(), await put.text()).toBeTruthy();
    await page.goto('/#/mail');
    // The grant is gone and the server refuses the sign-in.
    await control(page, idpRevokeUrl(env('STATE_DIR')));
    await control(page, `${sink}/_reject?on=true`);
    await testSubmission(page);
    await expect(entry(page, 'smtp')).toBeVisible(slow);
    await control(page, `${sink}/_reject?on=false`);

    await page.goto('about:blank');
    await page.goto(`/#/settings/external-accounts/smtp/${IDENTITY}`);
    const reconnect = page.getByTestId('submission-reconnect');
    await expect(reconnect).toBeFocused(slow);
    await expect(page).toHaveURL(subPage);
    await shot(page, 'sub-06-smtp-oauth-refused');
    await reconnect.click();
    await expect(entry(page, 'smtp')).toHaveCount(0, slow);
    await expect(page).toHaveURL(subPage);
    await shot(page, 'sub-07-smtp-oauth-repaired');

    const restore = await page.request.put(`/api/v1/identities/${IDENTITY}/submission`, {
      headers: await csrfHeaders(page),
      data: { ...endpoint, submit_auth_method: 'password', password: 'a-new-password' },
    });
    expect(restore.ok(), await restore.text()).toBeTruthy();
  });

  await test.step('IMAP OAuth: consent from the sub-account page', async () => {
    const tokens = await idpTokens(page, env('STATE_DIR'));
    await page.goto('/#/mail');
    await control(page, idpRevokeUrl(env('STATE_DIR')));
    await imapSet(page, sub, {
      update: { [importId]: { authMethod: 'xoauth2', credential: tokens.refresh_token } },
    });
    await reconnectImport(page, sub, importId);
    await expect(entry(page, 'imap')).toBeVisible(slow);

    await page.goto('about:blank');
    await page.goto(`/#/settings/external-accounts/imap/${encodeURIComponent(importId)}`);
    const reconnect = page.getByTestId('import-reconnect-btn');
    await expect(reconnect).toBeFocused(slow);
    await expect(page).toHaveURL(subPage);
    await shot(page, 'sub-08-imap-oauth-refused');
    await reconnect.click();
    await expect(page.getByText('Mail import reconnected.')).toBeVisible(slow);
    await expect(page).toHaveURL(subPage);
    await expect(entry(page, 'imap')).toHaveCount(0, slow);

    // The live status of the sub-account's worker, once it has synced.
    const refresh = page.getByRole('button', { name: 'Refresh', exact: true });
    await expect(async () => {
      await refresh.click();
      await expect(page.getByTestId('live-status-connected')).toHaveText('Connected');
      await expect(page.getByTestId('live-status-last-sync')).toBeVisible();
    }).toPass({ timeout: 90_000, intervals: [5_000] });
    await shot(page, 'sub-09-live-status', page.getByTestId('live-status-last-sync'));
  });

  await test.step('last sync and pause in Settings, Accounts', async () => {
    await page.goto('/#/settings/accounts');
    const row = page.getByTestId(`account-row-${sub}`);
    await expect(row).not.toContainText('Never', slow);
    const pause = page.getByTestId(`account-pause-${sub}`);
    await expect(pause).toHaveText('Pause');
    await pause.click();
    await expect(pause).toHaveText('Resume');
    await shot(page, 'sub-10-accounts-paused', row);
  });

  await emptySubAccount(page, sub);
});
