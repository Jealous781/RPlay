import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { HevcVideoRenderer, VIDEO_CHUNK_HEADER_SIZE, VIDEO_CHUNK_MAGIC, VIDEO_FLAG_KEYFRAME } from './hevc';

// A stand-in for WebCodecs' VideoDecoder that records what it was asked to do.
class FakeDecoder {
  static instances: FakeDecoder[] = [];
  static supported = true;

  state: 'unconfigured' | 'configured' | 'closed' = 'unconfigured';
  decodeQueueSize = 0;
  configures: string[] = [];
  decoded: Array<'key' | 'delta'> = [];

  constructor(private readonly init: { error: (e: Error) => void }) {
    FakeDecoder.instances.push(this);
  }
  static async isConfigSupported(): Promise<{ supported: boolean }> {
    return { supported: FakeDecoder.supported };
  }
  configure(config: { codec: string }): void {
    this.state = 'configured';
    this.configures.push(config.codec);
  }
  decode(chunk: { type: 'key' | 'delta' }): void {
    if (this.state !== 'configured') throw new Error('not configured');
    this.decoded.push(chunk.type);
  }
  close(): void {
    this.state = 'closed';
  }
  /** Simulates a decode error: WebCodecs closes the decoder and reports it. */
  fail(): void {
    this.state = 'closed';
    this.init.error(new Error('decode failed'));
  }
}

class FakeChunk {
  readonly type: 'key' | 'delta';
  constructor(init: { type: 'key' | 'delta' }) {
    this.type = init.type;
  }
}

function packet(frameId: number, keyframe: boolean): ArrayBuffer {
  const payload = new Uint8Array([0, 0, 0, 1, keyframe ? 0x26 : 0x02, 0x01]);
  const buf = new ArrayBuffer(VIDEO_CHUNK_HEADER_SIZE + payload.byteLength);
  const bytes = new Uint8Array(buf);
  const view = new DataView(buf);
  bytes[0] = VIDEO_CHUNK_MAGIC;
  bytes[1] = keyframe ? VIDEO_FLAG_KEYFRAME : 0;
  view.setUint16(2, frameId, true);
  view.setUint16(4, 0, true);
  view.setUint16(6, 1, true);
  view.setUint32(8, frameId * 16, true);
  bytes.set(payload, VIDEO_CHUNK_HEADER_SIZE);
  return buf;
}

describe('HevcVideoRenderer', () => {
  let keyframeRequests: number;
  let errors: string[];
  let renderer: HevcVideoRenderer;
  let now: number;

  beforeEach(() => {
    FakeDecoder.instances = [];
    FakeDecoder.supported = true;
    vi.stubGlobal('VideoDecoder', FakeDecoder);
    vi.stubGlobal('EncodedVideoChunk', FakeChunk);
    now = 0;
    vi.spyOn(performance, 'now').mockImplementation(() => now);
    keyframeRequests = 0;
    errors = [];
    const canvas = document.createElement('canvas');
    // jsdom has no 2D canvas; the renderer copes with a null context.
    canvas.getContext = (() => null) as unknown as HTMLCanvasElement['getContext'];
    renderer = new HevcVideoRenderer(canvas, {
      hdr: false,
      onRequestKeyframe: () => (keyframeRequests += 1),
      onError: (m) => errors.push(m),
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  const decoder = (): FakeDecoder => FakeDecoder.instances[FakeDecoder.instances.length - 1];

  it('decodes deltas that arrive while the decoder is still being configured, in order', async () => {
    // Pushed back to back without awaiting, as DataChannel messages arrive.
    const pending = [renderer.pushPacket(packet(1, true)), renderer.pushPacket(packet(2, false)), renderer.pushPacket(packet(3, false))];
    await Promise.all(pending);
    expect(decoder().decoded).toEqual(['key', 'delta', 'delta']);
  });

  it('recovers after a decoder error at the next keyframe', async () => {
    await renderer.pushPacket(packet(1, true));
    decoder().fail();
    expect(keyframeRequests).toBe(1);

    await renderer.pushPacket(packet(2, false)); // dropped: waiting for a keyframe
    await renderer.pushPacket(packet(3, true));
    await renderer.pushPacket(packet(4, false));

    expect(FakeDecoder.instances).toHaveLength(2);
    expect(decoder().configures).toHaveLength(1);
    expect(decoder().decoded).toEqual(['key', 'delta']);
  });

  it('waits for a keyframe after a gap in frame IDs', async () => {
    await renderer.pushPacket(packet(1, true));
    await renderer.pushPacket(packet(2, false));
    await renderer.pushPacket(packet(4, false)); // frame 3 was dropped upstream
    await renderer.pushPacket(packet(5, false));
    expect(decoder().decoded).toEqual(['key', 'delta']);
    expect(keyframeRequests).toBeGreaterThanOrEqual(1);

    await renderer.pushPacket(packet(6, true));
    await renderer.pushPacket(packet(7, false));
    expect(decoder().decoded).toEqual(['key', 'delta', 'key', 'delta']);
  });

  it('treats frame IDs as wrapping at 65536', async () => {
    await renderer.pushPacket(packet(65535, true));
    await renderer.pushPacket(packet(0, false));
    expect(decoder().decoded).toEqual(['key', 'delta']);
    expect(keyframeRequests).toBe(0);
  });

  it('skips to the next keyframe when the decoder falls behind', async () => {
    await renderer.pushPacket(packet(1, true));
    decoder().decodeQueueSize = 10;
    await renderer.pushPacket(packet(2, false));
    decoder().decodeQueueSize = 0;
    await renderer.pushPacket(packet(3, false)); // depends on the skipped frame
    expect(decoder().decoded).toEqual(['key']);
    expect(keyframeRequests).toBe(1);
  });

  it('rate-limits keyframe requests', async () => {
    await renderer.pushPacket(packet(1, true));
    await renderer.pushPacket(packet(3, false));
    await renderer.pushPacket(packet(5, false));
    await renderer.pushPacket(packet(6, false));
    expect(keyframeRequests).toBe(1);
    now = 600;
    await renderer.pushPacket(packet(7, false));
    expect(keyframeRequests).toBe(2);
  });

  it('reports an unsupported codec once and stops', async () => {
    FakeDecoder.supported = false;
    await renderer.pushPacket(packet(1, true));
    await renderer.pushPacket(packet(2, true));
    expect(errors).toHaveLength(1);
    expect(decoder().decoded).toEqual([]);
  });
});
