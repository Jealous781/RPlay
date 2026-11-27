export const VIDEO_CHUNK_MAGIC = 0x52; // 'R'
export const VIDEO_CHUNK_HEADER_SIZE = 12;
export const VIDEO_FLAG_KEYFRAME = 1 << 0;
export const VIDEO_FLAG_HDR = 1 << 1;

export interface VideoChunkPacket {
  isKeyframe: boolean;
  hdr: boolean;
  frameId: number;
  chunkIndex: number;
  chunkCount: number;
  timestampMs: number;
  payload: Uint8Array;
}

export interface ReassembledVideoFrame {
  frameId: number;
  isKeyframe: boolean;
  hdr: boolean;
  timestampMs: number;
  data: Uint8Array;
}

export interface HevcRenderStats {
  fps: number;
  bitrateKbps: number;
  resolution: string;
  codec: string;
}

interface PendingFrame {
  chunks: Array<Uint8Array | null>;
  received: number;
  chunkCount: number;
  isKeyframe: boolean;
  hdr: boolean;
  timestampMs: number;
  totalBytes: number;
}

export function parseVideoChunkPacket(raw: ArrayBuffer | Uint8Array): VideoChunkPacket | null {
  const bytes = raw instanceof Uint8Array ? raw : new Uint8Array(raw);
  if (bytes.byteLength <= VIDEO_CHUNK_HEADER_SIZE) {
    return null;
  }
  if (bytes[0] !== VIDEO_CHUNK_MAGIC) {
    return null;
  }

  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const flags = bytes[1];
  const frameId = view.getUint16(2, true);
  const chunkIndex = view.getUint16(4, true);
  const chunkCount = view.getUint16(6, true);
  const timestampMs = view.getUint32(8, true);

  if (chunkCount === 0 || chunkIndex >= chunkCount) {
    return null;
  }

  return {
    isKeyframe: (flags & VIDEO_FLAG_KEYFRAME) !== 0,
    hdr: (flags & VIDEO_FLAG_HDR) !== 0,
    frameId,
    chunkIndex,
    chunkCount,
    timestampMs,
    payload: bytes.subarray(VIDEO_CHUNK_HEADER_SIZE),
  };
}

/** Reassembles fragmented binary `"video"` DataChannel packets back into full Annex-B access units. */
export class VideoFrameReassembler {
  private readonly inflight = new Map<number, PendingFrame>();
  private readonly maxInflight = 6;

  pushPacket(raw: ArrayBuffer | Uint8Array): ReassembledVideoFrame | null {
    const pkt = parseVideoChunkPacket(raw);
    if (!pkt) return null;

    if (pkt.chunkCount === 1) {
      this.dropOlderFrames(pkt.frameId);
      return {
        frameId: pkt.frameId,
        isKeyframe: pkt.isKeyframe,
        hdr: pkt.hdr,
        timestampMs: pkt.timestampMs,
        data: pkt.payload,
      };
    }

    let entry = this.inflight.get(pkt.frameId);
    if (!entry) {
      if (this.inflight.size >= this.maxInflight) {
        const oldestKey = this.inflight.keys().next().value;
        if (oldestKey !== undefined) {
          this.inflight.delete(oldestKey);
        }
      }
      entry = {
        chunks: new Array<Uint8Array | null>(pkt.chunkCount).fill(null),
        received: 0,
        chunkCount: pkt.chunkCount,
        isKeyframe: pkt.isKeyframe,
        hdr: pkt.hdr,
        timestampMs: pkt.timestampMs,
        totalBytes: 0,
      };
      this.inflight.set(pkt.frameId, entry);
    }

    if (entry.chunkCount !== pkt.chunkCount) {
      this.inflight.delete(pkt.frameId);
      return null;
    }

    if (entry.chunks[pkt.chunkIndex] === null) {
      entry.chunks[pkt.chunkIndex] = pkt.payload;
      entry.received += 1;
      entry.totalBytes += pkt.payload.byteLength;
    }

    if (entry.received < entry.chunkCount) {
      return null;
    }

    const joined = new Uint8Array(entry.totalBytes);
    let offset = 0;
    for (const part of entry.chunks) {
      if (!part) {
        this.inflight.delete(pkt.frameId);
        return null;
      }
      joined.set(part, offset);
      offset += part.byteLength;
    }

    this.inflight.delete(pkt.frameId);
    this.dropOlderFrames(pkt.frameId);

    return {
      frameId: pkt.frameId,
      isKeyframe: entry.isKeyframe,
      hdr: entry.hdr,
      timestampMs: entry.timestampMs,
      data: joined,
    };
  }

  reset(): void {
    this.inflight.clear();
  }

  private dropOlderFrames(completedFrameId: number): void {
    for (const id of this.inflight.keys()) {
      const signedDiff = ((id - completedFrameId) << 16) >> 16;
      if (signedDiff <= 0) {
        this.inflight.delete(id);
      }
    }
  }
}

function unescapeRBSP(nal: Uint8Array, start: number, maxOut: number): Uint8Array {
  const out: number[] = [];
  let zeros = 0;
  for (let i = start; i < nal.length && out.length < maxOut; i++) {
    const b = nal[i];
    if (zeros === 2 && b === 0x03) {
      zeros = 0;
      continue;
    }
    out.push(b);
    zeros = b === 0 ? zeros + 1 : 0;
  }
  return new Uint8Array(out);
}

function reverse32Bits(n: number): number {
  let x = n >>> 0;
  let r = 0;
  for (let i = 0; i < 32; i++) {
    r = ((r << 1) | (x & 1)) >>> 0;
    x >>>= 1;
  }
  return r >>> 0;
}

/**
 * Extracts an RFC 6381 `hev1.*` codec string from an Annex-B HEVC SPS NAL unit
 * for WebCodecs `VideoDecoder.configure(...)`, falling back cleanly when SPS is absent.
 */
export function extractHevcCodecStringFromAnnexB(annexB: Uint8Array, hdr: boolean): string {
  const fallback = hdr ? 'hev1.2.4.L123.B0' : 'hev1.1.6.L123.B0';
  const nals = splitAnnexBNALs(annexB);

  for (const nal of nals) {
    if (nal.byteLength < 16) continue;
    const nalType = (nal[0] >> 1) & 0x3f;
    if (nalType !== 33) continue; // SPS

    // Skip 2-byte HEVC NAL header -> RBSP starts at sps_video_parameter_set_id byte
    const rbsp = unescapeRBSP(nal, 2, 16);
    if (rbsp.byteLength < 13) continue;

    // profile_tier_level begins at RBSP byte 1
    const ptl = rbsp[1];
    const profileSpace = (ptl >> 6) & 0x03;
    const tierFlag = (ptl & 0x20) !== 0;
    const profileIdc = ptl & 0x1f;
    if (profileIdc === 0) continue;

    const compatRaw =
      ((rbsp[2] << 24) | (rbsp[3] << 16) | (rbsp[4] << 8) | rbsp[5]) >>> 0;
    const compatRev = reverse32Bits(compatRaw);

    let lastNonZeroConstraint = 5;
    while (lastNonZeroConstraint > 0 && rbsp[6 + lastNonZeroConstraint] === 0) {
      lastNonZeroConstraint -= 1;
    }
    const constraintParts: string[] = [];
    for (let i = 0; i <= lastNonZeroConstraint; i++) {
      constraintParts.push(rbsp[6 + i].toString(16).toUpperCase());
    }

    const levelIdc = rbsp[12];
    const spacePrefix = ['', 'A', 'B', 'C'][profileSpace] ?? '';
    const tierChar = tierFlag ? 'H' : 'L';
    return `hev1.${spacePrefix}${profileIdc}.${compatRev.toString(16)}.${tierChar}${levelIdc}.${constraintParts.join('.')}`;
  }

  return fallback;
}

function splitAnnexBNALs(data: Uint8Array): Uint8Array[] {
  const out: Uint8Array[] = [];
  let idx = findStartCodeOffset(data, 0);
  while (idx >= 0) {
    const scLen = data[idx + 2] === 0x01 ? 3 : 4;
    const payloadStart = idx + scLen;
    const nextIdx = findStartCodeOffset(data, payloadStart);
    const payloadEnd = nextIdx >= 0 ? nextIdx : data.byteLength;
    if (payloadStart < payloadEnd) {
      out.push(data.subarray(payloadStart, payloadEnd));
    }
    idx = nextIdx;
  }
  return out;
}

function findStartCodeOffset(data: Uint8Array, from: number): number {
  for (let i = from; i + 2 < data.byteLength; i++) {
    if (data[i] === 0 && data[i + 1] === 0) {
      if (i + 3 < data.byteLength && data[i + 2] === 0 && data[i + 3] === 1) {
        return i;
      }
      if (data[i + 2] === 1) {
        return i;
      }
    }
  }
  return -1;
}

// Deltas queued in the decoder beyond this mean it is falling behind.
const MAX_DECODE_QUEUE = 3;
// Minimum spacing between keyframe requests.
const KEYFRAME_REQUEST_INTERVAL_MS = 500;

export interface HevcVideoRendererOptions {
  hdr: boolean;
  onRequestKeyframe?: () => void;
  onError?: (message: string) => void;
}

/**
 * Decodes Annex-B HEVC / HDR10 frames received over the `"video"` DataChannel via
 * WebCodecs `VideoDecoder` and blits decoded hardware `VideoFrame`s onto a `<canvas>`.
 */
export class HevcVideoRenderer {
  private readonly ctx: CanvasRenderingContext2D | null;
  private readonly reassembler = new VideoFrameReassembler();
  private decoder: VideoDecoder | null = null;
  private configuredCodec = '';
  private waitingForKeyframe = true;
  private closed = false;
  // Frame ID of the last frame handed to the decoder path, to spot gaps.
  private lastFrameId: number | null = null;
  // Frames are decoded strictly in arrival order, even while configuring the
  // decoder awaits; a delta decoded ahead of its keyframe corrupts the picture.
  private queue: Promise<void> = Promise.resolve();
  private lastKeyframeRequestAt = -Infinity;

  private bytesReceivedSincePoll = 0;
  private framesDecodedSincePoll = 0;
  private resolution = '';

  constructor(
    private readonly canvas: HTMLCanvasElement,
    private readonly options: HevcVideoRendererOptions,
  ) {
    this.ctx = canvas.getContext('2d', {
      alpha: false,
      colorSpace: options.hdr ? 'display-p3' : 'srgb',
    }) ?? canvas.getContext('2d', { alpha: false });
  }

  static isSupported(): boolean {
    return (
      typeof VideoDecoder === 'function' &&
      typeof EncodedVideoChunk === 'function'
    );
  }

  /** Accepts one DataChannel packet. The returned promise settles once any completed frame was handled. */
  pushPacket(raw: ArrayBuffer | Uint8Array): Promise<void> {
    if (this.closed) return Promise.resolve();

    const bytes = raw instanceof Uint8Array ? raw : new Uint8Array(raw);
    this.bytesReceivedSincePoll += bytes.byteLength;

    const frame = this.reassembler.pushPacket(bytes);
    if (!frame) return this.queue;

    // A missing frame ID before a delta frame means a frame was dropped (by the
    // server under backpressure, or never completed). Wait for the next keyframe.
    if (!frame.isKeyframe && this.lastFrameId !== null && frame.frameId !== ((this.lastFrameId + 1) & 0xffff)) {
      this.awaitKeyframe();
    }
    this.lastFrameId = frame.frameId;

    this.queue = this.queue.then(() => this.decodeFrame(frame)).catch(() => {});
    return this.queue;
  }

  /** Drops deltas until the next keyframe and asks the console for one. */
  private awaitKeyframe(): void {
    this.waitingForKeyframe = true;
    // The console takes a moment to answer; asking repeatedly only adds load.
    const now = performance.now();
    if (now - this.lastKeyframeRequestAt >= KEYFRAME_REQUEST_INTERVAL_MS) {
      this.lastKeyframeRequestAt = now;
      this.options.onRequestKeyframe?.();
    }
  }

  private async decodeFrame(frame: ReassembledVideoFrame): Promise<void> {
    if (this.closed) return;
    if (this.waitingForKeyframe && !frame.isKeyframe) {
      this.awaitKeyframe();
      return;
    }

    if (!HevcVideoRenderer.isSupported()) {
      this.options.onError?.('WebCodecs VideoDecoder is not supported in this browser for HEVC');
      this.stop();
      return;
    }

    if (!this.decoder || this.decoder.state === 'closed') {
      this.createDecoder();
    }

    if (frame.isKeyframe) {
      const targetCodec = extractHevcCodecStringFromAnnexB(frame.data, frame.hdr);
      const decoder = this.decoder;
      if (decoder && (targetCodec !== this.configuredCodec || decoder.state !== 'configured')) {
        const config: VideoDecoderConfig = {
          codec: targetCodec,
          optimizeForLatency: true,
          hardwareAcceleration: 'prefer-hardware',
        };
        try {
          const support = await VideoDecoder.isConfigSupported(config);
          if (!support.supported) {
            this.options.onError?.(
              `This browser does not support hardware HEVC decoding (${targetCodec}). Switch codec to H.264.`,
            );
            this.stop();
            return;
          }
          if (this.closed || this.decoder !== decoder || decoder.state === 'closed') return;
          decoder.configure(config);
          this.configuredCodec = targetCodec;
        } catch (err) {
          const msg = err instanceof Error ? err.message : String(err);
          this.options.onError?.(`Failed to configure HEVC decoder: ${msg}`);
          this.stop();
          return;
        }
      }
      this.waitingForKeyframe = false;
    }

    if (!this.decoder || this.decoder.state !== 'configured') {
      this.awaitKeyframe();
      return;
    }

    // Backpressure: the decoder is falling behind. Skipping a delta breaks the
    // reference chain, so skip until the next keyframe instead.
    if (!frame.isKeyframe && this.decoder.decodeQueueSize > MAX_DECODE_QUEUE) {
      this.awaitKeyframe();
      return;
    }

    try {
      const chunk = new EncodedVideoChunk({
        type: frame.isKeyframe ? 'key' : 'delta',
        timestamp: frame.timestampMs * 1000,
        data: frame.data,
      });
      this.decoder.decode(chunk);
    } catch {
      this.awaitKeyframe();
    }
  }

  pollStats(dtSec: number): HevcRenderStats {
    const safeDt = Math.max(0.001, dtSec);
    const fps = Math.round(this.framesDecodedSincePoll / safeDt);
    const bitrateKbps = Math.round((this.bytesReceivedSincePoll * 8) / safeDt / 1000);
    this.framesDecodedSincePoll = 0;
    this.bytesReceivedSincePoll = 0;
    return {
      fps,
      bitrateKbps,
      resolution: this.resolution,
      codec: this.options.hdr ? 'HEVC HDR' : 'HEVC',
    };
  }

  stop(): void {
    this.closed = true;
    this.reassembler.reset();
    this.configuredCodec = '';
    this.waitingForKeyframe = true;
    this.lastFrameId = null;
    if (this.decoder && this.decoder.state !== 'closed') {
      try {
        this.decoder.close();
      } catch {
        // Ignore already-closed decoder
      }
    }
    this.decoder = null;
  }

  private createDecoder(): void {
    this.decoder = new VideoDecoder({
      output: (videoFrame: VideoFrame) => {
        try {
          const w = videoFrame.displayWidth;
          const h = videoFrame.displayHeight;
          if (w > 0 && h > 0) {
            if (this.canvas.width !== w || this.canvas.height !== h) {
              this.canvas.width = w;
              this.canvas.height = h;
            }
            this.resolution = `${w}x${h}`;
          }
          this.ctx?.drawImage(videoFrame, 0, 0, this.canvas.width, this.canvas.height);
          this.framesDecodedSincePoll += 1;
        } finally {
          videoFrame.close();
        }
      },
      error: () => {
        // A decoder that reported an error is closed and cannot be reused.
        // Forget its configuration so the next keyframe configures a new one.
        this.decoder = null;
        this.configuredCodec = '';
        this.awaitKeyframe();
      },
    });
  }
}
