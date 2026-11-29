import { describe, expect, it } from 'vitest';
import { PSButton } from '../api/types';
import {
  KBM_ACTIONS,
  KBM_PRESETS,
  KbmMapper,
  MOUSE_FULL_SPEED,
  WHEEL_GAP_MS,
  WHEEL_PULSE_MS,
  WHEEL_UP,
  applyPreset,
  assignBinding,
  bindsShortcutModifier,
  clearBinding,
  createDefaultKbmConfig,
  formatInput,
  isBindableInput,
  mouseButtonCode,
  mouseStickVector,
  sanitizeKbmConfig,
  wheelDeltaPx,
  type KbmConfig,
} from './kbm';

const MOUSE = {
  sensitivity: 1,
  yRatio: 1,
  invertY: false,
  antiDeadzone: 0.2,
  curve: 1,
};

function mapper(mutate?: (c: KbmConfig) => void): KbmMapper {
  const config = createDefaultKbmConfig();
  mutate?.(config);
  return new KbmMapper(config);
}

describe('kbm config', () => {
  it('falls back to defaults for garbage', () => {
    expect(sanitizeKbmConfig(null)).toEqual(createDefaultKbmConfig());
    expect(sanitizeKbmConfig('nope')).toEqual(createDefaultKbmConfig());
  });

  it('clamps numbers, drops unbindable and duplicate codes, caps slots', () => {
    const cfg = sanitizeKbmConfig({
      enabled: false,
      walkScale: 7,
      mouse: { target: 'sideways', sensitivity: -3, smoothingMs: Number.NaN, invertY: true },
      bindings: {
        cross: ['Escape', 'Space', 'KeyK', 'KeyJ'],
        circle: ['Space', 'MetaLeft', 'KeyL'],
        bogus: ['KeyZ'],
      },
    });
    expect(cfg.enabled).toBe(false);
    expect(cfg.walkScale).toBe(0.9);
    expect(cfg.mouse.target).toBe('right');
    expect(cfg.mouse.sensitivity).toBe(0.1);
    expect(cfg.mouse.smoothingMs).toBe(createDefaultKbmConfig().mouse.smoothingMs);
    expect(cfg.mouse.invertY).toBe(true);
    expect(cfg.bindings.cross).toEqual(['Space', 'KeyK']);
    expect(cfg.bindings.circle).toEqual(['KeyL']);
    for (const action of KBM_ACTIONS) expect(Array.isArray(cfg.bindings[action])).toBe(true);
  });

  it('presets only use bindable inputs and never share one', () => {
    for (const preset of KBM_PRESETS) {
      const cfg = applyPreset(createDefaultKbmConfig(), preset);
      const all = KBM_ACTIONS.flatMap((a) => cfg.bindings[a]);
      expect(all.every(isBindableInput)).toBe(true);
      expect(new Set(all).size).toBe(all.length);
      expect(sanitizeKbmConfig(cfg)).toEqual(cfg);
    }
  });

  it('reserves Escape, Meta and CapsLock but accepts keys and mouse inputs', () => {
    expect(isBindableInput('Escape')).toBe(false);
    expect(isBindableInput('MetaLeft')).toBe(false);
    expect(isBindableInput('CapsLock')).toBe(false);
    expect(isBindableInput('KeyW')).toBe(true);
    expect(isBindableInput('Mouse4')).toBe(true);
    expect(isBindableInput('Mouse9')).toBe(false);
    expect(isBindableInput(WHEEL_UP)).toBe(true);
  });

  it('moves an input that was bound elsewhere', () => {
    const base = createDefaultKbmConfig();
    const { config, movedFrom } = assignBinding(base, 'circle', 0, 'Space');
    expect(movedFrom).toBe('cross');
    expect(config.bindings.cross).not.toContain('Space');
    expect(config.bindings.circle[0]).toBe('Space');
    // The original is untouched.
    expect(base.bindings.cross).toContain('Space');
  });

  it('replaces a slot or appends, and clears', () => {
    let cfg = createDefaultKbmConfig();
    cfg.bindings.micmute = [];
    cfg = assignBinding(cfg, 'micmute', 1, 'KeyN').config;
    expect(cfg.bindings.micmute).toEqual(['KeyN']);
    cfg = assignBinding(cfg, 'micmute', 1, 'KeyB').config;
    expect(cfg.bindings.micmute).toEqual(['KeyN', 'KeyB']);
    cfg = assignBinding(cfg, 'micmute', 0, 'KeyY').config;
    expect(cfg.bindings.micmute).toEqual(['KeyY', 'KeyB']);
    cfg = clearBinding(cfg, 'micmute', 0);
    expect(cfg.bindings.micmute).toEqual(['KeyB']);
  });

  it('flags Ctrl/Alt bindings', () => {
    const cfg = createDefaultKbmConfig();
    expect(bindsShortcutModifier(cfg)).toBe(true); // Walk is on Left Alt
    cfg.bindings.walk = [];
    expect(bindsShortcutModifier(cfg)).toBe(false);
  });

  it('labels inputs, preferring the keyboard layout', () => {
    expect(formatInput('KeyW')).toBe('W');
    expect(formatInput('Digit3')).toBe('3');
    expect(formatInput('ArrowLeft')).toBe('←');
    expect(formatInput(mouseButtonCode(0))).toBe('Left click');
    const azerty = new Map([['KeyW', 'z']]);
    expect(formatInput('KeyW', azerty)).toBe('Z');
    expect(formatInput(mouseButtonCode(2), azerty)).toBe('Right click');
  });

  it('normalises wheel deltas to pixels', () => {
    expect(wheelDeltaPx({ deltaY: -3, deltaMode: 1 })).toBe(-120);
    expect(wheelDeltaPx({ deltaY: 100, deltaMode: 0 })).toBe(100);
  });
});

describe('mouseStickVector', () => {
  it('rests at zero and ignores a stray count', () => {
    expect(mouseStickVector(0, 0, MOUSE)).toEqual([0, 0]);
    expect(mouseStickVector(5, 0, MOUSE)).toEqual([0, 0]);
  });

  it('lifts slow movement to the anti-deadzone ring', () => {
    const [x, y] = mouseStickVector(60, 0, MOUSE);
    expect(y).toBe(0);
    expect(x).toBeGreaterThanOrEqual(0.2);
    expect(x).toBeLessThan(0.25);
  });

  it('is linear between the ring and full speed, then clamps', () => {
    const [half] = mouseStickVector(MOUSE_FULL_SPEED / 2, 0, MOUSE);
    expect(half).toBeCloseTo(0.2 + 0.8 * 0.5, 5);
    const [full] = mouseStickVector(MOUSE_FULL_SPEED * 4, 0, MOUSE);
    expect(full).toBeCloseTo(1, 5);
  });

  it('keeps direction and honours ratio and inversion', () => {
    const [x, y] = mouseStickVector(-1000, 1000, MOUSE);
    expect(x).toBeCloseTo(-y, 6);
    const [, inverted] = mouseStickVector(0, 1000, { ...MOUSE, invertY: true });
    expect(inverted).toBeLessThan(0);
    const [, doubled] = mouseStickVector(0, 600, { ...MOUSE, yRatio: 2, antiDeadzone: 0 });
    expect(doubled).toBeCloseTo((600 * 2) / MOUSE_FULL_SPEED, 6);
  });
});

describe('KbmMapper', () => {
  it('maps keys to buttons and analog triggers', () => {
    const m = mapper();
    expect(m.press('Space')).toBe(true);
    expect(m.press('Space')).toBe(false);
    expect(m.press('KeyZ')).toBe(false); // unbound
    m.press(mouseButtonCode(0));
    const s = m.compose(0);
    expect(s.buttons & PSButton.Cross).toBeTruthy();
    expect(s.buttons & PSButton.R2).toBeTruthy();
    expect(s.r2).toBe(255);
    expect(s.l2).toBe(0);
  });

  it('normalises diagonals and scales with Walk', () => {
    const m = mapper();
    m.press('KeyW');
    m.press('KeyD');
    let s = m.compose(0);
    expect(s.lx).toBe(Math.round(Math.SQRT1_2 * 32767));
    expect(s.ly).toBe(Math.round(-Math.SQRT1_2 * 32768));
    m.press('AltLeft');
    s = m.compose(0);
    expect(s.lx).toBe(Math.round(Math.SQRT1_2 * 0.5 * 32767));
  });

  it('resolves opposing keys to the last one pressed', () => {
    const m = mapper();
    m.press('KeyA');
    m.press('KeyD');
    expect(m.compose(0).lx).toBeGreaterThan(0);
    m.release('KeyD');
    expect(m.compose(0).lx).toBeLessThan(0);
    m.press('KeyD');
    m.release('KeyA');
    m.press('KeyA');
    expect(m.compose(0).lx).toBeLessThan(0);
  });

  it('turns mouse speed into right-stick deflection that settles after the window', () => {
    const m = mapper((c) => {
      c.mouse.smoothingMs = 40;
      c.mouse.sensitivity = 1;
    });
    // 40 counts in a 40 ms window = 1000 counts/s.
    m.addMouseMotion(20, 0, 0);
    m.addMouseMotion(20, 0, 16);
    const s = m.compose(20);
    const expected = 0.2 + 0.8 * (1000 / MOUSE_FULL_SPEED);
    expect(s.rx / 32767).toBeCloseTo(expected, 3);
    expect(s.lx).toBe(0);
    expect(m.needsTicking(20)).toBe(true);
    expect(m.compose(60).rx).toBe(0);
    expect(m.needsTicking(60)).toBe(false);
  });

  it('can steer the left stick or ignore the mouse', () => {
    const left = mapper((c) => {
      c.mouse.target = 'left';
    });
    left.addMouseMotion(0, -50, 0);
    const s = left.compose(1);
    expect(s.ly).toBeLessThan(0);
    expect(s.ry).toBe(0);

    const off = mapper((c) => {
      c.mouse.target = 'off';
    });
    off.addMouseMotion(50, 0, 0);
    expect(off.compose(1).rx).toBe(0);
    expect(off.needsTicking(1)).toBe(false);
  });

  it('pulses each wheel notch as a separate press', () => {
    const m = mapper(); // Wheel up → Triangle
    expect(m.wheel(-100, 0)).toBe(true); // two notches
    const tri = (t: number) => (m.compose(t).buttons & PSButton.Triangle) !== 0;
    expect(tri(0)).toBe(true);
    expect(tri(WHEEL_PULSE_MS)).toBe(false);
    expect(tri(WHEEL_PULSE_MS + WHEEL_GAP_MS)).toBe(true);
    expect(tri(2 * WHEEL_PULSE_MS + WHEEL_GAP_MS)).toBe(false);
    expect(m.needsTicking(2 * (WHEEL_PULSE_MS + WHEEL_GAP_MS))).toBe(false);
    // Wheel down is unbound by default.
    expect(m.wheel(100, 1000)).toBe(false);
  });

  it('accumulates small trackpad deltas into notches', () => {
    const m = mapper();
    expect(m.wheel(-20, 0)).toBe(false);
    expect(m.wheel(-20, 5)).toBe(false);
    expect(m.wheel(-20, 10)).toBe(true);
  });

  it('drops held inputs whose binding is removed', () => {
    const m = mapper();
    m.press('Space');
    const next = createDefaultKbmConfig();
    next.bindings.cross = [];
    m.setConfig(next);
    expect(m.hasPressed()).toBe(false);
    expect(m.compose(0).buttons).toBe(0);
  });

  it('releases only mouse inputs when the pointer lock ends', () => {
    const m = mapper();
    m.press('KeyW');
    m.press(mouseButtonCode(2));
    m.addMouseMotion(100, 0, 0);
    m.releaseMouse();
    const s = m.compose(1);
    expect(s.l2).toBe(0);
    expect(s.rx).toBe(0);
    expect(s.ly).toBeLessThan(0);
  });

  it('outputs neutral when disabled', () => {
    const m = mapper((c) => {
      c.enabled = false;
    });
    m.press('Space');
    expect(m.compose(0).buttons).toBe(0);
  });
});
