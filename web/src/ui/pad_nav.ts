export type PadDirection = 'up' | 'down' | 'left' | 'right';

export interface FocusRect {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

const DIRECTION_BUTTONS: Record<PadDirection, number> = {
  up: 12,
  down: 13,
  left: 14,
  right: 15,
};

const DIRECTIONS: PadDirection[] = ['up', 'down', 'left', 'right'];

const SELECTOR =
  'button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

const FOCUS_CLASS = 'pad-nav-focus';
const INITIAL_DELAY_MS = 350;
const REPEAT_DELAY_MS = 120;
const STICK_THRESHOLD = 0.6;

function center(rect: FocusRect): { x: number; y: number } {
  return { x: (rect.left + rect.right) / 2, y: (rect.top + rect.bottom) / 2 };
}

/**
 * Scores a candidate for spatial navigation from `from`. Lower is better;
 * null means the candidate is not in that direction. The perpendicular
 * distance is weighted so an aligned candidate wins over a diagonal one.
 */
export function scoreCandidate(
  from: FocusRect,
  candidate: FocusRect,
  direction: PadDirection,
): number | null {
  const a = center(from);
  const b = center(candidate);
  const dx = b.x - a.x;
  const dy = b.y - a.y;

  const primary =
    direction === 'up'
      ? -dy
      : direction === 'down'
        ? dy
        : direction === 'left'
          ? -dx
          : dx;
  if (primary <= 4) return null;

  const secondary = direction === 'up' || direction === 'down' ? Math.abs(dx) : Math.abs(dy);
  return primary + secondary * 1.6;
}

/** Index of the best candidate in `direction`, or -1 when there is none. */
export function pickCandidate(
  from: FocusRect,
  candidates: FocusRect[],
  direction: PadDirection,
): number {
  let best = -1;
  let bestScore = Number.POSITIVE_INFINITY;

  candidates.forEach((candidate, index) => {
    const score = scoreCandidate(from, candidate, direction);
    if (score !== null && score < bestScore) {
      best = index;
      bestScore = score;
    }
  });

  return best;
}

function visibleFocusables(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(SELECTOR)).filter((el) => {
    if (el.closest('[aria-hidden="true"]')) return false;
    const style = getComputedStyle(el);
    if (style.display === 'none' || style.visibility === 'hidden') return false;
    const rect = el.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0;
  });
}

/**
 * Drives dashboard focus from the first connected gamepad using the standard
 * mapping: D-pad or left stick to move, ✕ to activate, L1/R1 to step through
 * controls. It stays out of the way while a dialog is open (the controller
 * settings remapper needs the pad to itself) and stops when unmounted.
 */
export function createPadNavigator(root: HTMLElement): () => void {
  if (typeof navigator === 'undefined' || typeof navigator.getGamepads !== 'function') {
    return () => {};
  }

  let running = true;
  let raf = 0;
  let crossHeld = false;
  let prevHeld = false;
  let nextHeld = false;

  const held: Record<PadDirection, { nextRepeat: number } | null> = {
    up: null,
    down: null,
    left: null,
    right: null,
  };

  function dialogOpen(): boolean {
    return document.querySelector('[role="dialog"], [role="alertdialog"]') !== null;
  }

  function clearRing(except?: HTMLElement): void {
    root.querySelectorAll<HTMLElement>(`.${FOCUS_CLASS}`).forEach((el) => {
      if (el !== except) el.classList.remove(FOCUS_CLASS);
    });
  }

  function focusElement(element: HTMLElement): void {
    clearRing(element);
    element.classList.add(FOCUS_CLASS);
    element.focus({ preventScroll: true });
    element.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }

  function currentElement(): HTMLElement | null {
    const current = document.activeElement as HTMLElement | null;
    return current && root.contains(current) ? current : null;
  }

  function navigate(direction: PadDirection): void {
    if (dialogOpen()) return;
    const items = visibleFocusables(root);
    if (!items.length) return;

    const current = currentElement();
    if (!current) {
      focusElement(items[0]);
      return;
    }

    const index = pickCandidate(
      current.getBoundingClientRect(),
      items.map((item) => item.getBoundingClientRect()),
      direction,
    );
    if (index >= 0) focusElement(items[index]);
  }

  function step(delta: number): void {
    if (dialogOpen()) return;
    const items = visibleFocusables(root);
    if (!items.length) return;

    const current = currentElement();
    const index = current ? items.indexOf(current) : -1;
    focusElement(items[(index + delta + items.length) % items.length]);
  }

  function activate(): void {
    if (dialogOpen()) return;

    const current = currentElement();
    if (!current) {
      // The first press only reveals the ring; it must not click something
      // the user has not chosen yet.
      const first = visibleFocusables(root)[0];
      if (first) focusElement(first);
      return;
    }

    focusElement(current);
    current.click();
  }

  function stickDirection(pad: Gamepad): PadDirection | null {
    const x = pad.axes[0] ?? 0;
    const y = pad.axes[1] ?? 0;
    if (Math.abs(x) < STICK_THRESHOLD && Math.abs(y) < STICK_THRESHOLD) return null;
    if (Math.abs(x) >= Math.abs(y)) return x < 0 ? 'left' : 'right';
    return y < 0 ? 'up' : 'down';
  }

  function pressed(pad: Gamepad, index: number): boolean {
    return pad.buttons[index]?.pressed === true;
  }

  function tick(now: number): void {
    if (!running) return;
    raf = requestAnimationFrame(tick);
    if (document.hidden) return;

    let pad: Gamepad | null = null;
    for (const candidate of navigator.getGamepads()) {
      if (candidate?.connected) {
        pad = candidate;
        break;
      }
    }
    if (!pad) return;

    const stick = stickDirection(pad);
    for (const direction of DIRECTIONS) {
      const down = pressed(pad, DIRECTION_BUTTONS[direction]) || stick === direction;
      const state = held[direction];

      if (!down) {
        held[direction] = null;
      } else if (!state) {
        navigate(direction);
        held[direction] = { nextRepeat: now + INITIAL_DELAY_MS };
      } else if (now >= state.nextRepeat) {
        navigate(direction);
        state.nextRepeat = now + REPEAT_DELAY_MS;
      }
    }

    const cross = pressed(pad, 0);
    if (cross && !crossHeld) activate();
    crossHeld = cross;

    const prev = pressed(pad, 4);
    if (prev && !prevHeld) step(-1);
    prevHeld = prev;

    const next = pressed(pad, 5);
    if (next && !nextHeld) step(1);
    nextHeld = next;
  }

  const onPointerDown = (): void => {
    // Mouse and touch input take the focus back from the controller ring.
    clearRing();
  };

  root.addEventListener('pointerdown', onPointerDown, { capture: true });
  raf = requestAnimationFrame(tick);

  return () => {
    running = false;
    cancelAnimationFrame(raf);
    root.removeEventListener('pointerdown', onPointerDown, { capture: true });
    clearRing();
  };
}
