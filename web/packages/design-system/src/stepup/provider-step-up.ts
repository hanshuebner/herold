/**
 * Confirmation at an external OIDC provider in place of a TOTP code
 * (REQ-AS-28, REQ-AS-29, server REQ-AUTH-83). Shared by the suite and the
 * admin SPA.
 *
 * The normal path opens the provider in a popup. The popup is opened
 * synchronously inside the click handler, so it counts as user-initiated,
 * and gets its address once the server has answered the begin request. The
 * outcome arrives on the `herold:step-up` BroadcastChannel and by
 * postMessage; the flow's `state` identifies it.
 *
 * When the browser blocks the popup the page itself goes to the provider.
 * The place and the form input are kept in sessionStorage and restored when
 * the browser comes back.
 */

/** BroadcastChannel name, message type and sessionStorage key. */
export const STEP_UP_CHANNEL = 'herold:step-up';
/** sessionStorage key for the place and input kept across a full-page flow. */
const PLACE_KEY = 'herold:step-up:place';
/** How long a popup may stay open before the dialog reports a timeout. */
export const STEP_UP_TIMEOUT_MS = 3 * 60_000;
const POLL_MS = 400;
/** Time a result has to arrive after its window closed. */
const CLOSED_GRACE_MS = 1_200;
/** Longest return_path sent to the server; longer places drop the fragment. */
const RETURN_PATH_MAX = 1_000;

export interface StepUpProvider {
  id: string;
  name: string;
}

/** How the signed-in account can confirm (`step_up_methods`). */
export interface StepUpMethods {
  totp: boolean;
  providers: StepUpProvider[];
}

export function parseStepUpMethods(value: unknown): StepUpMethods | null {
  if (typeof value !== 'object' || value === null) return null;
  const v = value as { totp?: unknown; providers?: unknown };
  const providers = Array.isArray(v.providers)
    ? (v.providers as unknown[]).filter(
        (p): p is StepUpProvider =>
          typeof p === 'object' &&
          p !== null &&
          typeof (p as StepUpProvider).id === 'string' &&
          typeof (p as StepUpProvider).name === 'string',
      )
    : [];
  return { totp: v.totp === true, providers };
}

const REASONS = [
  'cancelled',
  'expired',
  'browser_mismatch',
  'session_mismatch',
  'provider_disabled',
  'provider_error',
  'wrong_account',
  'not_fresh',
  'weak_method',
  'session_expired',
  'rate_limited',
  'failed',
  'window_closed',
  'timeout',
  'network',
  'unavailable',
] as const;

export type StepUpReason = (typeof REASONS)[number];

function asReason(value: unknown): StepUpReason {
  return REASONS.find((r) => r === value) ?? 'failed';
}

export type StepUpOutcome =
  | { ok: true; elevationExpiresAt: string | null }
  | { ok: false; reason: StepUpReason };

interface ResultMessage {
  type: string;
  state: string;
  ok: boolean;
  elevation_expires_at?: string;
  reason?: string;
}

function asResult(data: unknown): ResultMessage | null {
  if (typeof data !== 'object' || data === null) return null;
  const m = data as ResultMessage;
  return m.type === STEP_UP_CHANNEL && typeof m.state === 'string' ? m : null;
}

function toOutcome(m: ResultMessage): StepUpOutcome {
  return m.ok
    ? { ok: true, elevationExpiresAt: m.elevation_expires_at ?? null }
    : { ok: false, reason: asReason(m.reason) };
}

export interface ProviderAttempt {
  /** Brings the provider window to the front. False when it is gone. */
  focus(): boolean;
  /** Closes the window and stops listening. */
  cancel(): void;
}

export interface ConfirmOptions {
  providerId: string;
  /** The CSRF token of the session, read when the request is sent. */
  csrfToken: () => string;
  /** The signed-in account, or null when unknown. */
  account: () => string | null;
  /**
   * The outcome. A `window_closed` or `timeout` failure may be followed by
   * the result of the same flow, which then counts.
   */
  onOutcome: (outcome: StepUpOutcome) => void;
}

/**
 * Starts a confirmation. Must be called synchronously from a click handler.
 */
export function confirmAtProvider(opts: ConfirmOptions): ProviderAttempt {
  const popup = window.open('', 'herold-step-up', popupFeatures());
  let state = '';
  let done = false;
  let poll: ReturnType<typeof setInterval> | null = null;
  let grace: ReturnType<typeof setTimeout> | null = null;
  let timeout: ReturnType<typeof setTimeout> | null = null;
  let channel: BroadcastChannel | null = null;

  function stopTimers(): void {
    if (poll !== null) clearInterval(poll);
    if (grace !== null) clearTimeout(grace);
    if (timeout !== null) clearTimeout(timeout);
    poll = grace = timeout = null;
  }

  function stop(): void {
    done = true;
    stopTimers();
    channel?.close();
    channel = null;
    window.removeEventListener('message', onWindowMessage);
  }

  function finish(outcome: StepUpOutcome): void {
    if (done) return;
    stop();
    popup?.close();
    opts.onOutcome(outcome);
  }

  function receive(data: unknown): void {
    const m = asResult(data);
    if (m && state !== '' && m.state === state) finish(toOutcome(m));
  }

  function onWindowMessage(e: MessageEvent): void {
    if (e.origin === window.location.origin) receive(e.data);
  }

  function watch(win: Window): void {
    window.addEventListener('message', onWindowMessage);
    if (typeof BroadcastChannel !== 'undefined') {
      channel = new BroadcastChannel(STEP_UP_CHANNEL);
      channel.onmessage = (e: MessageEvent) => receive(e.data);
    }
    poll = setInterval(() => {
      if (!win.closed || grace !== null) return;
      grace = setTimeout(() => {
        stopTimers();
        if (!done) opts.onOutcome({ ok: false, reason: 'window_closed' });
      }, CLOSED_GRACE_MS);
    }, POLL_MS);
    timeout = setTimeout(() => {
      stopTimers();
      win.close();
      if (!done) opts.onOutcome({ ok: false, reason: 'timeout' });
    }, STEP_UP_TIMEOUT_MS);
  }

  async function run(): Promise<void> {
    const here = window.location.pathname + window.location.search + window.location.hash;
    const body: Record<string, string> = {
      provider_id: opts.providerId,
      mode: popup ? 'popup' : 'redirect',
    };
    if (!popup) {
      body['return_path'] =
        here.length <= RETURN_PATH_MAX
          ? here
          : window.location.pathname + window.location.search;
    }
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    };
    const csrf = opts.csrfToken();
    if (csrf) headers['X-CSRF-Token'] = csrf;

    const res = await fetch('/api/v1/auth/step-up/oidc/begin', {
      method: 'POST',
      credentials: 'include',
      headers,
      body: JSON.stringify(body),
    });
    if (done) return;
    if (!res.ok) {
      finish({
        ok: false,
        reason:
          res.status === 429
            ? 'rate_limited'
            : res.status === 401
              ? 'session_expired'
              : res.status === 403
                ? 'unavailable'
                : 'failed',
      });
      return;
    }
    const started = (await res.json()) as { auth_url: string; state: string };
    if (done) return;
    state = started.state;
    if (popup) {
      watch(popup);
      popup.location.href = started.auth_url;
    } else {
      keepPlace(state, here, opts.account());
      window.location.assign(started.auth_url);
    }
  }

  run().catch(() => finish({ ok: false, reason: 'network' }));

  return {
    focus(): boolean {
      if (!popup || popup.closed || done) return false;
      popup.focus();
      return true;
    },
    cancel(): void {
      if (done) return;
      stop();
      popup?.close();
    },
  };
}

function popupFeatures(): string {
  const width = 480;
  const height = 640;
  const left = Math.max(0, Math.round(window.screenX + (window.outerWidth - width) / 2));
  const top = Math.max(0, Math.round(window.screenY + (window.outerHeight - height) / 2));
  return `popup,width=${width},height=${height},left=${left},top=${top}`;
}

// ── The step-up dialog ─────────────────────────────────────────────────────

/*
 * The step-up dialog (`data-stepup-dialog`) lies over whatever the page was
 * doing, including a dialog with a focus trap and a view with shortcuts.
 * Both listen on the document, so these window capture listeners keep the
 * dialog's focus and the keys of its buttons to itself.
 */
function inStepUpDialog(target: EventTarget | null): target is Element {
  return target instanceof Element && target.closest('[data-stepup-dialog]') !== null;
}

if (typeof window !== 'undefined') {
  window.addEventListener(
    'focusin',
    (e) => {
      if (inStepUpDialog(e.target)) e.stopPropagation();
    },
    true,
  );
  window.addEventListener(
    'keydown',
    (e) => {
      if ((e.key === 'Enter' || e.key === ' ') && inStepUpDialog(e.target)) {
        // Only the propagation stops: the button still activates.
        if (e.target instanceof HTMLButtonElement) e.stopPropagation();
      }
    },
    true,
  );
}

// ── Full-page flow ─────────────────────────────────────────────────────────

/** One form field kept across the full-page flow. */
export interface KeptField {
  key: string;
  index: number;
  value: string;
  checked?: boolean;
}

interface KeptPlace {
  state: string;
  path: string;
  /** Who typed the input; it goes back to this account only. */
  account: string | null;
  /** When the input left the page, in ms. */
  at: number;
  fields: KeptField[];
}

/** Marks a field whose input is kept across the full-page flow. */
export const KEEP_ATTRIBUTE = 'data-stepup-keep';

/** Kept input older than this is dropped. */
const KEPT_MAX_AGE_MS = 10 * 60_000;

const SKIPPED_TYPES = new Set(['password', 'hidden', 'file', 'submit', 'button', 'reset', 'image']);
const SECRET_NAME = /password|secret|token|totp/i;

type Field = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;

// The fields somebody has edited. Only their values are kept, so coming back
// never overwrites what the server sent, or flips a setting nobody touched.
const edited = new WeakSet<EventTarget>();
if (typeof window !== 'undefined') {
  const note = (e: Event): void => {
    if (e.target) edited.add(e.target);
  };
  window.addEventListener('input', note, true);
  window.addEventListener('change', note, true);
}

function fieldKey(el: Field): string | null {
  if (!el.hasAttribute(KEEP_ATTRIBUTE)) return null;
  const key = el.id || el.getAttribute('name') || el.getAttribute('aria-label') || '';
  if (!key || SECRET_NAME.test(key)) return null;
  if (el instanceof HTMLInputElement && SKIPPED_TYPES.has(el.type)) return null;
  const autocomplete = el.getAttribute('autocomplete') ?? '';
  if (/password|one-time-code/.test(autocomplete)) return null;
  if (el.closest('[data-stepup-dialog]') || (el as HTMLInputElement).readOnly) return null;
  return key;
}

function isToggle(el: Field): el is HTMLInputElement {
  return el instanceof HTMLInputElement && (el.type === 'checkbox' || el.type === 'radio');
}

function fields(root: ParentNode): Map<string, Field[]> {
  const out = new Map<string, Field[]>();
  for (const el of root.querySelectorAll<Field>('input, textarea, select')) {
    const key = fieldKey(el);
    if (key === null) continue;
    const list = out.get(key);
    if (list) list.push(el);
    else out.set(key, [el]);
  }
  return out;
}

/**
 * The edited input of the fields marked with `data-stepup-keep`. Passwords
 * and other secrets are left out even when marked.
 */
export function snapshotFields(root: ParentNode = document): KeptField[] {
  const out: KeptField[] = [];
  for (const [key, list] of fields(root)) {
    list.forEach((el, index) => {
      if (!edited.has(el)) return;
      if (isToggle(el)) out.push({ key, index, value: el.value, checked: el.checked });
      else out.push({ key, index, value: el.value });
    });
  }
  return out;
}

/** How long kept input waits for its form, which the user may have to reopen. */
const RESTORE_TIMEOUT_MS = 5 * 60_000;

// Kept input whose fields have not been rendered yet. A further full-page
// confirmation takes it along.
let unrestored: KeptField[] = [];
// Whose input `unrestored` is, and since when.
let keptFrom: { account: string; at: number } | null = null;

/** Drops all kept input. Call when the session ends or the account changes. */
export function forgetKeptInput(): void {
  unrestored = [];
  keptFrom = null;
  try {
    window.sessionStorage.removeItem(PLACE_KEY);
  } catch {
    // Without storage nothing was kept there.
  }
}

/**
 * Puts kept input back as its fields are rendered, for as long as the page
 * stays on the view it was taken from.
 */
export function restoreFields(kept: KeptField[]): void {
  unrestored = kept;
  const started = Date.now();
  const view = window.location.pathname + window.location.hash;
  function attempt(): void {
    if (window.location.pathname + window.location.hash !== view) return;
    const present = fields(document);
    unrestored = unrestored.filter((k) => {
      const el = present.get(k.key)?.[k.index];
      if (!el || el.disabled) return true;
      if (isToggle(el)) {
        if (el.checked !== k.checked) el.click();
      } else if (el.value !== k.value) {
        el.value = k.value;
        el.dispatchEvent(new Event('input', { bubbles: true }));
        el.dispatchEvent(new Event('change', { bubbles: true }));
      }
      return false;
    });
    if (unrestored.length > 0 && Date.now() - started < RESTORE_TIMEOUT_MS) {
      setTimeout(attempt, 300);
    }
  }
  if (unrestored.length > 0) setTimeout(attempt, 300);
}

function keepPlace(state: string, path: string, account: string | null): void {
  const now = account === null ? [] : snapshotFields();
  const carried =
    keptFrom !== null && keptFrom.account === account && Date.now() - keptFrom.at <= KEPT_MAX_AGE_MS
      ? unrestored.filter((k) => !now.some((n) => n.key === k.key && n.index === k.index))
      : [];
  const place: KeptPlace = {
    state,
    path,
    account,
    at: carried.length > 0 && keptFrom !== null ? keptFrom.at : Date.now(),
    fields: [...now, ...carried],
  };
  try {
    window.sessionStorage.setItem(PLACE_KEY, JSON.stringify(place));
  } catch {
    // Storage is full or disabled: the confirmation still works.
  }
}

/** What a page finds on coming back from the full-page flow. */
export interface StepUpReturn {
  outcome: StepUpOutcome;
  fields: KeptField[];
}

let pendingReturn: { outcome: StepUpOutcome; place: KeptPlace | null } | null = null;

function readJSON(key: string): unknown {
  try {
    const raw = window.sessionStorage.getItem(key);
    return raw === null ? null : (JSON.parse(raw) as unknown);
  } catch {
    return null;
  }
}

/**
 * Reads the result of a full-page confirmation, once, at application start.
 * When the server sent the browser elsewhere (it returns to `/` when it does
 * not know the place), goes back to the kept place first.
 */
export function receiveStepUpReturn(): void {
  const result = asResult(readJSON(STEP_UP_CHANNEL));
  if (!result) return;
  const stored = readJSON(PLACE_KEY) as KeptPlace | null;
  const place = stored && stored.state === result.state ? stored : null;
  if (place) {
    const url = new URL(place.path, window.location.origin);
    if (url.origin === window.location.origin) {
      const elsewhere =
        url.pathname !== window.location.pathname || url.search !== window.location.search;
      if (elsewhere) {
        window.location.replace(url.href);
        return;
      }
      if (url.hash !== window.location.hash) window.location.replace(url.href);
    }
  }
  window.sessionStorage.removeItem(STEP_UP_CHANNEL);
  window.sessionStorage.removeItem(PLACE_KEY);
  pendingReturn = { outcome: toOutcome(result), place };
}

/**
 * Hands the received result to the application, once. The kept input comes
 * with it when `account`, now signed in, is the one that typed it and it is
 * recent enough; otherwise it is dropped.
 */
export function takeStepUpReturn(account: string | null): StepUpReturn | null {
  const r = pendingReturn;
  pendingReturn = null;
  if (!r) return null;
  const { place } = r;
  if (!place || account === null || place.account !== account || !(Date.now() - place.at <= KEPT_MAX_AGE_MS)) {
    return { outcome: r.outcome, fields: [] };
  }
  keptFrom = { account, at: place.at };
  return { outcome: r.outcome, fields: place.fields };
}

// ── Refused changes to a second factor ─────────────────────────────────────

/**
 * The accounts named by a 409 `admin_second_factor_required` problem body:
 * the change would have left these admins without a second factor
 * (REQ-AUTH-44). Null for any other problem.
 */
export function strandedAccounts(problem: unknown): string[] | null {
  const p = problem as { type?: unknown; accounts?: unknown } | null | undefined;
  if (typeof p?.type !== 'string' || !p.type.endsWith('/admin_second_factor_required')) return null;
  const list = Array.isArray(p.accounts) ? p.accounts : [];
  return list
    .map((a) => (a as { email?: unknown }).email)
    .filter((e): e is string => typeof e === 'string');
}
