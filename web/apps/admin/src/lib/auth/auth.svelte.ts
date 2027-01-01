/**
 * Auth state machine for the admin SPA.
 *
 * States:
 *   idle -> bootstrapping -> ready              (active elevation present)
 *                         -> step_up_pending    (authenticated, no elevation)
 *                         -> unauthenticated    (no valid session)
 *                         -> error              (server unreachable)
 *
 * Bootstrap probes GET /api/v1/auth/me (no elevation required) to confirm
 * session validity and read roles + elevation_expires_at. Based on those values:
 *   - No session (401) -> unauthenticated
 *   - Non-admin role   -> unauthenticated
 *   - Admin role, active elevation -> fetch server/status, then ready
 *   - Admin role, no elevation     -> step_up_pending (REQ-AS-21, re #79)
 *
 * Login posts to POST /api/v1/auth/login (landed by http-api-implementor).
 * The server issues a herold_public_session cookie plus a herold_public_csrf
 * non-HttpOnly cookie (the admin SPA is served on the public listener, re #58);
 * the client reads the CSRF token via document.cookie
 * and sends X-CSRF-Token on every mutating request (see src/lib/api/client.ts).
 *
 * On 401 from any /api/v1/ call (surfaced by client.ts via handleUnauthorized),
 * the SPA transitions to 'unauthenticated' and routes to /login.
 */

import { router } from '../router/router.svelte';
import { t } from '../i18n/i18n.svelte';
import { readAdminCsrfToken } from '../api/client';
import { holdAutoRedirect, noteSignedIn } from '@herold/design-system/signin';
import { parseStepUpMethods, type StepUpMethods } from '@herold/design-system/step-up';

export type AuthStatus =
  | 'idle'
  | 'bootstrapping'
  | 'unauthenticated'
  | 'step_up_pending'
  | 'ready';

export interface Principal {
  id: string;
  email: string;
  scopes: string[];
}

interface ClientlogBlock {
  telemetry_enabled?: boolean;
  livetail_until?: string | null;
}

interface AuthMeResponse {
  principal_id: string;
  email: string;
  scopes: string[];
  /** Role memberships; 'admin' or 'superadmin' grants access to the admin SPA. */
  roles?: string[];
  /** RFC 3339 timestamp when current TOTP elevation expires, or null. */
  elevation_expires_at?: string | null;
  /** How the account can confirm a step-up. */
  step_up_methods?: unknown;
  /**
   * Rolling idle deadline as an RFC 3339 UTC timestamp. The SPA arms a
   * setTimeout against this so the login page appears the moment the idle
   * window closes, without waiting for the next user-initiated API call.
   * Preferred over session_expires_at (re #106).
   */
  session_idle_deadline?: string;
  /**
   * Absolute session deadline as an RFC 3339 UTC timestamp. Used as a fallback
   * when session_idle_deadline is absent (re #106).
   */
  session_expires_at?: string;
}

interface ServerStatusResponse {
  principal_id: string;
  email: string;
  scopes: string[];
  // clientlog block added by task #7's protoadmin extension (REQ-OPS-208/211).
  // Present once the server-side extension ships; absent on older servers.
  clientlog?: ClientlogBlock;
}

interface LoginRequest {
  email: string;
  password: string;
  totp_code?: string;
}

interface LoginResponse {
  principal_id: string;
  scopes: string[];
  roles?: string[];
  elevation_expires_at?: string | null;
}

interface LoginErrorResponse {
  step_up_required?: boolean;
  message?: string;
}

export interface LoginResult {
  ok: boolean;
  stepUpRequired: boolean;
  errorMessage: string | null;
}

/** How long before an elevation deadline the server is asked for it again. */
const REFRESH_LEAD_MS = 5_000;
/** How often, at most, activity is reported to the server. */
const TOUCH_INTERVAL_MS = 60_000;

class Auth {
  status = $state<AuthStatus>('idle');
  principal = $state<Principal | null>(null);
  errorMessage = $state<string | null>(null);
  /**
   * Role memberships for the current principal.
   * 'admin' or 'superadmin' grants access to the admin SPA.
   */
  roles = $state<string[]>([]);
  /** How the account can confirm a step-up, or null when unknown. */
  stepUpMethods = $state<StepUpMethods | null>(null);
  /**
   * When the current TOTP elevation expires, or null when no elevation is
   * active. Updated by updateElevation() after a successful step-up.
   */
  elevationExpiresAt = $state<Date | null>(null);

  /**
   * True once the views are up, until the session ends. They stay mounted
   * through a lapsed elevation (`locked`), so unsaved input survives it.
   */
  entered = $state(false);

  /** The account the kept views belong to. */
  #enteredAs: string | null = null;

  /** The lock of re #106 over views that are kept: hidden and out of reach. */
  get locked(): boolean {
    return this.entered && this.status === 'step_up_pending';
  }

  /** Called when the session ends or passes to another account. */
  #sessionEndCallbacks: Array<() => void> = [];

  onSessionEnd(callback: () => void): void {
    this.#sessionEndCallbacks.push(callback);
  }

  #endSession(): void {
    for (const callback of this.#sessionEndCallbacks) callback();
  }

  /**
   * True when the session still belongs to `account`. The views are rebuilt
   * when it has passed to another one.
   */
  async confirmAccount(account: string | null): Promise<boolean> {
    const me = await this.#fetchMe();
    if (!me) return false;
    const current = String(me.principal_id);
    if (this.entered && current !== this.#enteredAs) {
      await this.#startOver();
      return false;
    }
    return account !== null && current === account;
  }

  /** Refreshes the deadline shortly before it passes. */
  #refreshTimer: ReturnType<typeof setTimeout> | null = null;

  /** When activity last reached the server. */
  #lastTouch = 0;

  /**
   * Handle for the pending elevation-expiry timer. Cleared on logout,
   * handleUnauthorized, and whenever the timer fires or is rescheduled.
   */
  #elevationTimer: ReturnType<typeof setTimeout> | null = null;

  /**
   * Handle for the pending session-expiry timer. Fires when the session idle
   * deadline (or, as a fallback, the hard session deadline) passes, transitioning
   * to 'unauthenticated' and routing to /login (re #106).
   */
  #sessionTimer: ReturnType<typeof setTimeout> | null = null;

  /**
   * The session deadline currently armed in #sessionTimer, or null when no
   * timer is pending. Stored so checkSessionExpiry() can compare the current
   * time against it without re-parsing the server response.
   */
  #sessionDeadline: Date | null = null;

  // clientlog predicates read by the clientlog wrapper in main.ts.
  // Defaults: telemetry enabled, no live-tail. Updated after a successful
  // session probe or login when the server returns the clientlog block.
  clientlogTelemetryEnabled = $state(true);
  clientlogLivetailUntil = $state<number | null>(null);

  /** Parse an RFC 3339 timestamp string into a Date or null. */
  #parseDate(raw: string | null | undefined): Date | null {
    if (!raw) return null;
    const d = new Date(raw);
    return Number.isNaN(d.getTime()) ? null : d;
  }

  /** Parse an RFC 3339 elevation_expires_at into a Date or null. */
  #parseElevation(raw: string | null | undefined): Date | null {
    return this.#parseDate(raw);
  }

  /**
   * Arm a setTimeout that transitions to 'step_up_pending' when the TOTP
   * elevation expires. Idempotent: calling twice cancels the previous timer.
   * A null expiresAt just clears any pending timer.
   *
   * Past expiry timestamps use delay 0 so the signal fires after the current
   * call stack unwinds (not during bootstrap or step-up completion), allowing
   * `status = 'ready'` to land first.
   *
   * The timer fires proactively so the TOTP requestor appears without waiting
   * for the next API call to return 403 step_up_required (re #106).
   */
  #scheduleElevationExpiry(expiresAt: Date | null): void {
    if (this.#elevationTimer !== null) {
      clearTimeout(this.#elevationTimer);
      this.#elevationTimer = null;
    }
    if (this.#refreshTimer !== null) {
      clearTimeout(this.#refreshTimer);
      this.#refreshTimer = null;
    }
    if (expiresAt === null) return;
    const delayMs = Math.max(0, expiresAt.getTime() - Date.now());
    // The server's deadline moves with every elevated request, here or in
    // another tab: ask for it before locking.
    const lead = Math.min(REFRESH_LEAD_MS, delayMs / 2);
    if (lead >= 500) {
      this.#refreshTimer = setTimeout(() => {
        this.#refreshTimer = null;
        void this.#refreshElevation();
      }, delayMs - lead);
    }
    this.#elevationTimer = setTimeout(() => {
      this.#elevationTimer = null;
      if (this.status === 'ready') {
        this.elevationExpiresAt = null;
        this.status = 'step_up_pending';
      }
    }, delayMs);
  }

  /**
   * Proactively check whether the elevation has expired and, if so,
   * transition to 'step_up_pending'. Called from the visibilitychange
   * listener when the tab returns from background after a long idle period
   * (re #106).
   */
  checkElevationExpiry(): void {
    if (this.status !== 'ready') return;
    const exp = this.elevationExpiresAt;
    if (exp !== null && Date.now() >= exp.getTime()) {
      this.#scheduleElevationExpiry(null);
      this.elevationExpiresAt = null;
      this.status = 'step_up_pending';
    }
  }

  async #fetchMe(): Promise<AuthMeResponse | null> {
    try {
      const response = await fetch('/api/v1/auth/me', {
        method: 'GET',
        credentials: 'include',
        headers: { Accept: 'application/json' },
      });
      if (response.status === 401) this.handleUnauthorized();
      return response.status === 200 ? ((await response.json()) as AuthMeResponse) : null;
    } catch {
      return null;
    }
  }

  /** Moves the timers to a deadline the server has pushed back. */
  async #refreshElevation(): Promise<void> {
    const me = await this.#fetchMe();
    if (!me || this.status !== 'ready') return;
    if (String(me.principal_id) !== this.#enteredAs) {
      await this.#startOver();
      return;
    }
    const deadline = this.#parseElevation(me.elevation_expires_at);
    if (deadline && deadline.getTime() > (this.elevationExpiresAt?.getTime() ?? 0)) {
      this.elevationExpiresAt = deadline;
      this.#scheduleElevationExpiry(deadline);
    }
    this.#scheduleSessionExpiry(
      this.#parseDate(me.session_idle_deadline ?? me.session_expires_at),
    );
  }

  /**
   * Somebody is working in the app. Typing and reading send no request, so
   * an elevated one is made now and then, which extends the idle time on the
   * server, and the timers follow the deadline it reports.
   */
  noteActivity(): void {
    if (this.status !== 'ready' || !this.elevationExpiresAt) return;
    const now = Date.now();
    const remaining = this.elevationExpiresAt.getTime() - now;
    if (remaining <= 0) return;
    const interval = Math.min(TOUCH_INTERVAL_MS, Math.max(1_000, remaining / 3));
    if (now - this.#lastTouch < interval) return;
    this.#lastTouch = now;
    void fetch('/api/v1/server/status', {
      method: 'GET',
      credentials: 'include',
      headers: { Accept: 'application/json' },
    })
      .then((response) => (response.ok ? this.#refreshElevation() : undefined))
      .catch(() => {
        // Without the server the deadline stands.
      });
  }

  /** Another account holds the session: drop the kept views. */
  async #startOver(): Promise<void> {
    this.#endSession();
    this.entered = false;
    this.principal = null;
    this.#scheduleElevationExpiry(null);
    this.status = 'idle';
    await this.bootstrap();
  }

  /** While locked, notice that another account has signed in meanwhile. */
  async checkAccount(): Promise<void> {
    if (!this.locked) return;
    const me = await this.#fetchMe();
    if (me && this.locked && String(me.principal_id) !== this.#enteredAs) {
      await this.#startOver();
    }
  }

  /**
   * Arm a setTimeout that calls handleUnauthorized() when the session idle
   * deadline passes, transitioning the SPA to 'unauthenticated' and routing
   * to /login without waiting for the next user-initiated API call (re #106).
   * Idempotent: calling twice cancels the previous timer.
   * A null deadline just clears any pending timer (used on logout and 401).
   *
   * Past deadlines use delay 0 so the signal fires after the current call
   * stack unwinds.
   */
  #scheduleSessionExpiry(deadline: Date | null): void {
    if (this.#sessionTimer !== null) {
      clearTimeout(this.#sessionTimer);
      this.#sessionTimer = null;
    }
    this.#sessionDeadline = deadline;
    if (deadline === null) return;
    const delayMs = Math.max(0, deadline.getTime() - Date.now());
    this.#sessionTimer = setTimeout(() => {
      this.#sessionTimer = null;
      this.#sessionDeadline = null;
      // handleUnauthorized() checks status and routes to /login only when
      // we are in an authenticated state; it is a no-op otherwise.
      this.handleUnauthorized();
    }, delayMs);
  }

  /**
   * Proactively check whether the session deadline has passed and, if so,
   * transition to 'unauthenticated' and route to /login. Called from the
   * visibilitychange listener when the tab returns from background after a
   * long idle period (re #106).
   */
  checkSessionExpiry(): void {
    if (this.status !== 'ready' && this.status !== 'step_up_pending') return;
    const deadline = this.#sessionDeadline;
    if (deadline !== null && Date.now() >= deadline.getTime()) {
      this.#scheduleSessionExpiry(null);
      this.handleUnauthorized();
    }
  }

  /** True when elevationExpiresAt is set and is in the future. */
  #hasActiveElevation(): boolean {
    const exp = this.elevationExpiresAt;
    return exp !== null && exp.getTime() > Date.now();
  }

  /**
   * Bootstrap the admin SPA session.
   *
   * Calls GET /api/v1/auth/me (no elevation required) to verify session
   * and read roles + elevation_expires_at. Based on those values:
   *   - No session (401) -> unauthenticated
   *   - Non-admin role   -> unauthenticated
   *   - Admin role, active elevation -> fetch server/status, then ready
   *   - Admin role, no elevation     -> step_up_pending (REQ-AS-21)
   *
   * Idempotent: subsequent calls while bootstrapping or ready are no-ops.
   */
  async bootstrap(): Promise<void> {
    if (this.status === 'bootstrapping' || this.status === 'ready') return;
    this.status = 'bootstrapping';
    this.entered = false;
    this.errorMessage = null;
    try {
      const response = await fetch('/api/v1/auth/me', {
        method: 'GET',
        credentials: 'include',
        headers: { Accept: 'application/json' },
      });

      if (response.status === 401) {
        this.status = 'unauthenticated';
        return;
      }

      if (response.status !== 200) {
        this.status = 'unauthenticated';
        this.errorMessage = t('auth.error.unexpectedResponse', { status: response.status });
        return;
      }

      const me = (await response.json()) as AuthMeResponse;
      noteSignedIn();
      const roles = me.roles ?? [];
      const isAdmin = roles.includes('admin') || roles.includes('superadmin');

      if (!isAdmin) {
        // Authenticated but not an admin principal — the admin SPA is not
        // accessible to end-user principals.
        this.errorMessage = t('auth.error.notAdmin');
        this.status = 'unauthenticated';
        return;
      }

      this.roles = roles;
      this.stepUpMethods = parseStepUpMethods(me.step_up_methods);
      this.elevationExpiresAt = this.#parseElevation(me.elevation_expires_at);
      this.principal = {
        id: me.principal_id,
        email: me.email,
        scopes: me.scopes,
      };

      // Arm the proactive session-expiry timer. Prefer the rolling idle
      // deadline over the absolute hard deadline (re #106).
      this.#scheduleSessionExpiry(
        this.#parseDate(me.session_idle_deadline ?? me.session_expires_at),
      );

      if (this.#hasActiveElevation()) {
        // Elevation is live; fetch server/status for clientlog block.
        await this.#fetchServerStatus();
      } else {
        // Need to elevate before showing admin content (REQ-AS-21, re #79).
        this.status = 'step_up_pending';
      }
    } catch (err) {
      // Network error: treat as unauthenticated rather than crashing; the
      // login page will surface the connectivity problem on the next attempt.
      this.status = 'unauthenticated';
      this.errorMessage = err instanceof Error ? err.message : String(err);
    }
  }

  /**
   * Fetch GET /api/v1/server/status (requires authAdmin) and apply
   * clientlog config. Transitions to 'ready' on success.
   * Called after bootstrap confirms active elevation, and after step-up.
   */
  async #fetchServerStatus(): Promise<void> {
    try {
      const response = await fetch('/api/v1/server/status', {
        method: 'GET',
        credentials: 'include',
        headers: { Accept: 'application/json' },
      });
      if (response.status === 200) {
        const body = (await response.json()) as ServerStatusResponse;
        // Update principal from status response (may have fresher scopes).
        this.principal = {
          id: body.principal_id,
          email: body.email,
          scopes: body.scopes,
        };
        this._applyClientlogBlock(body.clientlog);
        this.#enteredAs = String(body.principal_id);
        this.entered = true;
        this.status = 'ready';
        if (router.current === '/login') router.replace('/dashboard');
        // Arm the proactive expiry timer so the TOTP requestor appears
        // automatically when the elevation window closes (re #106).
        this.#scheduleElevationExpiry(this.elevationExpiresAt);
        return;
      }
      // If server/status returns 403 after we thought elevation was active,
      // the elevation has just expired — fall back to step_up_pending.
      if (response.status === 403) {
        this.elevationExpiresAt = null;
        this.#scheduleElevationExpiry(null);
        this.status = 'step_up_pending';
        return;
      }
      this.#scheduleElevationExpiry(null);
      this.entered = false;
      this.status = 'unauthenticated';
    } catch {
      this.#scheduleElevationExpiry(null);
      this.entered = false;
      this.status = 'unauthenticated';
    }
  }

  /**
   * Called by AdminStepUpModal after a successful POST /api/v1/auth/step-up.
   * Fetches server/status to confirm elevation and transitions to 'ready'.
   * REQ-AS-21, re #79.
   */
  async afterStepUp(): Promise<void> {
    if (this.entered) {
      const me = await this.#fetchMe();
      if (me && String(me.principal_id) !== this.#enteredAs) {
        await this.#startOver();
        return;
      }
    }
    await this.#fetchServerStatus();
    // If the status is now 'ready', navigate to dashboard if at root.
    if (this.status === 'ready') {
      const cur = router.current;
      if (!cur || cur === '/' || cur === '/login') {
        router.replace('/dashboard');
      }
    }
  }

  /**
   * Update elevationExpiresAt after a successful step-up response.
   * Called by the step-up store with the elevation_expires_at value from
   * the POST /api/v1/auth/step-up response (REQ-AS-23, re #79).
   * Reschedules the proactive expiry timer for the new deadline (re #106).
   */
  updateElevation(raw: string | null): void {
    this.elevationExpiresAt = this.#parseElevation(raw);
    this.#scheduleElevationExpiry(this.elevationExpiresAt);
  }

  /**
   * Submit credentials to POST /api/v1/auth/login.
   * On success the server sets the session + CSRF cookies; we read the
   * principal from the response body and transition via bootstrap.
   * On TOTP step-up required the result carries stepUpRequired: true.
   */
  async login(req: LoginRequest): Promise<LoginResult> {
    this.errorMessage = null;
    try {
      const response = await fetch('/api/v1/auth/login', {
        method: 'POST',
        credentials: 'include',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
        },
        body: JSON.stringify(req),
      });

      if (response.status === 200) {
        const body = (await response.json()) as LoginResponse;
        this.roles = body.roles ?? [];
        this.elevationExpiresAt = this.#parseElevation(body.elevation_expires_at);
        this.principal = {
          id: body.principal_id,
          email: req.email,
          scopes: body.scopes,
        };
        // Re-bootstrap from idle to fetch server/status + clientlog.
        this.status = 'idle';
        await this.bootstrap();
        return { ok: true, stepUpRequired: false, errorMessage: null };
      }

      if (response.status === 401) {
        let stepUpRequired = false;
        let errorMessage = t('auth.error.invalidCredentials');
        try {
          const body = (await response.json()) as LoginErrorResponse;
          if (body.step_up_required) {
            stepUpRequired = true;
            errorMessage = t('auth.error.totpRequired');
          } else if (body.message) {
            errorMessage = body.message;
          }
        } catch {
          // ignore parse error; use defaults above
        }
        return { ok: false, stepUpRequired, errorMessage };
      }

      return {
        ok: false,
        stepUpRequired: false,
        errorMessage: t('auth.error.unexpectedResponse', { status: response.status }),
      };
    } catch (err) {
      const errorMessage = err instanceof Error ? err.message : t('auth.error.networkError');
      return { ok: false, stepUpRequired: false, errorMessage };
    }
  }

  /**
   * POST /api/v1/auth/logout to clear the server-side session, then
   * transition to 'unauthenticated' and route to /login regardless of
   * server response.
   */
  async logout(): Promise<void> {
    try {
      const headers: Record<string, string> = { Accept: 'application/json' };
      const csrf = readAdminCsrfToken();
      if (csrf) headers['X-CSRF-Token'] = csrf;
      await fetch('/api/v1/auth/logout', {
        method: 'POST',
        credentials: 'include',
        headers,
      });
    } catch {
      // Swallow network errors: we are logging out regardless.
    }
    this.principal = null;
    this.roles = [];
    this.elevationExpiresAt = null;
    this.#scheduleElevationExpiry(null);
    this.#scheduleSessionExpiry(null);
    // A sign-out stays signed out: no automatic provider sign-in.
    holdAutoRedirect();
    this.#endSession();
    this.entered = false;
    this.status = 'unauthenticated';
    router.replace('/login');
  }

  /**
   * Called by client.ts when any /api/v1/ call returns 401, and by the
   * proactive session-expiry timer when the session deadline passes.
   * Transitions to unauthenticated and routes to /login.
   */
  handleUnauthorized(): void {
    if (this.status === 'ready' || this.status === 'step_up_pending') {
      this.principal = null;
      this.roles = [];
      this.elevationExpiresAt = null;
      this.#scheduleElevationExpiry(null);
      this.#scheduleSessionExpiry(null);
      this.entered = false;
      this.status = 'unauthenticated';
      this.#endSession();
      router.replace('/login');
    }
  }

  /**
   * Apply the optional clientlog block from the session response.
   * Updates the predicates read by the clientlog wrapper (REQ-OPS-208/211).
   */
  _applyClientlogBlock(block: ClientlogBlock | undefined): void {
    if (!block) return;
    if (typeof block.telemetry_enabled === 'boolean') {
      this.clientlogTelemetryEnabled = block.telemetry_enabled;
    }
    if (block.livetail_until) {
      const ms = new Date(block.livetail_until).getTime();
      this.clientlogLivetailUntil = isNaN(ms) ? null : ms;
    } else {
      this.clientlogLivetailUntil = null;
    }
  }
}

export const auth = new Auth();

// Proactive expiry checks on tab visibility change (re #106).
// When the tab returns from background after the elevation or session window
// has closed, transition immediately rather than waiting for the next API call.
if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') {
      auth.checkElevationExpiry();
      auth.checkSessionExpiry();
      void auth.checkAccount();
    }
  });
  for (const type of ['keydown', 'pointerdown', 'input', 'wheel']) {
    document.addEventListener(type, () => auth.noteActivity(), { capture: true, passive: true });
  }
}
