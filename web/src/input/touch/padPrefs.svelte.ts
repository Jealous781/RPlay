// Look and feel of the on-screen pad, shared by the settings modal and the pad.
import type { ResponseCurve } from '../../api/types';

const STORAGE_KEY = 'rplay_touch_pad_v1';

export type PadHandedness = 'right' | 'left';
export type PadStickMode = 'floating' | 'fixed';
export type PadOrientation = 'landscape' | 'portrait';
// Draggable groups of the on-screen pad.
export type PadGroup = 'triggersLeft' | 'triggersRight' | 'system' | 'movement' | 'action';

export interface PadOffset {
  // Percentages of the viewport, relative to the group's default position.
  x: number;
  y: number;
}

export type PadLayout = Record<PadOrientation, Record<PadGroup, PadOffset>>;

export interface TouchPadPrefs {
  // Landscape profile (kept as scale/opacity so older saves still load).
  scale: number;
  opacity: number;
  portraitScale: number;
  portraitOpacity: number;
  handedness: PadHandedness;
  stickMode: PadStickMode;
  stickDeadzone: number;
  stickCurve: ResponseCurve;
  triggerInvert: boolean;
  // Fraction of the trigger slide that does nothing, so light grazes release.
  triggerStart: number;
  // Extra downward offset (px) for the portrait video band.
  videoOffset: number;
  layout: PadLayout;
}

export const TOUCH_PAD_SCALE = { min: 0.8, max: 1.4, step: 0.05 } as const;
export const TOUCH_PAD_OPACITY = { min: 0.35, max: 1, step: 0.05 } as const;
export const TOUCH_PAD_DEADZONE = { min: 0, max: 0.4, step: 0.02 } as const;
export const TOUCH_PAD_TRIGGER_START = { min: 0, max: 0.5, step: 0.05 } as const;
export const TOUCH_PAD_VIDEO_OFFSET = { min: -60, max: 120, step: 4 } as const;
export const PAD_LAYOUT_LIMIT = 35;

const GROUPS: PadGroup[] = ['triggersLeft', 'triggersRight', 'system', 'movement', 'action'];
const ORIENTATIONS: PadOrientation[] = ['landscape', 'portrait'];
const CURVES: ResponseCurve[] = ['linear', 'precise', 'aggressive'];

function clamp(value: unknown, min: number, max: number, fallback: number): number {
  const n = typeof value === 'number' && Number.isFinite(value) ? value : fallback;
  return Math.min(max, Math.max(min, n));
}

function zeroOffsets(): Record<PadGroup, PadOffset> {
  return {
    triggersLeft: { x: 0, y: 0 },
    triggersRight: { x: 0, y: 0 },
    system: { x: 0, y: 0 },
    movement: { x: 0, y: 0 },
    action: { x: 0, y: 0 },
  };
}

function zeroLayout(): PadLayout {
  return { landscape: zeroOffsets(), portrait: zeroOffsets() };
}

function loadLayout(raw: unknown): PadLayout {
  const layout = zeroLayout();
  if (!raw || typeof raw !== 'object') return layout;

  for (const orientation of ORIENTATIONS) {
    const saved = (raw as Record<string, unknown>)[orientation];
    if (!saved || typeof saved !== 'object') continue;
    for (const group of GROUPS) {
      const offset = (saved as Record<string, unknown>)[group] as Partial<PadOffset> | undefined;
      if (!offset || typeof offset !== 'object') continue;
      layout[orientation][group] = {
        x: clamp(offset.x, -PAD_LAYOUT_LIMIT, PAD_LAYOUT_LIMIT, 0),
        y: clamp(offset.y, -PAD_LAYOUT_LIMIT, PAD_LAYOUT_LIMIT, 0),
      };
    }
  }
  return layout;
}

function load(): TouchPadPrefs {
  const fallback: TouchPadPrefs = {
    scale: 1,
    opacity: 1,
    portraitScale: 1,
    portraitOpacity: 1,
    handedness: 'right',
    stickMode: 'floating',
    stickDeadzone: 0.05,
    stickCurve: 'linear',
    triggerInvert: false,
    triggerStart: 0,
    videoOffset: 0,
    layout: zeroLayout(),
  };

  try {
    const parsed = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '{}') as Partial<TouchPadPrefs>;
    const scale = clamp(parsed.scale, TOUCH_PAD_SCALE.min, TOUCH_PAD_SCALE.max, 1);
    const opacity = clamp(parsed.opacity, TOUCH_PAD_OPACITY.min, TOUCH_PAD_OPACITY.max, 1);
    return {
      scale,
      opacity,
      // Saves made before portrait had its own profile inherit the landscape one.
      portraitScale: clamp(parsed.portraitScale, TOUCH_PAD_SCALE.min, TOUCH_PAD_SCALE.max, scale),
      portraitOpacity: clamp(
        parsed.portraitOpacity,
        TOUCH_PAD_OPACITY.min,
        TOUCH_PAD_OPACITY.max,
        opacity,
      ),
      handedness: parsed.handedness === 'left' ? 'left' : 'right',
      stickMode: parsed.stickMode === 'fixed' ? 'fixed' : 'floating',
      stickDeadzone: clamp(
        parsed.stickDeadzone,
        TOUCH_PAD_DEADZONE.min,
        TOUCH_PAD_DEADZONE.max,
        fallback.stickDeadzone,
      ),
      stickCurve: CURVES.includes(parsed.stickCurve as ResponseCurve)
        ? (parsed.stickCurve as ResponseCurve)
        : 'linear',
      triggerInvert: parsed.triggerInvert === true,
      triggerStart: clamp(
        parsed.triggerStart,
        TOUCH_PAD_TRIGGER_START.min,
        TOUCH_PAD_TRIGGER_START.max,
        0,
      ),
      videoOffset: clamp(
        parsed.videoOffset,
        TOUCH_PAD_VIDEO_OFFSET.min,
        TOUCH_PAD_VIDEO_OFFSET.max,
        0,
      ),
      layout: loadLayout(parsed.layout),
    };
  } catch {
    return fallback;
  }
}

export const touchPadPrefs = $state<TouchPadPrefs>(load());

// Layout editing is transient: it only lasts while the pad is on screen.
export const padEdit = $state({ active: false });

export function saveTouchPadPrefs(): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(touchPadPrefs));
  } catch {
    // Storage can be unavailable (private mode); changes still apply.
  }
}

export function setTouchPadPrefs(patch: Partial<TouchPadPrefs>): void {
  Object.assign(touchPadPrefs, patch);
  saveTouchPadPrefs();
}

export function startPadEditing(): void {
  padEdit.active = true;
}

export function stopPadEditing(): void {
  padEdit.active = false;
}

export function resetPadLayout(): void {
  touchPadPrefs.layout = zeroLayout();
  saveTouchPadPrefs();
}
