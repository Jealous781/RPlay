import { describe, expect, it, vi } from 'vitest';
import { GamepadPoller } from './gamepad';

function mockNavigatorGamepads(pads: Array<Record<string, unknown> | null>) {
  Object.defineProperty(globalThis, 'navigator', {
    configurable: true,
    value: {
      getGamepads: () => pads,
    },
  });
}

describe('GamepadPoller rumble support', () => {
  it('uses vibrationActuator.playEffect and reset() on zero rumble', () => {
    const playEffect = vi.fn().mockResolvedValue('complete');
    const reset = vi.fn().mockResolvedValue('complete');

    mockNavigatorGamepads([
      {
        index: 0,
        id: 'Xbox Wireless Controller',
        connected: true,
        mapping: 'standard',
        axes: [0, 0, 0, 0],
        buttons: [],
        vibrationActuator: { playEffect, reset },
      },
    ]);

    const poller = new GamepadPoller({ onState: () => {} });
    expect(poller.hasHapticGamepad()).toBe(true);
    expect(poller.setRumble(255, 128)).toBe(true);
    expect(playEffect).toHaveBeenCalledWith(
      'dual-rumble',
      expect.objectContaining({
        strongMagnitude: 1,
        weakMagnitude: 128 / 255,
      }),
    );

    expect(poller.setRumble(0, 0)).toBe(true);
    expect(reset).toHaveBeenCalledTimes(1);
  });

  it('falls back to legacy hapticActuators.pulse when vibrationActuator is absent', () => {
    const pulse = vi.fn().mockResolvedValue(true);

    mockNavigatorGamepads([
      {
        index: 0,
        id: 'Backbone One',
        connected: true,
        mapping: 'standard',
        axes: [0, 0, 0, 0],
        buttons: [],
        hapticActuators: [{ pulse }],
      },
    ]);

    const poller = new GamepadPoller({ onState: () => {} });
    expect(poller.hasHapticGamepad()).toBe(true);
    expect(poller.setRumble(100, 200)).toBe(true);
    expect(pulse).toHaveBeenCalledWith(200 / 255, 250);

    expect(poller.setRumble(0, 0)).toBe(true);
    expect(pulse).toHaveBeenLastCalledWith(0, 0);
  });
});
