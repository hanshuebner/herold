/**
 * The repair behind each entry of the refused sign-in notice (re #602): the
 * OAuth consent flow where herold has one, otherwise the settings form that
 * takes the new password or refresh token. The same settings views back the
 * `/settings/external-accounts/<kind>/<id>` route.
 */

import { startOAuth, type OAuthProvider } from '../api/identity-submission';
import { ApiError, post } from '../api/client';
import { submissionStore } from '../identities/identity-submission.svelte';
import { connectGoogle } from '../invite/google';
import { jmap, strict } from '../jmap/client';
import { imapImportStore } from '../jmap/imap-import-store.svelte';
import { Capability } from '../jmap/types';
import type { IMAPImportAccount, IMAPImportGetResponse } from '../jmap/imap-import';
import { mail } from '../mail/store.svelte';
import { router } from '../router/router.svelte';
import type { ExternalAccount } from './external-accounts.svelte';

/**
 * Set while a calendar consent started from the notice is under way, so the
 * outcome the callback appends to the route is reported once.
 */
export const CALENDAR_REPAIR_KEY = 'herold_repair_calendar';

/** Query parameter that makes a settings view bring the repair to hand. */
export const REPAIR_PARAM = 'repair';

/** Query parameter with the outcome of an IMAP import consent. */
export const IMAP_OUTCOME_PARAM = 'imap_oauth';

export type RepairAction = 'reconnect' | 'password';

export function repairAction(account: ExternalAccount): RepairAction {
  return account.auth === 'password' ? 'password' : 'reconnect';
}

/**
 * The settings view of an identity's sign-in: the identity editor, or the
 * page of the sub-account for a separated identity (re #636).
 */
function editorPath(
  account: ExternalAccount,
  identityId: string,
  kind: 'smtp' | 'imap' | 'imap-form',
): string {
  const view = account.sub_account
    ? `/settings/accounts/${encodeURIComponent(account.sub_account.id)}`
    : `/settings/identities/${encodeURIComponent(identityId)}`;
  return `${view}?${REPAIR_PARAM}=${kind}`;
}

/**
 * The IMAP import with this id, with the editor's cached view of it refetched:
 * it may predate the import or its last change. Null when there is none.
 */
async function findImport(account: ExternalAccount): Promise<IMAPImportAccount | null> {
  const accountId = account.sub_account?.id ?? mail.mailAccountId;
  if (!accountId) throw new Error('no mail account');
  const { responses } = await jmap.batch((b) => {
    b.call('IMAPImport/get', { accountId }, [Capability.HeroldIMAPImport]);
  });
  strict(responses);
  const result = responses[0]?.[1] as IMAPImportGetResponse | undefined;
  const found = result?.list?.find((a) => a.id === account.id);
  if (!found) return null;
  await imapImportStore.forIdentity(found.identityId, accountId).refresh();
  return found;
}

/**
 * The settings location that holds the repair of `account`, with the data of
 * that view refetched. Null when the account no longer exists.
 */
export async function settingsPathFor(account: ExternalAccount): Promise<string | null> {
  switch (account.kind) {
    case 'calendar':
      return `/settings/calendar?${REPAIR_PARAM}=calendar`;
    case 'smtp':
      await submissionStore.forIdentity(account.id).refresh();
      return editorPath(account, account.id, 'smtp');
    case 'imap': {
      const found = await findImport(account);
      return found ? editorPath(account, found.identityId, 'imap') : null;
    }
  }
}

/** The current location without the parameters a repair adds to it. */
function returnLocation(): string {
  const l = window.location;
  const [path, query] = l.hash.split('?');
  const kept = (query ?? '')
    .split('&')
    .filter(
      (p) => p && !p.startsWith(`${REPAIR_PARAM}=`) && !p.startsWith(`${IMAP_OUTCOME_PARAM}=`),
    );
  const hash = kept.length ? `${path}?${kept.join('&')}` : path;
  return l.pathname + l.search + hash;
}

/**
 * Starts the consent flow of an IMAP import, which leaves the page. Returns
 * false when the server has no consent client for the import.
 */
export async function startImportConsent(importId: string): Promise<boolean> {
  try {
    const res = await post<{ auth_url: string }>(
      `/api/v1/me/imap-imports/${encodeURIComponent(importId)}/oauth/start`,
      { return_url: returnLocation() },
    );
    window.location.assign(res.auth_url);
    return true;
  } catch (err) {
    if (
      err instanceof ApiError &&
      err.status === 409 &&
      String(err.detail?.type ?? '').endsWith('imap_oauth_consent_unavailable')
    ) {
      return false;
    }
    throw err;
  }
}

export async function repair(account: ExternalAccount): Promise<void> {
  switch (account.kind) {
    case 'calendar':
      sessionStorage.setItem(CALENDAR_REPAIR_KEY, '1');
      await connectGoogle();
      return;
    case 'smtp':
      if (account.auth === 'oauth' && account.provider) {
        await startOAuth(account.id, account.provider as OAuthProvider, { announce: false });
        return;
      }
      break;
    case 'imap': {
      const found = await findImport(account);
      if (!found) throw new Error(`IMAP import ${account.id} not found`);
      let refused = false;
      if (account.auth === 'oauth' && found.oauthConsentAvailable) {
        if (await startImportConsent(account.id)) return;
        // The server has no consent client after all: the form is the repair.
        refused = true;
      }
      router.navigate(editorPath(account, found.identityId, refused ? 'imap-form' : 'imap'));
      return;
    }
  }
  const path = await settingsPathFor(account);
  if (path) router.navigate(path);
}
