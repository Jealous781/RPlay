import { describe, expect, it, vi } from 'vitest';
import { PSButton, TOUCHPAD_HEIGHT, TOUCHPAD_WIDTH } from '../../api/types';
import {
  parseDualSenseReport,
  sendDualSenseOutput,
  type HIDDeviceLike,
} from './dualsense';

describe('DualSense WebHID parser and output reports', () => {
  it('parses USB report 0x01 sticks, buttons, IMU, and 2-point touchpad', () => {
    const buf = new Uint8Array(63);
    const dv = new DataView(buf.buffer);

    buf[0] = 0x00; // lx = -32768
    buf[1] = 0x80; // ly = 0
    buf[2] = 0xff; // rx = 32767
    buf[3] = 0x80; // ry = 0
    buf[4] = 0xc0; // l2 = 192
    buf[5] = 0x40; // r2 = 64

    // D-pad up-right (1) + Cross (0x20) + Triangle (0x80)
    buf[7] = 0x01 | 0x20 | 0x80;
    // L1 (0x01) + Options (0x20)
    buf[8] = 0x01 | 0x20;
    // PS (0x01) + MicMute (0x04)
    buf[9] = 0x01 | 0x04;

    dv.setInt16(15, 123, true);
    dv.setInt16(17, -456, true);
    dv.setInt16(19, 789, true);
    dv.setInt16(21, 1000, true);
    dv.setInt16(23, -2000, true);
    dv.setInt16(25, 3000, true);

    // Touch 0 active, id=7, x=1920 (0x780), y=943 (0x3af)
    buf[32] = 7;
    buf[33] = 0x80;
    buf[34] = 0x07 | ((0x0f) << 4);
    buf[35] = 0x3a;
    // Touch 1 inactive
    buf[36] = 0x80;

    const state = parseDualSenseReport(0x01, dv);
    expect(state).not.toBeNull();
    expect(state!.lx).toBe(-32768);
    expect(state!.ly).toBe(0);
    expect(state!.rx).toBe(32767);
    expect(state!.l2).toBe(192);
    expect(state!.r2).toBe(64);
    expect(state!.buttons & PSButton.DpadUp).toBeTruthy();
    expect(state!.buttons & PSButton.DpadRight).toBeTruthy();
    expect(state!.buttons & PSButton.Cross).toBeTruthy();
    expect(state!.buttons & PSButton.Triangle).toBeTruthy();
    expect(state!.buttons & PSButton.L1).toBeTruthy();
    expect(state!.buttons & PSButton.Options).toBeTruthy();
    expect(state!.buttons & PSButton.PS).toBeTruthy();
    expect(state!.buttons & PSButton.MicMute).toBeTruthy();
    expect(state!.hasImu).toBe(true);
    expect(state!.gyroX).toBe(123);
    expect(state!.gyroY).toBe(-456);
    expect(state!.accelZ).toBe(3000);
    expect(state!.touches[0]).toEqual({
      id: 7,
      active: true,
      x: TOUCHPAD_WIDTH,
      y: TOUCHPAD_HEIGHT,
    });
    expect(state!.touches[1].active).toBe(false);
  });

  it('encodes USB 0x02 and Bluetooth 0x31 adaptive trigger, LED, and rumble output reports', async () => {
    const sent: Array<{ reportId: number; bytes: Uint8Array }> = [];
    const dev: HIDDeviceLike = {
      vendorId: 0x054c,
      productId: 0x0ce6,
      productName: 'DualSense Wireless Controller',
      opened: true,
      sendReport: vi.fn(async (reportId: number, data: BufferSource) => {
        const view = ArrayBuffer.isView(data)
          ? new Uint8Array(data.buffer, data.byteOffset, data.byteLength)
          : new Uint8Array(data);
        sent.push({ reportId, bytes: new Uint8Array(view) });
      }),
    };

    await sendDualSenseOutput(dev, false, {
      leftRumble: 180,
      rightRumble: 90,
      leftTrigger: { mode: 0x02, params: [10, 20, 30] },
      rightTrigger: { mode: 0x21, params: [5, 15] },
      led: { r: 10, g: 120, b: 255 },
    });

    expect(sent).toHaveLength(1);
    expect(sent[0].reportId).toBe(0x02);
    expect(sent[0].bytes.byteLength).toBe(47);
    expect(sent[0].bytes[0]).toBe(0x0f); // rumble + right trigger + left trigger
    expect(sent[0].bytes[1]).toBe(0x04); // lightbar
    expect(sent[0].bytes[2]).toBe(90);
    expect(sent[0].bytes[3]).toBe(180);
    expect(sent[0].bytes[10]).toBe(0x21);
    expect(sent[0].bytes[11]).toBe(5);
    expect(sent[0].bytes[21]).toBe(0x02);
    expect(sent[0].bytes[22]).toBe(10);
    expect(sent[0].bytes[44]).toBe(10);
    expect(sent[0].bytes[45]).toBe(120);
    expect(sent[0].bytes[46]).toBe(255);

    await sendDualSenseOutput(dev, true, {
      leftRumble: 50,
      rightRumble: 60,
    });
    expect(sent).toHaveLength(2);
    expect(sent[1].reportId).toBe(0x31);
    expect(sent[1].bytes.byteLength).toBe(77);
    expect(sent[1].bytes[0]).toBe(0x02);
    expect(sent[1].bytes[3]).toBe(60);
    expect(sent[1].bytes[4]).toBe(50);
  });
});
