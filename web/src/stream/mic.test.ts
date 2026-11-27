import { describe, expect, it } from 'vitest';
import {
  MIC_FRAME_SAMPLES,
  MicFrameBatcher,
  resampleFloatToInt1648k,
} from './mic';

describe('Mic resampler and 10 ms frame batcher', () => {
  it('converts 48 kHz float samples to clamped little-endian Int16', () => {
    const input = new Float32Array([-1.5, -0.5, 0, 0.5, 1.5]);
    const out = resampleFloatToInt1648k(input, 48_000);
    expect(Array.from(out)).toEqual([-32768, -16384, 0, 16384, 32767]);
  });

  it('resamples lower sample rates cleanly to 48 kHz', () => {
    // 10 ms @ 16 kHz = 160 samples -> 480 samples @ 48 kHz
    const input = new Float32Array(160);
    for (let i = 0; i < input.length; i++) {
      input[i] = Math.sin((i / input.length) * Math.PI * 2) * 0.5;
    }
    const out = resampleFloatToInt1648k(input, 16_000);
    expect(out.length).toBe(480);
  });

  it('batches arbitrary sample counts into exact 960-byte (480-sample) frames', () => {
    const batcher = new MicFrameBatcher();
    const emitted: Uint8Array[] = [];

    batcher.pushSamples(new Int16Array(300).fill(42), (f) => emitted.push(f));
    expect(emitted).toHaveLength(0);

    batcher.pushSamples(new Int16Array(700).fill(99), (f) => emitted.push(f));
    // Total 1000 samples -> 2 full 480-sample frames, 40 samples buffered
    expect(emitted).toHaveLength(2);
    expect(emitted[0].byteLength).toBe(MIC_FRAME_SAMPLES * 2);
    expect(emitted[1].byteLength).toBe(MIC_FRAME_SAMPLES * 2);

    const view0 = new Int16Array(emitted[0].buffer, emitted[0].byteOffset, MIC_FRAME_SAMPLES);
    expect(view0[0]).toBe(42);
    expect(view0[300]).toBe(99);
  });
});
