import { describe, expect, it } from 'vitest';
import {
  extractHevcCodecStringFromAnnexB,
  VIDEO_CHUNK_HEADER_SIZE,
  VIDEO_CHUNK_MAGIC,
  VIDEO_FLAG_HDR,
  VIDEO_FLAG_KEYFRAME,
  VideoFrameReassembler,
} from './hevc';

function makePacket(
  frameId: number,
  chunkIndex: number,
  chunkCount: number,
  payload: Uint8Array,
  isKeyframe = false,
  hdr = false,
  timestampMs = 1000,
): ArrayBuffer {
  const buf = new ArrayBuffer(VIDEO_CHUNK_HEADER_SIZE + payload.byteLength);
  const bytes = new Uint8Array(buf);
  const view = new DataView(buf);
  bytes[0] = VIDEO_CHUNK_MAGIC;
  bytes[1] = (isKeyframe ? VIDEO_FLAG_KEYFRAME : 0) | (hdr ? VIDEO_FLAG_HDR : 0);
  view.setUint16(2, frameId, true);
  view.setUint16(4, chunkIndex, true);
  view.setUint16(6, chunkCount, true);
  view.setUint32(8, timestampMs, true);
  bytes.set(payload, VIDEO_CHUNK_HEADER_SIZE);
  return buf;
}

describe('VideoFrameReassembler', () => {
  it('passes single-chunk keyframes through immediately', () => {
    const reassembler = new VideoFrameReassembler();
    const payload = new Uint8Array([0x00, 0x00, 0x00, 0x01, 0x26, 0x01]);
    const frame = reassembler.pushPacket(makePacket(1, 0, 1, payload, true, true, 555));
    expect(frame).not.toBeNull();
    expect(frame?.frameId).toBe(1);
    expect(frame?.isKeyframe).toBe(true);
    expect(frame?.hdr).toBe(true);
    expect(frame?.timestampMs).toBe(555);
    expect(Array.from(frame?.data ?? [])).toEqual(Array.from(payload));
  });

  it('reassembles out-of-order multi-chunk frames and drops older incomplete frames', () => {
    const reassembler = new VideoFrameReassembler();

    // Start frame 10 (2 chunks) but never deliver chunk 1
    expect(reassembler.pushPacket(makePacket(10, 0, 2, new Uint8Array([1, 2]), false))).toBeNull();

    // Deliver frame 11 chunks in reverse order: chunk 1 then chunk 0
    expect(reassembler.pushPacket(makePacket(11, 1, 2, new Uint8Array([30, 40]), true))).toBeNull();
    const completed = reassembler.pushPacket(
      makePacket(11, 0, 2, new Uint8Array([10, 20]), true),
    );
    expect(completed).not.toBeNull();
    expect(completed?.frameId).toBe(11);
    expect(completed?.isKeyframe).toBe(true);
    expect(Array.from(completed?.data ?? [])).toEqual([10, 20, 30, 40]);

    // Late chunk 1 for expired frame 10 should not falsely finish it unless resent cleanly
    expect(reassembler.pushPacket(makePacket(10, 1, 2, new Uint8Array([3, 4]), false))).toBeNull();
  });
});

describe('extractHevcCodecStringFromAnnexB', () => {
  it('parses Main10 HDR profile_tier_level from an HEVC SPS NAL unit', () => {
    // 4-byte start code + NAL header (0x42, 0x01 => type 33 SPS)
    // RBSP byte 0: vps_id/max_sub_layers/nesting = 0x01
    // RBSP byte 1 (PTL): profile_space=0, tier=0 (L), profile_idc=2 (Main 10) -> 0x02
    // compat = 0x20000000 (bit 2 -> reversed 0x04 -> '4')
    // constraints = [0xB0, 0, 0, 0, 0, 0]
    // level_idc = 123 (Level 4.1)
    const sps = new Uint8Array([
      0x00, 0x00, 0x00, 0x01,
      0x42, 0x01,
      0x01,
      0x02,
      0x20, 0x00, 0x00, 0x00,
      0xb0, 0x00, 0x00, 0x00, 0x00, 0x00,
      123,
    ]);
    expect(extractHevcCodecStringFromAnnexB(sps, true)).toBe('hev1.2.4.L123.B0');
  });

  it('falls back cleanly when no SPS NAL unit is present', () => {
    expect(extractHevcCodecStringFromAnnexB(new Uint8Array([0, 0, 0, 1, 0x02, 0x01]), false)).toBe(
      'hev1.1.6.L123.B0',
    );
    expect(extractHevcCodecStringFromAnnexB(new Uint8Array([0, 0, 0, 1, 0x02, 0x01]), true)).toBe(
      'hev1.2.4.L123.B0',
    );
  });
});
