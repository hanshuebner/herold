/**
 * Calendar grant view of the settings (re #595): the connected Google
 * account, its imported calendars, the per-calendar switch and disconnect.
 */

import { get, patch, del, ApiError } from '../api/client';
import { grantsBase } from '../invite/google';

export interface ImportedCalendar {
  /** JMAP Calendar id. */
  id: string;
  name: string;
  color?: string;
  enabled: boolean;
  last_sync_at?: string;
  last_error?: string;
}

export interface CalendarGrantView {
  provider: string;
  status: 'active' | 'needs-consent';
  account_email?: string;
  connected_at?: string;
  last_error?: string;
  calendars?: ImportedCalendar[];
}

export type GoogleGrantView =
  /** The server cannot offer Google; `message` is the server's sentence. */
  | { kind: 'unavailable'; message: string }
  | { kind: 'disconnected' }
  | { kind: 'connected'; grant: CalendarGrantView };

function base(): string {
  const b = grantsBase();
  if (!b) throw new Error('not signed in');
  return b;
}

export async function loadGoogleGrant(): Promise<GoogleGrantView> {
  try {
    const grants = await get<CalendarGrantView[]>(base());
    const grant = (grants ?? []).find((g) => g.provider === 'google');
    return grant ? { kind: 'connected', grant } : { kind: 'disconnected' };
  } catch (err) {
    if (err instanceof ApiError && err.status === 503) {
      return { kind: 'unavailable', message: err.message };
    }
    throw err;
  }
}

export function setCalendarEnabled(id: string, enabled: boolean): Promise<ImportedCalendar> {
  return patch<ImportedCalendar>(`${base()}/google/calendars/${encodeURIComponent(id)}`, {
    enabled,
  });
}

export function disconnectGoogleCalendar(): Promise<void> {
  return del<void>(`${base()}/google`);
}
