/**
 * thread-switch-expansion.spec.ts (re #613)
 *
 * A thread reached from another open thread -- Next unread, Previous
 * unread, browser history -- opens like one opened from the list: only the
 * unread messages (or, with none unread, the last one) are expanded and
 * the first of them sits at the top of the scroll container.
 *
 * Seeds three ten-message threads, each with only its last message unread.
 *
 * Requires a live herold instance (scripts/dev-instance.sh):
 *   SUITE_URL, SMTP_ADDR
 *
 *   SUITE_URL=http://localhost:PORT SMTP_ADDR=127.0.0.1:PORT \
 *     pnpm --filter @herold/suite exec playwright test \
 *       --config=playwright.live.config.ts tests/e2e-live/thread-switch-expansion.spec.ts
 *
 * Set SCREENSHOT_PATH to also capture the thread reached by Next.
 */

import { test, expect, type Page } from '@playwright/test';
import net from 'node:net';
import { login, clearMailbox, jmapSession, jmapCall, ALICE } from './live-helpers';

const SMTP_ADDR = process.env.SMTP_ADDR;
const SCREENSHOT = process.env.SCREENSHOT_PATH;
const MESSAGE_COUNT = 10;

/** Deliver messages over one SMTP connection. */
async function sendSmtp(addr: string, messages: string[]): Promise<void> {
  const [host, portStr] = addr.split(':');
  await new Promise<void>((resolve, reject) => {
    const socket = net.createConnection({ host, port: Number(portStr) });
    const commands: string[] = ['EHLO test.local'];
    for (const message of messages) {
      commands.push('MAIL FROM:<sender@example.local>', `RCPT TO:<${ALICE}>`, 'DATA', `${message}\r\n.`);
    }
    commands.push('QUIT');
    let buf = '';
    socket.setEncoding('utf8');
    socket.on('error', reject);
    socket.on('data', (chunk: string) => {
      buf += chunk;
      if (!buf.endsWith('\r\n')) return;
      const last = buf.trim().split('\r\n').pop() ?? '';
      // A multi-line reply is complete at the line with a space after the code.
      if (last[3] === '-') return;
      buf = '';
      if (!/^[23]/.test(last)) {
        reject(new Error(`SMTP error: ${last}`));
        return;
      }
      const next = commands.shift();
      if (next === undefined) {
        socket.end();
        resolve();
        return;
      }
      socket.write(`${next}\r\n`);
    });
  });
}

function threadMessages(subject: string, key: string): string[] {
  const refs: string[] = [];
  const out: string[] = [];
  for (let i = 1; i <= MESSAGE_COUNT; i++) {
    const id = `<issue613-${key}-${i}@test.local>`;
    const headers = [
      'From: sender@example.local',
      `To: ${ALICE}`,
      `Subject: ${i === 1 ? subject : `Re: ${subject}`}`,
      `Date: ${new Date().toUTCString()}`,
      `Message-ID: ${id}`,
    ];
    if (refs.length > 0) {
      headers.push(`In-Reply-To: ${refs[refs.length - 1]}`, `References: ${refs.join(' ')}`);
    }
    refs.push(id);
    out.push(`${headers.join('\r\n')}\r\n\r\nMessage number ${i} of ${subject}.`);
  }
  return out;
}

interface Seeded {
  subject: string;
  threadId: string;
  ids: string[];
}

/** Subject, expanded message positions and the last message's offset. */
function readerState(page: Page, thread: Seeded) {
  return page.evaluate((ids) => {
    const container = document.querySelector<HTMLElement>('.thread-frame .scroll');
    if (!container) return null;
    const boxes = [...container.querySelectorAll<HTMLElement>('[data-email-id]')];
    const last = boxes.find((b) => b.dataset.emailId === ids[ids.length - 1]);
    if (!last) return null;
    return {
      subject: container.querySelector('h1')?.textContent?.trim(),
      expanded: boxes
        .filter((b) => b.querySelector('article.message.expanded'))
        .map((b) => ids.indexOf(b.dataset.emailId!) + 1),
      lastAtTop:
        Math.abs(last.getBoundingClientRect().top - container.getBoundingClientRect().top) <= 2,
    };
  }, thread.ids);
}

async function expectOpenedFresh(page: Page, thread: Seeded): Promise<void> {
  const want = { subject: thread.subject, expanded: [MESSAGE_COUNT], lastAtTop: true };
  await expect.poll(() => readerState(page, thread), { timeout: 10_000 }).toEqual(want);
  // Still so after late layout has settled.
  await page.waitForTimeout(1000);
  expect(await readerState(page, thread)).toEqual(want);
}

test.describe('thread to thread (issue #613)', () => {
  test.skip(!SMTP_ADDR, 'SMTP_ADDR not set -- run against scripts/dev-instance.sh');

  test('Next, Previous and browser history open a thread like the list does', async ({
    page,
    request,
  }) => {
    await login(page);
    await clearMailbox(page, request);
    const stamp = Date.now();
    // Oldest first; the Inbox lists newest first: C, B, A.
    const subjects = ['A', 'B', 'C'].map((k) => `Switch ${k} ${stamp}`);
    for (const [i, subject] of subjects.entries()) {
      await sendSmtp(SMTP_ADDR!, threadMessages(subject, `${stamp}-${i}`));
      // The list sorts by receivedAt (second resolution); keep the order stable.
      await page.waitForTimeout(1100);
    }

    const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
    const using = ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'];
    type Row = { id: string; threadId: string; subject: string; messageId: string[] };
    let rows: Row[] = [];
    await expect
      .poll(
        async () => {
          const body = await jmapCall(request, apiUrl, cookieHeader, using, [
            ['Email/query', { accountId: mailAccountId, limit: 100 }, 'q'],
            [
              'Email/get',
              {
                accountId: mailAccountId,
                '#ids': { resultOf: 'q', name: 'Email/query', path: '/ids' },
                properties: ['id', 'threadId', 'subject', 'messageId'],
              },
              'g',
            ],
          ]);
          rows = (body.methodResponses as [string, { list: Row[] }, string][])[1]![1].list;
          return rows.length;
        },
        { timeout: 20_000, message: 'not all messages arrived' },
      )
      .toBe(subjects.length * MESSAGE_COUNT);

    const position = (r: Row): number => Number(/-(\d+)@/.exec(r.messageId[0]!)![1]);
    const [a, b, c] = subjects.map((subject): Seeded => {
      const members = rows
        .filter((r) => r.subject.endsWith(subject))
        .sort((x, y) => position(x) - position(y));
      return { subject, threadId: members[0]!.threadId, ids: members.map((r) => r.id) };
    }) as [Seeded, Seeded, Seeded];

    const update: Record<string, unknown> = {};
    for (const t of [a, b, c]) {
      for (const id of t.ids.slice(0, -1)) update[id] = { 'keywords/$seen': true };
    }
    await jmapCall(request, apiUrl, cookieHeader, using, [
      ['Email/set', { accountId: mailAccountId, update }, 's'],
    ]);

    await page.reload();
    await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
    await expect(page.locator('.thread-list .thread-row')).toHaveCount(3, { timeout: 15_000 });

    await page
      .locator('.thread-list .thread-row', { hasText: b.subject })
      .locator('.row-activate')
      .click();
    await expectOpenedFresh(page, b);

    await page.getByRole('button', { name: 'Next unread thread' }).click();
    await expectOpenedFresh(page, a);
    if (SCREENSHOT) await page.screenshot({ path: SCREENSHOT });

    // B has been read by now, so the previous unread thread is C.
    await page.getByRole('button', { name: 'Previous unread thread' }).click();
    await expectOpenedFresh(page, c);

    // A history entry of its own for B, then Back to C and Forward to B.
    await page.evaluate((tid) => {
      window.location.hash = `#/mail/thread/${encodeURIComponent(tid)}`;
    }, b.threadId);
    await expectOpenedFresh(page, b);
    await page.goBack();
    await expectOpenedFresh(page, c);
    await page.goForward();
    await expectOpenedFresh(page, b);
  });
});
