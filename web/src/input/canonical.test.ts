import { describe, expect, it } from 'vitest';
import {
  FLAG_HAS_IMU,
  FLAG_HAS_TOUCH,
  INPUT_FRAME_SIZE,
  INPUT_FRAME_VERSION,
  PSButton,
  TOUCHPAD_HEIGHT,
  TOUCHPAD_WIDTH,
} from '../api/types';
import {
  createNeutralState,
  decodeInputFrame,
  encodeInputFrame,
  type ControllerState,
} from './canonical';

describe('canonical 42-byte input codec', () => {
  it('encodes exact golden 42-byte little-endian vector matching Go protocol layout', () => {
    const state: ControllerState = {
      seq: 0x1234,
      buttons: PSButton.Cross | PSButton.L1 | PSButton.PS,
      lx: -32768,
      ly: 32767,
      rx: -1000,
      ry: 500,
      l2: 128,
      r2: 255,
      touches: [
        { id: 3, active: true, x: 1920, y: 943 },
        { id: 7, active: false, x: 0, y: 0 },
      ],
      hasImu: true,
      gyroX: -10,
      gyroY: 20,
      gyroZ: -30,
      accelX: 100,
      accelY: -200,
      accelZ: 300,
    };

    const frame = encodeInputFrame(state);
    expect(frame).toHaveLength(INPUT_FRAME_SIZE);

    const expected = new Uint8Array([
      INPUT_FRAME_VERSION, // [0] version = 1
      FLAG_HAS_TOUCH | FLAG_HAS_IMU, // [1] flags = 0x03
      0x34, 0x12, // [2..3] seq = 0x1234 LE
      0x01, 0x01, 0x01, 0x00, // [4..7] buttons = 0x00010101 LE
      0x00, 0x80, // [8..9] lx = -32768 LE
      0xff, 0x7f, // [10..11] ly = 32767 LE
      0x18, 0xfc, // [12..13] rx = -1000 LE
      0xf4, 0x01, // [14..15] ry = 500 LE
      0x80, // [16] l2 = 128
      0xff, // [17] r2 = 255
      0x03, 0x01, 0x80, 0x07, 0xaf, 0x03, // [18..23] touch0: id=3, active=1, x=1920, y=943
      0x07, 0x00, 0x00, 0x00, 0x00, 0x00, // [24..29] touch1: id=7, active=0, x=0, y=0
      0xf6, 0xff, 0x14, 0x00, 0xe2, 0xff, // [30..35] gyro = [-10, 20, -30] LE
      0x64, 0x00, 0x38, 0xff, 0x2c, 0x01, // [36..41] accel = [100, -200, 300] LE
    ]);

    expect(Array.from(frame)).toEqual(Array.from(expected));
  });

  it('encodes neutral state cleanly with zeroed payload', () => {
    const neutral = createNeutralState();
    const frame = encodeInputFrame(neutral, 42);

    expect(frame[0]).toBe(INPUT_FRAME_VERSION);
    expect(frame[1]).toBe(0);
    expect(frame[2]).toBe(42);
    expect(frame[3]).toBe(0);
    for (let i = 4; i < INPUT_FRAME_SIZE; i++) {
      expect(frame[i]).toBe(0);
    }
  });

  it('round-trips negative sticks, triggers, dual touchpad coords, and IMU', () => {
    const input: ControllerState = {
      seq: 65535,
      buttons: PSButton.Triangle | PSButton.Touchpad | PSButton.MicMute,
      lx: -16384,
      ly: -32768,
      rx: 12345,
      ry: -23456,
      l2: 199,
      r2: 1,
      touches: [
        { id: 1, active: true, x: 420, y: 512 },
        { id: 2, active: true, x: 1500, y: 900 },
      ],
      hasImu: true,
      gyroX: -32000,
      gyroY: 32000,
      gyroZ: -1,
      accelX: 0,
      accelY: -1234,
      accelZ: 4321,
    };

    const encoded = encodeInputFrame(input);
    const decoded = decodeInputFrame(encoded);

    expect(decoded).toEqual(input);
  });

  it('clamps out-of-range stick, trigger, and touchpad values', () => {
    const outOfRange: ControllerState = {
      seq: 0x10005,
      buttons: PSButton.Square,
      lx: -99999,
      ly: 99999,
      rx: Number.NaN,
      ry: -40000,
      l2: -25,
      r2: 999,
      touches: [
        { id: 300, active: true, x: 5000, y: -10 },
        { id: -5, active: true, x: -100, y: 2000 },
      ],
      hasImu: false,
      gyroX: 50000,
      gyroY: -50000,
      gyroZ: 0,
      accelX: 0,
      accelY: 0,
      accelZ: 0,
    };

    const decoded = decodeInputFrame(encodeInputFrame(outOfRange));

    expect(decoded.seq).toBe(5);
    expect(decoded.lx).toBe(-32768);
    expect(decoded.ly).toBe(32767);
    expect(decoded.rx).toBe(0);
    expect(decoded.ry).toBe(-32768);
    expect(decoded.l2).toBe(0);
    expect(decoded.r2).toBe(255);
    expect(decoded.touches[0]).toEqual({
      id: 255,
      active: true,
      x: TOUCHPAD_WIDTH,
      y: 0,
    });
    expect(decoded.touches[1]).toEqual({
      id: 0,
      active: true,
      x: 0,
      y: TOUCHPAD_HEIGHT,
    });
    expect(decoded.gyroX).toBe(32767);
    expect(decoded.gyroY).toBe(-32768);
  });

  it('rejects truncated or wrong-version frames', () => {
    expect(() => decodeInputFrame(new Uint8Array(10))).toThrow();

    const badVersion = encodeInputFrame(createNeutralState());
    badVersion[0] = 99;
    expect(() => decodeInputFrame(badVersion)).toThrow();
  });
});
