import { PSButton, TOUCHPAD_HEIGHT, TOUCHPAD_WIDTH } from '../../api/types';
import { createNeutralState, type ControllerState, type TouchPoint } from '../canonical';

export const DUALSENSE_VENDOR_ID = 0x054c;
export const DUALSENSE_PIDS = [0x0ce6, 0x0df2] as const;

export interface HIDDeviceLike {
  vendorId: number;
  productId: number;
  productName: string;
  opened: boolean;
  sendReport(reportId: number, data: BufferSource): Promise<void>;
}

export interface DualSenseOutputOptions {
  leftRumble?: number;
  rightRumble?: number;
  led?: { r: number; g: number; b: number };
  leftTrigger?: { mode: number; params: number[] };
  rightTrigger?: { mode: number; params: number[] };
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

export function parseDualSenseReport(reportId: number, data: DataView): ControllerState | null {
  if (reportId !== 0x01 && reportId !== 0x31) {
    return null;
  }

  const off = reportId === 0x31 ? 1 : 0;
  if (data.byteLength < 40 + off) {
    return null;
  }

  const state = createNeutralState();
  state.lx = u8ToInt16(data.getUint8(0 + off));
  state.ly = u8ToInt16(data.getUint8(1 + off));
  state.rx = u8ToInt16(data.getUint8(2 + off));
  state.ry = u8ToInt16(data.getUint8(3 + off));
  state.l2 = data.getUint8(4 + off);
  state.r2 = data.getUint8(5 + off);

  const b0 = data.getUint8(7 + off);
  const b1 = data.getUint8(8 + off);
  const b2 = data.getUint8(9 + off);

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
  if (b2 & 0x04) buttons |= PSButton.MicMute;

  state.buttons = buttons >>> 0;
  state.hasImu = true;
  state.gyroX = data.getInt16(15 + off, true);
  state.gyroY = data.getInt16(17 + off, true);
  state.gyroZ = data.getInt16(19 + off, true);
  state.accelX = data.getInt16(21 + off, true);
  state.accelY = data.getInt16(23 + off, true);
  state.accelZ = data.getInt16(25 + off, true);

  state.touches[0] = parseTouchPoint(data, 32 + off);
  state.touches[1] = parseTouchPoint(data, 36 + off);

  return state;
}

function writeDualSenseBody(buf: Uint8Array, base: number, opts: DualSenseOutputOptions): void {
  let validFlag0 = 0;
  let validFlag1 = 0;

  if (opts.leftRumble !== undefined || opts.rightRumble !== undefined) {
    validFlag0 |= 0x03;
    buf[base + 2] = clampByte(opts.rightRumble);
    buf[base + 3] = clampByte(opts.leftRumble);
  }

  if (opts.rightTrigger) {
    validFlag0 |= 0x04;
    buf[base + 10] = clampByte(opts.rightTrigger.mode);
    for (let i = 0; i < Math.min(10, opts.rightTrigger.params.length); i++) {
      buf[base + 11 + i] = clampByte(opts.rightTrigger.params[i]);
    }
  }

  if (opts.leftTrigger) {
    validFlag0 |= 0x08;
    buf[base + 21] = clampByte(opts.leftTrigger.mode);
    for (let i = 0; i < Math.min(10, opts.leftTrigger.params.length); i++) {
      buf[base + 22 + i] = clampByte(opts.leftTrigger.params[i]);
    }
  }

  if (opts.led) {
    validFlag1 |= 0x04;
    buf[base + 38] = 0x02;
    buf[base + 41] = 0x02;
    buf[base + 44] = clampByte(opts.led.r);
    buf[base + 45] = clampByte(opts.led.g);
    buf[base + 46] = clampByte(opts.led.b);
  }

  buf[base + 0] = validFlag0;
  buf[base + 1] = validFlag1;
}

export async function sendDualSenseOutput(
  device: HIDDeviceLike,
  isBluetooth: boolean,
  opts: DualSenseOutputOptions,
): Promise<void> {
  if (!device.opened) return;

  if (!isBluetooth) {
    const buf = new Uint8Array(new ArrayBuffer(47));
    writeDualSenseBody(buf, 0, opts);
    await device.sendReport(0x02, buf);
    return;
  }

  const buf = new Uint8Array(new ArrayBuffer(77));
  buf[0] = 0x02;
  writeDualSenseBody(buf, 1, opts);
  const crc = computePsBtCrc32(0x31, buf, 73);
  const view = new DataView(buf.buffer);
  view.setUint32(73, crc, true);
  await device.sendReport(0x31, buf);
}
