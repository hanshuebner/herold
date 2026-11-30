/**
 * thread-unread-navigation.spec.ts (re #573)
 *
 * The thread toolbar's Previous / Next unread buttons: seeds five threads
 * (newest first: unread, read, read, unread, read), opens the middle read
 * thread from the Inbox list, and walks the unread neighbours. Each button
 * is present only while an unread thread exists on that side, and a
 * reload (no originating list) shows neither.
 *
 * Requires a live herold instance (scripts/dev-instance.sh):
 *   SUITE_URL, SMTP_ADDR
 *
 *   SUITE_URL=http://localhost:PORT SMTP_ADDR=127.0.0.1:PORT \
 *     pnpm --filter @herold/suite exec playwright test \
 *       --config=playwright.live.config.ts tests/e2e-live/thread-unread-navigation.spec.ts
 *
 * Set SCREENSHOT_PATH to also capture the toolbar with both buttons shown.
 */

import { test, expect } from '@playwright/test';
import net from 'node:net';
import {
  login,
  clearMailbox,
  jmapSession,
  jmapCall,
  findEmailIdsBySubject,
  ALICE,
} from './live-helpers';

const SMTP_ADDR = process.env.SMTP_ADDR;
const SCREENSHOT = process.env.SCREENSHOT_PATH;

/** Minimal SMTP client: EHLO, MAIL FROM, RCPT TO, DATA, QUIT. */
async function sendSmtp(
  addr: string,
  from: string,
  to: string,
  subject: string,
  body: string,
): Promise<void> {
  const [host, portStr] = addr.split(':');
  const port = Number(portStr);

  await new Promise<void>((resolve, reject) => {
    const socket = net.createConnection({ host, port });
    let buf = '';
    const steps = [
      `EHLO test.local\r\n`,
      `MAIL FROM:<${from}>\r\n`,
      `RCPT TO:<${to}>\r\n`,
      `DATA\r\n`,
    ];
    let stepIdx = 0;
    let inData = false;

    socket.setEncoding('utf8');
    socket.on('error', reject);
    socket.on('data', (chunk: string) => {
      buf += chunk;
      if (!buf.endsWith('\r\n')) return;
      const lastLine = buf.trim().split('\r\n').pop() ?? '';
      buf = '';
      const code = lastLine.slice(0, 3);

      if (inData) {
        if (code === '250') {
          socket.write('QUIT\r\n');
          socket.end();
          resolve();
        } else {
          reject(new Error(`SMTP DATA rejected: ${lastLine}`));
        }
        return;
      }

      if (!code.startsWith('2') && !code.startsWith('3')) {
        reject(new Error(`SMTP error at step ${stepIdx}: ${lastLine}`));
        return;
      }

      if (stepIdx < steps.length) {
        socket.write(steps[stepIdx]!);
        stepIdx++;
      } else if (!inData) {
        const msg =
          `From: ${from}\r\n` +
          `To: ${to}\r\n` +
          `Subject: ${subject}\r\n` +
          `Date: ${new Date().toUTCString()}\r\n` +
          `Message-ID: <${Math.random().toString(36).slice(2)}@test.local>\r\n` +
          `\r\n` +
          `${body}\r\n` +
          `.\r\n`;
        inData = true;
        socket.write(msg);
      }
    });
  });
}

// Oldest first; the Inbox lists newest first, so the on-screen order is
// the reverse: T5 T4 T3 T2 T1.
const SUBJECTS = ['Nav T1 read', 'Nav T2 unread', 'Nav T3 read', 'Nav T4 read', 'Nav T5 unread'];

test.describe('thread toolbar unread navigation', () => {
  test.skip(!SMTP_ADDR, 'SMTP_ADDR not set -- run against scripts/dev-instance.sh');

  test('Next / Previous open the adjacent unread thread and hide at the ends (re #573)', async ({
    page,
    request,
  }) => {
    await login(page);
    await clearMailbox(page, request);
    for (const subject of SUBJECTS) {
      await sendSmtp(SMTP_ADDR!, 'sender@example.com', ALICE, subject, `${subject} body.`);
      // The list sorts by receivedAt (second resolution); keep the order stable.
      await page.waitForTimeout(1100);
    }

    const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
    const readIds: string[] = [];
    for (const subject of SUBJECTS.filter((s) => s.endsWith(' read'))) {
      readIds.push(
        ...(await findEmailIdsBySubject(request, apiUrl, cookieHeader, mailAccountId, subject)),
      );
    }
    const update: Record<string, unknown> = {};
    for (const id of readIds) update[id] = { 'keywords/$seen': true };
    await jmapCall(
      request,
      apiUrl,
      cookieHeader,
      ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
      [['Email/set', { accountId: mailAccountId, update }, 'u']],
    );

    await page.reload();
    await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
    await expect(page.locator('.thread-list .thread-row')).toHaveCount(5, { timeout: 15_000 });

    const prev = page.getByRole('button', { name: 'Previous unread thread' });
    const next = page.getByRole('button', { name: 'Next unread thread' });
    const subjectH1 = page.locator('.thread-frame h1');
    const row = (subject: string) =>
      page.locator('.thread-list .thread-row', { hasText: subject }).locator('.row-activate');

    // Open the middle read thread (T3): unread threads exist on both sides.
    await row('Nav T3 read').click();
    await expect(subjectH1).toHaveText('Nav T3 read');
    await expect(prev).toBeVisible();
    await expect(next).toBeVisible();
    if (SCREENSHOT) await page.locator('.thread-toolbar').screenshot({ path: SCREENSHOT });

    // Next -> T2, the following unread thread. T1 is read and is the last
    // thread, so no unread thread remains after T2.
    await next.click();
    await expect(subjectH1).toHaveText('Nav T2 unread');
    await expect(next).toHaveCount(0);
    await expect(prev).toBeVisible();

    // The route was replaced, so browser Back returns to the list.
    await page.goBack();
    await expect(page).toHaveURL(/#\/mail$/);
    await expect(page.locator('.thread-list .thread-row')).toHaveCount(5);

    // Re-open T2, then Previous -> T5, the first thread: nothing unread
    // remains on either side (T2 is read once opened).
    await row('Nav T2 unread').click();
    await expect(subjectH1).toHaveText('Nav T2 unread');
    await prev.click();
    await expect(subjectH1).toHaveText('Nav T5 unread');
    await expect(prev).toHaveCount(0);
    await expect(next).toHaveCount(0);

    // Reload: the originating list is gone, so neither button shows.
    await page.reload();
    await expect(subjectH1).toHaveText('Nav T5 unread');
    await expect(page.locator('.thread-toolbar .back')).toBeVisible();
    await expect(prev).toHaveCount(0);
    await expect(next).toHaveCount(0);
  });
});
