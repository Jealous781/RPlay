import { describe, expect, it } from 'vitest';
import { PSButton } from '../../api/types';
import { dpadMask, stickVector, triggerValue } from './pad_geometry';

describe('stickVector', () => {
  it('reports the displacement from where the thumb landed, normalised to the radius', () => {
    expect(stickVector(200, 300, 224, 288, 48)).toEqual({
      dx: 24,
      dy: -12,
      normX: 0.5,
      normY: -0.25,
    });
  });

  it('clamps a drag past the radius without changing its direction', () => {
    const vector = stickVector(0, 0, 100, 0, 48);
    expect(vector.dx).toBe(48);
    expect(vector.normX).toBe(1);
    expect(vector.dy).toBe(0);
  });

  it('is neutral at the touch point', () => {
    expect(stickVector(10, 20, 10, 20, 48)).toEqual({
      dx: 0,
      dy: 0,
      normX: 0,
      normY: 0,
    });
  });
});

describe('dpadMask', () => {
  it('stays neutral inside the dead zone', () => {
    expect(dpadMask(0, 0, 50)).toBe(0);
    expect(dpadMask(5, -5, 50)).toBe(0);
  });

  it('presses one direction when the thumb is near a cardinal edge', () => {
    expect(dpadMask(0, -50, 50)).toBe(PSButton.DpadUp);
    expect(dpadMask(0, 50, 50)).toBe(PSButton.DpadDown);
    expect(dpadMask(-50, 0, 50)).toBe(PSButton.DpadLeft);
    expect(dpadMask(50, 0, 50)).toBe(PSButton.DpadRight);
  });

  it('presses two directions on a diagonal', () => {
    expect(dpadMask(35, 35, 50)).toBe(PSButton.DpadDown | PSButton.DpadRight);
    expect(dpadMask(-35, -35, 50)).toBe(PSButton.DpadUp | PSButton.DpadLeft);
  });

  it('ignores a barely tilted axis', () => {
    expect(dpadMask(45, -5, 50)).toBe(PSButton.DpadRight);
  });
});

describe('triggerValue', () => {
  it('maps the top of the zone to released and the bottom to full pressure', () => {
    expect(triggerValue(100, 100, 100)).toBe(0);
    expect(triggerValue(100, 100, 200)).toBe(255);
    expect(triggerValue(100, 100, 150)).toBe(128);
  });

  it('clamps touches outside the zone', () => {
    expect(triggerValue(100, 100, 0)).toBe(0);
    expect(triggerValue(100, 100, 400)).toBe(255);
    expect(triggerValue(100, 0, 150)).toBe(0);
  });

  it('supports an inverted slide', () => {
    expect(triggerValue(100, 100, 100, { invert: true })).toBe(255);
    expect(triggerValue(100, 100, 200, { invert: true })).toBe(0);
  });

  it('reserves a dead zone at the start of the slide', () => {
    expect(triggerValue(100, 100, 140, { deadzone: 0.5 })).toBe(0);
    expect(triggerValue(100, 100, 150, { deadzone: 0.5 })).toBe(0);
    expect(triggerValue(100, 100, 175, { deadzone: 0.5 })).toBe(128);
    expect(triggerValue(100, 100, 200, { deadzone: 0.5 })).toBe(255);
  });
});
