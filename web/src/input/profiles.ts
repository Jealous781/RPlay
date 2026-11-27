import {
  PSButton,
  type ControllerKind,
  type ControllerProfile,
  type ResponseCurve,
} from '../api/types';
import { parseGamepadIds } from './sdl_db';

export const BACKBONE_MEDIUM_MIN_MS = 200;
export const BACKBONE_LONG_MS = 850;
export const BACKBONE_PULSE_MS = 100;

export interface BackboneChordState {
  capturePressStart: number | null;
  captureLongFired: boolean;
  captureConsumedByChord: boolean;
  chordActive: boolean;
  touchpadPulseUntil: number;
  homePressStart: number | null;
  homeLongFired: boolean;
  psPulseUntil: number;
}

export function createBackboneChordState(): BackboneChordState {
  return {
    capturePressStart: null,
    captureLongFired: false,
    captureConsumedByChord: false,
    chordActive: false,
    touchpadPulseUntil: 0,
    homePressStart: null,
    homeLongFired: false,
    psPulseUntil: 0,
  };
}

export function detectControllerKind(id: string): ControllerKind {
  const lower = id.toLowerCase();
  const ids = parseGamepadIds(id);
  const vid = ids?.vendorId;

  if (lower.includes('backbone') || vid === 0x358a) {
    return 'backbone';
  }
  if (vid === 0x057e) {
    return 'nintendo';
  }
  if (vid === 0x054c) {
    return 'sony';
  }
  if (
    vid === 0x045e ||
    lower.includes('xbox') ||
    lower.includes('xinput') ||
    lower.includes('x-box') ||
    lower.includes('microsoft')
  ) {
    return 'xinput';
  }
  if (
    lower.includes('nintendo') ||
    lower.includes('switch') ||
    lower.includes('joy-con') ||
    lower.includes('pro controller')
  ) {
    return 'nintendo';
  }
  if (
    lower.includes('mfi') ||
    lower.includes('made for iphone') ||
    lower.includes('extended gamepad') ||
    lower.includes('nimbus')
  ) {
    return 'mfi';
  }
  if (
    lower.includes('sony') ||
    lower.includes('playstation') ||
    lower.includes('dualsense') ||
    lower.includes('dualshock') ||
    lower.includes('ps4') ||
    lower.includes('ps5') ||
    lower.includes('wireless controller')
  ) {
    return 'sony';
  }

  return 'dinput';
}

export function createDefaultProfile(id: string, name: string): ControllerProfile {
  const kind = detectControllerKind(`${id} ${name}`);
  return {
    id,
    name,
    kind,
    nintendoSwap: kind === 'nintendo',
    deadzoneLeft: 0.08,
    deadzoneRight: 0.08,
    responseCurve: 'linear',
    backboneChordMode: kind === 'backbone' || kind === 'mfi',
  };
}

function toInt16Axis(value: number): number {
  if (value === 0) return 0;
  if (value > 0) {
    return Math.min(32767, Math.round(value * 32767));
  }
  const scaled = Math.round(value * 32768);
  return scaled === 0 ? 0 : Math.max(-32768, scaled);
}

export function applyStickResponse(
  rawX: number,
  rawY: number,
  deadzone: number,
  curve: ResponseCurve,
): [number, number] {
  const dz = Math.max(0, Math.min(0.95, Number.isFinite(deadzone) ? deadzone : 0));
  const x = Number.isFinite(rawX) ? rawX : 0;
  const y = Number.isFinite(rawY) ? rawY : 0;

  const mag = Math.hypot(x, y);
  if (mag === 0 || mag <= dz) {
    return [0, 0];
  }

  const clampedMag = Math.min(1, mag);
  const norm = (clampedMag - dz) / (1 - dz);

  let shaped: number;
  switch (curve) {
    case 'precise':
      shaped = Math.pow(norm, 1.8);
      break;
    case 'aggressive':
      shaped = Math.pow(norm, 0.65);
      break;
    case 'linear':
    default:
      shaped = norm;
      break;
  }

  const ux = x / mag;
  const uy = y / mag;
  return [toInt16Axis(ux * shaped), toInt16Axis(uy * shaped)];
}

export function applyNintendoSwap(buttons: number, enabled: boolean): number {
  if (!enabled) return buttons >>> 0;

  let out =
    buttons & ~(PSButton.Cross | PSButton.Circle | PSButton.Square | PSButton.Triangle);

  if (buttons & PSButton.Cross) out |= PSButton.Circle;
  if (buttons & PSButton.Circle) out |= PSButton.Cross;
  if (buttons & PSButton.Square) out |= PSButton.Triangle;
  if (buttons & PSButton.Triangle) out |= PSButton.Square;

  return out >>> 0;
}

export function applyBackboneChords(
  buttons: number,
  nowMs: number,
  state: BackboneChordState,
  enabled: boolean,
): number {
  if (!enabled) {
    state.capturePressStart = null;
    state.captureLongFired = false;
    state.captureConsumedByChord = false;
    state.chordActive = false;
    state.touchpadPulseUntil = 0;
    state.homePressStart = null;
    state.homeLongFired = false;
    state.psPulseUntil = 0;
    return buttons >>> 0;
  }

  const optionsDown = (buttons & PSButton.Options) !== 0;
  const captureDown = (buttons & PSButton.Share) !== 0;
  const homeDown = (buttons & PSButton.PS) !== 0;

  let out = buttons & ~(PSButton.Options | PSButton.Share | PSButton.PS);

  if (nowMs < state.touchpadPulseUntil) {
    out |= PSButton.Touchpad;
  }
  if (nowMs < state.psPulseUntil) {
    out |= PSButton.PS;
  }

  // Gate Home button (PSButton.PS) before chord early-returns so state never goes stale:
  // short taps (< 200ms) are ignored, medium (200-849ms) pulse PS, long (>= 850ms) hold PS.
  if (homeDown) {
    if (state.homePressStart === null) {
      state.homePressStart = nowMs;
      state.homeLongFired = false;
    }
    if (nowMs - state.homePressStart >= BACKBONE_LONG_MS) {
      state.homeLongFired = true;
      out |= PSButton.PS;
    }
  } else {
    if (state.homePressStart !== null && !state.homeLongFired) {
      const heldMs = nowMs - state.homePressStart;
      if (heldMs >= BACKBONE_MEDIUM_MIN_MS && heldMs < BACKBONE_LONG_MS) {
        state.psPulseUntil = nowMs + BACKBONE_PULSE_MS;
        out |= PSButton.PS;
      }
    }
    state.homePressStart = null;
    state.homeLongFired = false;
  }

  if (optionsDown && captureDown) {
    state.chordActive = true;
    state.capturePressStart = null;
    state.captureLongFired = false;
    state.captureConsumedByChord = true;
    out |= PSButton.PS;
    return out >>> 0;
  }

  if (state.chordActive) {
    if (!optionsDown && !captureDown) {
      state.chordActive = false;
      state.captureConsumedByChord = false;
    } else if (!captureDown) {
      state.captureConsumedByChord = false;
    }
    return out >>> 0;
  }

  if (optionsDown) {
    out |= PSButton.Options;
  }

  if (captureDown) {
    if (state.captureConsumedByChord) {
      return out >>> 0;
    }
    if (state.capturePressStart === null) {
      state.capturePressStart = nowMs;
      state.captureLongFired = false;
    }
    if (nowMs - state.capturePressStart >= BACKBONE_LONG_MS) {
      state.captureLongFired = true;
      out |= PSButton.Share;
    }
  } else {
    if (
      state.capturePressStart !== null &&
      !state.captureLongFired &&
      !state.captureConsumedByChord
    ) {
      const heldMs = nowMs - state.capturePressStart;
      if (heldMs >= BACKBONE_MEDIUM_MIN_MS && heldMs < BACKBONE_LONG_MS) {
        state.touchpadPulseUntil = nowMs + BACKBONE_PULSE_MS;
        out |= PSButton.Touchpad;
      }
    }
    state.capturePressStart = null;
    state.captureLongFired = false;
    state.captureConsumedByChord = false;
  }

  return out >>> 0;
}
