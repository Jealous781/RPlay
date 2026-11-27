import { PSButton } from '../../api/types';
import { createNeutralState, type ControllerState } from '../canonical';
import { applyNintendoSwap } from '../profiles';
import type { HIDDeviceLike } from './dualsense';

export const SWITCH_PRO_VENDOR_ID = 0x057e;
export const SWITCH_PRO_PRODUCT_ID = 0x2009;

function scaleSwitchStick(raw12Bit: number, invertY: boolean): number {
  const normalized = Math.max(-1, Math.min(1, (raw12Bit - 2048) / 1600));
  const value = invertY ? -normalized : normalized;
  if (value === 0) return 0;
  return value > 0
    ? Math.min(32767, Math.round(value * 32767))
    : Math.max(-32768, Math.round(value * 32768));
}

function decodeSimpleHat(hat: number): number {
  switch (hat) {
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

export function parseSwitchProReport(
  reportId: number,
  data: DataView,
  nintendoSwap = true,
): ControllerState | null {
  if (reportId === 0x30) {
    if (data.byteLength < 24) {
      return null;
    }

    const state = createNeutralState();
    const right = data.getUint8(2);
    const shared = data.getUint8(3);
    const left = data.getUint8(4);

    let buttons = 0;
    // Physical positions: B->Cross, A->Circle, Y->Square, X->Triangle (then optional Nintendo swap)
    if (right & 0x01) buttons |= PSButton.Square; // Y
    if (right & 0x02) buttons |= PSButton.Triangle; // X
    if (right & 0x04) buttons |= PSButton.Cross; // B
    if (right & 0x08) buttons |= PSButton.Circle; // A
    if (right & 0x40) buttons |= PSButton.R1; // R
    if (right & 0x80) {
      buttons |= PSButton.R2; // ZR
      state.r2 = 255;
    }

    if (shared & 0x01) buttons |= PSButton.Share; // Minus
    if (shared & 0x02) buttons |= PSButton.Options; // Plus
    if (shared & 0x04) buttons |= PSButton.R3;
    if (shared & 0x08) buttons |= PSButton.L3;
    if (shared & 0x10) buttons |= PSButton.PS; // Home
    if (shared & 0x20) buttons |= PSButton.Touchpad; // Capture

    if (left & 0x01) buttons |= PSButton.DpadDown;
    if (left & 0x02) buttons |= PSButton.DpadUp;
    if (left & 0x04) buttons |= PSButton.DpadRight;
    if (left & 0x08) buttons |= PSButton.DpadLeft;
    if (left & 0x40) buttons |= PSButton.L1; // L
    if (left & 0x80) {
      buttons |= PSButton.L2; // ZL
      state.l2 = 255;
    }

    state.buttons = applyNintendoSwap(buttons, nintendoSwap);

    const lx12 = data.getUint8(5) | ((data.getUint8(6) & 0x0f) << 8);
    const ly12 = (data.getUint8(6) >> 4) | (data.getUint8(7) << 4);
    const rx12 = data.getUint8(8) | ((data.getUint8(9) & 0x0f) << 8);
    const ry12 = (data.getUint8(9) >> 4) | (data.getUint8(10) << 4);

    state.lx = scaleSwitchStick(lx12, false);
    state.ly = scaleSwitchStick(ly12, true);
    state.rx = scaleSwitchStick(rx12, false);
    state.ry = scaleSwitchStick(ry12, true);

    state.hasImu = true;
    state.accelX = data.getInt16(12, true);
    state.accelY = data.getInt16(14, true);
    state.accelZ = data.getInt16(16, true);
    state.gyroX = data.getInt16(18, true);
    state.gyroY = data.getInt16(20, true);
    state.gyroZ = data.getInt16(22, true);

    return state;
  }

  if (reportId === 0x3f && data.byteLength >= 11) {
    const state = createNeutralState();
    const b0 = data.getUint8(0);
    const b1 = data.getUint8(1);
    const hat = data.getUint8(2);

    let buttons = decodeSimpleHat(hat);
    if (b0 & 0x01) buttons |= PSButton.Cross; // B
    if (b0 & 0x02) buttons |= PSButton.Circle; // A
    if (b0 & 0x04) buttons |= PSButton.Square; // Y
    if (b0 & 0x08) buttons |= PSButton.Triangle; // X
    if (b0 & 0x10) buttons |= PSButton.L1;
    if (b0 & 0x20) buttons |= PSButton.R1;
    if (b0 & 0x40) {
      buttons |= PSButton.L2;
      state.l2 = 255;
    }
    if (b0 & 0x80) {
      buttons |= PSButton.R2;
      state.r2 = 255;
    }

    if (b1 & 0x01) buttons |= PSButton.Share;
    if (b1 & 0x02) buttons |= PSButton.Options;
    if (b1 & 0x04) buttons |= PSButton.L3;
    if (b1 & 0x08) buttons |= PSButton.R3;
    if (b1 & 0x10) buttons |= PSButton.PS;
    if (b1 & 0x20) buttons |= PSButton.Touchpad;

    state.buttons = applyNintendoSwap(buttons, nintendoSwap);
    state.lx = data.getUint16(3, true) - 32768;
    state.ly = data.getUint16(5, true) - 32768;
    state.rx = data.getUint16(7, true) - 32768;
    state.ry = data.getUint16(9, true) - 32768;
    return state;
  }

  return null;
}

async function sendSwitchProSubcommand(
  device: HIDDeviceLike,
  packetNum: number,
  subcommand: number,
  arg: number,
): Promise<void> {
  const buf = new Uint8Array(new ArrayBuffer(11));
  buf[0] = packetNum & 0x0f;
  // Neutral rumble data
  buf[1] = 0x00;
  buf[2] = 0x01;
  buf[3] = 0x40;
  buf[4] = 0x40;
  buf[5] = 0x00;
  buf[6] = 0x01;
  buf[7] = 0x40;
  buf[8] = 0x40;
  buf[9] = subcommand;
  buf[10] = arg;
  await device.sendReport(0x01, buf);
}

export async function enableSwitchProFullMode(device: HIDDeviceLike): Promise<void> {
  if (!device.opened) return;
  await sendSwitchProSubcommand(device, 0, 0x40, 0x01); // Enable 6-axis IMU
  await sendSwitchProSubcommand(device, 1, 0x03, 0x30); // Standard full report mode 0x30
}

function encodeHalfRumble(amplitudeByte: number, highBand: boolean): [number, number, number, number] {
  if (amplitudeByte <= 4) {
    return [0x00, 0x01, 0x40, 0x40];
  }
  const amp = Math.min(1, amplitudeByte / 255);
  const hfAmp = Math.round(amp * 100) << 1;
  const lfAmp = 0x40 + Math.round(amp * 32);
  const freq = highBand ? 0x98 : 0x58;
  return [freq & 0xff, hfAmp & 0xff, 0x40, lfAmp & 0xff];
}

export async function sendSwitchProRumble(
  device: HIDDeviceLike,
  left: number,
  right: number,
  packetNum: number,
): Promise<void> {
  if (!device.opened) return;
  const buf = new Uint8Array(new ArrayBuffer(9));
  buf[0] = packetNum & 0x0f;
  const l = encodeHalfRumble(left, false);
  const r = encodeHalfRumble(right, true);
  buf.set(l, 1);
  buf.set(r, 5);
  await device.sendReport(0x10, buf);
}
