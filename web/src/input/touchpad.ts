import { TOUCHPAD_HEIGHT, TOUCHPAD_WIDTH } from '../api/types';
import type { TouchPoint } from './canonical';

export const TOUCHPAD_TAP_MAX_MS = 260;
export const TOUCHPAD_TAP_MAX_DIST_PX = 14;
export const TOUCHPAD_CLICK_PULSE_MS = 100;
export const TOUCHPAD_DOUBLE_TAP_WINDOW_MS = 320;
export const TOUCHPAD_DOUBLE_TAP_MAX_DIST_PX = 64;

export interface TouchRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

export interface ActiveTouchVisual {
  pointerId: number;
  slot: 0 | 1;
  touchId: number;
  x: number;
  y: number;
  pctX: number;
  pctY: number;
  clickHeld: boolean;
}

export interface TouchpadClickRipple {
  pctX: number;
  pctY: number;
  held: boolean;
}

export interface TouchpadSurfaceCallbacks {
  onTouch: (slot: 0 | 1, point: TouchPoint) => void;
  onClickChange: (pressed: boolean) => void;
  onVisualsChange?: (touches: ActiveTouchVisual[]) => void;
  onClickFeedback?: (ripple: TouchpadClickRipple) => void;
}

interface TrackedTouch extends ActiveTouchVisual {
  startClientX: number;
  startClientY: number;
  startTime: number;
  moved: boolean;
}

interface LastTapInfo {
  time: number;
  clientX: number;
  clientY: number;
}

/** Maps browser pointer events onto the 2-finger DualSense touchpad with tap-to-click and double-tap-and-hold. */
export class TouchpadSurfaceController {
  private readonly activeTouches = new Map<number, TrackedTouch>();
  private readonly deferredReleaseTimers: Record<0 | 1, ReturnType<typeof setTimeout> | null> = {
    0: null,
    1: null,
  };
  private readonly deferredPoints: Record<0 | 1, TouchPoint | null> = {
    0: null,
    1: null,
  };

  private nextTouchId = 1;
  private clickPulseTimer: ReturnType<typeof setTimeout> | null = null;
  private clickHeldPointerId: number | null = null;
  private clickAsserted = false;
  private lastTap: LastTapInfo | null = null;

  constructor(private readonly callbacks: TouchpadSurfaceCallbacks) {}

  pointerDown(
    pointerId: number,
    clientX: number,
    clientY: number,
    rect: TouchRect,
    nowMs = performance.now(),
  ): boolean {
    if (this.activeTouches.has(pointerId)) {
      return false;
    }

    const slot = this.allocateFreeSlot();
    if (slot === null) {
      return false;
    }

    this.cancelDeferredRelease(slot);

    const coords = this.mapCoords(clientX, clientY, rect);
    const touchId = this.nextId();

    const isDoubleTapHold =
      this.activeTouches.size === 0 &&
      this.lastTap !== null &&
      nowMs - this.lastTap.time <= TOUCHPAD_DOUBLE_TAP_WINDOW_MS &&
      Math.hypot(clientX - this.lastTap.clientX, clientY - this.lastTap.clientY) <=
        TOUCHPAD_DOUBLE_TAP_MAX_DIST_PX;

    const entry: TrackedTouch = {
      pointerId,
      slot,
      touchId,
      x: coords.x,
      y: coords.y,
      pctX: coords.pctX,
      pctY: coords.pctY,
      clickHeld: isDoubleTapHold,
      startClientX: clientX,
      startClientY: clientY,
      startTime: nowMs,
      moved: false,
    };

    this.activeTouches.set(pointerId, entry);

    if (isDoubleTapHold) {
      this.lastTap = null;
      this.cancelClickPulseTimer();
      this.clickHeldPointerId = pointerId;
      this.callbacks.onTouch(slot, {
        id: touchId,
        active: true,
        x: coords.x,
        y: coords.y,
      });
      this.setClick(true);
      this.callbacks.onClickFeedback?.({
        pctX: coords.pctX,
        pctY: coords.pctY,
        held: true,
      });
    } else {
      this.callbacks.onTouch(slot, {
        id: touchId,
        active: true,
        x: coords.x,
        y: coords.y,
      });
    }

    this.notifyVisuals();
    return true;
  }

  pointerMove(pointerId: number, clientX: number, clientY: number, rect: TouchRect): void {
    const current = this.activeTouches.get(pointerId);
    if (!current) return;

    const coords = this.mapCoords(clientX, clientY, rect);
    const dist = Math.hypot(clientX - current.startClientX, clientY - current.startClientY);

    current.x = coords.x;
    current.y = coords.y;
    current.pctX = coords.pctX;
    current.pctY = coords.pctY;
    if (dist > TOUCHPAD_TAP_MAX_DIST_PX) {
      current.moved = true;
    }

    this.callbacks.onTouch(current.slot, {
      id: current.touchId,
      active: true,
      x: coords.x,
      y: coords.y,
    });
    this.notifyVisuals();
  }

  pointerUp(
    pointerId: number,
    clientX: number,
    clientY: number,
    rect: TouchRect,
    isCancel = false,
    nowMs = performance.now(),
  ): void {
    const current = this.activeTouches.get(pointerId);
    if (!current) return;

    this.activeTouches.delete(pointerId);
    const coords = this.mapCoords(clientX, clientY, rect);

    if (current.clickHeld) {
      if (this.clickHeldPointerId === pointerId) {
        this.clickHeldPointerId = null;
      }
      if (this.clickPulseTimer === null) {
        this.setClick(false);
      }
      this.callbacks.onTouch(current.slot, {
        id: current.touchId,
        active: false,
        x: coords.x,
        y: coords.y,
      });
      this.notifyVisuals();
      return;
    }

    const elapsed = nowMs - current.startTime;
    const isSingleTap =
      !isCancel &&
      !current.moved &&
      elapsed <= TOUCHPAD_TAP_MAX_MS &&
      this.activeTouches.size === 0;

    if (isSingleTap) {
      this.lastTap = { time: nowMs, clientX, clientY };

      // Keep the touch point active during the click pulse so PS4/PS5 games
      // register positional left- vs. right-half touchpad clicks.
      const point: TouchPoint = {
        id: current.touchId,
        active: true,
        x: coords.x,
        y: coords.y,
      };
      this.callbacks.onTouch(current.slot, point);
      this.setClick(true);
      this.callbacks.onClickFeedback?.({
        pctX: coords.pctX,
        pctY: coords.pctY,
        held: false,
      });

      this.cancelClickPulseTimer();
      this.clickPulseTimer = setTimeout(() => {
        this.clickPulseTimer = null;
        if (this.clickHeldPointerId === null) {
          this.setClick(false);
        }
      }, TOUCHPAD_CLICK_PULSE_MS);

      this.cancelDeferredRelease(current.slot);
      this.deferredPoints[current.slot] = { ...point, active: false };
      this.deferredReleaseTimers[current.slot] = setTimeout(() => {
        this.deferredReleaseTimers[current.slot] = null;
        const releasePoint = this.deferredPoints[current.slot];
        this.deferredPoints[current.slot] = null;
        if (releasePoint && !this.isSlotInUse(current.slot)) {
          this.callbacks.onTouch(current.slot, releasePoint);
        }
      }, TOUCHPAD_CLICK_PULSE_MS);
    } else {
      if (isCancel) {
        this.lastTap = null;
      }
      this.callbacks.onTouch(current.slot, {
        id: current.touchId,
        active: false,
        x: coords.x,
        y: coords.y,
      });
    }

    this.notifyVisuals();
  }

  reset(): void {
    this.cancelClickPulseTimer();
    this.clickHeldPointerId = null;
    this.lastTap = null;

    if (this.clickAsserted) {
      this.setClick(false);
    }

    for (const slot of [0, 1] as const) {
      if (this.deferredReleaseTimers[slot] !== null) {
        clearTimeout(this.deferredReleaseTimers[slot]!);
        this.deferredReleaseTimers[slot] = null;
        const pt = this.deferredPoints[slot];
        this.deferredPoints[slot] = null;
        if (pt) {
          this.callbacks.onTouch(slot, { ...pt, active: false });
        }
      }
    }

    for (const touch of this.activeTouches.values()) {
      this.callbacks.onTouch(touch.slot, {
        id: touch.touchId,
        active: false,
        x: touch.x,
        y: touch.y,
      });
    }
    this.activeTouches.clear();
    this.notifyVisuals();
  }

  private allocateFreeSlot(): 0 | 1 | null {
    let slot0Used = false;
    let slot1Used = false;
    for (const t of this.activeTouches.values()) {
      if (t.slot === 0) slot0Used = true;
      if (t.slot === 1) slot1Used = true;
    }
    if (!slot0Used) return 0;
    if (!slot1Used) return 1;
    return null;
  }

  private isSlotInUse(slot: 0 | 1): boolean {
    for (const t of this.activeTouches.values()) {
      if (t.slot === slot) return true;
    }
    return false;
  }

  private nextId(): number {
    const id = this.nextTouchId;
    this.nextTouchId = (this.nextTouchId + 1) & 0x7f;
    if (this.nextTouchId === 0) this.nextTouchId = 1;
    return id;
  }

  private mapCoords(
    clientX: number,
    clientY: number,
    rect: TouchRect,
  ): { x: number; y: number; pctX: number; pctY: number } {
    const width = Math.max(1, rect.width);
    const height = Math.max(1, rect.height);
    const normX = Math.min(1, Math.max(0, (clientX - rect.left) / width));
    const normY = Math.min(1, Math.max(0, (clientY - rect.top) / height));
    return {
      x: Math.round(normX * TOUCHPAD_WIDTH),
      y: Math.round(normY * TOUCHPAD_HEIGHT),
      pctX: normX * 100,
      pctY: normY * 100,
    };
  }

  private setClick(pressed: boolean): void {
    if (this.clickAsserted === pressed) return;
    this.clickAsserted = pressed;
    this.callbacks.onClickChange(pressed);
  }

  private cancelClickPulseTimer(): void {
    if (this.clickPulseTimer !== null) {
      clearTimeout(this.clickPulseTimer);
      this.clickPulseTimer = null;
    }
  }

  private cancelDeferredRelease(slot: 0 | 1): void {
    if (this.deferredReleaseTimers[slot] !== null) {
      clearTimeout(this.deferredReleaseTimers[slot]!);
      this.deferredReleaseTimers[slot] = null;
    }
    this.deferredPoints[slot] = null;
  }

  private notifyVisuals(): void {
    if (!this.callbacks.onVisualsChange) return;
    const visuals: ActiveTouchVisual[] = [];
    for (const t of this.activeTouches.values()) {
      visuals.push({
        pointerId: t.pointerId,
        slot: t.slot,
        touchId: t.touchId,
        x: t.x,
        y: t.y,
        pctX: t.pctX,
        pctY: t.pctY,
        clickHeld: t.clickHeld,
      });
    }
    this.callbacks.onVisualsChange(visuals);
  }
}
