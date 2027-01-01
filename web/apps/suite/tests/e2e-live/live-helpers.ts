/**
 * Shared helpers for e2e-live specs (re #202): specs that need a real
 * herold backend (scripts/dev-instance.sh) instead of page.route() mocks.
 * See playwright.live.config.ts for how to run these.
 */

import { readFileSync } from 'node:fs';
import { expect, type Page, type APIRequestContext } from '@playwright/test';

export const ALICE = 'alice@example.local';
export const ALICE_PASSWORD = 'testpass123...';
/** Used by the OIDC specs, so their requests do not share alice's
 *  per-principal rate limit with the rest of the suite. All seeded
 *  principals have the same password. */
export const FILIP = 'filip@example.local';

export async function login(page: Page, email: string = ALICE): Promise<void> {
  // The password form's own address, which also holds on an instance that
  // redirects the sign-in page to an OIDC provider.
  await page.goto('/?signin=password#/mail');
  await page.locator('#email').fill(email);
  await page.locator('#password').fill(ALICE_PASSWORD);
  await page.locator('.submit-btn').click();
  // Wait for the authenticated shell (compose button) rather than for rows
  // -- the inbox may be empty right after login (fresh account, or a prior
  // test's cleanup).
  await page.locator('button.compose').first().waitFor({ timeout: 15_000 });
}

/**
 * Fetch the current JMAP session + a cookie header usable for direct API
 * calls alongside the page's own authenticated requests (used to seed/clear
 * data out-of-band, simulating another client/device touching the account).
 */
export async function jmapSession(
  page: Page,
  request: APIRequestContext,
): Promise<{
  cookieHeader: string;
  mailAccountId: string;
  contactsAccountId: string;
  apiUrl: string;
}> {
  const cookies = await page.context().cookies();
  const cookieHeader = cookies.map((c) => `${c.name}=${c.value}`).join('; ');
  const base = new URL(page.url()).origin;
  const resp = await request.get(`${base}/.well-known/jmap`, {
    headers: { cookie: cookieHeader },
  });
  const session = await resp.json();
  return {
    cookieHeader,
    mailAccountId: session.primaryAccounts['urn:ietf:params:jmap:mail'],
    contactsAccountId: session.primaryAccounts['urn:ietf:params:jmap:contacts'],
    apiUrl: session.apiUrl,
  };
}

export async function jmapCall(
  request: APIRequestContext,
  apiUrl: string,
  cookieHeader: string,
  using: string[],
  methodCalls: unknown[],
): Promise<Record<string, unknown>> {
  const resp = await request.post(apiUrl, {
    headers: { cookie: cookieHeader, 'content-type': 'application/json' },
    data: { using, methodCalls },
  });
  return resp.json();
}

/** Destroy every Email in the account so each test starts from an empty
 *  mailbox regardless of what earlier tests (or manual seeding) left behind. */
export async function clearMailbox(page: Page, request: APIRequestContext): Promise<void> {
  const { cookieHeader, mailAccountId, apiUrl } = await jmapSession(page, request);
  const queryBody = await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
    [['Email/query', { accountId: mailAccountId, filter: null, limit: 1000 }, 'q']],
  );
  const responses = queryBody.methodResponses as [string, { ids: string[] }, string][];
  const ids = responses[0]![1].ids;
  if (ids.length === 0) return;
  await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
    [['Email/set', { accountId: mailAccountId, destroy: ids }, 'd']],
  );
}

/** Destroy every Contact in the account so each test starts from an empty
 *  address book regardless of what earlier tests left behind. */
export async function clearContacts(page: Page, request: APIRequestContext): Promise<void> {
  const { cookieHeader, contactsAccountId, apiUrl } = await jmapSession(page, request);
  const queryBody = await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:contacts'],
    [['Contact/query', { accountId: contactsAccountId, limit: 1000 }, 'q']],
  );
  const responses = queryBody.methodResponses as [string, { ids: string[] }, string][];
  const ids = responses[0]![1].ids;
  if (ids.length === 0) return;
  await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:contacts'],
    [['Contact/set', { accountId: contactsAccountId, destroy: ids }, 'd']],
  );
}

/** Create N deterministic contacts, in order, via JMAP `Contact/set`. */
export async function seedContacts(
  page: Page,
  request: APIRequestContext,
  names: string[],
): Promise<void> {
  const { cookieHeader, contactsAccountId, apiUrl } = await jmapSession(page, request);
  const create: Record<string, unknown> = {};
  names.forEach((name, i) => {
    create[`c${i}`] = { name: { full: name } };
  });
  await jmapCall(
    request,
    apiUrl,
    cookieHeader,
    ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:contacts'],
    [['Contact/set', { accountId: contactsAccountId, create }, 'c']],
  );
}

export function bulkCountText(page: Page) {
  return page.locator('.bulk-count');
}

/**
 * Sum of every visible category-tab badge's count.
 *
 * Reads via `page.evaluate()` rather than the Locator API
 * (`allTextContents()` goes through Playwright's own actionability/
 * auto-wait machinery, which resolves through Chromium's CDP DOM domain).
 * Under CPU load (re #498), a `.tab-badge`/`.count` node the app has
 * ALREADY updated or removed -- confirmed via an in-page MutationObserver
 * firing within ~100ms of the underlying JMAP round trip -- can still read
 * stale through `Locator.count()`/`.textContent()`/`.allTextContents()` for
 * the remainder of an `expect.poll` budget: those methods' mutation
 * bookkeeping can lag arbitrarily far behind the live document when the
 * renderer's main thread is saturated. `page.evaluate()` runs synchronous
 * JS directly against the current document, so it does not inherit that
 * lag.
 */
export async function tabBadgeSum(page: Page): Promise<number> {
  return page.evaluate(() => {
    const nodes = document.querySelectorAll('.tab-strip .tab .tab-badge');
    let sum = 0;
    for (const n of nodes) sum += Number((n.textContent ?? '').trim()) || 0;
    return sum;
  });
}

/** The sidebar Inbox row's unread badge, or 0 when no badge is shown (the
 *  app renders no `.count` span at all when unreadThreads is 0). See
 *  `tabBadgeSum` for why this reads the live DOM via `page.evaluate()`
 *  instead of the Locator API. */
export async function sidebarInboxCount(page: Page): Promise<number> {
  return page.evaluate(() => {
    const li = document.querySelector('.mailbox-list > li');
    const badge = li?.querySelector('.count');
    if (!badge) return 0;
    return Number((badge.textContent ?? '').trim()) || 0;
  });
}

/**
 * Find Email ids by an `Email/query` `subject` filter, retrying until at
 * least one match shows up. `subject` (like every other text-bearing
 * predicate) is routed through the server's FTS index
 * (`internal/protojmap/mail/email/query.go`'s `gatherCandidatesRaw`),
 * which indexes asynchronously after a message lands via SMTP -- a message
 * already rendered in the SPA's own (non-filtered, non-FTS) folder list can
 * still miss a `subject:` query issued moments later. Poll instead of
 * querying once so a live spec doesn't flake on that indexing race.
 */
export async function findEmailIdsBySubject(
  request: APIRequestContext,
  apiUrl: string,
  cookieHeader: string,
  mailAccountId: string,
  subject: string,
): Promise<string[]> {
  let ids: string[] = [];
  await expect
    .poll(
      async () => {
        const body = await jmapCall(
          request,
          apiUrl,
          cookieHeader,
          ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
          [['Email/query', { accountId: mailAccountId, filter: { subject } }, 'q']],
        );
        ids = (body.methodResponses as [string, { ids: string[] }, string][])[0]![1].ids;
        return ids.length;
      },
      { timeout: 10_000, message: `Email/query subject:"${subject}" never returned a match` },
    )
    .toBeGreaterThan(0);
  return ids;
}

/** The report of the instance's fake identity provider. */
function idpReport(stateDir: string): Record<string, string> {
  return Object.fromEntries(
    readFileSync(`${stateDir}/fakeidp.report`, 'utf8')
      .split('\n')
      .filter((l) => l.includes('='))
      .map((l) => [l.slice(0, l.indexOf('=')), l.slice(l.indexOf('=') + 1)]),
  );
}

/** Tokens of the fake identity provider, by its consent flow. */
export async function idpTokens(
  page: Page,
  stateDir: string,
): Promise<{ access_token: string; refresh_token: string; token_endpoint: string }> {
  const report = idpReport(stateDir);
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
  return { ...(await res.json()), token_endpoint: report.token_url! };
}

/** The address that revokes every grant of the fake identity provider. */
export function idpRevokeUrl(stateDir: string): string {
  return idpReport(stateDir).token_url!.replace(/\/token$/, '/_revoke');
}
