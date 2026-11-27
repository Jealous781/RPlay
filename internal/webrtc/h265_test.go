package webrtc

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestH265Processor_CachesParamsAndInjectsBeforeIRAP(t *testing.T) {
	var p H265Processor

	// HEVC NAL types use bits [6:1] of byte 0:
	// VPS=32 -> 0x40, SPS=33 -> 0x42, PPS=34 -> 0x44, IDR_W_RADL=19 -> 0x26, TRAIL_R=1 -> 0x02
	vps := []byte{0x00, 0x00, 0x01, 0x40, 0x01, 0x0C}
	sps := []byte{0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01}
	pps := []byte{0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1}

	paramFrame := append(append(append([]byte(nil), vps...), sps...), pps...)
	outParams, keyParams := p.ProcessFrame(paramFrame)
	if keyParams {
		t.Fatal("expected parameter-set-only frame not to be marked as IRAP keyframe")
	}
	// Normalized 4-byte start codes everywhere:
	expectedNormalized := []byte{
		0x00, 0x00, 0x00, 0x01, 0x40, 0x01, 0x0C,
		0x00, 0x00, 0x00, 0x01, 0x42, 0x01, 0x01, 0x01,
		0x00, 0x00, 0x00, 0x01, 0x44, 0x01, 0xC1,
	}
	if !bytes.Equal(outParams, expectedNormalized) {
		t.Fatalf("unexpected normalized params: got %x want %x", outParams, expectedNormalized)
	}

	// Standalone IRAP IDR_W_RADL slice (type 19 -> 0x26) without inline params
	idrOnly := []byte{0x00, 0x00, 0x00, 0x01, 0x26, 0x01, 0xAF, 0x10}
	outIDR, keyIDR := p.ProcessFrame(idrOnly)
	if !keyIDR {
		t.Fatal("expected IDR_W_RADL to be marked keyframe")
	}
	wantIDR := append(append([]byte(nil), expectedNormalized...), idrOnly...)
	if !bytes.Equal(outIDR, wantIDR) {
		t.Fatalf("expected VPS+SPS+PPS prepended before IRAP: got %x want %x", outIDR, wantIDR)
	}

	// Non-IRAP TRAIL_R slice (type 1 -> 0x02) must pass through untouched without parameter sets
	delta := []byte{0x00, 0x00, 0x00, 0x01, 0x02, 0x01, 0x99}
	outDelta, keyDelta := p.ProcessFrame(delta)
	if keyDelta {
		t.Fatal("expected TRAIL_R not to be keyframe")
	}
	if !bytes.Equal(outDelta, delta) {
		t.Fatalf("expected delta frame passthrough: got %x want %x", outDelta, delta)
	}
}

func TestBuildVideoChunks_FragmentsAndHeaders(t *testing.T) {
	frame := bytes.Repeat([]byte{0xAB}, 40)
	chunks := buildVideoChunks(frame, 42, 12345, true, true, 16)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks (16+16+8), got %d", len(chunks))
	}

	var reassembled []byte
	for idx, pkt := range chunks {
		if pkt[0] != videoChunkMagic {
			t.Fatalf("chunk %d magic = %x want %x", idx, pkt[0], videoChunkMagic)
		}
		if pkt[1] != (videoFlagKeyframe | videoFlagHDR) {
			t.Fatalf("chunk %d flags = %x want %x", idx, pkt[1], videoFlagKeyframe|videoFlagHDR)
		}
		if gotID := binary.LittleEndian.Uint16(pkt[2:4]); gotID != 42 {
			t.Fatalf("chunk %d frameID = %d want 42", idx, gotID)
		}
		if gotIdx := binary.LittleEndian.Uint16(pkt[4:6]); gotIdx != uint16(idx) {
			t.Fatalf("chunk %d index = %d want %d", idx, gotIdx, idx)
		}
		if gotCount := binary.LittleEndian.Uint16(pkt[6:8]); gotCount != 3 {
			t.Fatalf("chunk %d count = %d want 3", idx, gotCount)
		}
		if gotTS := binary.LittleEndian.Uint32(pkt[8:12]); gotTS != 12345 {
			t.Fatalf("chunk %d ts = %d want 12345", idx, gotTS)
		}
		reassembled = append(reassembled, pkt[videoChunkHeaderSize:]...)
	}

	if !bytes.Equal(reassembled, frame) {
		t.Fatal("reassembled payload mismatch")
	}
}
