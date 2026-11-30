/**
 * inbox-tab-badges-follow-push.spec.ts (issue #581)
 *
 * With the Inbox open on the Primary tab, new unread mail delivered into
 * a non-active category ("+updates" / "+promo" drive the dev instance's
 * fake classifier) and into Primary must raise the matching tab badges
 * without a reload, and the badge sum must equal the sidebar Inbox count
 * (the server's `Mailbox.unreadThreads`).
 *
 * Requires a live herold instance (scripts/dev-instance.sh) and:
 *   SUITE_URL, SMTP_ADDR (see inbox-unread-count-agreement.spec.ts)
 *
 *   SUITE_URL=http://localhost:PORT SMTP_ADDR=127.0.0.1:PORT \
 *     pnpm --filter @herold/suite exec playwright test \
 *       --config=playwright.live.config.ts tests/e2e-live/inbox-tab-badges-follow-push.spec.ts
 */

import { test, expect } from '@playwright/test';
import net from 'node:net';
import { login, clearMailbox, tabBadgeSum, sidebarInboxCount, ALICE } from './live-helpers';

const SMTP_ADDR = process.env.SMTP_ADDR;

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

test.describe('Inbox tab badges follow push (issue #581)', () => {
  test.skip(!SMTP_ADDR, 'SMTP_ADDR not set -- run against scripts/dev-instance.sh');

  test('badges of non-active categories update without reload and sum to the sidebar count', async ({
    page,
    request,
  }) => {
    const stamp = Date.now();
    await login(page);
    await clearMailbox(page, request);

    // Seed one message per category so the tab strip renders.
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Seed primary ${stamp}`, 'x');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Seed updates +updates ${stamp}`, 'x');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Seed promo +promo ${stamp}`, 'x');
    await page.reload();
    await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
    await expect(page.locator('.tab-strip .tab', { hasText: 'Updates' })).toBeVisible({ timeout: 15_000 });
    await expect.poll(() => sidebarInboxCount(page), { timeout: 15_000 }).toBe(3);
    await expect.poll(() => tabBadgeSum(page), { timeout: 15_000 }).toBe(3);

    // Stay on Primary (the active tab) and deliver without reloading.
    const badge = (name: string) =>
      page.locator('.tab-strip .tab', { hasText: name }).locator('.tab-badge');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Push updates A +updates ${stamp}`, 'x');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Push updates B +updates ${stamp}`, 'x');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Push promo +promo ${stamp}`, 'x');
    await sendSmtp(SMTP_ADDR!, 'sender@example.local', ALICE, `Push primary ${stamp}`, 'x');

    await expect.poll(() => sidebarInboxCount(page), { timeout: 20_000 }).toBe(7);
    await expect.poll(() => tabBadgeSum(page), { timeout: 20_000 }).toBe(7);
    await expect(badge('Updates')).toHaveText('3', { timeout: 20_000 });
    await expect(badge('Promotions')).toHaveText('2', { timeout: 20_000 });
    await expect(badge('Primary')).toHaveText('2', { timeout: 20_000 });

    await page.screenshot({ path: 'test-results/issue-581-tab-badges-follow-push.png' });
  });
});
