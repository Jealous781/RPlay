// Phone motion sensors as a controller IMU.
//
// The canonical input frame carries gyro and accelerometer values in the units
// and axes of a DualSense report, which is what the console expects:
//
//   gyro   int16, 1024 units per rad/s
//   accel  int16, 8192 units per g (includes gravity)
//   X  left → right
//   Y  out of the controller's face (the sky when it lies flat, buttons up)
//   Z  from the far edge toward the player
//
// A phone held as a handheld shows its screen where a controller shows its
// face, so "out of the screen" becomes Y, screen-right becomes X and
// screen-down becomes Z. Screen-right and screen-up depend on how the screen
// is rotated relative to the device's own axes.

export const GYRO_UNITS_PER_RAD_S = 1024;
export const ACCEL_UNITS_PER_G = 8192;
const STANDARD_GRAVITY = 9.80665;
const DEG_TO_RAD = Math.PI / 180;

/** The parts of a DeviceMotionEvent this module reads. */
export interface RawDeviceMotion {
  /** deg/s: alpha about the device z axis, beta about x, gamma about y. */
  rotationRate: { alpha: number | null; beta: number | null; gamma: number | null } | null;
  /** m/s² in the device frame: x toward its right edge, y toward its top edge, z out of the screen. */
  accelerationIncludingGravity: { x: number | null; y: number | null; z: number | null } | null;
}

export interface ControllerImu {
  gyroX: number;
  gyroY: number;
  gyroZ: number;
  accelX: number;
  accelY: number;
  accelZ: number;
}

function clampInt16(v: number): number {
  // `|| 0` also turns the -0 that negating a zero component produces into 0.
  return Math.max(-32768, Math.min(32767, Math.round(v))) || 0;
}

/** Rotates a device-frame vector into the controller frame for the given screen angle. */
function toControllerFrame(
  x: number,
  y: number,
  z: number,
  screenAngleDeg: number,
): [number, number, number] {
  const a = screenAngleDeg * DEG_TO_RAD;
  const cos = Math.cos(a);
  const sin = Math.sin(a);
  const right = cos * x - sin * y;
  const up = sin * x + cos * y;
  return [right, z, -up];
}

/**
 * Converts one device motion sample into canonical controller IMU values.
 *
 * `screenAngleDeg` is `screen.orientation.angle` (0, 90, 180 or 270).
 * `invertAcceleration` covers iOS Safari, which reports acceleration with the
 * opposite sign to the W3C convention used elsewhere (a device lying screen-up
 * reads -9.81 on z instead of +9.81).
 *
 * Returns null when the sample has no usable rotation rate, because a frame
 * that claims to carry IMU data must not carry zeros the sensors never measured.
 */
export function mapDeviceMotion(
  raw: RawDeviceMotion,
  screenAngleDeg: number,
  invertAcceleration: boolean,
): ControllerImu | null {
  const rate = raw.rotationRate;
  if (!rate || rate.alpha === null || rate.beta === null || rate.gamma === null) {
    return null;
  }

  const [gx, gy, gz] = toControllerFrame(
    rate.beta * DEG_TO_RAD,
    rate.gamma * DEG_TO_RAD,
    rate.alpha * DEG_TO_RAD,
    screenAngleDeg,
  );

  const acc = raw.accelerationIncludingGravity;
  const sign = invertAcceleration ? -1 : 1;
  const [ax, ay, az] = toControllerFrame(
    (sign * (acc?.x ?? 0)) / STANDARD_GRAVITY,
    (sign * (acc?.y ?? 0)) / STANDARD_GRAVITY,
    (sign * (acc?.z ?? 0)) / STANDARD_GRAVITY,
    screenAngleDeg,
  );

  return {
    gyroX: clampInt16(gx * GYRO_UNITS_PER_RAD_S),
    gyroY: clampInt16(gy * GYRO_UNITS_PER_RAD_S),
    gyroZ: clampInt16(gz * GYRO_UNITS_PER_RAD_S),
    accelX: clampInt16(ax * ACCEL_UNITS_PER_G),
    accelY: clampInt16(ay * ACCEL_UNITS_PER_G),
    accelZ: clampInt16(az * ACCEL_UNITS_PER_G),
  };
}

interface DeviceMotionEventWithPermission {
  requestPermission?: () => Promise<'granted' | 'denied'>;
}

/** Whether this browser exposes motion sensors at all. */
export function deviceMotionSupported(): boolean {
  return typeof window !== 'undefined' && typeof window.DeviceMotionEvent === 'function';
}

function isIos(): boolean {
  if (typeof navigator === 'undefined') return false;
  return (
    /iPad|iPhone|iPod/.test(navigator.userAgent) ||
    (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1)
  );
}

function currentScreenAngle(): number {
  if (typeof screen !== 'undefined' && screen.orientation && typeof screen.orientation.angle === 'number') {
    return screen.orientation.angle;
  }
  // Older iOS: window.orientation is 0, 90, -90 or 180.
  const legacy = (window as unknown as { orientation?: number }).orientation;
  return typeof legacy === 'number' ? (legacy + 360) % 360 : 0;
}

/** Feeds phone motion samples to a callback as controller IMU values. */
export class DeviceMotionSource {
  private listening = false;
  private readonly invert = isIos();

  private readonly onMotion = (ev: DeviceMotionEvent): void => {
    const imu = mapDeviceMotion(ev, currentScreenAngle(), this.invert);
    if (imu) {
      this.onSample(imu);
    }
  };

  constructor(private readonly onSample: (imu: ControllerImu) => void) {}

  /**
   * Starts listening. On iOS this must be called from a user gesture, because
   * the permission prompt is only shown then. Resolves false when the browser
   * has no sensors or the user declined.
   */
  async start(): Promise<boolean> {
    if (this.listening) return true;
    if (!deviceMotionSupported()) return false;

    const ctor = window.DeviceMotionEvent as unknown as DeviceMotionEventWithPermission;
    if (typeof ctor.requestPermission === 'function') {
      try {
        if ((await ctor.requestPermission()) !== 'granted') return false;
      } catch {
        return false;
      }
    }

    window.addEventListener('devicemotion', this.onMotion);
    this.listening = true;
    return true;
  }

  stop(): void {
    if (!this.listening) return;
    window.removeEventListener('devicemotion', this.onMotion);
    this.listening = false;
  }
}
