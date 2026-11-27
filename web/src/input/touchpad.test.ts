import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TOUCHPAD_HEIGHT, TOUCHPAD_WIDTH } from '../api/types';
import type { TouchPoint } from './canonical';
import {
  TOUCHPAD_CLICK_PULSE_MS,
  TouchpadSurfaceController,
  type TouchRect,
} from './touchpad';

const RECT: TouchRect = { left: 100, top: 50, width: 1000, height: 500 };

describe('TouchpadSurfaceController', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('maps pointer coordinates accurately within bounds and clamps edges', () => {
    const touches: Array<{ slot: 0 | 1; point: TouchPoint }> = [];
    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => touches.push({ slot, point }),
      onClickChange: () => {},
    });

    // Top-left clamped outside rect -> (0, 0)
    expect(controller.pointerDown(1, 50, 0, RECT, 1000)).toBe(true);
    expect(touches[0]).toEqual({
      slot: 0,
      point: { id: 1, active: true, x: 0, y: 0 },
    });

    // Center -> (960, 472)
    controller.pointerMove(1, 600, 300, RECT);
    expect(touches[1]).toEqual({
      slot: 0,
      point: { id: 1, active: true, x: TOUCHPAD_WIDTH / 2, y: Math.round(TOUCHPAD_HEIGHT / 2) },
    });

    // Bottom-right clamped -> (1920, 943)
    controller.pointerMove(1, 1500, 900, RECT);
    expect(touches[2]).toEqual({
      slot: 0,
      point: { id: 1, active: true, x: TOUCHPAD_WIDTH, y: TOUCHPAD_HEIGHT },
    });
  });

  it('pulses positional click for 100ms on single tap while keeping touch active at tap point', () => {
    const touchCalls: Array<{ slot: 0 | 1; point: TouchPoint }> = [];
    const clickStates: boolean[] = [];

    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => touchCalls.push({ slot, point }),
      onClickChange: (pressed) => clickStates.push(pressed),
    });

    // Tap right half (850 -> 75% across width = x: 1440)
    controller.pointerDown(1, 850, 300, RECT, 1000);
    controller.pointerUp(1, 854, 302, RECT, false, 1080);

    // Click asserted, touch remains active at tapped coordinates during pulse
    expect(clickStates).toEqual([true]);
    expect(touchCalls[touchCalls.length - 1].point.active).toBe(true);
    expect(touchCalls[touchCalls.length - 1].point.x).toBeGreaterThan(TOUCHPAD_WIDTH * 0.7);

    vi.advanceTimersByTime(TOUCHPAD_CLICK_PULSE_MS - 1);
    expect(clickStates).toEqual([true]);

    vi.advanceTimersByTime(1);
    expect(clickStates).toEqual([true, false]);
    expect(touchCalls[touchCalls.length - 1]).toEqual({
      slot: 0,
      point: { id: 1, active: false, x: Math.round(0.754 * TOUCHPAD_WIDTH), y: Math.round(0.504 * TOUCHPAD_HEIGHT) },
    });
  });

  it('tracks drags continuously without firing a click on release', () => {
    const clickStates: boolean[] = [];
    const touchCalls: Array<{ slot: 0 | 1; point: TouchPoint }> = [];

    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => touchCalls.push({ slot, point }),
      onClickChange: (pressed) => clickStates.push(pressed),
    });

    controller.pointerDown(1, 300, 200, RECT, 1000);
    controller.pointerMove(1, 350, 200, RECT); // moved 50px > 14px
    controller.pointerUp(1, 350, 200, RECT, false, 1100);

    expect(clickStates).toEqual([]);
    expect(touchCalls[touchCalls.length - 1].point.active).toBe(false);
  });

  it('tracks two simultaneous fingers independently across slots 0 and 1', () => {
    const slotTouches = new Map<0 | 1, TouchPoint>();
    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => slotTouches.set(slot, point),
      onClickChange: () => {},
    });

    expect(controller.pointerDown(10, 200, 150, RECT, 1000)).toBe(true);
    expect(controller.pointerDown(11, 800, 400, RECT, 1010)).toBe(true);
    // 3rd finger rejected
    expect(controller.pointerDown(12, 500, 300, RECT, 1020)).toBe(false);

    expect(slotTouches.get(0)?.active).toBe(true);
    expect(slotTouches.get(1)?.active).toBe(true);
    expect(slotTouches.get(0)?.id).not.toBe(slotTouches.get(1)?.id);

    controller.pointerUp(10, 200, 150, RECT, false, 1050);
    expect(slotTouches.get(0)?.active).toBe(false);
    expect(slotTouches.get(1)?.active).toBe(true);
  });

  it('supports double-tap and hold to hold PSButton.Touchpad while dragging', () => {
    const clickStates: boolean[] = [];
    const touchCalls: Array<{ slot: 0 | 1; point: TouchPoint }> = [];

    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => touchCalls.push({ slot, point }),
      onClickChange: (pressed) => clickStates.push(pressed),
    });

    // First tap
    controller.pointerDown(1, 500, 250, RECT, 1000);
    controller.pointerUp(1, 500, 250, RECT, false, 1080);
    expect(clickStates).toEqual([true]);

    // Second tap within 320ms window enters held click mode immediately
    controller.pointerDown(2, 505, 255, RECT, 1220);
    expect(clickStates).toEqual([true]);

    // Advance past first tap pulse duration -> click MUST remain held!
    vi.advanceTimersByTime(TOUCHPAD_CLICK_PULSE_MS + 50);
    expect(clickStates).toEqual([true]);

    // Drag while holding click
    controller.pointerMove(2, 700, 350, RECT);
    expect(clickStates).toEqual([true]);

    // Lift finger -> click and touch both release cleanly
    controller.pointerUp(2, 700, 350, RECT, false, 2000);
    expect(clickStates).toEqual([true, false]);
    expect(touchCalls[touchCalls.length - 1].point.active).toBe(false);
  });

  it('releases active touches and click button cleanly on reset()', () => {
    const clickStates: boolean[] = [];
    const lastBySlot = new Map<0 | 1, TouchPoint>();

    const controller = new TouchpadSurfaceController({
      onTouch: (slot, point) => lastBySlot.set(slot, point),
      onClickChange: (pressed) => clickStates.push(pressed),
    });

    controller.pointerDown(1, 500, 250, RECT, 1000);
    controller.pointerUp(1, 500, 250, RECT, false, 1050);
    controller.pointerDown(2, 500, 250, RECT, 1180);

    controller.reset();

    expect(clickStates[clickStates.length - 1]).toBe(false);
    expect(lastBySlot.get(0)?.active).toBe(false);
  });
});
