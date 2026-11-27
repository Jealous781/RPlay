import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  MIC_FRAME_SAMPLES,
  MicCapturer,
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

describe('MicCapturer cleanup', () => {
  function fakeStream() {
    const track = { stopped: false, stop() { this.stopped = true; } };
    return { track, stream: { getTracks: () => [track] } as unknown as MediaStream };
  }

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('releases the microphone when audio setup fails', async () => {
    const { track, stream } = fakeStream();
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: async () => stream } });
    vi.stubGlobal('AudioContext', class {
      constructor() {
        throw new Error('sample rate not supported');
      }
    });
    const mic = new MicCapturer(() => {});
    await expect(mic.start()).rejects.toThrow('sample rate not supported');
    expect(track.stopped).toBe(true);
  });

  it('releases the microphone when stopped while permission is pending', async () => {
    const { track, stream } = fakeStream();
    let grant: (s: MediaStream) => void = () => {};
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: () => new Promise<MediaStream>((resolve) => (grant = resolve)) },
    });
    const mic = new MicCapturer(() => {});
    const started = mic.start();
    mic.stop();
    grant(stream);
    await started;
    expect(track.stopped).toBe(true);
  });
});
