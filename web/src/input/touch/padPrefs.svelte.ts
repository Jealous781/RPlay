// Look and feel of the on-screen pad, shared by the settings modal and the pad.
const STORAGE_KEY = 'rplay_touch_pad_v1';

export interface TouchPadPrefs {
  scale: number;
  opacity: number;
}

export const TOUCH_PAD_SCALE = { min: 0.8, max: 1.4, step: 0.05 } as const;
export const TOUCH_PAD_OPACITY = { min: 0.35, max: 1, step: 0.05 } as const;

function clamp(value: unknown, min: number, max: number, fallback: number): number {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : fallback;
  return Math.min(max, Math.max(min, n));
}

function load(): TouchPadPrefs {
  try {
    const parsed = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '{}') as Partial<TouchPadPrefs>;
    return {
      scale: clamp(parsed.scale, TOUCH_PAD_SCALE.min, TOUCH_PAD_SCALE.max, 1),
      opacity: clamp(parsed.opacity, TOUCH_PAD_OPACITY.min, TOUCH_PAD_OPACITY.max, 1),
    };
  } catch {
    return { scale: 1, opacity: 1 };
  }
}

export const touchPadPrefs = $state<TouchPadPrefs>(load());

export function setTouchPadPrefs(patch: Partial<TouchPadPrefs>): void {
  Object.assign(touchPadPrefs, patch);
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(touchPadPrefs));
  } catch {
    // Storage can be unavailable (private mode); the change still applies.
  }
}
