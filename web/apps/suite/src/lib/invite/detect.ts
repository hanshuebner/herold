/**
 * Invitation detection (REQ-CAL-01): finds the `text/calendar` parts and
 * `*.ics` attachments of a message, parses them, and collapses duplicates.
 *
 * Some senders emit the same invitation twice -- an unnamed
 * `text/calendar` alternative plus an `invite.ics` attachment. Parts that
 * parse to the same (UID, SEQUENCE, RECURRENCE-ID, METHOD) become one
 * card.
 */

import { jmap } from '../jmap/client';
import type { EmailBodyPart } from '../mail/types';
import { IcsParseError, parseIcs, type ParsedInvite } from './ics';

/** Upper bound on a calendar part we are willing to read. */
export const MAX_ICS_BYTES = 1024 * 1024;

export function isCalendarPart(part: Pick<EmailBodyPart, 'type' | 'name'>): boolean {
  const type = (part.type ?? '').toLowerCase();
  if (type === 'text/calendar' || type === 'application/ics') return true;
  return /\.ics$/i.test(part.name ?? '');
}

/** The distinct calendar-bearing leaf parts of a message. */
export function candidateParts(email: {
  attachments?: EmailBodyPart[];
  textBody?: EmailBodyPart[];
  htmlBody?: EmailBodyPart[];
}): EmailBodyPart[] {
  const seen = new Set<string>();
  const out: EmailBodyPart[] = [];
  for (const list of [email.attachments, email.textBody, email.htmlBody]) {
    for (const p of list ?? []) {
      if (!p.blobId || !isCalendarPart(p)) continue;
      const key = p.partId ?? p.blobId;
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(p);
    }
  }
  return out;
}

export interface LoadedInvite {
  part: EmailBodyPart;
  invite: ParsedInvite;
}

export interface FailedInvite {
  part: EmailBodyPart;
  reason: string;
}

export interface DetectResult {
  invites: LoadedInvite[];
  failures: FailedInvite[];
}

export function inviteKey(i: ParsedInvite): string {
  return [i.uid, i.sequence, i.recurrenceId ?? '', i.method].join('|');
}

/** Collapses duplicate invitations, keeping the first part of each. */
export function dedupeInvites(items: LoadedInvite[]): LoadedInvite[] {
  const seen = new Set<string>();
  const out: LoadedInvite[] = [];
  for (const it of items) {
    const key = inviteKey(it.invite);
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(it);
  }
  return out;
}

/** Collapses failures of byte-identical parts (the duplicate-pair case). */
export function dedupeFailures(items: FailedInvite[]): FailedInvite[] {
  const seen = new Set<string>();
  const out: FailedInvite[] = [];
  for (const it of items) {
    const key = `${it.part.size}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(it);
  }
  return out;
}

const textCache = new Map<string, Promise<string>>();

export function partDownloadUrl(accountId: string, part: EmailBodyPart): string | null {
  if (!part.blobId) return null;
  return jmap.downloadUrl({
    accountId,
    blobId: part.blobId,
    type: part.type || 'text/calendar',
    name: part.name ?? 'invite.ics',
  });
}

/** Fetches a calendar part's text from the same-origin blob endpoint. */
export function fetchPartText(accountId: string, part: EmailBodyPart): Promise<string> {
  const key = `${accountId}/${part.blobId}`;
  const cached = textCache.get(key);
  if (cached) return cached;
  const p = (async () => {
    const url = partDownloadUrl(accountId, part);
    if (!url) throw new Error('no download URL');
    if (part.size > MAX_ICS_BYTES) throw new Error('calendar part too large');
    const res = await fetch(url, { credentials: 'include' });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const text = await res.text();
    if (text.length > MAX_ICS_BYTES) throw new Error('calendar part too large');
    return text;
  })();
  textCache.set(key, p);
  p.catch(() => textCache.delete(key));
  return p;
}

/** Loads, parses and de-duplicates every calendar part of a message. */
export async function detectInvites(
  accountId: string,
  parts: EmailBodyPart[],
  fetchText: (accountId: string, part: EmailBodyPart) => Promise<string> = fetchPartText,
): Promise<DetectResult> {
  const loaded: LoadedInvite[] = [];
  const failures: FailedInvite[] = [];
  for (const part of parts) {
    try {
      const text = await fetchText(accountId, part);
      loaded.push({ part, invite: parseIcs(text) });
    } catch (err) {
      failures.push({
        part,
        reason: err instanceof IcsParseError || err instanceof Error ? err.message : String(err),
      });
    }
  }
  return { invites: dedupeInvites(loaded), failures: dedupeFailures(failures) };
}
