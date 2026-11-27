import { describe, expect, it } from 'vitest';
import {
  defaultSDLDB,
  evaluateSDLBinding,
  extractVidPidFromGuid,
  parseGamepadIds,
  parseSDLBinding,
  parseSDLMappingLine,
} from './sdl_db';

function makeMockGamepad(overrides: {
  id?: string;
  axes?: number[];
  buttons?: Array<{ pressed: boolean; value: number }>;
}): Gamepad {
  return {
    id: overrides.id ?? 'Mock Gamepad',
    index: 0,
    connected: true,
    timestamp: 0,
    mapping: '',
    axes: overrides.axes ?? [],
    buttons: (overrides.buttons ?? []).map((b) => ({
      pressed: b.pressed,
      touched: b.pressed,
      value: b.value,
    })),
    hapticActuators: [],
    vibrationActuator: null,
  } as unknown as Gamepad;
}

describe('SDL_GameControllerDB parser and lookup', () => {
  it('parses hats, inverted axes, and half-axes accurately', () => {
    expect(parseSDLBinding('h0.1')).toEqual({ type: 'hat', hatIndex: 0, mask: 1 });
    expect(parseSDLBinding('h0.4')).toEqual({ type: 'hat', hatIndex: 0, mask: 4 });
    expect(parseSDLBinding('h0.8')).toEqual({ type: 'hat', hatIndex: 0, mask: 8 });
    expect(parseSDLBinding('h0.2')).toEqual({ type: 'hat', hatIndex: 0, mask: 2 });

    expect(parseSDLBinding('~a1')).toEqual({
      type: 'axis',
      index: 1,
      invert: true,
      half: undefined,
    });
    expect(parseSDLBinding('a1~')).toEqual({
      type: 'axis',
      index: 1,
      invert: true,
      half: undefined,
    });
    expect(parseSDLBinding('+a2')).toEqual({
      type: 'axis',
      index: 2,
      invert: false,
      half: '+',
    });
    expect(parseSDLBinding('-a2')).toEqual({
      type: 'axis',
      index: 2,
      invert: false,
      half: '-',
    });

    const line =
      '030000006d04000016c2000010010000,Test Pad,a:b1,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,lefty:~a1,lefttrigger:+a2,righttrigger:-a2,platform:Linux,';
    const parsed = parseSDLMappingLine(line);
    expect(parsed).not.toBeNull();
    expect(parsed?.name).toBe('Test Pad');
    expect(parsed?.platform).toBe('Linux');
    expect(parsed?.vendorId).toBe(0x046d);
    expect(parsed?.productId).toBe(0xc216);
    expect(parsed?.bindings.dpup).toEqual({ type: 'hat', hatIndex: 0, mask: 1 });
    expect(parsed?.bindings.lefty).toEqual({
      type: 'axis',
      index: 1,
      invert: true,
      half: undefined,
    });
  });

  it('extracts VID/PID from Chrome, Safari, Firefox gamepad IDs and SDL GUIDs', () => {
    expect(
      parseGamepadIds('DualSense Wireless Controller (STANDARD GAMEPAD Vendor: 054c Product: 0ce6)'),
    ).toEqual({ vendorId: 0x054c, productId: 0x0ce6 });

    expect(parseGamepadIds('054c-0ce6-DualSense Wireless Controller')).toEqual({
      vendorId: 0x054c,
      productId: 0x0ce6,
    });

    expect(extractVidPidFromGuid('030000004c050000e60c000011010000')).toEqual({
      vendorId: 0x054c,
      productId: 0x0ce6,
    });
  });

  it('looks up curated built-in mappings for DInput and major controllers', () => {
    const f310 = defaultSDLDB.findMapping('Logitech Dual Action (Vendor: 046d Product: c216)');
    expect(f310).not.toBeNull();
    expect(f310?.bindings.dpup).toEqual({ type: 'hat', hatIndex: 0, mask: 1 });
    expect(f310?.bindings.a).toEqual({ type: 'button', index: 1 });
    expect(f310?.bindings.lefttrigger).toEqual({ type: 'button', index: 6 });

    expect(defaultSDLDB.findMapping('054c-0ce6-DualSense')).not.toBeNull();
    expect(defaultSDLDB.findMapping('054c-0df2-DualSense Edge')).not.toBeNull();
    expect(defaultSDLDB.findMapping('Vendor: 054c Product: 09cc')).not.toBeNull();
    expect(defaultSDLDB.findMapping('Vendor: 057e Product: 2009')).not.toBeNull();
    expect(defaultSDLDB.findMapping('Backbone One')).not.toBeNull();
    expect(defaultSDLDB.findMapping('Vendor: 045e Product: 0b12')).not.toBeNull();
    expect(defaultSDLDB.findMapping('Vendor: 2dc8 Product: 3106')).not.toBeNull();
  });

  it('evaluates hat, inverted axis, and half-axis bindings against Gamepad state', () => {
    const gp = makeMockGamepad({
      axes: [0, 0.75, -0.6, 0, 0, 0, 0, 0, 0, -1.0], // hat up (-1.0) on axis 9
    });

    const upHat = parseSDLBinding('h0.1')!;
    const downHat = parseSDLBinding('h0.4')!;
    const invAxis = parseSDLBinding('~a1')!;
    const posHalf = parseSDLBinding('+a2')!;
    const negHalf = parseSDLBinding('-a2')!;

    expect(evaluateSDLBinding(gp, upHat)).toBe(1);
    expect(evaluateSDLBinding(gp, downHat)).toBe(0);
    expect(evaluateSDLBinding(gp, invAxis)).toBeCloseTo(-0.75);
    expect(evaluateSDLBinding(gp, posHalf, true)).toBe(0);
    expect(evaluateSDLBinding(gp, negHalf, true)).toBeCloseTo(0.6);
  });
});
