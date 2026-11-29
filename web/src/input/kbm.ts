/**
 * Keyboard & mouse → DualSense translation.
 *
 * Keys and mouse buttons map to controller actions through rebindable
 * bindings (event.code for keys, so a binding follows the physical key on any
 * layout). Mouse movement drives a stick the way XIM / Steam Input's
 * "joystick camera" do: the stick deflects in proportion to mouse *speed*,
 * not position, because a console game's camera turns at a rate set by the
 * stick. An anti-deadzone lifts small movements past the game's own inner
 * deadzone, and a short averaging window smooths uneven mouse event timing.
 *
 * Pure TypeScript with injected time so the 120 Hz path stays out of Svelte
 * state and is unit-testable.
 */
import { PSButton } from '../api/types';
import { createNeutralState, type ControllerState } from './canonical';

export type KbmButtonAction =
  | 'cross'
  | 'circle'
  | 'square'
  | 'triangle'
  | 'l1'
  | 'r1'
  | 'l2'
  | 'r2'
  | 'l3'
  | 'r3'
  | 'options'
  | 'share'
  | 'ps'
  | 'touchpad'
  | 'micmute'
  | 'dpadup'
  | 'dpaddown'
  | 'dpadleft'
  | 'dpadright';

export type KbmStickAction =
  | 'lsUp'
  | 'lsDown'
  | 'lsLeft'
  | 'lsRight'
  | 'rsUp'
  | 'rsDown'
  | 'rsLeft'
  | 'rsRight';

/** `walk` scales the left stick down while held, for analog-only movement speeds. */
export type KbmAction = KbmButtonAction | KbmStickAction | 'walk';

export const KBM_BUTTON_BITS: Readonly<Record<KbmButtonAction, number>> = {
  cross: PSButton.Cross,
  circle: PSButton.Circle,
  square: PSButton.Square,
  triangle: PSButton.Triangle,
  l1: PSButton.L1,
  r1: PSButton.R1,
  l2: PSButton.L2,
  r2: PSButton.R2,
  l3: PSButton.L3,
  r3: PSButton.R3,
  options: PSButton.Options,
  share: PSButton.Share,
  ps: PSButton.PS,
  touchpad: PSButton.Touchpad,
  micmute: PSButton.MicMute,
  dpadup: PSButton.DpadUp,
  dpaddown: PSButton.DpadDown,
  dpadleft: PSButton.DpadLeft,
  dpadright: PSButton.DpadRight,
};

const BUTTON_ACTIONS = Object.keys(KBM_BUTTON_BITS) as KbmButtonAction[];

export interface KbmActionInfo {
  action: KbmAction;
  label: string;
}

export interface KbmActionGroup {
  label: string;
  actions: KbmActionInfo[];
}

/** Display order for the bindings editor. */
export const KBM_ACTION_GROUPS: readonly KbmActionGroup[] = [
  {
    label: 'Movement (left stick)',
    actions: [
      { action: 'lsUp', label: 'Forward' },
      { action: 'lsDown', label: 'Back' },
      { action: 'lsLeft', label: 'Left' },
      { action: 'lsRight', label: 'Right' },
      { action: 'walk', label: 'Walk (slow)' },
    ],
  },
  {
    label: 'Face buttons',
    actions: [
      { action: 'cross', label: 'Cross ✕' },
      { action: 'circle', label: 'Circle ○' },
      { action: 'square', label: 'Square □' },
      { action: 'triangle', label: 'Triangle △' },
    ],
  },
  {
    label: 'Shoulders, triggers & sticks',
    actions: [
      { action: 'l1', label: 'L1' },
      { action: 'r1', label: 'R1' },
      { action: 'l2', label: 'L2' },
      { action: 'r2', label: 'R2' },
      { action: 'l3', label: 'L3' },
      { action: 'r3', label: 'R3' },
    ],
  },
  {
    label: 'D-pad',
    actions: [
      { action: 'dpadup', label: 'D-pad Up' },
      { action: 'dpaddown', label: 'D-pad Down' },
      { action: 'dpadleft', label: 'D-pad Left' },
      { action: 'dpadright', label: 'D-pad Right' },
    ],
  },
  {
    label: 'System',
    actions: [
      { action: 'options', label: 'Options' },
      { action: 'share', label: 'Create' },
      { action: 'touchpad', label: 'Touchpad click' },
      { action: 'ps', label: 'PS button' },
      { action: 'micmute', label: 'Mic mute' },
    ],
  },
  {
    label: 'Camera keys (right stick)',
    actions: [
      { action: 'rsUp', label: 'Look up' },
      { action: 'rsDown', label: 'Look down' },
      { action: 'rsLeft', label: 'Look left' },
      { action: 'rsRight', label: 'Look right' },
    ],
  },
];

export const KBM_ACTIONS: readonly KbmAction[] = KBM_ACTION_GROUPS.flatMap((g) =>
  g.actions.map((a) => a.action),
);

export function actionLabel(action: KbmAction): string {
  for (const group of KBM_ACTION_GROUPS) {
    const found = group.actions.find((a) => a.action === action);
    if (found) return found.label;
  }
  return action;
}

export const MAX_BINDINGS_PER_ACTION = 2;

export const WHEEL_UP = 'WheelUp';
export const WHEEL_DOWN = 'WheelDown';

export function mouseButtonCode(button: number): string {
  return `Mouse${button}`;
}

export type KbmBindings = Record<KbmAction, string[]>;

export type MouseTarget = 'right' | 'left' | 'off';

export interface KbmMouseSettings {
  target: MouseTarget;
  /** Multiplier on MOUSE_FULL_SPEED: full deflection at MOUSE_FULL_SPEED / sensitivity counts/s. */
  sensitivity: number;
  /** Vertical sensitivity relative to horizontal. */
  yRatio: number;
  invertY: boolean;
  /** Minimum stick magnitude for any movement, to clear the game's inner deadzone. */
  antiDeadzone: number;
  /** Exponent on normalised speed: <1 boosts slow moves, >1 favours precision. */
  curve: number;
  /** Averaging window for mouse speed. Must exceed the mouse event interval. */
  smoothingMs: number;
  /** Ask for unaccelerated mouse counts (Chromium `unadjustedMovement`). */
  rawInput: boolean;
}

export interface KbmConfig {
  version: 1;
  enabled: boolean;
  bindings: KbmBindings;
  mouse: KbmMouseSettings;
  /** Left stick magnitude while Walk is held. */
  walkScale: number;
}

/** Mouse speed (counts per second) that reaches full stick at sensitivity 1. */
export const MOUSE_FULL_SPEED = 3000;

export const KBM_RANGES = {
  sensitivity: { min: 0.1, max: 10, step: 0.05 },
  yRatio: { min: 0.25, max: 4, step: 0.05 },
  antiDeadzone: { min: 0, max: 0.5, step: 0.01 },
  curve: { min: 0.5, max: 2, step: 0.05 },
  smoothingMs: { min: 8, max: 100, step: 1 },
  walkScale: { min: 0.2, max: 0.9, step: 0.05 },
} as const;

export const DEFAULT_MOUSE_SETTINGS: Readonly<KbmMouseSettings> = {
  target: 'right',
  sensitivity: 3,
  yRatio: 1,
  invertY: false,
  antiDeadzone: 0.2,
  curve: 1,
  smoothingMs: 34,
  rawInput: true,
};

function emptyBindings(): KbmBindings {
  const out = {} as KbmBindings;
  for (const action of KBM_ACTIONS) out[action] = [];
  return out;
}

export interface KbmPreset {
  id: string;
  label: string;
  description: string;
  bindings: Partial<Record<KbmAction, string[]>>;
  mouseTarget: MouseTarget;
}

export const KBM_PRESETS: readonly KbmPreset[] = [
  {
    id: 'shooter',
    label: 'Mouse aim',
    description: 'WASD to move, mouse to look. Suits shooters and third-person games.',
    mouseTarget: 'right',
    bindings: {
      lsUp: ['KeyW'],
      lsDown: ['KeyS'],
      lsLeft: ['KeyA'],
      lsRight: ['KeyD'],
      walk: ['AltLeft'],
      cross: ['Space'],
      circle: ['KeyC', 'Backspace'],
      square: ['KeyR'],
      triangle: ['KeyF', WHEEL_UP],
      l1: ['KeyQ'],
      r1: ['KeyE'],
      l2: [mouseButtonCode(2)],
      r2: [mouseButtonCode(0)],
      l3: ['ShiftLeft'],
      r3: ['KeyV', mouseButtonCode(1)],
      dpadup: ['ArrowUp', 'Digit1'],
      dpaddown: ['ArrowDown', 'Digit2'],
      dpadleft: ['ArrowLeft', 'Digit3'],
      dpadright: ['ArrowRight', 'Digit4'],
      options: ['Enter', 'KeyP'],
      share: ['Backquote'],
      touchpad: ['Tab', 'KeyM'],
      ps: ['Home', 'KeyH'],
    },
  },
  {
    id: 'keyboard',
    label: 'Keyboard only',
    description: 'Arrows and IJKL, no mouse. Suits menus, platformers and laptops.',
    mouseTarget: 'off',
    bindings: {
      lsUp: ['KeyW'],
      lsDown: ['KeyS'],
      lsLeft: ['KeyA'],
      lsRight: ['KeyD'],
      cross: ['KeyK', 'Space'],
      circle: ['KeyL', 'Backspace'],
      square: ['KeyJ'],
      triangle: ['KeyI'],
      l1: ['KeyQ'],
      r1: ['KeyE'],
      l2: ['KeyU'],
      r2: ['KeyO'],
      l3: ['KeyZ'],
      r3: ['KeyX'],
      dpadup: ['ArrowUp'],
      dpaddown: ['ArrowDown'],
      dpadleft: ['ArrowLeft'],
      dpadright: ['ArrowRight'],
      options: ['Enter'],
      share: ['Backquote'],
      touchpad: ['Tab'],
      ps: ['Home', 'KeyH'],
      rsUp: ['Numpad8'],
      rsDown: ['Numpad5'],
      rsLeft: ['Numpad4'],
      rsRight: ['Numpad6'],
    },
  },
];

export function presetBindings(preset: KbmPreset): KbmBindings {
  const out = emptyBindings();
  for (const [action, codes] of Object.entries(preset.bindings)) {
    out[action as KbmAction] = [...(codes ?? [])];
  }
  return out;
}

export function applyPreset(config: KbmConfig, preset: KbmPreset): KbmConfig {
  return {
    ...config,
    bindings: presetBindings(preset),
    mouse: { ...config.mouse, target: preset.mouseTarget },
  };
}

export function createDefaultKbmConfig(): KbmConfig {
  return {
    version: 1,
    enabled: true,
    bindings: presetBindings(KBM_PRESETS[0]),
    mouse: { ...DEFAULT_MOUSE_SETTINGS },
    walkScale: 0.5,
  };
}

// Escape always releases the pointer lock (the browser enforces this), so it
// can never be a game input. Meta/OS keys are browser and OS shortcuts, and
// macOS drops keyup for other keys released while Cmd is held. CapsLock only
// toggles on macOS, so it cannot be held.
const UNBINDABLE = new Set([
  '',
  'Unidentified',
  'Escape',
  'MetaLeft',
  'MetaRight',
  'OSLeft',
  'OSRight',
  'CapsLock',
  'Fn',
  'FnLock',
]);

export function isMouseCode(code: string): boolean {
  return /^Mouse[0-4]$/.test(code) || code === WHEEL_UP || code === WHEEL_DOWN;
}

export function isBindableInput(code: string): boolean {
  if (typeof code !== 'string' || UNBINDABLE.has(code)) return false;
  if (isMouseCode(code)) return true;
  if (/^(Mouse\d+|Wheel\w*)$/.test(code)) return false;
  return /^[A-Za-z][A-Za-z0-9]{0,31}$/.test(code);
}

function clampNum(value: unknown, min: number, max: number, fallback: number): number {
  const n = typeof value === 'number' ? value : Number.NaN;
  if (!Number.isFinite(n)) return fallback;
  return Math.max(min, Math.min(max, n));
}

/** Normalises anything loaded from storage into a valid config. */
export function sanitizeKbmConfig(raw: unknown): KbmConfig {
  const def = createDefaultKbmConfig();
  if (!raw || typeof raw !== 'object') return def;
  const src = raw as Partial<KbmConfig> & { mouse?: Partial<KbmMouseSettings> };

  let bindings = def.bindings;
  if (src.bindings && typeof src.bindings === 'object') {
    bindings = emptyBindings();
    const seen = new Set<string>();
    for (const action of KBM_ACTIONS) {
      const list = (src.bindings as Record<string, unknown>)[action];
      if (!Array.isArray(list)) continue;
      for (const code of list) {
        if (bindings[action].length >= MAX_BINDINGS_PER_ACTION) break;
        if (typeof code !== 'string' || !isBindableInput(code) || seen.has(code)) continue;
        seen.add(code);
        bindings[action].push(code);
      }
    }
  }

  const m: Partial<KbmMouseSettings> = src.mouse ?? {};
  const target: MouseTarget =
    m.target === 'left' || m.target === 'off' || m.target === 'right' ? m.target : def.mouse.target;
  const r = KBM_RANGES;
  return {
    version: 1,
    enabled: src.enabled !== false,
    bindings,
    mouse: {
      target,
      sensitivity: clampNum(m.sensitivity, r.sensitivity.min, r.sensitivity.max, def.mouse.sensitivity),
      yRatio: clampNum(m.yRatio, r.yRatio.min, r.yRatio.max, def.mouse.yRatio),
      invertY: m.invertY === true,
      antiDeadzone: clampNum(m.antiDeadzone, r.antiDeadzone.min, r.antiDeadzone.max, def.mouse.antiDeadzone),
      curve: clampNum(m.curve, r.curve.min, r.curve.max, def.mouse.curve),
      smoothingMs: clampNum(m.smoothingMs, r.smoothingMs.min, r.smoothingMs.max, def.mouse.smoothingMs),
      rawInput: m.rawInput !== false,
    },
    walkScale: clampNum(src.walkScale, r.walkScale.min, r.walkScale.max, def.walkScale),
  };
}

export function cloneKbmConfig(config: KbmConfig): KbmConfig {
  const bindings = emptyBindings();
  for (const action of KBM_ACTIONS) bindings[action] = [...(config.bindings[action] ?? [])];
  return { ...config, bindings, mouse: { ...config.mouse } };
}

export const KBM_STORAGE_KEY = 'rplay_kbm_config_v1';

export function loadKbmConfig(): KbmConfig {
  try {
    const raw = localStorage.getItem(KBM_STORAGE_KEY);
    if (raw) return sanitizeKbmConfig(JSON.parse(raw));
  } catch {
    // Storage blocked or corrupt: fall back to defaults.
  }
  return createDefaultKbmConfig();
}

export function saveKbmConfig(config: KbmConfig): void {
  try {
    localStorage.setItem(KBM_STORAGE_KEY, JSON.stringify(config));
  } catch {
    // Ignore storage restrictions
  }
}

export interface AssignResult {
  config: KbmConfig;
  /** The action the input was taken from, if it was bound elsewhere. */
  movedFrom: KbmAction | null;
}

/**
 * Binds `code` to `action` in `slot`. One input drives one action, so the code
 * is removed from wherever else it was bound.
 */
export function assignBinding(
  config: KbmConfig,
  action: KbmAction,
  slot: number,
  code: string,
): AssignResult {
  const next = cloneKbmConfig(config);
  if (!isBindableInput(code)) return { config: next, movedFrom: null };
  let movedFrom: KbmAction | null = null;
  for (const other of KBM_ACTIONS) {
    const list = next.bindings[other];
    const idx = list.indexOf(code);
    if (idx === -1) continue;
    if (other !== action) movedFrom = other;
    list.splice(idx, 1);
  }
  const list = next.bindings[action];
  const at = Math.max(0, Math.min(slot, MAX_BINDINGS_PER_ACTION - 1));
  if (at < list.length) {
    list[at] = code;
  } else {
    list.push(code);
  }
  next.bindings[action] = list.slice(0, MAX_BINDINGS_PER_ACTION);
  return { config: next, movedFrom };
}

export function clearBinding(config: KbmConfig, action: KbmAction, slot: number): KbmConfig {
  const next = cloneKbmConfig(config);
  next.bindings[action].splice(slot, 1);
  return next;
}

/** Whether any binding uses a modifier whose browser shortcuts can't all be suppressed. */
export function bindsShortcutModifier(config: KbmConfig): boolean {
  return KBM_ACTIONS.some((a) =>
    config.bindings[a].some((c) => /^(Control|Alt)(Left|Right)$/.test(c)),
  );
}

const NAMED_KEYS: Record<string, string> = {
  Space: 'Space',
  Enter: 'Enter',
  Tab: 'Tab',
  Backspace: 'Backspace',
  Delete: 'Delete',
  Insert: 'Insert',
  Home: 'Home',
  End: 'End',
  PageUp: 'Page Up',
  PageDown: 'Page Down',
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  ShiftLeft: 'L Shift',
  ShiftRight: 'R Shift',
  ControlLeft: 'L Ctrl',
  ControlRight: 'R Ctrl',
  AltLeft: 'L Alt',
  AltRight: 'R Alt',
  ContextMenu: 'Menu',
  Backquote: '`',
  Minus: '-',
  Equal: '=',
  BracketLeft: '[',
  BracketRight: ']',
  Backslash: '\\',
  IntlBackslash: '\\',
  Semicolon: ';',
  Quote: "'",
  Comma: ',',
  Period: '.',
  Slash: '/',
  NumpadEnter: 'Num Enter',
  NumpadAdd: 'Num +',
  NumpadSubtract: 'Num -',
  NumpadMultiply: 'Num *',
  NumpadDivide: 'Num /',
  NumpadDecimal: 'Num .',
  [mouseButtonCode(0)]: 'Left click',
  [mouseButtonCode(1)]: 'Middle click',
  [mouseButtonCode(2)]: 'Right click',
  [mouseButtonCode(3)]: 'Mouse back',
  [mouseButtonCode(4)]: 'Mouse forward',
  [WHEEL_UP]: 'Wheel up',
  [WHEEL_DOWN]: 'Wheel down',
};

/** Layout map from `navigator.keyboard.getLayoutMap()` (Chromium only). */
export type KeyboardLayout = { get(code: string): string | undefined };

/**
 * A short label for a binding. With a layout map, character keys show what is
 * printed on this user's keyboard (KeyW reads "Z" on AZERTY).
 */
export function formatInput(code: string, layout?: KeyboardLayout | null): string {
  if (layout && !isMouseCode(code) && !code.startsWith('Numpad')) {
    const ch = layout.get(code);
    if (ch && ch.trim() !== '') return ch.length === 1 ? ch.toUpperCase() : ch;
  }
  if (code in NAMED_KEYS) return NAMED_KEYS[code];
  let m = /^Key([A-Z])$/.exec(code);
  if (m) return m[1];
  m = /^Digit(\d)$/.exec(code);
  if (m) return m[1];
  m = /^Numpad(\d)$/.exec(code);
  if (m) return `Num ${m[1]}`;
  return code;
}

/**
 * Converts mouse velocity (counts per second, screen axes: +x right, +y down)
 * into a stick vector in -1..1 using the radial anti-deadzone / curve model.
 */
export function mouseStickVector(
  vx: number,
  vy: number,
  settings: Pick<KbmMouseSettings, 'sensitivity' | 'yRatio' | 'invertY' | 'antiDeadzone' | 'curve'>,
): [number, number] {
  const x = (vx * settings.sensitivity) / MOUSE_FULL_SPEED;
  const y = ((settings.invertY ? -vy : vy) * settings.sensitivity * settings.yRatio) / MOUSE_FULL_SPEED;
  const mag = Math.hypot(x, y);
  // A single stray count shouldn't jump the stick to the anti-deadzone ring.
  if (!Number.isFinite(mag) || mag < 0.004) return [0, 0];
  const shaped = Math.pow(Math.min(1, mag), settings.curve);
  const out = settings.antiDeadzone + (1 - settings.antiDeadzone) * shaped;
  return [(x / mag) * out, (y / mag) * out];
}

function toAxis(v: number): number {
  if (v === 0 || !Number.isFinite(v)) return 0;
  const c = Math.max(-1, Math.min(1, v));
  return c < 0 ? Math.max(-32768, Math.round(c * 32768)) : Math.min(32767, Math.round(c * 32767));
}

// Wheel notches have no "up" event, so each becomes a short press then a gap,
// queued so a quick double flick still registers twice.
export const WHEEL_PULSE_MS = 70;
export const WHEEL_GAP_MS = 50;
const WHEEL_NOTCH_PX = 50;
const WHEEL_MAX_QUEUE = 3;

interface WheelChannel {
  queue: number;
  on: boolean;
  until: number;
  accum: number;
}

interface MotionSample {
  t: number;
  dx: number;
  dy: number;
}

export class KbmMapper {
  private config: KbmConfig;
  private codeToActions = new Map<string, KbmAction[]>();
  // Held inputs with a press counter, so opposing directions resolve to the
  // most recent one (last-input priority) instead of cancelling out.
  private pressed = new Map<string, number>();
  private pressCounter = 0;
  private samples: MotionSample[] = [];
  private wheelUp: WheelChannel = { queue: 0, on: false, until: 0, accum: 0 };
  private wheelDown: WheelChannel = { queue: 0, on: false, until: 0, accum: 0 };

  constructor(config: KbmConfig) {
    this.config = config;
    this.rebuildIndex();
  }

  setConfig(config: KbmConfig): void {
    this.config = config;
    this.rebuildIndex();
    // Drop inputs whose binding vanished so nothing stays stuck.
    for (const code of [...this.pressed.keys()]) {
      if (!this.codeToActions.has(code)) this.pressed.delete(code);
    }
    if (config.mouse.target === 'off') this.samples = [];
  }

  getConfig(): KbmConfig {
    return this.config;
  }

  private rebuildIndex(): void {
    this.codeToActions.clear();
    for (const action of KBM_ACTIONS) {
      for (const code of this.config.bindings[action] ?? []) {
        const list = this.codeToActions.get(code);
        if (list) list.push(action);
        else this.codeToActions.set(code, [action]);
      }
    }
  }

  isBound(code: string): boolean {
    return this.codeToActions.has(code);
  }

  isPressed(code: string): boolean {
    return this.pressed.has(code);
  }

  /** Returns true if this newly pressed a bound input. */
  press(code: string): boolean {
    if (!this.codeToActions.has(code) || this.pressed.has(code)) return false;
    this.pressed.set(code, ++this.pressCounter);
    return true;
  }

  /** Returns true if the input was held. */
  release(code: string): boolean {
    return this.pressed.delete(code);
  }

  addMouseMotion(dx: number, dy: number, now: number): void {
    if (this.config.mouse.target === 'off') return;
    if (!Number.isFinite(dx) || !Number.isFinite(dy) || (dx === 0 && dy === 0)) return;
    this.samples.push({ t: now, dx, dy });
    // Bound memory if time stalls (tests, throttled timers).
    if (this.samples.length > 512) this.samples.splice(0, this.samples.length - 512);
  }

  /** Feeds a wheel delta in pixels (negative = up). Returns true if it queued a press. */
  wheel(deltaPx: number, now: number): boolean {
    if (!Number.isFinite(deltaPx) || deltaPx === 0) return false;
    const code = deltaPx < 0 ? WHEEL_UP : WHEEL_DOWN;
    const ch = deltaPx < 0 ? this.wheelUp : this.wheelDown;
    const other = deltaPx < 0 ? this.wheelDown : this.wheelUp;
    other.accum = 0;
    if (!this.codeToActions.has(code)) return false;
    ch.accum += Math.abs(deltaPx);
    let queued = false;
    while (ch.accum >= WHEEL_NOTCH_PX) {
      ch.accum -= WHEEL_NOTCH_PX;
      if (ch.queue < WHEEL_MAX_QUEUE) {
        ch.queue += 1;
        queued = true;
      }
    }
    if (queued) this.advanceWheel(ch, now);
    return queued;
  }

  /** Releases mouse buttons, wheel presses and motion (pointer lock ended). */
  releaseMouse(): void {
    for (const code of [...this.pressed.keys()]) {
      if (isMouseCode(code)) this.pressed.delete(code);
    }
    this.samples = [];
    this.wheelUp = { queue: 0, on: false, until: 0, accum: 0 };
    this.wheelDown = { queue: 0, on: false, until: 0, accum: 0 };
  }

  releaseAll(): void {
    this.pressed.clear();
    this.releaseMouse();
  }

  hasPressed(): boolean {
    return this.pressed.size > 0;
  }

  /** True while time alone can still change the output (motion window, wheel pulses). */
  needsTicking(now: number): boolean {
    this.pruneSamples(now);
    return (
      this.samples.length > 0 ||
      this.wheelUp.on ||
      this.wheelUp.queue > 0 ||
      this.wheelDown.on ||
      this.wheelDown.queue > 0
    );
  }

  private advanceWheel(ch: WheelChannel, now: number): void {
    // Loop so a long gap between ticks still steps through on → off → on.
    for (let i = 0; i < 8; i++) {
      if (now < ch.until) return;
      if (ch.on) {
        ch.on = false;
        ch.until = ch.until + WHEEL_GAP_MS;
      } else if (ch.queue > 0) {
        ch.queue -= 1;
        ch.on = true;
        ch.until = Math.max(ch.until, now) + WHEEL_PULSE_MS;
        if (now < ch.until) return;
      } else {
        return;
      }
    }
  }

  private pruneSamples(now: number): void {
    const cutoff = now - this.config.mouse.smoothingMs;
    let drop = 0;
    while (drop < this.samples.length && this.samples[drop].t <= cutoff) drop++;
    if (drop > 0) this.samples.splice(0, drop);
  }

  private isDown(code: string): boolean {
    if (code === WHEEL_UP) return this.wheelUp.on;
    if (code === WHEEL_DOWN) return this.wheelDown.on;
    return this.pressed.has(code);
  }

  /** Most recent press order among an action's held inputs; 0 when none is held. */
  private actionOrder(action: KbmAction): number {
    let best = 0;
    for (const code of this.config.bindings[action] ?? []) {
      if (code === WHEEL_UP || code === WHEEL_DOWN) {
        if (this.isDown(code)) best = Math.max(best, 1);
        continue;
      }
      const order = this.pressed.get(code);
      if (order !== undefined && order > best) best = order;
    }
    return best;
  }

  private axis(neg: KbmAction, pos: KbmAction): number {
    const n = this.actionOrder(neg);
    const p = this.actionOrder(pos);
    if (n === 0 && p === 0) return 0;
    return p > n ? 1 : -1;
  }

  /** Current mouse velocity in counts per second over the smoothing window. */
  mouseVelocity(now: number): [number, number] {
    this.pruneSamples(now);
    if (this.samples.length === 0) return [0, 0];
    let sx = 0;
    let sy = 0;
    for (const s of this.samples) {
      sx += s.dx;
      sy += s.dy;
    }
    const windowSec = this.config.mouse.smoothingMs / 1000;
    return [sx / windowSec, sy / windowSec];
  }

  compose(now: number): ControllerState {
    const out = createNeutralState();
    if (!this.config.enabled) return out;
    this.advanceWheel(this.wheelUp, now);
    this.advanceWheel(this.wheelDown, now);

    let buttons = 0;
    for (const action of BUTTON_ACTIONS) {
      if (this.actionOrder(action) > 0) buttons |= KBM_BUTTON_BITS[action];
    }
    out.buttons = buttons >>> 0;
    if (buttons & PSButton.L2) out.l2 = 255;
    if (buttons & PSButton.R2) out.r2 = 255;

    let lx = this.axis('lsLeft', 'lsRight');
    let ly = this.axis('lsUp', 'lsDown');
    if (lx !== 0 && ly !== 0) {
      lx *= Math.SQRT1_2;
      ly *= Math.SQRT1_2;
    }
    if (this.actionOrder('walk') > 0) {
      lx *= this.config.walkScale;
      ly *= this.config.walkScale;
    }

    let rx = this.axis('rsLeft', 'rsRight');
    let ry = this.axis('rsUp', 'rsDown');
    if (rx !== 0 && ry !== 0) {
      rx *= Math.SQRT1_2;
      ry *= Math.SQRT1_2;
    }

    const target = this.config.mouse.target;
    if (target !== 'off') {
      const [vx, vy] = this.mouseVelocity(now);
      const [mx, my] = mouseStickVector(vx, vy, this.config.mouse);
      if (target === 'right') {
        if (Math.abs(mx) > Math.abs(rx)) rx = mx;
        if (Math.abs(my) > Math.abs(ry)) ry = my;
      } else {
        if (Math.abs(mx) > Math.abs(lx)) lx = mx;
        if (Math.abs(my) > Math.abs(ly)) ly = my;
      }
    }

    out.lx = toAxis(lx);
    out.ly = toAxis(ly);
    out.rx = toAxis(rx);
    out.ry = toAxis(ry);
    return out;
  }
}

/** What the browser has shown of a keyboard and mouse so far. */
export interface KbmPresence {
  keyboard: boolean;
  mouse: boolean;
  /** Whether this browser can lock the pointer (needed for mouse aiming). */
  pointerLock: boolean;
}

export function pointerLockSupported(): boolean {
  return typeof document !== 'undefined' && 'pointerLockElement' in document &&
    typeof Element !== 'undefined' && typeof Element.prototype.requestPointerLock === 'function';
}

/** Normalises a WheelEvent delta to pixels. */
export function wheelDeltaPx(ev: Pick<WheelEvent, 'deltaY' | 'deltaMode'>): number {
  if (ev.deltaMode === 1) return ev.deltaY * 40;
  if (ev.deltaMode === 2) return ev.deltaY * 800;
  return ev.deltaY;
}

/**
 * Locks the pointer to `el` for mouse aiming. Must run inside a user gesture.
 * Tries unaccelerated movement first where asked, then falls back: Chromium
 * rejects `unadjustedMovement` on platforms without it, and older engines
 * return nothing instead of a promise.
 */
export async function requestPointerCapture(el: Element, raw: boolean): Promise<boolean> {
  type LockFn = (opts?: { unadjustedMovement?: boolean }) => Promise<void> | void;
  const lock = (el.requestPointerLock as unknown as LockFn | undefined)?.bind(el);
  if (!lock) return false;
  if (raw) {
    try {
      await lock({ unadjustedMovement: true });
      return true;
    } catch {
      // Fall through to a plain lock.
    }
  }
  try {
    await lock();
    return true;
  } catch {
    return false;
  }
}
