/**
 * sub-account-refused-sign-in.spec.ts (re #636)
 *
 * The external accounts of a separated identity, signed in as the parent: a
 * refused sign-in raises a notice that names the sub-account, its button leads
 * to the settings of the sub-account, the repair there takes the notice away.
 * Covers external SMTP and the IMAP import with a password, the repair route
 * on a cold load, and last sync and pause in Settings, Accounts.
 *
 * Requires an instance started with HEROLD_DEV_SUB_ACCOUNTS=1 and
 * HEROLD_DEV_EXTERNAL_SUBMISSION=1 and, in the environment, SUITE_URL,
 * FAKESMTP_HTTP_ADDR, FAKEIMAP_ADDR, FAKEIMAP_USER, FAKEIMAP_PASSWORD and
 * FAKEIMAP_CONTROL_URL as scripts/dev-instance.sh prints them. It uses the
 * seeded separable identity 800101 and separates it unless an earlier spec
 * has; the file name sorts after sub-account-external-submission.spec.ts,
 * which expects to do the separating.
 */

import { test, expect, type Page } from '@playwright/test';
import { login, jmapSession, jmapCall } from './live-helpers';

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

/** With EXTERNAL_ACCOUNTS_SHOTS set, write screenshots at both widths. */
async function shot(page: Page, name: string): Promise<void> {
  const dir = process.env.EXTERNAL_ACCOUNTS_SHOTS;
  if (!dir) return;
  await page.screenshot({ path: `${dir}/${name}-desktop.png` });
  await page.setViewportSize({ width: 390, height: 760 });
  await page.screenshot({ path: `${dir}/${name}-phone.png` });
  await page.setViewportSize({ width: 1280, height: 720 });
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
    const csrf = (await page.context().cookies()).find((c) => c.name === 'herold_public_csrf');
    await expect(async () => {
      const res = await page.request.post(`/api/v1/identities/${IDENTITY}/submission/test`, {
        headers: { 'X-CSRF-Token': csrf!.value },
      });
      expect(res.status()).toBe(200);
    }).toPass({ timeout: 90_000, intervals: [5_000] });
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
    // fake. A connected worker rereads its state every 30 s.
    await imapSet(page, sub, { update: { [importId]: { state: 'disabled' } } });
    await page.waitForTimeout(35_000);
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

  await test.step('last sync and pause in Settings, Accounts', async () => {
    await page.goto('/#/settings/accounts');
    const row = page.getByTestId(`account-row-${sub}`);
    await expect(row).not.toContainText('Never', slow);
    const pause = page.getByTestId(`account-pause-${sub}`);
    await expect(pause).toHaveText('Pause');
    await pause.click();
    await expect(pause).toHaveText('Resume');
    await shot(page, 'sub-06-accounts-paused');
  });
});
