/**
 * The external accounts of the signed-in principal and of its sub-accounts
 * whose sign-in is refused (re #602, re #636): calendar grants, external SMTP
 * submissions and IMAP imports.
 *
 * Loaded from GET /api/v1/me/external-accounts and reloaded whenever the
 * `ExternalAccount` push state moves, and when the EventSource (re)connects,
 * which covers transitions that happened while it was down. A failed load
 * keeps the list as it was: only the server's answer raises or clears the
 * notice.
 */

import { get } from '../api/client';
import { registerAccountResetCallback } from '../auth/auth.svelte';
import { sync } from '../jmap/sync.svelte';

export interface ExternalAccount {
  kind: 'calendar' | 'smtp' | 'imap';
  /** Id of the grant, identity or import of that kind. */
  id: string;
  /** Address or user name to show. */
  account: string;
  auth: 'oauth' | 'password';
  provider?: string;
  state: 'ok' | 'refused';
  since?: string;
  /**
   * The sub-account (separated identity) the account belongs to: its JMAP
   * accountId and canonical address. Absent on the signed-in principal's own
   * accounts.
   */
  sub_account?: { id: string; name: string };
}

class ExternalAccounts {
  refused = $state<ExternalAccount[]>([]);

  /** Orders responses: only the answer to the latest request is applied. */
  #request = 0;

  async load(): Promise<void> {
    const request = ++this.#request;
    try {
      const page = await get<{ items: ExternalAccount[] | null }>(
        '/api/v1/me/external-accounts',
      );
      if (request !== this.#request) return;
      this.refused = (page?.items ?? []).filter((a) => a.state === 'refused');
    } catch (err) {
      console.warn('external accounts: load failed', err);
    }
  }

  reset(): void {
    this.#request += 1;
    this.refused = [];
  }
}

export const externalAccounts = new ExternalAccounts();

sync.on('ExternalAccount', () => void externalAccounts.load());
registerAccountResetCallback(() => externalAccounts.reset());
