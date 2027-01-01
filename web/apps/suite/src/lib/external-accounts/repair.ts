/**
 * The repair behind each entry of the refused sign-in notice (re #602): the
 * OAuth consent flow where herold has one, otherwise the settings form that
 * takes the new password or refresh token.
 */

import { startOAuth, type OAuthProvider } from '../api/identity-submission';
import { submissionStore } from '../identities/identity-submission.svelte';
import { connectGoogle } from '../invite/google';
import { jmap, strict } from '../jmap/client';
import { imapImportStore } from '../jmap/imap-import-store.svelte';
import { Capability } from '../jmap/types';
import type { IMAPImportGetResponse } from '../jmap/imap-import';
import { mail } from '../mail/store.svelte';
import { router } from '../router/router.svelte';
import type { ExternalAccount } from './external-accounts.svelte';

/**
 * Set while a calendar consent started from the notice is under way, so the
 * outcome the callback appends to the route is reported once.
 */
export const CALENDAR_REPAIR_KEY = 'herold_repair_calendar';

/** Query parameter that makes the identity editor open the credential field. */
export const REPAIR_PARAM = 'repair';

export type RepairAction = 'reconnect' | 'password' | 'token';

export function repairAction(account: ExternalAccount): RepairAction {
  if (account.auth === 'password') return 'password';
  // herold has no consent flow for an IMAP import.
  return account.kind === 'imap' ? 'token' : 'reconnect';
}

function editorPath(identityId: string, kind: 'smtp' | 'imap'): string {
  return `/settings/identities/${encodeURIComponent(identityId)}?${REPAIR_PARAM}=${kind}`;
}

/**
 * The identity an IMAP import belongs to, with the editor's cached view of
 * the import refetched: it may predate the import or its last change.
 */
async function importIdentity(importId: string): Promise<string> {
  const accountId = mail.mailAccountId;
  if (!accountId) throw new Error('no mail account');
  const { responses } = await jmap.batch((b) => {
    b.call('IMAPImport/get', { accountId }, [Capability.HeroldIMAPImport]);
  });
  strict(responses);
  const result = responses[0]?.[1] as IMAPImportGetResponse | undefined;
  const found = result?.list?.find((a) => a.id === importId);
  if (!found) throw new Error(`IMAP import ${importId} not found`);
  await imapImportStore.forIdentity(found.identityId, accountId).refresh();
  return found.identityId;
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
      await submissionStore.forIdentity(account.id).refresh();
      router.navigate(editorPath(account.id, 'smtp'));
      return;
    case 'imap':
      router.navigate(editorPath(await importIdentity(account.id), 'imap'));
  }
}
