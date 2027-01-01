/**
 * A provider sign-in started on the admin sign-in page. The server's callback
 * lands on `/`, the suite, with the return fragment the sign-in asked for, or
 * with `?oidc_error=`. The admin app notes where to go back to; the suite
 * forwards such a landing there before it starts.
 */

/** The return fragment of a sign-in that belongs to the admin app. */
export const ADMIN_SIGNIN_FRAGMENT = '#/admin-signin';

const KEY = 'herold.admin.signin.return';
/** Longer than the server keeps a pending sign-in. */
const MAX_AGE_MS = 10 * 60_000;

/** Notes the admin page a sign-in is to return to. */
export function noteAdminReturn(
  loc: Pick<Location, 'pathname' | 'hash'> = window.location,
  now: number = Date.now(),
): void {
  // The sign-in route itself is no place to return to.
  const hash = loc.hash === '#/login' ? '' : loc.hash;
  try {
    window.sessionStorage.setItem(KEY, JSON.stringify({ path: loc.pathname + hash, at: now }));
  } catch {
    // Without storage the sign-in returns to the admin app's start page.
  }
}

function noted(now: number): string | null {
  try {
    const raw = window.sessionStorage.getItem(KEY);
    if (raw === null) return null;
    const { path, at } = JSON.parse(raw) as { path?: unknown; at?: unknown };
    if (typeof path !== 'string' || typeof at !== 'number' || now - at > MAX_AGE_MS) return null;
    return path.startsWith('/admin/') ? path : null;
  } catch {
    return null;
  }
}

function forget(): void {
  try {
    window.sessionStorage.removeItem(KEY);
  } catch {
    // As above.
  }
}

/**
 * The admin address this suite page load belongs to, or null when it is an
 * ordinary one.
 */
export function adminSignInTarget(
  loc: Pick<Location, 'search' | 'hash'>,
  now: number = Date.now(),
): string | null {
  const path = noted(now);
  const error = new URLSearchParams(loc.search).get('oidc_error');
  if (loc.hash === ADMIN_SIGNIN_FRAGMENT) {
    const target = path ?? '/admin/';
    if (error === null) return target;
    return withError(target, error);
  }
  // A refusal that lost the fragment (expired or foreign flow).
  return error !== null && path !== null ? withError(path, error) : null;
}

function withError(path: string, error: string): string {
  const hash = path.indexOf('#');
  const base = hash < 0 ? path : path.slice(0, hash);
  return `${base}?oidc_error=${encodeURIComponent(error)}${hash < 0 ? '' : path.slice(hash)}`;
}

/** Leaves for the admin app when this load is its sign-in's landing. */
export function forwardAdminSignIn(): boolean {
  const target = adminSignInTarget(window.location);
  if (target === null) return false;
  forget();
  window.location.replace(target);
  return true;
}
