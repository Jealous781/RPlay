import { PSButton, TOUCHPAD_HEIGHT, TOUCHPAD_WIDTH } from '../../api/types';
import { createNeutralState, type ControllerState, type TouchPoint } from '../canonical';
import type { HIDDeviceLike } from './dualsense';

export const DS4_VENDOR_ID = 0x054c;
export const DS4_PIDS = [0x05c4, 0x09cc] as const;

export interface DS4OutputOptions {
  leftRumble?: number;
  rightRumble?: number;
  led?: { r: number; g: number; b: number };
}

function u8ToInt16(v: number): number {
  if (v === 128) return 0;
  if (v < 128) {
    return Math.max(-32768, Math.round(((v - 128) / 128) * 32768));
  }
  return Math.min(32767, Math.round(((v - 128) / 127) * 32767));
}

function decodeDpadHat(hat: number): number {
  switch (hat & 0x0f) {
    case 0:
      return PSButton.DpadUp;
    case 1:
      return PSButton.DpadUp | PSButton.DpadRight;
    case 2:
      return PSButton.DpadRight;
    case 3:
      return PSButton.DpadRight | PSButton.DpadDown;
    case 4:
      return PSButton.DpadDown;
    case 5:
      return PSButton.DpadDown | PSButton.DpadLeft;
    case 6:
      return PSButton.DpadLeft;
    case 7:
      return PSButton.DpadLeft | PSButton.DpadUp;
    default:
      return 0;
  }
}

function parseTouchPoint(data: DataView, offset: number): TouchPoint {
  const b0 = data.getUint8(offset);
  const b1 = data.getUint8(offset + 1);
  const b2 = data.getUint8(offset + 2);
  const b3 = data.getUint8(offset + 3);

  const active = (b0 & 0x80) === 0;
  const id = b0 & 0x7f;
  const x = Math.min(TOUCHPAD_WIDTH, b1 | ((b2 & 0x0f) << 8));
  const y = Math.min(TOUCHPAD_HEIGHT, ((b2 & 0xf0) >> 4) | (b3 << 4));

  return { id, active, x, y };
}

function clampByte(v: number | undefined): number {
  if (v === undefined || !Number.isFinite(v)) return 0;
  return Math.max(0, Math.min(255, Math.round(v)));
}

function computePsBtCrc32(reportId: number, payload: Uint8Array, length: number): number {
  let crc = 0xffffffff;
  const update = (byte: number) => {
    crc ^= byte;
    for (let i = 0; i < 8; i++) {
      crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
    }
  };

  update(0xa2);
  update(reportId);
  for (let i = 0; i < length; i++) {
    update(payload[i]);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

export function parseDS4Report(reportId: number, data: DataView): ControllerState | null {
  if (reportId !== 0x01 && reportId !== 0x11) {
    return null;
  }

  const off = reportId === 0x11 ? 2 : 0;
  if (data.byteLength < 24 + off) {
    return null;
  }

  const state = createNeutralState();
  state.lx = u8ToInt16(data.getUint8(0 + off));
  state.ly = u8ToInt16(data.getUint8(1 + off));
  state.rx = u8ToInt16(data.getUint8(2 + off));
  state.ry = u8ToInt16(data.getUint8(3 + off));

  const b0 = data.getUint8(4 + off);
  const b1 = data.getUint8(5 + off);
  const b2 = data.getUint8(6 + off);

  let buttons = decodeDpadHat(b0 & 0x0f);
  if (b0 & 0x10) buttons |= PSButton.Square;
  if (b0 & 0x20) buttons |= PSButton.Cross;
  if (b0 & 0x40) buttons |= PSButton.Circle;
  if (b0 & 0x80) buttons |= PSButton.Triangle;

  if (b1 & 0x01) buttons |= PSButton.L1;
  if (b1 & 0x02) buttons |= PSButton.R1;
  if (b1 & 0x04) buttons |= PSButton.L2;
  if (b1 & 0x08) buttons |= PSButton.R2;
  if (b1 & 0x10) buttons |= PSButton.Share;
  if (b1 & 0x20) buttons |= PSButton.Options;
  if (b1 & 0x40) buttons |= PSButton.L3;
  if (b1 & 0x80) buttons |= PSButton.R3;

  if (b2 & 0x01) buttons |= PSButton.PS;
  if (b2 & 0x02) buttons |= PSButton.Touchpad;

  state.buttons = buttons >>> 0;
  state.l2 = data.getUint8(7 + off);
  state.r2 = data.getUint8(8 + off);

  state.hasImu = true;
  state.gyroX = data.getInt16(12 + off, true);
  state.gyroY = data.getInt16(14 + off, true);
  state.gyroZ = data.getInt16(16 + off, true);
  state.accelX = data.getInt16(18 + off, true);
  state.accelY = data.getInt16(20 + off, true);
  state.accelZ = data.getInt16(22 + off, true);

  if (data.byteLength >= 43 + off) {
    const packetCount = data.getUint8(33 + off);
    if (packetCount > 0) {
      state.touches[0] = parseTouchPoint(data, 35 + off);
      state.touches[1] = parseTouchPoint(data, 39 + off);
    }
  }

  return state;
}

export async function sendDS4Output(
  device: HIDDeviceLike,
  isBluetooth: boolean,
  opts: DS4OutputOptions,
): Promise<void> {
  if (!device.opened) return;

  const flags =
    (opts.leftRumble !== undefined || opts.rightRumble !== undefined ? 0x01 : 0) |
    (opts.led ? 0x02 : 0);

  if (!isBluetooth) {
    const buf = new Uint8Array(new ArrayBuffer(31));
    buf[0] = flags;
    buf[3] = clampByte(opts.rightRumble);
    buf[4] = clampByte(opts.leftRumble);
    if (opts.led) {
      buf[5] = clampByte(opts.led.r);
      buf[6] = clampByte(opts.led.g);
      buf[7] = clampByte(opts.led.b);
    }
    await device.sendReport(0x05, buf);
    return;
  }

  const buf = new Uint8Array(new ArrayBuffer(77));
  buf[0] = 0x80;
  buf[1] = 0x00;
  buf[2] = flags;
  buf[5] = clampByte(opts.rightRumble);
  buf[6] = clampByte(opts.leftRumble);
  if (opts.led) {
    buf[7] = clampByte(opts.led.r);
    buf[8] = clampByte(opts.led.g);
    buf[9] = clampByte(opts.led.b);
  }
  const crc = computePsBtCrc32(0x11, buf, 73);
  const view = new DataView(buf.buffer);
  view.setUint32(73, crc, true);
  await device.sendReport(0x11, buf);
}
