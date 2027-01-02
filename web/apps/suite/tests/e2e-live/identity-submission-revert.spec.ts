/**
 * e2e-live: "Use this server" on an identity with an external SMTP
 * configuration removes the configuration after a confirmation, and mail
 * sent afterwards is delivered by this server (re #647).
 *
 * Needs an instance started with HEROLD_DEV_EXTERNAL_SUBMISSION=1 and the
 * FAKESMTP_HTTP_ADDR it prints; skips itself otherwise. It creates a second
 * identity on filip's local address, configures it, and destroys it at the end.
 */

import { test, expect, type Page, type APIRequestContext, type Browser } from '@playwright/test';
import { login, jmapSession, jmapCall, findEmailIdsBySubject, clearMailbox, FILIP } from './live-helpers';

const FAKESMTP_HTTP_ADDR = process.env.FAKESMTP_HTTP_ADDR;
const BOB = 'bob@example.local';
const IDENTITY_NAME = 'Filip Route Check';
const ROUTE_ADDRESS = 'filip-route@example.local';

test.skip(
  !FAKESMTP_HTTP_ADDR,
  'requires the dev instance started with HEROLD_DEV_EXTERNAL_SUBMISSION=1 (FAKESMTP_HTTP_ADDR not set)',
);

async function setIdentity(page: Page, request: APIRequestContext, args: object) {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
  const body = await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:submission'],
    [['Identity/set', { accountId: mailAccountId, ...args }, 'i']],
  );
  return (body.methodResponses as [string, { created?: Record<string, { id: string }> }, string][])[0]![1];
}

/** Enters the code herold mailed to the new identity's address. */
async function verifyIdentity(page: Page, request: APIRequestContext, id: string): Promise<void> {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
  const ids = await findEmailIdsBySubject(
    request,
    apiUrl,
    cookieHeader,
    mailAccountId,
    'Verify your email address',
  );
  const body = await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
    [['Email/get', { accountId: mailAccountId, ids, fetchTextBodyValues: true }, 'g']],
  );
  const mails = (
    body.methodResponses as [string, { list: { to: { email: string }[]; bodyValues: Record<string, { value: string }> }[] }, string][]
  )[0]![1].list;
  const text = Object.values(mails.find((m) => m.to[0]!.email === ROUTE_ADDRESS)!.bodyValues)[0]!.value;
  const csrf = (await page.context().cookies()).find((c) => c.name === 'herold_public_csrf');
  const resp = await page.request.post(`/api/v1/identities/${id}/verify`, {
    headers: { 'X-CSRF-Token': decodeURIComponent(csrf!.value) },
    data: { code: /\b\d{6}\b/.exec(text)![0] },
  });
  expect(resp.status()).toBe(204);
}

async function sinkMessages(request: APIRequestContext): Promise<string[]> {
  const resp = await request.get(`http://${FAKESMTP_HTTP_ADDR}/messages?raw=1`);
  const messages = (await resp.json()) as Array<{ raw: string }>;
  return messages.map((m) => Buffer.from(m.raw, 'base64').toString('utf8'));
}

async function reachedSink(request: APIRequestContext, subject: string): Promise<boolean> {
  return (await sinkMessages(request)).some((raw) => raw.includes(subject));
}

/** The sink's SMTP address, as configured on alice's seeded external identity. */
async function sinkAddress(browser: Browser): Promise<{ host: string; port: string }> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await login(page);
  const resp = await page.request.get('/api/v1/identities/800002/submission');
  const config = (await resp.json()) as { submit_host: string; submit_port: number };
  await context.close();
  return { host: config.submit_host, port: String(config.submit_port) };
}

async function send(page: Page, subject: string): Promise<void> {
  await page.goto('/#/mail');
  await page.locator('button.compose-btn, button.compose').first().click();
  await page.getByTestId('from-picker-trigger').click();
  await page.getByTestId('from-picker-row').filter({ hasText: IDENTITY_NAME }).click();
  await page.locator('[placeholder="recipient@example.com"]').first().fill(BOB);
  await page.locator('label:has-text("Subject") input').fill(subject);
  await page.locator('.ProseMirror').fill('route check');
  await expect(page.locator('.recipient-field .chip-label', { hasText: BOB })).toBeVisible();
  await page.getByTestId('compose-send').click();
  await expect(page.locator('div.modal[role="dialog"]')).toHaveCount(0, { timeout: 15_000 });
}

async function bobReceives(browser: Browser, subject: string): Promise<void> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await login(page, BOB);
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, context.request);
  await findEmailIdsBySubject(context.request, apiUrl, cookieHeader, mailAccountId, subject);
  await context.close();
}

// The synthesised default identity takes no external server, so the spec works
// on an identity of its own; destroying it drops any configuration left behind.
let createdId: string | null = null;
test.afterEach(async ({ page, request }) => {
  if (createdId) await setIdentity(page, request, { destroy: [createdId] });
  createdId = null;
});

test('choosing this server removes the external server and mail leaves through this server', async ({
  page,
  request,
  browser,
}) => {
  test.setTimeout(120_000);
  await login(page, FILIP);
  // The only verification mail in the mailbox is then the one for this identity.
  await clearMailbox(page, request);
  const created = await setIdentity(page, request, {
    create: { route: { name: IDENTITY_NAME, email: ROUTE_ADDRESS } },
  });
  const id = created.created!['route']!.id;
  createdId = id;
  await verifyIdentity(page, request, id);
  const editor = `/#/settings/identities/${id}`;
  const local = page.getByRole('radio', { name: /Use this server/ });
  const external = page.getByRole('radio', { name: 'Use an external SMTP server' });
  const pending = page.getByTestId('submission-external-pending');
  const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'));

  // Choosing the external server shows the form; the route stays local until saved.
  await page.goto(editor);
  await page.reload();
  await expect(local).toBeChecked();
  await external.check();
  await expect(pending).toBeVisible();
  await page.reload();
  await expect(local).toBeChecked();

  await external.check();
  const { host, port } = await sinkAddress(browser);
  await page.locator(`#sub-host-${id}`).fill(host);
  await page.locator(`#sub-port-${id}`).fill(port);
  await page.locator(`#sub-security-${id}`).selectOption('none');
  await page.locator(`#sub-password-${id}`).fill('route-check');
  await page.getByRole('button', { name: 'Save and test connection' }).click();
  await expect(page.getByRole('button', { name: 'Remove external configuration' })).toBeVisible();
  await expect(pending).toHaveCount(0);

  const viaExternal = `via external ${Date.now()}`;
  await send(page, viaExternal);
  await expect.poll(() => reachedSink(request, viaExternal), { timeout: 20_000 }).toBe(true);

  // Cancel keeps the external server.
  await page.goto(editor);
  await local.click();
  await expect(dialog).toContainText('Remove external submission config?');
  await expect(external).toBeChecked();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(external).toBeChecked();
  await page.reload();
  await expect(external).toBeChecked();

  // Confirm removes it.
  await local.click();
  await dialog.getByRole('button', { name: 'Remove', exact: true }).click();
  await expect(local).toBeChecked();
  await page.reload();
  await expect(local).toBeChecked();

  const viaThisServer = `via this server ${Date.now()}`;
  await send(page, viaThisServer);
  await bobReceives(browser, viaThisServer);
  expect(await reachedSink(request, viaThisServer)).toBe(false);
});
