import { describe, expect, it } from 'vitest';
import { PSButton } from '../api/types';
import {
  applyBackboneChords,
  applyNintendoSwap,
  applyStickResponse,
  createBackboneChordState,
  createDefaultProfile,
  detectControllerKind,
} from './profiles';

describe('controller profiles, stick response, Nintendo swap & Backbone chords', () => {
  it('detects controller kinds and configures smart profile defaults', () => {
    expect(detectControllerKind('Backbone One USB-C (Vendor: 358a Product: 0102)')).toBe(
      'backbone',
    );
    expect(detectControllerKind('MFi Extended Gamepad')).toBe('mfi');
    expect(detectControllerKind('Nintendo Switch Pro Controller (Vendor: 057e Product: 2009)')).toBe(
      'nintendo',
    );
    expect(detectControllerKind('DualSense Wireless Controller (Vendor: 054c Product: 0ce6)')).toBe(
      'sony',
    );
    expect(detectControllerKind('Xbox Wireless Controller (Vendor: 045e Product: 0b13)')).toBe(
      'xinput',
    );
    expect(detectControllerKind('Logitech Dual Action (Vendor: 046d Product: c216)')).toBe(
      'dinput',
    );

    const backbone = createDefaultProfile('bb-1', 'Backbone One');
    expect(backbone.backboneChordMode).toBe(true);
    expect(backbone.nintendoSwap).toBe(false);

    const switchPro = createDefaultProfile('Vendor: 057e Product: 2009', 'Switch Pro');
    expect(switchPro.nintendoSwap).toBe(true);
    expect(switchPro.backboneChordMode).toBe(false);
  });

  it('applies radial deadzone zeroing, max deflection, and response curves', () => {
    expect(applyStickResponse(0.05, 0.05, 0.08, 'linear')).toEqual([0, 0]);
    expect(applyStickResponse(1, 0, 0.08, 'linear')).toEqual([32767, 0]);
    expect(applyStickResponse(-1, 0, 0.08, 'linear')).toEqual([-32768, 0]);
    expect(applyStickResponse(0, -1, 0.08, 'linear')).toEqual([0, -32768]);

    const [linX] = applyStickResponse(0.54, 0, 0.08, 'linear');
    const [precX] = applyStickResponse(0.54, 0, 0.08, 'precise');
    const [aggX] = applyStickResponse(0.54, 0, 0.08, 'aggressive');

    expect(precX).toBeLessThan(linX);
    expect(aggX).toBeGreaterThan(linX);
  });

  it('swaps Nintendo face buttons positionally when enabled', () => {
    const input = PSButton.Cross | PSButton.Square | PSButton.L1 | PSButton.Options;
    const swapped = applyNintendoSwap(input, true);

    expect(swapped & PSButton.Circle).toBeTruthy();
    expect(swapped & PSButton.Triangle).toBeTruthy();
    expect(swapped & PSButton.Cross).toBe(0);
    expect(swapped & PSButton.Square).toBe(0);
    expect(swapped & PSButton.L1).toBeTruthy();
    expect(swapped & PSButton.Options).toBeTruthy();

    expect(applyNintendoSwap(input, false)).toBe(input);
  });

  it('handles Backbone chord Options+Capture -> PS without leaking Options or Share', () => {
    const state = createBackboneChordState();

    // Press Options + Capture together
    const duringChord = applyBackboneChords(
      PSButton.Options | PSButton.Share | PSButton.Cross,
      100,
      state,
      true,
    );
    expect(duringChord & PSButton.PS).toBeTruthy();
    expect(duringChord & PSButton.Cross).toBeTruthy();
    expect(duringChord & PSButton.Options).toBe(0);
    expect(duringChord & PSButton.Share).toBe(0);

    // Release Capture first while Options still held -> should not pulse Touchpad or fire Options
    const partialRelease = applyBackboneChords(PSButton.Options, 140, state, true);
    expect(partialRelease & PSButton.Touchpad).toBe(0);
    expect(partialRelease & PSButton.Options).toBe(0);

    // Release all
    const released = applyBackboneChords(0, 160, state, true);
    expect(released).toBe(0);
  });

  it('ignores short Capture (<200ms), pulses Touchpad on medium (200-849ms), and holds Share on long (>=850ms)', () => {
    const state = createBackboneChordState();

    // Short Capture tap (< 200ms) must be ignored
    expect(applyBackboneChords(PSButton.Share, 500, state, true)).toBe(0);
    expect(applyBackboneChords(0, 600, state, true)).toBe(0);

    // Medium Capture press (200ms <= held < 850ms) -> Touchpad click pulse
    expect(applyBackboneChords(PSButton.Share, 1000, state, true)).toBe(0);
    expect(applyBackboneChords(PSButton.Share, 1399, state, true)).toBe(0);

    const mediumRelease = applyBackboneChords(0, 1400, state, true);
    expect(mediumRelease & PSButton.Touchpad).toBeTruthy();
    expect(mediumRelease & PSButton.Share).toBe(0);

    const duringPulse = applyBackboneChords(0, 1490, state, true);
    expect(duringPulse & PSButton.Touchpad).toBeTruthy();

    const afterPulse = applyBackboneChords(0, 1500, state, true);
    expect(afterPulse & PSButton.Touchpad).toBe(0);

    // Long Capture hold (>= 850ms) -> holds Share cleanly
    expect(applyBackboneChords(PSButton.Share, 2000, state, true)).toBe(0);
    expect(applyBackboneChords(PSButton.Share, 2849, state, true)).toBe(0);

    const longHeld = applyBackboneChords(PSButton.Share, 2850, state, true);
    expect(longHeld & PSButton.Share).toBeTruthy();
    expect(longHeld & PSButton.Touchpad).toBe(0);

    // Release after long hold must NOT trigger Touchpad pulse
    const longRelease = applyBackboneChords(0, 2900, state, true);
    expect(longRelease).toBe(0);
  });

  it('ignores short Home (<200ms), pulses PS on medium (200-849ms), and holds PS on long (>=850ms)', () => {
    const state = createBackboneChordState();

    // Short Home tap (< 200ms) must be ignored
    expect(applyBackboneChords(PSButton.PS, 100, state, true)).toBe(0);
    expect(applyBackboneChords(0, 200, state, true)).toBe(0);

    // Medium Home press (400ms held) -> pulses PS on release
    expect(applyBackboneChords(PSButton.PS, 1000, state, true)).toBe(0);
    expect(applyBackboneChords(PSButton.PS, 1399, state, true)).toBe(0);

    const mediumRelease = applyBackboneChords(0, 1400, state, true);
    expect(mediumRelease & PSButton.PS).toBeTruthy();

    const duringPulse = applyBackboneChords(0, 1490, state, true);
    expect(duringPulse & PSButton.PS).toBeTruthy();

    const afterPulse = applyBackboneChords(0, 1500, state, true);
    expect(afterPulse & PSButton.PS).toBe(0);

    // Long Home hold (>= 850ms) -> continuously holds PS
    expect(applyBackboneChords(PSButton.PS, 2000, state, true)).toBe(0);
    expect(applyBackboneChords(PSButton.PS, 2849, state, true)).toBe(0);
    expect(applyBackboneChords(PSButton.PS, 2850, state, true) & PSButton.PS).toBeTruthy();
    expect(applyBackboneChords(PSButton.PS, 2950, state, true) & PSButton.PS).toBeTruthy();

    // Releasing long hold must NOT double-pulse PS
    expect(applyBackboneChords(0, 2960, state, true)).toBe(0);
  });

  it('passes Home and Share through untouched when Backbone chord mode is disabled', () => {
    const state = createBackboneChordState();
    const mask = PSButton.PS | PSButton.Share;
    expect(applyBackboneChords(mask, 100, state, false)).toBe(mask);
  });
});
