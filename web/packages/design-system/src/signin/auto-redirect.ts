/**
 * Sign-in page redirect to the only OIDC provider (REQ-AUTH-59).
 *
 * With [server.ui] oidc_auto_redirect set and exactly one provider offered,
 * the sign-in page goes straight to that provider. It shows the password
 * form when any of these holds:
 *
 *   - the address is the password form's (?signin=password);
 *   - the page carries a sign-in error (?oidc_error=);
 *   - the TOTP step of a password sign-in is open;
 *   - the session was revoked;
 *   - the user signed out, or the session was revoked, and nobody has
 *     signed in since (the hold: localStorage, so it covers every tab of
 *     the origin and survives reloads and browser restarts);
 *   - this tab started a provider sign-in within ATTEMPT_WINDOW_MS
 *     (loop protection, sessionStorage);
 *   - the browser's storage is unusable, because the two records above
 *     cannot be kept.
 *
 * A click on the provider button works in every one of these states and
 * releases the hold.
 */

/** One provider offered on the sign-in page. */
export interface SignInProvider {
  id: string;
  name: string;
}

/** What the sign-in page needs to know about external providers. */
export interface SignInOptions {
  providers: SignInProvider[];
  /** [server.ui] oidc_auto_redirect. */
  autoRedirect: boolean;
}

const HOLD_KEY = 'herold.suite.oidc.autoRedirectHold';
const ATTEMPT_KEY = 'herold.suite.oidc.autoRedirectAttempt';

/** A provider sign-in started this recently suppresses the next redirect. */
export const ATTEMPT_WINDOW_MS = 60_000;

/** The password form appears at the latest this long after the page loads. */
export const DECIDE_DEADLINE_MS = 4_000;

/** Fallback to the form when the navigation to the provider does not happen. */
export const NAVIGATE_STALL_MS = 10_000;

const PASSWORD_PARAM = 'signin';
const PASSWORD_VALUE = 'password';

type Loc = Pick<Location, 'pathname' | 'search' | 'hash'>;

/** True when `search` is that of the password form's address. */
export function isPasswordAddress(search: string): boolean {
  return new URLSearchParams(search).get(PASSWORD_PARAM) === PASSWORD_VALUE;
}

/** The password form's address for the page at `loc`, keeping its hash. */
export function passwordAddress(loc: Loc = window.location): string {
  return `${loc.pathname}?${PASSWORD_PARAM}=${PASSWORD_VALUE}${loc.hash}`;
}

/** Stops automatic redirects until someone signs in (sign-out, revocation). */
export function holdAutoRedirect(): void {
  try {
    window.localStorage.setItem(HOLD_KEY, '1');
  } catch {
    // Unusable storage disables the redirect altogether (storageUsable).
  }
}

export function releaseAutoRedirect(): void {
  try {
    window.localStorage.removeItem(HOLD_KEY);
  } catch {
    // As above.
  }
}

/** Records that this tab is starting a provider sign-in. */
export function noteSignInAttempt(now: number = Date.now()): void {
  try {
    window.sessionStorage.setItem(ATTEMPT_KEY, String(now));
  } catch {
    // As above.
  }
}

/** True when both storages accept writes. */
function storageUsable(): boolean {
  try {
    for (const store of [window.localStorage, window.sessionStorage]) {
      const probe = `${ATTEMPT_KEY}.probe`;
      store.setItem(probe, '1');
      store.removeItem(probe);
    }
    return true;
  } catch {
    return false;
  }
}

/** What the page itself knows, before the provider list is fetched. */
export interface RedirectContext {
  search: string;
  signInError: string | null;
  needsStepUp: boolean;
  forcedReason: 'expired' | 'revoked' | null | undefined;
}

export type RedirectBlocker =
  | 'password-address'
  | 'sign-in-error'
  | 'step-up'
  | 'revoked'
  | 'no-storage'
  | 'signed-out'
  | 'recent-attempt';

/**
 * Why the page must not redirect by itself, or null when it may. An
 * expired session is not a reason.
 */
export function redirectBlocker(ctx: RedirectContext, now: number = Date.now()): RedirectBlocker | null {
  if (isPasswordAddress(ctx.search)) return 'password-address';
  if (ctx.signInError !== null) return 'sign-in-error';
  if (ctx.needsStepUp) return 'step-up';
  if (ctx.forcedReason === 'revoked') return 'revoked';
  if (!storageUsable()) return 'no-storage';
  if (window.localStorage.getItem(HOLD_KEY) !== null) return 'signed-out';
  const last = Number(window.sessionStorage.getItem(ATTEMPT_KEY) ?? Number.NaN);
  if (Math.abs(now - last) < ATTEMPT_WINDOW_MS) return 'recent-attempt';
  return null;
}

/** The provider to redirect to: the option is on and there is exactly one. */
export function autoRedirectProvider(options: SignInOptions): SignInProvider | null {
  if (!options.autoRedirect || options.providers.length !== 1) return null;
  return options.providers[0] ?? null;
}

/**
 * Asks the server about the cookie the browser holds, before leaving for
 * the provider: 'revoked' for a session signed out from another device,
 * 'active' when the session works after all, 'none' otherwise. The request
 * bypasses the REST client so a 401 does not re-enter the auth state.
 */
export async function probeSession(): Promise<'revoked' | 'active' | 'none'> {
  try {
    const res = await fetch('/api/v1/auth/me', {
      credentials: 'include',
      headers: { Accept: 'application/json' },
    });
    if (res.ok) return 'active';
    const body = (await res.json()) as { type?: string };
    return body.type?.endsWith('/session_revoked') ? 'revoked' : 'none';
  } catch {
    return 'none';
  }
}

/**
 * Called when a session is established: releases the hold and drops the
 * password form's parameter from the address, so a bookmark or a later
 * reload of the tab is an ordinary Suite address.
 */
export function noteSignedIn(): void {
  releaseAutoRedirect();
  const loc = window.location;
  if (!isPasswordAddress(loc.search)) return;
  const params = new URLSearchParams(loc.search);
  params.delete(PASSWORD_PARAM);
  const qs = params.toString();
  window.history.replaceState(window.history.state, '', loc.pathname + (qs ? `?${qs}` : '') + loc.hash);
}

/** Resolves once the document is visible; a background tab waits. */
export function whenVisible(doc: Document = document): Promise<void> {
  if (doc.visibilityState !== 'hidden') return Promise.resolve();
  return new Promise((resolve) => {
    const onChange = (): void => {
      if (doc.visibilityState === 'hidden') return;
      doc.removeEventListener('visibilitychange', onChange);
      resolve();
    };
    doc.addEventListener('visibilitychange', onChange);
  });
}

/** Sign-in failure reasons the callback reports via ?oidc_error=. */
const SIGN_IN_ERRORS = new Set(['not_linked', 'expired', 'browser_mismatch', 'cancelled', 'failed']);

/** i18n key for a sign-in failure reason; unknown reasons map to 'failed'. */
export function signInErrorKey(reason: string): string {
  return `login.oidc.error.${SIGN_IN_ERRORS.has(reason) ? reason : 'failed'}`;
}

/**
 * Reads and removes ?oidc_error= from the page URL so a reload does not
 * show the message again. Returns the reason, or null when absent.
 */
export function takeSignInError(loc: Location = window.location, hist: History = window.history): string | null {
  const params = new URLSearchParams(loc.search);
  const reason = params.get('oidc_error');
  if (reason === null) return null;
  params.delete('oidc_error');
  const qs = params.toString();
  hist.replaceState(hist.state, '', loc.pathname + (qs ? `?${qs}` : '') + loc.hash);
  return reason;
}

/** What the sign-in page does while it decides about the redirect. */
export interface RedirectPage {
  /** 'deciding' and 'redirecting' hide the form. */
  phase(): 'deciding' | 'redirecting' | 'form';
  blocked(): boolean;
  /** Shows the form; must call stop() of the runner. */
  showForm(): void;
  /** The session was revoked from elsewhere. */
  revoked(): void;
  /** The session works after all. */
  resume(): void;
  redirecting(provider: SignInProvider): void;
  /** Starts the sign-in and returns the provider URL. */
  begin(providerId: string): Promise<string>;
  failed(err: unknown): void;
}

/**
 * The automatic redirect of a sign-in page that starts in the 'deciding'
 * phase (REQ-AUTH-59).
 */
export function autoRedirectRunner(page: RedirectPage): {
  run(options: Promise<SignInOptions>): Promise<void>;
  stop(): void;
} {
  // Bounds the time the form stays hidden.
  let timer: ReturnType<typeof setTimeout> | undefined;
  const stop = (): void => clearTimeout(timer);

  async function run(options: Promise<SignInOptions>): Promise<void> {
    // A background tab waits until it is looked at: several tabs expiring
    // together would overwrite each other's pending provider flow.
    await whenVisible();
    if (page.phase() !== 'deciding') return;
    timer = setTimeout(() => page.showForm(), DECIDE_DEADLINE_MS);
    const provider = autoRedirectProvider(await options);
    if (page.phase() !== 'deciding') return;
    if (provider === null || page.blocked()) return page.showForm();
    const session = await probeSession();
    if (page.phase() !== 'deciding') return;
    if (session === 'revoked') {
      holdAutoRedirect();
      return page.revoked();
    }
    noteSignInAttempt();
    if (session === 'active') {
      stop();
      page.resume();
      return;
    }
    page.redirecting(provider);
    try {
      const url = await page.begin(provider.id);
      if (page.phase() !== 'redirecting') return;
      window.location.assign(url);
      stop();
      timer = setTimeout(() => page.showForm(), NAVIGATE_STALL_MS);
    } catch (err) {
      if (page.phase() !== 'redirecting') return;
      page.failed(err);
    }
  }

  return { run, stop };
}
