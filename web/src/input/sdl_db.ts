export interface VendorProduct {
  vendorId: number;
  productId: number;
}

export type SDLBinding =
  | { type: 'button'; index: number }
  | { type: 'hat'; hatIndex: number; mask: number }
  | { type: 'axis'; index: number; invert: boolean; half?: '+' | '-' };

export interface SDLMapping {
  guid: string;
  name: string;
  platform?: string;
  vendorId?: number;
  productId?: number;
  bindings: Record<string, SDLBinding>;
}

const CHROME_ID_RE = /Vendor:\s*(?:0x)?([0-9a-fA-F]{4})\s+Product:\s*(?:0x)?([0-9a-fA-F]{4})/i;
const FIREFOX_ID_RE = /^([0-9a-fA-F]{4})-([0-9a-fA-F]{4})-/;
const WIN_ID_RE = /VID_([0-9a-fA-F]{4})&PID_([0-9a-fA-F]{4})/i;

export function parseGamepadIds(id: string): VendorProduct | null {
  if (!id) return null;

  const chromeMatch = CHROME_ID_RE.exec(id);
  if (chromeMatch) {
    return {
      vendorId: parseInt(chromeMatch[1], 16),
      productId: parseInt(chromeMatch[2], 16),
    };
  }

  const firefoxMatch = FIREFOX_ID_RE.exec(id);
  if (firefoxMatch) {
    return {
      vendorId: parseInt(firefoxMatch[1], 16),
      productId: parseInt(firefoxMatch[2], 16),
    };
  }

  const winMatch = WIN_ID_RE.exec(id);
  if (winMatch) {
    return {
      vendorId: parseInt(winMatch[1], 16),
      productId: parseInt(winMatch[2], 16),
    };
  }

  return null;
}

function parseLeHexUint16(hex4: string): number {
  const lo = parseInt(hex4.slice(0, 2), 16);
  const hi = parseInt(hex4.slice(2, 4), 16);
  return (hi << 8) | lo;
}

export function extractVidPidFromGuid(guid: string): VendorProduct | null {
  const normalized = guid.trim();
  if (!/^[0-9a-fA-F]{32}$/.test(normalized)) {
    return null;
  }

  const vendorId = parseLeHexUint16(normalized.slice(8, 12));
  const productId = parseLeHexUint16(normalized.slice(16, 20));
  if (vendorId === 0) {
    return null;
  }

  return { vendorId, productId };
}

export function parseSDLBinding(token: string): SDLBinding | null {
  const trimmed = token.trim();
  if (!trimmed) return null;

  const buttonMatch = /^b(\d+)$/.exec(trimmed);
  if (buttonMatch) {
    return { type: 'button', index: Number(buttonMatch[1]) };
  }

  const hatMatch = /^h(\d+)\.(\d+)$/.exec(trimmed);
  if (hatMatch) {
    return {
      type: 'hat',
      hatIndex: Number(hatMatch[1]),
      mask: Number(hatMatch[2]),
    };
  }

  const axisMatch = /^([~+-]?)a(\d+)([~]?)$/.exec(trimmed);
  if (axisMatch) {
    const prefix = axisMatch[1];
    const suffix = axisMatch[3];
    const half = prefix === '+' || prefix === '-' ? prefix : undefined;
    const invert = prefix === '~' || suffix === '~';
    return {
      type: 'axis',
      index: Number(axisMatch[2]),
      invert,
      half,
    };
  }

  return null;
}

export function parseSDLMappingLine(line: string): SDLMapping | null {
  const trimmed = line.trim();
  if (!trimmed || trimmed.startsWith('#')) {
    return null;
  }

  const parts = trimmed.split(',');
  if (parts.length < 3) {
    return null;
  }

  const guid = parts[0].trim();
  const name = parts[1].trim();
  if (!guid || !name) {
    return null;
  }

  const bindings: Record<string, SDLBinding> = {};
  let platform: string | undefined;

  for (let i = 2; i < parts.length; i++) {
    const item = parts[i].trim();
    if (!item) continue;

    const colon = item.indexOf(':');
    if (colon <= 0) continue;

    const key = item.slice(0, colon).trim().toLowerCase();
    const rawVal = item.slice(colon + 1).trim();

    if (key === 'platform') {
      platform = rawVal;
      continue;
    }

    const parsed = parseSDLBinding(rawVal);
    if (parsed) {
      bindings[key] = parsed;
    }
  }

  const ids = extractVidPidFromGuid(guid);
  return {
    guid,
    name,
    platform,
    vendorId: ids?.vendorId,
    productId: ids?.productId,
    bindings,
  };
}

// Standard Linux/Chrome HID POV hat encoding on axis[9] (values roughly -1.0..1.0, >1.1 = neutral).
export function evaluateHatAxis(axisValue: number): number {
  if (!Number.isFinite(axisValue) || Math.abs(axisValue) > 1.1) {
    return 0;
  }
  if (axisValue < -0.85) return 1; // N
  if (axisValue < -0.57) return 3; // NE
  if (axisValue < -0.28) return 2; // E
  if (axisValue < 0.0) return 6; // SE
  if (axisValue < 0.28) return 4; // S
  if (axisValue < 0.57) return 12; // SW
  if (axisValue < 0.85) return 8; // W
  return 9; // NW
}

export function evaluateSDLBinding(
  gp: Gamepad,
  binding: SDLBinding,
  isTrigger = false,
): number {
  if (binding.type === 'button') {
    const btn = gp.buttons[binding.index];
    if (!btn) return 0;
    return typeof btn.value === 'number' ? btn.value : btn.pressed ? 1 : 0;
  }

  if (binding.type === 'hat') {
    // Browser Gamepad API commonly surfaces POV hat 0 on axis 9 (or fallback axis 6+hatIndex*2).
    const axisIdx = binding.hatIndex === 0 ? 9 : 9 + binding.hatIndex;
    const axisVal = gp.axes[axisIdx];
    if (typeof axisVal === 'number') {
      const mask = evaluateHatAxis(axisVal);
      return (mask & binding.mask) !== 0 ? 1 : 0;
    }
    return 0;
  }

  const raw = gp.axes[binding.index] ?? 0;
  if (isTrigger) {
    let val: number;
    if (binding.half === '+') {
      val = Math.max(0, raw);
    } else if (binding.half === '-') {
      val = Math.max(0, -raw);
    } else {
      val = (raw + 1) / 2;
    }
    if (binding.invert) {
      val = 1 - val;
    }
    return Math.max(0, Math.min(1, val));
  }

  let stick = raw;
  if (binding.half === '+') {
    stick = Math.max(0, raw);
  } else if (binding.half === '-') {
    stick = Math.max(0, -raw);
  }
  if (binding.invert) {
    stick = -stick;
  }
  return Math.max(-1, Math.min(1, stick));
}

const BUILTIN_SDL_MAPPINGS: readonly string[] = [
  // Sony DualSense (054c:0ce6)
  '030000004c050000e60c000011010000,DualSense Wireless Controller,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b16,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,touchpad:b17,leftx:a0,lefty:a1,rightx:a2,righty:a5,lefttrigger:a3,righttrigger:a4,',
  // Sony DualSense Edge (054c:0df2)
  '030000004c050000f20d000011010000,DualSense Edge Wireless Controller,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b16,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,touchpad:b17,leftx:a0,lefty:a1,rightx:a2,righty:a5,lefttrigger:a3,righttrigger:a4,',
  // Sony DualShock 4 v1 (054c:05c4)
  '030000004c050000c405000011010000,PS4 Controller,a:b1,b:b2,x:b0,y:b3,back:b8,guide:b12,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,touchpad:b13,leftx:a0,lefty:a1,rightx:a2,righty:a5,lefttrigger:a3,righttrigger:a4,',
  // Sony DualShock 4 v2 (054c:09cc)
  '030000004c050000cc09000011010000,PS4 Controller v2,a:b1,b:b2,x:b0,y:b3,back:b8,guide:b12,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,touchpad:b13,leftx:a0,lefty:a1,rightx:a2,righty:a5,lefttrigger:a3,righttrigger:a4,',
  // Nintendo Switch Pro Controller (057e:2009)
  '030000007e0500000920000010020000,Nintendo Switch Pro Controller,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b12,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,misc1:b13,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  // Backbone One USB-C / PlayStation Edition (358a:0101, 358a:0102, 358a:0103)
  '030000008a3500000101000000010000,Backbone One,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b16,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:b12,dpdown:b13,dpleft:b14,dpright:b15,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  '030000008a3500000201000000010000,Backbone One USB-C,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b16,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:b12,dpdown:b13,dpleft:b14,dpright:b15,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  '030000008a3500000301000000010000,Backbone One PlayStation,a:b0,b:b1,x:b2,y:b3,back:b8,guide:b16,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:b12,dpdown:b13,dpleft:b14,dpright:b15,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  // Xbox Series / One (045e:0b12, 045e:0b13, 045e:02ea, 045e:02dd, wildcard 045e:0000)
  '030000005e040000120b000005050000,Xbox Series X Controller,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  '030000005e040000130b000005050000,Xbox Series X Bluetooth,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  '030000005e040000ea02000001040000,Xbox One Controller,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  '030000005e040000dd02000003020000,Xbox One Wired,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  '030000005e0400000000000000000000,Xbox Generic Controller,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  // 8BitDo (2dc8:3106, 2dc8:6001, wildcard 2dc8:0000)
  '03000000c82d00000631000014010000,8BitDo Ultimate,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  '03000000c82d00000160000011010000,8BitDo SN30 Pro,a:b1,b:b0,x:b4,y:b3,back:b10,guide:b12,start:b11,leftstick:b13,rightstick:b14,leftshoulder:b6,rightshoulder:b7,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b8,righttrigger:b9,',
  '03000000c82d00000000000000000000,8BitDo Generic Controller,a:b0,b:b1,x:b2,y:b3,back:b6,guide:b8,start:b7,leftstick:b9,rightstick:b10,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a3,righty:a4,lefttrigger:a2,righttrigger:a5,',
  // Logitech F310 / F710 DInput (046d:c216, 046d:c218, 046d:c219, wildcard 046d:0000)
  '030000006d04000016c2000010010000,Logitech Dual Action / F310 DInput,a:b1,b:b2,x:b0,y:b3,back:b8,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  '030000006d04000018c2000010010000,Logitech F510 DInput,a:b1,b:b2,x:b0,y:b3,back:b8,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  '030000006d04000019c2000011010000,Logitech F710 DInput,a:b1,b:b2,x:b0,y:b3,back:b8,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
  '030000006d0400000000000000000000,Logitech DInput Generic,a:b1,b:b2,x:b0,y:b3,back:b8,start:b9,leftstick:b10,rightstick:b11,leftshoulder:b4,rightshoulder:b5,dpup:h0.1,dpdown:h0.4,dpleft:h0.8,dpright:h0.2,leftx:a0,lefty:a1,rightx:a2,righty:a3,lefttrigger:b6,righttrigger:b7,',
];

function vidPidKey(vid: number, pid: number): string {
  return `${vid.toString(16).padStart(4, '0')}:${pid.toString(16).padStart(4, '0')}`;
}

export class SDLControllerDB {
  private readonly exactMap = new Map<string, SDLMapping>();
  private readonly vendorMap = new Map<number, SDLMapping>();
  private readonly allMappings: SDLMapping[] = [];

  constructor(extraLines: readonly string[] = []) {
    this.loadLines(BUILTIN_SDL_MAPPINGS);
    if (extraLines.length > 0) {
      this.loadLines(extraLines);
    }
  }

  loadLines(lines: string | readonly string[]): void {
    const arr = typeof lines === 'string' ? lines.split(/\r?\n/) : lines;
    for (const line of arr) {
      const mapping = parseSDLMappingLine(line);
      if (!mapping) continue;

      this.allMappings.push(mapping);
      if (mapping.vendorId !== undefined && mapping.productId !== undefined) {
        if (mapping.productId === 0) {
          this.vendorMap.set(mapping.vendorId, mapping);
        } else {
          this.exactMap.set(vidPidKey(mapping.vendorId, mapping.productId), mapping);
        }
      }
    }
  }

  findMapping(gamepadId: string): SDLMapping | null {
    const ids = parseGamepadIds(gamepadId);
    if (ids) {
      const exact = this.exactMap.get(vidPidKey(ids.vendorId, ids.productId));
      if (exact) return exact;

      const vendorMatch = this.vendorMap.get(ids.vendorId);
      if (vendorMatch) return vendorMatch;
    }

    const lower = gamepadId.toLowerCase();
    for (const mapping of this.allMappings) {
      if (lower.includes(mapping.name.toLowerCase())) {
        return mapping;
      }
    }

    if (lower.includes('backbone')) {
      return this.exactMap.get('358a:0101') ?? null;
    }
    if (lower.includes('dualsense edge')) {
      return this.exactMap.get('054c:0df2') ?? null;
    }
    if (lower.includes('dualsense')) {
      return this.exactMap.get('054c:0ce6') ?? null;
    }
    if (lower.includes('dualshock')) {
      return this.exactMap.get('054c:09cc') ?? this.exactMap.get('054c:05c4') ?? null;
    }
    if (lower.includes('switch pro')) {
      return this.exactMap.get('057e:2009') ?? null;
    }
    if (lower.includes('logitech') || lower.includes('f310') || lower.includes('f710')) {
      return this.vendorMap.get(0x046d) ?? null;
    }
    if (lower.includes('8bitdo')) {
      return this.vendorMap.get(0x2dc8) ?? null;
    }
    if (lower.includes('xbox')) {
      return this.vendorMap.get(0x045e) ?? null;
    }

    return null;
  }
}

export const defaultSDLDB = new SDLControllerDB();
