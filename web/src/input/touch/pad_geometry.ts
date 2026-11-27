import { PSButton } from '../../api/types';

export interface StickVector {
  dx: number;
  dy: number;
  normX: number;
  normY: number;
}

/**
 * Displacement of a floating stick from the point the thumb landed, limited to
 * `radius`. The stick's neutral position is under the thumb, not the pad centre.
 */
export function stickVector(
  originX: number,
  originY: number,
  clientX: number,
  clientY: number,
  radius: number,
): StickVector {
  let dx = clientX - originX;
  let dy = clientY - originY;
  const dist = Math.hypot(dx, dy);
  if (dist > radius) {
    const scale = radius / dist;
    dx *= scale;
    dy *= scale;
  }
  const clamp = (value: number): number => Math.max(-1, Math.min(1, value));
  return { dx, dy, normX: clamp(dx / radius), normY: clamp(dy / radius) };
}

// A glide d-pad engages a direction once the thumb leaves the central dead
// zone. Two directions can be held at once, which is how a real d-pad gives
// diagonals.
export const DPAD_DEADZONE = 0.38;

/** 8-way d-pad direction mask from an offset to the d-pad centre. */
export function dpadMask(dx: number, dy: number, radius: number): number {
  if (radius <= 0) return 0;
  const nx = dx / radius;
  const ny = dy / radius;
  if (Math.hypot(nx, ny) < DPAD_DEADZONE) return 0;

  let mask = 0;
  if (ny < -DPAD_DEADZONE) mask |= PSButton.DpadUp;
  if (ny > DPAD_DEADZONE) mask |= PSButton.DpadDown;
  if (nx < -DPAD_DEADZONE) mask |= PSButton.DpadLeft;
  if (nx > DPAD_DEADZONE) mask |= PSButton.DpadRight;
  return mask;
}

/** Analog trigger pressure (0..255) from a vertical position inside its zone. */
export interface TriggerOptions {
  /** Slide upwards instead of downwards for more pressure. */
  invert?: boolean;
  /** Fraction of the slide that stays released, 0..0.9. */
  deadzone?: number;
}

export function triggerValue(
  rectTop: number,
  rectHeight: number,
  clientY: number,
  options: TriggerOptions = {},
): number {
  if (rectHeight <= 0) return 0;

  let fraction = (clientY - rectTop) / rectHeight;
  fraction = Math.max(0, Math.min(1, fraction));
  if (options.invert) fraction = 1 - fraction;

  const deadzone = Math.max(0, Math.min(0.9, options.deadzone ?? 0));
  if (fraction <= deadzone) return 0;
  return Math.round(((fraction - deadzone) / (1 - deadzone)) * 255);
}
