/**
 * Google Calendar target for the invitation card (#574).
 *
 * The server owns the per-user Google grant: this module reads its status,
 * starts the consent flow, and asks the server to push an invitation part
 * to the user's Google calendar.
 */

import { get, post, ApiError } from '../api/client';
import { auth } from '../auth/auth.svelte';

export type GoogleGrantState =
  /** Not yet known (grants request in flight). */
  | 'unknown'
  /** The server has no Google OAuth client configured; the target is hidden. */
  | 'unavailable'
  /** No grant, or the grant needs re-consent. */
  | 'needs-consent'
  | 'active';

interface CalendarGrant {
  provider: string;
  status: 'active' | 'needs-consent';
  connected_at?: string;
}

/** REST path of the signed-in principal's calendar grants; null when signed out. */
export function grantsBase(): string | null {
  const pid = auth.principalId;
  return pid ? `/api/v1/principals/${encodeURIComponent(pid)}/calendar-grants` : null;
}

/**
 * Reads the Google grant state. A 404 / 503 means Google is not configured;
 * any other failure also hides the target so the card stays usable.
 */
export async function loadGoogleGrantState(): Promise<GoogleGrantState> {
  const b = grantsBase();
  if (!b) return 'unavailable';
  try {
    const grants = await get<CalendarGrant[]>(b);
    const g = (grants ?? []).find((x) => x.provider === 'google');
    if (!g) return 'needs-consent';
    return g.status === 'active' ? 'active' : 'needs-consent';
  } catch {
    return 'unavailable';
  }
}

/** Thrown by rsvpToGoogle when the grant needs re-consent (409 needs_consent). */
export class NeedsConsentError extends Error {}

/** Thrown by rsvpToGoogle on 503 calendar_not_configured: the target is not usable. */
export class NotConfiguredError extends Error {}

/** The owner status the server writes to the Google copy; `declined` deletes it. */
export type GoogleResponseStatus = 'accepted' | 'tentative' | 'declined';

/**
 * Carries the user's RSVP to the Google calendar: accepted / tentative create
 * or update the Google copy with that owner status, declined deletes a linked
 * copy. Returns the remote event id ('' for declined).
 */
export async function rsvpToGoogle(
  emailId: string,
  partId: string,
  responseStatus: GoogleResponseStatus,
): Promise<string> {
  const b = grantsBase();
  if (!b) throw new Error('not signed in');
  try {
    const res = await post<{ remote_event_id?: string }>(`${b}/google/events`, {
      email_id: emailId,
      part_id: partId,
      response_status: responseStatus,
    });
    return res?.remote_event_id ?? '';
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) throw new NeedsConsentError(err.message);
    if (err instanceof ApiError && err.status === 503) throw new NotConfiguredError(err.message);
    throw err;
  }
}

/**
 * Starts the consent flow and navigates to Google to grant access. The
 * current route is passed as return_url so the callback lands the user back
 * on the invitation.
 */
export async function connectGoogle(): Promise<void> {
  const b = grantsBase();
  if (!b) throw new Error('not signed in');
  const l = window.location;
  let res: { redirect_url: string };
  try {
    res = await post<{ redirect_url: string }>(`${b}/google/begin`, {
      return_url: l.pathname + l.search + l.hash,
    });
  } catch (err) {
    if (err instanceof ApiError && err.status === 503) throw new NotConfiguredError(err.message);
    throw err;
  }
  window.location.href = res.redirect_url;
}
