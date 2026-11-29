import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PSButton } from '../api/types';
import type { ControllerState } from './canonical';
import { createDefaultKbmConfig, KBM_STORAGE_KEY, type KbmPresence } from './kbm';
import { InputManager } from './manager';

describe('InputManager keyboard & mouse', () => {
  let states: ControllerState[];
  let presence: KbmPresence[];
  let manager: InputManager;
  let lockElement: Element | null;

  beforeEach(async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'performance'] });
    vi.stubGlobal('navigator', { getGamepads: () => [], maxTouchPoints: 0 });
    localStorage.removeItem(KBM_STORAGE_KEY);
    lockElement = null;
    Object.defineProperty(document, 'pointerLockElement', {
      configurable: true,
      get: () => lockElement,
    });
    states = [];
    presence = [];
    manager = new InputManager({
      onFrame: (_frame, state) => states.push({ ...state }),
      onControllersChange: ({ kbm }) => presence.push(kbm),
      heartbeatMs: 60_000,
    });
    await manager.start();
  });

  afterEach(async () => {
    await manager.stop();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    localStorage.removeItem(KBM_STORAGE_KEY);
  });

  const last = (): ControllerState => states[states.length - 1];

  function key(type: 'keydown' | 'keyup', code: string, init: KeyboardEventInit = {}): KeyboardEvent {
    const ev = new KeyboardEvent(type, { code, cancelable: true, ...init });
    window.dispatchEvent(ev);
    return ev;
  }

  function mouse(type: 'mousedown' | 'mouseup' | 'mousemove', init: MouseEventInit & { movementX?: number; movementY?: number } = {}): MouseEvent {
    const ev = new MouseEvent(type, { cancelable: true, bubbles: true, ...init });
    // jsdom does not implement movementX/Y.
    Object.defineProperty(ev, 'movementX', { value: init.movementX ?? 0 });
    Object.defineProperty(ev, 'movementY', { value: init.movementY ?? 0 });
    document.dispatchEvent(ev);
    return ev;
  }

  function lock(): void {
    lockElement = document.body;
    document.dispatchEvent(new Event('pointerlockchange'));
  }

  function unlock(): void {
    lockElement = null;
    document.dispatchEvent(new Event('pointerlockchange'));
  }

  it('ignores the mouse until the pointer is locked', () => {
    manager.setKeyboardCaptureActive(true);
    const ev = mouse('mousedown', { button: 0 });
    expect(ev.defaultPrevented).toBe(false);
    expect(states.some((s) => s.r2 > 0)).toBe(false);
  });

  it('maps mouse buttons and movement while locked, and releases on unlock', () => {
    manager.setKeyboardCaptureActive(true);
    lock();
    const down = mouse('mousedown', { button: 0 });
    expect(down.defaultPrevented).toBe(true);
    expect(last().r2).toBe(255);
    expect(last().buttons & PSButton.R2).toBeTruthy();

    mouse('mousemove', { movementX: 40 });
    vi.advanceTimersByTime(8);
    expect(last().rx).toBeGreaterThan(0);

    unlock();
    expect(last().r2).toBe(0);
    expect(last().rx).toBe(0);
  });

  it('lets the stick settle after the mouse stops', () => {
    manager.setKeyboardCaptureActive(true);
    lock();
    mouse('mousemove', { movementX: 40 });
    vi.advanceTimersByTime(8);
    expect(last().rx).toBeGreaterThan(0);
    vi.advanceTimersByTime(200);
    expect(last().rx).toBe(0);
  });

  it('applies new bindings live and persists them', () => {
    manager.setKeyboardCaptureActive(true);
    const cfg = createDefaultKbmConfig();
    cfg.bindings.cross = ['KeyN'];
    manager.setKbmConfig(cfg);
    expect(JSON.parse(localStorage.getItem(KBM_STORAGE_KEY) ?? '{}').bindings.cross).toEqual(['KeyN']);

    expect(key('keydown', 'Space').defaultPrevented).toBe(false);
    key('keydown', 'KeyN');
    expect(last().buttons & PSButton.Cross).toBeTruthy();
  });

  it('treats a bound modifier as a game input rather than a shortcut', () => {
    manager.setKeyboardCaptureActive(true);
    const cfg = createDefaultKbmConfig();
    cfg.bindings.circle = ['ControlLeft'];
    manager.setKbmConfig(cfg);
    key('keydown', 'ControlLeft', { ctrlKey: true });
    const w = key('keydown', 'KeyW', { ctrlKey: true });
    expect(w.defaultPrevented).toBe(true);
    expect(last().buttons & PSButton.Circle).toBeTruthy();
    expect(last().ly).toBeLessThan(0);
  });

  it('does nothing when keyboard & mouse is disabled', () => {
    manager.setKeyboardCaptureActive(true);
    manager.setKbmConfig({ ...createDefaultKbmConfig(), enabled: false });
    expect(key('keydown', 'Space').defaultPrevented).toBe(false);
    expect(states.some((s) => s.buttons !== 0)).toBe(false);
  });

  it('drives the mapping from the settings test area without a stream', () => {
    manager.setKbmTestCapture(true);
    lock();
    mouse('mousedown', { button: 2 });
    expect(last().l2).toBe(255);
    unlock();
    // Unlocking ends the test capture.
    key('keydown', 'Space');
    expect(last().buttons).toBe(0);
  });

  it('reports a keyboard once a key is pressed outside a text field', () => {
    // jsdom matchMedia is absent, so nothing is assumed up front.
    expect(manager.getKbmPresence().keyboard).toBe(false);
    const input = document.createElement('input');
    document.body.appendChild(input);
    input.dispatchEvent(new KeyboardEvent('keydown', { code: 'KeyA', bubbles: true }));
    expect(manager.getKbmPresence().keyboard).toBe(false);
    input.remove();
    key('keydown', 'KeyA');
    expect(manager.getKbmPresence().keyboard).toBe(true);
    expect(presence[presence.length - 1].keyboard).toBe(true);
  });
});
