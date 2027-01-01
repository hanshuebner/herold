/**
 * thread-inline-reply.spec.ts (re #618)
 *
 * An inline reply belongs to its thread: it is absent under another thread,
 * the typed text (recipient input included) is back on return, and Send +
 * Archive archives the thread replied to. Reply in a second thread keeps the
 * first draft in the minimized tray.
 *
 * Requires a live herold instance (scripts/dev-instance.sh):
 *   SUITE_URL, SMTP_ADDR
 *
 *   SUITE_URL=http://localhost:PORT SMTP_ADDR=127.0.0.1:PORT \
 *     pnpm --filter @herold/suite exec playwright test \
 *       --config=playwright.live.config.ts tests/e2e-live/thread-inline-reply.spec.ts
 *
 * Set SCREENSHOT_DIR to also capture the other thread and the returned draft.
 */

import { test, expect, type Page, type APIRequestContext } from '@playwright/test';
import net from 'node:net';
import { login, clearMailbox, jmapSession, jmapCall, ALICE } from './live-helpers';

const SMTP_ADDR = process.env.SMTP_ADDR;
const SCREENSHOT_DIR = process.env.SCREENSHOT_DIR;
const USING = ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'];

/** Deliver one single-message thread. */
async function sendSmtp(addr: string, subject: string): Promise<void> {
  const [host, port] = addr.split(':');
  const message = [
    'From: Carol <carol@example.local>',
    `To: ${ALICE}`,
    `Subject: ${subject}`,
    `Date: ${new Date().toUTCString()}`,
    `Message-ID: <${subject.replace(/\s/g, '-')}@test.local>`,
    '',
    `Body of ${subject}.`,
  ].join('\r\n');
  const commands = [
    'EHLO test.local',
    'MAIL FROM:<carol@example.local>',
    `RCPT TO:<${ALICE}>`,
    'DATA',
    `${message}\r\n.`,
    'QUIT',
  ];
  await new Promise<void>((resolve, reject) => {
    const socket = net.createConnection({ host, port: Number(port) });
    let buf = '';
    socket.setEncoding('utf8');
    socket.on('error', reject);
    socket.on('data', (chunk: string) => {
      buf += chunk;
      if (!buf.endsWith('\r\n')) return;
      const last = buf.trim().split('\r\n').pop() ?? '';
      if (last[3] === '-') return;
      buf = '';
      if (!/^[23]/.test(last)) return reject(new Error(`SMTP error: ${last}`));
      const next = commands.shift();
      if (next === undefined) {
        socket.end();
        return resolve();
      }
      socket.write(`${next}\r\n`);
    });
  });
}

type Row = { id: string; threadId: string; subject: string; mailboxIds: Record<string, true> };

async function emails(page: Page, request: APIRequestContext): Promise<Row[]> {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
  const body = await jmapCall(request, apiUrl, cookieHeader, USING, [
    ['Email/query', { accountId: mailAccountId, limit: 100 }, 'q'],
    [
      'Email/get',
      {
        accountId: mailAccountId,
        '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' },
        properties: ['id', 'threadId', 'subject', 'mailboxIds'],
      },
      'g',
    ],
  ]);
  return (body.methodResponses as [string, { list: Row[] }, string][])[1]![1].list;
}

async function inboxId(page: Page, request: APIRequestContext): Promise<string> {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
  const body = await jmapCall(request, apiUrl, cookieHeader, USING, [
    ['Mailbox/get', { accountId: mailAccountId, ids: null }, 'm'],
  ]);
  const list = (body.methodResponses as [string, { list: { id: string; role: string }[] }, string][])[0]![1]
    .list;
  return list.find((m) => m.role === 'inbox')!.id;
}

/** Seed the two threads and return the thread ids. */
async function seed(page: Page, request: APIRequestContext) {
  await login(page);
  await clearMailbox(page, request);
  const stamp = Date.now();
  const subjects = { older: `Older ${stamp}`, newer: `Newer ${stamp}` };
  await sendSmtp(SMTP_ADDR!, subjects.older);
  await page.waitForTimeout(1100);
  await sendSmtp(SMTP_ADDR!, subjects.newer);
  await expect.poll(async () => (await emails(page, request)).length, { timeout: 20_000 }).toBe(2);
  const rows = await emails(page, request);
  const thread = (subject: string) => rows.find((r) => r.subject === subject)!;
  await page.reload();
  await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
  return { older: thread(subjects.older), newer: thread(subjects.newer) };
}

async function openThread(page: Page, row: Row): Promise<void> {
  await page.evaluate((tid) => {
    window.location.hash = `#/mail/thread/${encodeURIComponent(tid)}`;
  }, row.threadId);
  await expect(page.locator('.thread-reader h1')).toHaveText(row.subject);
}

const composer = (page: Page) => page.getByTestId('inline-composer');
const editor = (page: Page) => composer(page).locator('.ProseMirror');
const toInput = (page: Page) => composer(page).locator('.recipient-row input').first();
const replyBar = (page: Page) => page.locator('.reply-bar');

async function startReply(page: Page, text: string): Promise<void> {
  await replyBar(page).getByRole('button', { name: 'Reply', exact: true }).click();
  await editor(page).click();
  await page.keyboard.type(text);
}

test.describe('inline reply and its thread (issue #618)', () => {
  test.skip(!SMTP_ADDR, 'SMTP_ADDR not set -- run against scripts/dev-instance.sh');

  test('stays with its thread, keeps the typed text and archives that thread', async ({
    page,
    request,
  }) => {
    const { older, newer } = await seed(page, request);
    await openThread(page, newer);
    await startReply(page, 'typed under newer');
    // Focus stays in the recipient input while the route changes.
    await toInput(page).fill('half-typed');

    await openThread(page, older);
    await expect(composer(page)).toHaveCount(0);
    await expect(replyBar(page)).toBeVisible();
    await page.keyboard.press('Control+Enter');
    if (SCREENSHOT_DIR) await page.screenshot({ path: `${SCREENSHOT_DIR}/618-other-thread.png` });

    await openThread(page, newer);
    await expect(editor(page)).toContainText('typed under newer');
    await expect(toInput(page)).toHaveValue('half-typed');
    await expect(page.getByTestId('inline-send-archive')).toBeDisabled();
    if (SCREENSHOT_DIR) await page.screenshot({ path: `${SCREENSHOT_DIR}/618-returned.png` });

    await toInput(page).fill('');
    await toInput(page).blur();
    const inbox = await inboxId(page, request);
    await page.getByTestId('inline-send-archive').click();
    await expect
      .poll(async () => {
        const rows = await emails(page, request);
        return {
          newer: Boolean(rows.find((r) => r.id === newer.id)!.mailboxIds[inbox]),
          older: Boolean(rows.find((r) => r.id === older.id)!.mailboxIds[inbox]),
        };
      })
      .toEqual({ newer: false, older: true });
  });

  test('Reply in a second thread keeps the first draft; pop-out floats', async ({
    page,
    request,
  }) => {
    const { older, newer } = await seed(page, request);
    await openThread(page, newer);
    await startReply(page, 'first draft');

    await openThread(page, older);
    await replyBar(page).getByRole('button', { name: 'Reply', exact: true }).click();
    const floating = page.locator('.ProseMirror');
    await expect(floating).toContainText(`Body of ${older.subject}.`);
    await expect(composer(page)).toHaveCount(0);
    const chip = page.getByRole('button', { name: 'Restore compose' });
    await expect(chip).toContainText('Re: Newer');
    await page.keyboard.press('Escape');
    await expect(floating).toHaveCount(0);

    await chip.click();
    await expect(floating).toContainText('first draft');
    await page.keyboard.press('Escape');
    await page.getByRole('button', { name: 'Discard', exact: true }).last().click();
    await expect(floating).toHaveCount(0);

    await openThread(page, newer);
    await startReply(page, 'popped out');
    await composer(page).getByRole('button', { name: /pop out/i }).click();
    await openThread(page, older);
    await expect(floating).toContainText('popped out');
  });

  test('a recipient warning stays with its draft across the tray', async ({ page, request }) => {
    const { older, newer } = await seed(page, request);
    await openThread(page, newer);
    await startReply(page, 'reply to newer');
    await toInput(page).fill('half');

    await openThread(page, older);
    await replyBar(page).getByRole('button', { name: 'Reply', exact: true }).click();
    const floating = page.locator('.ProseMirror');
    await expect(floating).toContainText(`Body of ${older.subject}.`);

    const warning = page.getByText('Not a valid email address: half');
    const send = page.getByRole('button', { name: 'Send', exact: true });
    const minimize = page.getByRole('button', { name: /minimi[sz]e/i }).first();
    const restore = (subject: string) =>
      page.getByRole('button', { name: 'Restore compose' }).filter({ hasText: subject }).click();
    await expect(floating).toBeFocused();
    await page.keyboard.type('reply to older');
    await minimize.click();
    await restore('Re: Newer');
    await expect(warning).toBeVisible();
    await expect(send).toBeDisabled();
    await minimize.click();
    await restore('Re: Older');
    await expect(floating).toContainText('reply to older');
    await expect(warning).toHaveCount(0);
    await expect(send).toBeEnabled();
    if (SCREENSHOT_DIR) await page.screenshot({ path: `${SCREENSHOT_DIR}/618-other-draft.png` });
  });

  test('Reply elsewhere after an untouched inline reply opens inline', async ({ page, request }) => {
    const { older, newer } = await seed(page, request);
    await openThread(page, newer);
    await replyBar(page).getByRole('button', { name: 'Reply', exact: true }).click();
    await expect(composer(page)).toBeVisible();

    await openThread(page, older);
    await replyBar(page).getByRole('button', { name: 'Reply', exact: true }).click();
    await expect(editor(page)).toContainText(`Body of ${older.subject}.`);
    await expect(page.getByRole('button', { name: 'Restore compose' })).toHaveCount(0);
  });
});
