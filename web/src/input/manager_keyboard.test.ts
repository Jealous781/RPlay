import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PSButton } from '../api/types';
import type { ControllerState } from './canonical';
import { InputManager } from './manager';

describe('InputManager keyboard capture', () => {
  let states: ControllerState[];
  let manager: InputManager;

  beforeEach(async () => {
    vi.stubGlobal('navigator', { getGamepads: () => [] });
    states = [];
    manager = new InputManager({ onFrame: (_frame, state) => states.push({ ...state }) });
    await manager.start();
  });

  afterEach(async () => {
    await manager.stop();
    vi.unstubAllGlobals();
  });

  function key(type: 'keydown' | 'keyup', code: string, init: KeyboardEventInit = {}): KeyboardEvent {
    const ev = new KeyboardEvent(type, { code, cancelable: true, ...init });
    window.dispatchEvent(ev);
    return ev;
  }
  const last = (): ControllerState => states[states.length - 1];

  it('leaves the keyboard to the page until a stream turns capture on', () => {
    const ev = key('keydown', 'Enter');
    expect(ev.defaultPrevented).toBe(false);
    expect(states.some((s) => s.buttons !== 0)).toBe(false);
    key('keyup', 'Enter');

    manager.setKeyboardCaptureActive(true);
    const captured = key('keydown', 'Enter');
    expect(captured.defaultPrevented).toBe(true);
    expect(last().buttons).not.toBe(0);
  });

  it('releases held keys when capture turns off', () => {
    manager.setKeyboardCaptureActive(true);
    key('keydown', 'KeyW');
    expect(last().ly).toBeLessThan(0);
    manager.setKeyboardCaptureActive(false);
    expect(last().ly).toBe(0);
  });

  it('ignores shortcuts and drops held keys when a modifier is used', () => {
    manager.setKeyboardCaptureActive(true);
    key('keydown', 'KeyW');
    const shortcut = key('keydown', 'KeyL', { metaKey: true });
    expect(shortcut.defaultPrevented).toBe(false);
    expect(last().buttons & PSButton.Cross).toBe(0);
    expect(last().ly).toBe(0);
  });
});
