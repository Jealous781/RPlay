import { PSButton, type ControllerProfile } from '../api/types';
import { createNeutralState, type ControllerState } from './canonical';
import {
  applyBackboneChords,
  applyNintendoSwap,
  applyStickResponse,
  createBackboneChordState,
  createDefaultProfile,
  type BackboneChordState,
} from './profiles';
import { defaultSDLDB, evaluateSDLBinding, type SDLControllerDB } from './sdl_db';

export interface ConnectedGamepadInfo {
  index: number;
  id: string;
  mapping: string;
  profile: ControllerProfile;
}

export interface GamepadPollerOptions {
  onState: (state: ControllerState) => void;
  onControllersChange?: (controllers: ConnectedGamepadInfo[]) => void;
  isIgnoredGamepad?: (gp: Gamepad) => boolean;
  sdlDb?: SDLControllerDB;
  profiles?: Map<string, ControllerProfile>;
}

interface HapticActuatorLike {
  playEffect?: (
    type: string,
    params: {
      startDelay?: number;
      duration: number;
      weakMagnitude?: number;
      strongMagnitude?: number;
    },
  ) => Promise<string>;
  pulse?: (value: number, duration: number) => Promise<boolean> | boolean;
  reset?: () => Promise<string> | Promise<void> | void;
}

type GamepadWithHaptics = Omit<Gamepad, 'vibrationActuator' | 'hapticActuators'> & {
  vibrationActuator?: HapticActuatorLike;
  hapticActuators?: readonly HapticActuatorLike[] | null;
};

const BUTTON_NAME_TO_BIT: Record<string, number> = {
  cross: PSButton.Cross,
  circle: PSButton.Circle,
  square: PSButton.Square,
  triangle: PSButton.Triangle,
  dpadup: PSButton.DpadUp,
  dpaddown: PSButton.DpadDown,
  dpadleft: PSButton.DpadLeft,
  dpadright: PSButton.DpadRight,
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
};

const STANDARD_BUTTON_BITS: readonly (number | 0)[] = [
  PSButton.Cross,
  PSButton.Circle,
  PSButton.Square,
  PSButton.Triangle,
  PSButton.L1,
  PSButton.R1,
  PSButton.L2,
  PSButton.R2,
  PSButton.Share,
  PSButton.Options,
  PSButton.L3,
  PSButton.R3,
  PSButton.DpadUp,
  PSButton.DpadDown,
  PSButton.DpadLeft,
  PSButton.DpadRight,
  PSButton.PS,
  PSButton.Touchpad,
];

const SDL_BUTTON_FIELDS: readonly [string, number][] = [
  ['a', PSButton.Cross],
  ['b', PSButton.Circle],
  ['x', PSButton.Square],
  ['y', PSButton.Triangle],
  ['leftshoulder', PSButton.L1],
  ['rightshoulder', PSButton.R1],
  ['back', PSButton.Share],
  ['start', PSButton.Options],
  ['leftstick', PSButton.L3],
  ['rightstick', PSButton.R3],
  ['dpup', PSButton.DpadUp],
  ['dpdown', PSButton.DpadDown],
  ['dpleft', PSButton.DpadLeft],
  ['dpright', PSButton.DpadRight],
  ['guide', PSButton.PS],
  ['touchpad', PSButton.Touchpad],
  ['misc1', PSButton.Touchpad],
];

function resolveButtonMask(key: string): number {
  const normalized = key.trim().toLowerCase();
  if (normalized in BUTTON_NAME_TO_BIT) {
    return BUTTON_NAME_TO_BIT[normalized];
  }
  const parsed = Number(key);
  return Number.isFinite(parsed) && parsed > 0 ? parsed >>> 0 : 0;
}

function applyCustomButtonMap(
  buttons: number,
  buttonMap: Record<string, number> | undefined,
): number {
  if (!buttonMap) return buttons >>> 0;

  let remapped = buttons >>> 0;
  const entries = Object.entries(buttonMap);
  if (entries.length === 0) return remapped;

  const clearedSources: number[] = [];
  const addedTargets: number[] = [];

  for (const [srcKey, targetBit] of entries) {
    const srcBit = resolveButtonMask(srcKey);
    if (!srcBit || !targetBit) continue;
    clearedSources.push(srcBit);
    if ((buttons & srcBit) !== 0) {
      addedTargets.push(targetBit >>> 0);
    }
  }

  for (const srcBit of clearedSources) {
    remapped &= ~srcBit;
  }
  for (const targetBit of addedTargets) {
    remapped |= targetBit;
  }

  return remapped >>> 0;
}

export class GamepadPoller {
  private readonly sdlDb: SDLControllerDB;
  private readonly profiles: Map<string, ControllerProfile>;
  private readonly chordStates = new Map<number, BackboneChordState>();

  private rafId: number | null = null;
  private intervalId: ReturnType<typeof setInterval> | null = null;
  private running = false;
  private lastConnectedSignature = '';

  private readonly onVisibilityOrBlur = () => {
    if (typeof document !== 'undefined' && document.hidden) {
      this.chordStates.clear();
      this.options.onState(createNeutralState());
    }
  };

  private readonly onGamepadConnection = () => {
    this.syncConnectedList();
  };

  constructor(private readonly options: GamepadPollerOptions) {
    this.sdlDb = options.sdlDb ?? defaultSDLDB;
    this.profiles = options.profiles ?? new Map<string, ControllerProfile>();
  }

  start(): void {
    if (this.running) return;
    this.running = true;

    if (typeof document !== 'undefined') {
      document.addEventListener('visibilitychange', this.onVisibilityOrBlur);
    }
    if (typeof window !== 'undefined') {
      window.addEventListener('blur', this.onVisibilityOrBlur);
      window.addEventListener('gamepadconnected', this.onGamepadConnection);
      window.addEventListener('gamepaddisconnected', this.onGamepadConnection);
    }

    this.syncConnectedList();

    const tick = () => {
      if (!this.running) return;
      this.pollOnce();
      if (typeof requestAnimationFrame === 'function') {
        this.rafId = requestAnimationFrame(tick);
      }
    };

    if (typeof requestAnimationFrame === 'function') {
      this.rafId = requestAnimationFrame(tick);
    }
    this.intervalId = setInterval(() => {
      if (!this.running) return;
      this.pollOnce();
    }, 8);
  }

  stop(): void {
    if (!this.running) return;
    this.running = false;

    if (this.rafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(this.rafId);
      this.rafId = null;
    }
    if (this.intervalId !== null) {
      clearInterval(this.intervalId);
      this.intervalId = null;
    }

    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', this.onVisibilityOrBlur);
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('blur', this.onVisibilityOrBlur);
      window.removeEventListener('gamepadconnected', this.onGamepadConnection);
      window.removeEventListener('gamepaddisconnected', this.onGamepadConnection);
    }

    this.chordStates.clear();
  }

  setProfile(id: string, profile: ControllerProfile): void {
    if (this.profiles.get(id) === profile) return;
    this.profiles.set(id, profile);
    // Listeners only hear about it when what they display changes. Notifying
    // unconditionally let a listener that applies profiles re-enter forever.
    this.syncConnectedList();
  }

  getConnectedControllers(): ConnectedGamepadInfo[] {
    const pads = this.readRawGamepads();
    const list: ConnectedGamepadInfo[] = [];
    for (const gp of pads) {
      if (!gp || !gp.connected) continue;
      if (this.options.isIgnoredGamepad?.(gp)) continue;
      list.push({
        index: gp.index,
        id: gp.id,
        mapping: gp.mapping,
        profile: this.getProfile(gp),
      });
    }
    return list;
  }

  hasHapticGamepad(): boolean {
    const pads = this.readRawGamepads();
    for (const gp of pads) {
      if (!gp || !gp.connected) continue;
      if (this.options.isIgnoredGamepad?.(gp)) continue;
      const gph = gp as GamepadWithHaptics;
      const vib = gph.vibrationActuator;
      if (vib && (typeof vib.playEffect === 'function' || typeof vib.pulse === 'function')) {
        return true;
      }
      if (gph.hapticActuators && gph.hapticActuators.length > 0) {
        return true;
      }
    }
    return false;
  }

  setRumble(left: number, right: number): boolean {
    const pads = this.readRawGamepads();
    const strong = Math.max(0, Math.min(1, left / 255));
    const weak = Math.max(0, Math.min(1, right / 255));
    const stop = strong === 0 && weak === 0;
    const mono = Math.max(strong, weak);
    let triggered = false;

    const triggerActuator = (actuator: HapticActuatorLike | undefined): boolean => {
      if (!actuator) return false;
      if (stop) {
        if (typeof actuator.reset === 'function') {
          void Promise.resolve(actuator.reset()).catch(() => {});
          return true;
        }
        if (typeof actuator.playEffect === 'function') {
          void actuator
            .playEffect('dual-rumble', {
              startDelay: 0,
              duration: 0,
              strongMagnitude: 0,
              weakMagnitude: 0,
            })
            .catch(() => {});
          return true;
        }
        if (typeof actuator.pulse === 'function') {
          void Promise.resolve(actuator.pulse(0, 0)).catch(() => {});
          return true;
        }
        return false;
      }

      if (typeof actuator.playEffect === 'function') {
        void actuator
          .playEffect('dual-rumble', {
            startDelay: 0,
            duration: 250,
            strongMagnitude: strong,
            weakMagnitude: weak,
          })
          .catch(() => {});
        return true;
      }
      if (typeof actuator.pulse === 'function') {
        void Promise.resolve(actuator.pulse(mono, 250)).catch(() => {});
        return true;
      }
      return false;
    };

    for (const gp of pads) {
      if (!gp || !gp.connected) continue;
      if (this.options.isIgnoredGamepad?.(gp)) continue;

      const gph = gp as GamepadWithHaptics;
      if (triggerActuator(gph.vibrationActuator)) {
        triggered = true;
        continue;
      }
      const list = gph.hapticActuators;
      if (list && list.length > 0) {
        for (const actuator of list) {
          if (triggerActuator(actuator)) {
            triggered = true;
          }
        }
      }
    }

    return triggered;
  }

  pollOnce(nowMs = performance.now()): ControllerState {
    if (typeof document !== 'undefined' && document.hidden) {
      const neutral = createNeutralState();
      this.options.onState(neutral);
      return neutral;
    }

    this.syncConnectedList();

    const pads = this.readRawGamepads();
    const merged = createNeutralState();
    let anyPad = false;

    for (const gp of pads) {
      if (!gp || !gp.connected) continue;
      if (this.options.isIgnoredGamepad?.(gp)) continue;

      anyPad = true;
      const padState = this.mapGamepad(gp, nowMs);
      merged.buttons = (merged.buttons | padState.buttons) >>> 0;
      if (Math.abs(padState.lx) > Math.abs(merged.lx)) merged.lx = padState.lx;
      if (Math.abs(padState.ly) > Math.abs(merged.ly)) merged.ly = padState.ly;
      if (Math.abs(padState.rx) > Math.abs(merged.rx)) merged.rx = padState.rx;
      if (Math.abs(padState.ry) > Math.abs(merged.ry)) merged.ry = padState.ry;
      if (padState.l2 > merged.l2) merged.l2 = padState.l2;
      if (padState.r2 > merged.r2) merged.r2 = padState.r2;
    }

    if (!anyPad) {
      this.chordStates.clear();
    }

    this.options.onState(merged);
    return merged;
  }

  private readRawGamepads(): (Gamepad | null)[] {
    if (typeof navigator === 'undefined' || typeof navigator.getGamepads !== 'function') {
      return [];
    }
    try {
      return Array.from(navigator.getGamepads() ?? []);
    } catch {
      return [];
    }
  }

  private getProfile(gp: Gamepad): ControllerProfile {
    const existing = this.profiles.get(gp.id);
    if (existing) return existing;
    const created = createDefaultProfile(gp.id, gp.id);
    this.profiles.set(gp.id, created);
    return created;
  }

  private syncConnectedList(): void {
    const connected = this.getConnectedControllers();
    const sig = connected
      .map((c) => `${c.index}:${c.id}:${c.profile.id}:${c.profile.kind}:${c.profile.name}`)
      .join('|');
    if (sig !== this.lastConnectedSignature) {
      this.lastConnectedSignature = sig;
      this.options.onControllersChange?.(connected);
    }
  }

  private mapGamepad(gp: Gamepad, nowMs: number): ControllerState {
    const profile = this.getProfile(gp);
    const out = createNeutralState();

    let buttons = 0;
    let rawLx = 0;
    let rawLy = 0;
    let rawRx = 0;
    let rawRy = 0;
    let rawL2 = 0;
    let rawR2 = 0;

    const sdlMapping = gp.mapping !== 'standard' ? this.sdlDb.findMapping(gp.id) : null;

    if (sdlMapping) {
      const b = sdlMapping.bindings;
      for (const [field, bit] of SDL_BUTTON_FIELDS) {
        const binding = b[field];
        if (binding && evaluateSDLBinding(gp, binding) > 0.5) {
          buttons |= bit;
        }
      }
      if (b.leftx) rawLx = evaluateSDLBinding(gp, b.leftx);
      if (b.lefty) rawLy = evaluateSDLBinding(gp, b.lefty);
      if (b.rightx) rawRx = evaluateSDLBinding(gp, b.rightx);
      if (b.righty) rawRy = evaluateSDLBinding(gp, b.righty);
      if (b.lefttrigger) {
        rawL2 = evaluateSDLBinding(gp, b.lefttrigger, true);
        if (rawL2 > 0.1) buttons |= PSButton.L2;
      }
      if (b.righttrigger) {
        rawR2 = evaluateSDLBinding(gp, b.righttrigger, true);
        if (rawR2 > 0.1) buttons |= PSButton.R2;
      }
    } else {
      for (let i = 0; i < STANDARD_BUTTON_BITS.length && i < gp.buttons.length; i++) {
        const bit = STANDARD_BUTTON_BITS[i];
        if (!bit) continue;
        const btn = gp.buttons[i];
        if (btn && (btn.pressed || btn.value > 0.5)) {
          buttons |= bit;
        }
      }
      rawLx = gp.axes[0] ?? 0;
      rawLy = gp.axes[1] ?? 0;
      rawRx = gp.axes[2] ?? 0;
      rawRy = gp.axes[3] ?? 0;
      rawL2 = gp.buttons[6]?.value ?? (gp.buttons[6]?.pressed ? 1 : 0);
      rawR2 = gp.buttons[7]?.value ?? (gp.buttons[7]?.pressed ? 1 : 0);
    }

    buttons = applyNintendoSwap(buttons, profile.nintendoSwap);
    buttons = applyCustomButtonMap(buttons, profile.buttonMap);

    let chordState = this.chordStates.get(gp.index);
    if (!chordState) {
      chordState = createBackboneChordState();
      this.chordStates.set(gp.index, chordState);
    }
    buttons = applyBackboneChords(buttons, nowMs, chordState, profile.backboneChordMode);

    const [lx, ly] = applyStickResponse(rawLx, rawLy, profile.deadzoneLeft, profile.responseCurve);
    const [rx, ry] = applyStickResponse(rawRx, rawRy, profile.deadzoneRight, profile.responseCurve);

    out.buttons = buttons >>> 0;
    out.lx = lx;
    out.ly = ly;
    out.rx = rx;
    out.ry = ry;
    out.l2 = Math.max(0, Math.min(255, Math.round(rawL2 * 255)));
    out.r2 = Math.max(0, Math.min(255, Math.round(rawR2 * 255)));

    return out;
  }
}
