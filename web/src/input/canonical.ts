import {
  FLAG_HAS_IMU,
  FLAG_HAS_TOUCH,
  INPUT_FRAME_SIZE,
  INPUT_FRAME_VERSION,
  TOUCHPAD_HEIGHT,
  TOUCHPAD_WIDTH,
} from '../api/types';

export interface TouchPoint {
  id: number;
  active: boolean;
  x: number;
  y: number;
}

export interface ControllerState {
  seq: number;
  buttons: number;
  lx: number;
  ly: number;
  rx: number;
  ry: number;
  l2: number;
  r2: number;
  touches: [TouchPoint, TouchPoint];
  hasImu: boolean;
  gyroX: number;
  gyroY: number;
  gyroZ: number;
  accelX: number;
  accelY: number;
  accelZ: number;
}

function clampInt16(value: number): number {
  if (!Number.isFinite(value)) return 0;
  const rounded = Math.round(value);
  if (rounded < -32768) return -32768;
  if (rounded > 32767) return 32767;
  return rounded === 0 ? 0 : rounded;
}

function clampUint8(value: number): number {
  if (!Number.isFinite(value)) return 0;
  const rounded = Math.round(value);
  if (rounded < 0) return 0;
  if (rounded > 255) return 255;
  return rounded;
}

function clampUint16(value: number, max = 65535): number {
  if (!Number.isFinite(value)) return 0;
  const rounded = Math.round(value);
  if (rounded < 0) return 0;
  if (rounded > max) return max;
  return rounded;
}

export function createNeutralState(): ControllerState {
  return {
    seq: 0,
    buttons: 0,
    lx: 0,
    ly: 0,
    rx: 0,
    ry: 0,
    l2: 0,
    r2: 0,
    touches: [
      { id: 0, active: false, x: 0, y: 0 },
      { id: 0, active: false, x: 0, y: 0 },
    ],
    hasImu: false,
    gyroX: 0,
    gyroY: 0,
    gyroZ: 0,
    accelX: 0,
    accelY: 0,
    accelZ: 0,
  };
}

export function encodeInputFrame(state: ControllerState, seq?: number): Uint8Array {
  const buf = new Uint8Array(INPUT_FRAME_SIZE);
  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);

  const t0 = state.touches[0];
  const t1 = state.touches[1];
  const hasTouch = Boolean(t0?.active || t1?.active);
  const flags = (hasTouch ? FLAG_HAS_TOUCH : 0) | (state.hasImu ? FLAG_HAS_IMU : 0);
  const rawSeq = seq !== undefined ? seq : state.seq;
  const frameSeq = Number.isFinite(rawSeq) ? Math.trunc(rawSeq) & 0xffff : 0;

  view.setUint8(0, INPUT_FRAME_VERSION);
  view.setUint8(1, flags);
  view.setUint16(2, frameSeq, true);
  view.setUint32(4, state.buttons >>> 0, true);

  view.setInt16(8, clampInt16(state.lx), true);
  view.setInt16(10, clampInt16(state.ly), true);
  view.setInt16(12, clampInt16(state.rx), true);
  view.setInt16(14, clampInt16(state.ry), true);

  view.setUint8(16, clampUint8(state.l2));
  view.setUint8(17, clampUint8(state.r2));

  view.setUint8(18, clampUint8(t0.id));
  view.setUint8(19, t0.active ? 1 : 0);
  view.setUint16(20, clampUint16(t0.x, TOUCHPAD_WIDTH), true);
  view.setUint16(22, clampUint16(t0.y, TOUCHPAD_HEIGHT), true);

  view.setUint8(24, clampUint8(t1.id));
  view.setUint8(25, t1.active ? 1 : 0);
  view.setUint16(26, clampUint16(t1.x, TOUCHPAD_WIDTH), true);
  view.setUint16(28, clampUint16(t1.y, TOUCHPAD_HEIGHT), true);

  view.setInt16(30, clampInt16(state.gyroX), true);
  view.setInt16(32, clampInt16(state.gyroY), true);
  view.setInt16(34, clampInt16(state.gyroZ), true);

  view.setInt16(36, clampInt16(state.accelX), true);
  view.setInt16(38, clampInt16(state.accelY), true);
  view.setInt16(40, clampInt16(state.accelZ), true);

  return buf;
}

export function decodeInputFrame(buf: Uint8Array): ControllerState {
  if (buf.byteLength < INPUT_FRAME_SIZE) {
    throw new Error(
      `Invalid input frame size: expected at least ${INPUT_FRAME_SIZE} bytes, got ${buf.byteLength}`,
    );
  }

  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const version = view.getUint8(0);
  if (version !== INPUT_FRAME_VERSION) {
    throw new Error(
      `Unsupported input frame version: expected ${INPUT_FRAME_VERSION}, got ${version}`,
    );
  }

  const flags = view.getUint8(1);

  return {
    seq: view.getUint16(2, true),
    buttons: view.getUint32(4, true),
    lx: view.getInt16(8, true),
    ly: view.getInt16(10, true),
    rx: view.getInt16(12, true),
    ry: view.getInt16(14, true),
    l2: view.getUint8(16),
    r2: view.getUint8(17),
    touches: [
      {
        id: view.getUint8(18),
        active: view.getUint8(19) !== 0,
        x: view.getUint16(20, true),
        y: view.getUint16(22, true),
      },
      {
        id: view.getUint8(24),
        active: view.getUint8(25) !== 0,
        x: view.getUint16(26, true),
        y: view.getUint16(28, true),
      },
    ],
    hasImu: (flags & FLAG_HAS_IMU) !== 0,
    gyroX: view.getInt16(30, true),
    gyroY: view.getInt16(32, true),
    gyroZ: view.getInt16(34, true),
    accelX: view.getInt16(36, true),
    accelY: view.getInt16(38, true),
    accelZ: view.getInt16(40, true),
  };
}
