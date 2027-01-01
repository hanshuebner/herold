/**
 * Bringing a repair control to hand on a settings view (re #602).
 */

/** How long the view's sections above the control may still be loading. */
const SETTLE_MS = 3000;
const STEP_MS = 100;
const USER_INPUT = ['pointerdown', 'wheel', 'touchstart', 'keydown'] as const;

/**
 * Scrolls `element` into view and keeps it there while the content above it
 * loads, until the user interacts or the view has had time to settle. The
 * returned function ends it; the view calls it when it is destroyed.
 */
export function bringToView(element: HTMLElement): () => void {
  // 'nearest' scrolls the settings column alone; centring would also shift
  // the clipped shell around it and hide the top bar.
  const view = element.ownerDocument.defaultView;
  if (!view) return () => {};
  const scroll = (): void => element.scrollIntoView({ block: 'nearest' });
  let left = SETTLE_MS;
  const stop = (): void => {
    clearInterval(timer);
    for (const type of USER_INPUT) view.removeEventListener(type, stop, true);
  };
  const timer = setInterval(() => {
    left -= STEP_MS;
    if (left <= 0 || !element.isConnected) stop();
    else scroll();
  }, STEP_MS);
  for (const type of USER_INPUT) view.addEventListener(type, stop, true);
  scroll();
  return stop;
}

/** bringToView, with the keyboard focus on the control. */
export function focusInView(element: HTMLElement): () => void {
  element.focus({ preventScroll: true });
  return bringToView(element);
}
