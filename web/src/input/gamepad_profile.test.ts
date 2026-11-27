import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ControllerProfile } from '../api/types';
import { GamepadPoller, type ConnectedGamepadInfo } from './gamepad';

const pad = {
  index: 0,
  id: 'DualSense Wireless Controller (STANDARD GAMEPAD Vendor: 054c Product: 0ce6)',
  connected: true,
  mapping: 'standard',
  axes: [0, 0, 0, 0],
  buttons: [],
};

function profile(overrides: Partial<ControllerProfile> = {}): ControllerProfile {
  return {
    id: pad.id,
    name: 'Saved',
    kind: 'sony',
    nintendoSwap: false,
    deadzoneLeft: 0.1,
    deadzoneRight: 0.1,
    responseCurve: 'linear',
    backboneChordMode: false,
    ...overrides,
  };
}

describe('GamepadPoller profiles', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  // Regression: a listener that applies a saved profile whenever the controller
  // list changes used to re-enter setProfile until the stack overflowed.
  it('does not re-notify when a listener applies a profile', () => {
    vi.stubGlobal('navigator', { getGamepads: () => [pad] });
    let notifications = 0;
    const poller: GamepadPoller = new GamepadPoller({
      onState: () => {},
      onControllersChange: () => {
        notifications += 1;
        if (notifications > 50) throw new Error('runaway notifications');
        // A fresh object each time, as App does after a reload of the list.
        poller.setProfile(pad.id, profile());
      },
    });

    poller.pollOnce(0);
    for (let i = 1; i <= 20; i += 1) poller.pollOnce(i * 8);
    expect(notifications).toBe(2); // the pad appears; its profile changes once
  });

  it('notifies when a profile changes what the list shows', () => {
    vi.stubGlobal('navigator', { getGamepads: () => [pad] });
    const seen: ConnectedGamepadInfo[][] = [];
    const poller = new GamepadPoller({ onState: () => {}, onControllersChange: (list) => seen.push(list) });
    poller.pollOnce(0);

    const tuned = profile({ kind: 'nintendo', name: 'Tuned' });
    poller.setProfile(pad.id, tuned);
    poller.setProfile(pad.id, tuned);
    expect(seen).toHaveLength(2);
    expect(seen[1][0].profile).toBe(tuned);

    // Same displayed fields, different tuning: applied, but no list change.
    const deadzone = profile({ kind: 'nintendo', name: 'Tuned', deadzoneLeft: 0.3 });
    poller.setProfile(pad.id, deadzone);
    expect(seen).toHaveLength(2);
    expect(poller.getConnectedControllers()[0].profile).toBe(deadzone);
  });
});
