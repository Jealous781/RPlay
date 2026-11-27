import { describe, expect, it } from 'vitest';
import { ACCEL_UNITS_PER_G, GYRO_UNITS_PER_RAD_S, mapDeviceMotion, type RawDeviceMotion } from './motion';

const G = 9.80665;
const still = { alpha: 0, beta: 0, gamma: 0 };

function sample(partial: Partial<RawDeviceMotion>): RawDeviceMotion {
  return { rotationRate: still, accelerationIncludingGravity: { x: 0, y: 0, z: 0 }, ...partial };
}

describe('mapDeviceMotion', () => {
  it('reads +1g out of the face when lying flat, in every screen rotation', () => {
    for (const angle of [0, 90, 180, 270]) {
      const imu = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: 0, y: 0, z: G } }), angle, false);
      expect(imu).toMatchObject({ accelX: 0, accelY: ACCEL_UNITS_PER_G, accelZ: 0 });
    }
  });

  it('maps an upright landscape phone like a controller tilted to face the player', () => {
    // Top edge to the left (angle 90): the device's right edge points at the sky.
    const left = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: G, y: 0, z: 0 } }), 90, false);
    expect(left).toMatchObject({ accelX: 0, accelY: 0, accelZ: -ACCEL_UNITS_PER_G });

    // Top edge to the right (angle 270): the device's left edge points at the sky.
    const right = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: -G, y: 0, z: 0 } }), 270, false);
    expect(right).toMatchObject({ accelX: 0, accelY: 0, accelZ: -ACCEL_UNITS_PER_G });
  });

  it('keeps left and right the same when the phone is flipped to the other landscape', () => {
    // Rolling the phone toward the player's right lifts its left side: the
    // reaction to gravity gains a component toward screen-left.
    const tiltA = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: 0, y: 1, z: 9 } }), 90, false);
    const tiltB = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: 0, y: -1, z: 9 } }), 270, false);
    expect(tiltA?.accelX).toBeLessThan(0);
    expect(tiltB?.accelX).toBe(tiltA?.accelX);
  });

  it('maps turning about the vertical to controller yaw when lying flat', () => {
    const radPerSec = 2;
    const imu = mapDeviceMotion(
      sample({ rotationRate: { alpha: (radPerSec * 180) / Math.PI, beta: 0, gamma: 0 } }),
      90,
      false,
    );
    expect(imu).toMatchObject({ gyroX: 0, gyroY: radPerSec * GYRO_UNITS_PER_RAD_S, gyroZ: 0 });
  });

  it('maps tipping the screen toward the player to controller pitch in landscape', () => {
    // In landscape (angle 90) the screen's left-right axis is the device's y axis,
    // pointing screen-left, so pitch about screen-right is a negative gamma.
    const radPerSec = 1;
    const imu = mapDeviceMotion(
      sample({ rotationRate: { alpha: 0, beta: 0, gamma: (-radPerSec * 180) / Math.PI } }),
      90,
      false,
    );
    expect(imu).toMatchObject({ gyroX: radPerSec * GYRO_UNITS_PER_RAD_S, gyroY: 0, gyroZ: 0 });
  });

  it('undoes the inverted acceleration sign iOS reports', () => {
    const ios = mapDeviceMotion(sample({ accelerationIncludingGravity: { x: 0, y: 0, z: -G } }), 90, true);
    expect(ios).toMatchObject({ accelY: ACCEL_UNITS_PER_G });
  });

  it('clamps to the int16 range the wire format carries', () => {
    const imu = mapDeviceMotion(
      sample({
        rotationRate: { alpha: 100_000, beta: 0, gamma: 0 },
        accelerationIncludingGravity: { x: 0, y: 0, z: -1000 },
      }),
      0,
      false,
    );
    expect(imu?.gyroY).toBe(32767);
    expect(imu?.accelY).toBe(-32768);
  });

  it('returns null without a rotation rate', () => {
    expect(mapDeviceMotion(sample({ rotationRate: null }), 0, false)).toBeNull();
    expect(mapDeviceMotion(sample({ rotationRate: { alpha: null, beta: 0, gamma: 0 } }), 0, false)).toBeNull();
  });
});
