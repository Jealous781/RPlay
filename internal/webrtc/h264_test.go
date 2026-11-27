package webrtc

import (
	"bytes"
	"testing"
)

func TestH264Processor_StandaloneSPSPPSAndIDR_4ByteAnd3Byte(t *testing.T) {
	var proc H264Processor

	spsPayload := []byte{0x67, 0x42, 0xe0, 0x1f, 0xda, 0x01}
	ppsPayload := []byte{0x68, 0xce, 0x3c, 0x80}
	idrPayload := []byte{0x65, 0x88, 0x84, 0x21, 0xa0}

	// Send standalone SPS with 4-byte start code.
	spsFrame := append([]byte{0x00, 0x00, 0x00, 0x01}, spsPayload...)
	out, isKey := proc.ProcessFrame(spsFrame)
	if isKey {
		t.Fatalf("expected SPS frame not to be keyframe")
	}
	if !bytes.Equal(out, spsFrame) {
		t.Fatalf("unexpected SPS output: got %x, want %x", out, spsFrame)
	}

	// Send standalone PPS with 3-byte start code.
	ppsFrame := append([]byte{0x00, 0x00, 0x01}, ppsPayload...)
	out, isKey = proc.ProcessFrame(ppsFrame)
	if isKey {
		t.Fatalf("expected PPS frame not to be keyframe")
	}
	wantPPS := append([]byte{0x00, 0x00, 0x00, 0x01}, ppsPayload...)
	if !bytes.Equal(out, wantPPS) {
		t.Fatalf("unexpected PPS output: got %x, want %x", out, wantPPS)
	}

	// Send standalone IDR with 3-byte start code; cached SPS+PPS must be prepended with 4-byte start codes.
	idrFrame := append([]byte{0x00, 0x00, 0x01}, idrPayload...)
	out, isKey = proc.ProcessFrame(idrFrame)
	if !isKey {
		t.Fatalf("expected IDR frame to be keyframe")
	}

	want := make([]byte, 0, len(spsPayload)+len(ppsPayload)+len(idrPayload)+12)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, spsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, ppsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, idrPayload...)

	if !bytes.Equal(out, want) {
		t.Fatalf("IDR output mismatch:\ngot:  %x\nwant: %x", out, want)
	}
}

func TestH264Processor_InlineSPSPPSNoDuplicateInjection(t *testing.T) {
	var proc H264Processor

	spsPayload := []byte{0x67, 0x64, 0x00, 0x2a}
	ppsPayload := []byte{0x68, 0xeb, 0xe3, 0xcb}
	idrPayload := []byte{0x65, 0x88, 0x80, 0x40}

	// Prime cache with older SPS/PPS.
	proc.ProcessFrame(append([]byte{0x00, 0x00, 0x00, 0x01}, []byte{0x67, 0x42, 0x00, 0x1e}...))
	proc.ProcessFrame(append([]byte{0x00, 0x00, 0x00, 0x01}, []byte{0x68, 0xce, 0x06, 0xe2}...))

	// Send frame containing inline SPS (3-byte), PPS (4-byte), and IDR (3-byte).
	frame := make([]byte, 0, 32)
	frame = append(frame, 0x00, 0x00, 0x01)
	frame = append(frame, spsPayload...)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, ppsPayload...)
	frame = append(frame, 0x00, 0x00, 0x01)
	frame = append(frame, idrPayload...)

	out, isKey := proc.ProcessFrame(frame)
	if !isKey {
		t.Fatalf("expected inline SPS+PPS+IDR frame to be keyframe")
	}

	want := make([]byte, 0, 32)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, spsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, ppsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, idrPayload...)

	if !bytes.Equal(out, want) {
		t.Fatalf("expected no duplicate SPS/PPS injection:\ngot:  %x\nwant: %x", out, want)
	}

	// Verify cache updated to the inline SPS/PPS on subsequent standalone IDR.
	nextIDR := append([]byte{0x00, 0x00, 0x00, 0x01}, idrPayload...)
	out, isKey = proc.ProcessFrame(nextIDR)
	if !isKey {
		t.Fatalf("expected second IDR to be keyframe")
	}
	if !bytes.Equal(out, want) {
		t.Fatalf("expected updated cached SPS/PPS:\ngot:  %x\nwant: %x", out, want)
	}
}

func TestH264Processor_PartialInlineAndAUDPrefix(t *testing.T) {
	var proc H264Processor

	spsPayload := []byte{0x67, 0x42, 0xe0, 0x1f}
	ppsPayload := []byte{0x68, 0xce, 0x3c, 0x80}
	audPayload := []byte{0x09, 0xf0}
	idrSlice1 := []byte{0x65, 0x88, 0x01}
	idrSlice2 := []byte{0x65, 0x88, 0x02}

	proc.ProcessFrame(append([]byte{0x00, 0x00, 0x00, 0x01}, spsPayload...))
	proc.ProcessFrame(append([]byte{0x00, 0x00, 0x00, 0x01}, ppsPayload...))

	// Frame has AUD + 2 IDR slices without inline SPS/PPS.
	frame := make([]byte, 0, 32)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, audPayload...)
	frame = append(frame, 0x00, 0x00, 0x01)
	frame = append(frame, idrSlice1...)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, idrSlice2...)

	out, isKey := proc.ProcessFrame(frame)
	if !isKey {
		t.Fatalf("expected multi-slice IDR to be keyframe")
	}

	want := make([]byte, 0, 48)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, audPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, spsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, ppsPayload...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, idrSlice1...)
	want = append(want, 0x00, 0x00, 0x00, 0x01)
	want = append(want, idrSlice2...)

	if !bytes.Equal(out, want) {
		t.Fatalf("AUD+multi-slice IDR mismatch:\ngot:  %x\nwant: %x", out, want)
	}

	// Frame with only inline SPS before IDR should inject only cached PPS.
	newSPS := []byte{0x67, 0x4d, 0x40, 0x1f}
	partial := make([]byte, 0, 24)
	partial = append(partial, 0x00, 0x00, 0x00, 0x01)
	partial = append(partial, newSPS...)
	partial = append(partial, 0x00, 0x00, 0x00, 0x01)
	partial = append(partial, idrSlice1...)

	out, isKey = proc.ProcessFrame(partial)
	if !isKey {
		t.Fatalf("expected partial SPS+IDR to be keyframe")
	}

	wantPartial := make([]byte, 0, 32)
	wantPartial = append(wantPartial, 0x00, 0x00, 0x00, 0x01)
	wantPartial = append(wantPartial, newSPS...)
	wantPartial = append(wantPartial, 0x00, 0x00, 0x00, 0x01)
	wantPartial = append(wantPartial, ppsPayload...)
	wantPartial = append(wantPartial, 0x00, 0x00, 0x00, 0x01)
	wantPartial = append(wantPartial, idrSlice1...)

	if !bytes.Equal(out, wantPartial) {
		t.Fatalf("partial inline SPS+IDR mismatch:\ngot:  %x\nwant: %x", out, wantPartial)
	}
}

func TestH264Processor_NonIDRPFrameAndNoCachedParams(t *testing.T) {
	var proc H264Processor

	// IDR when nothing is cached yet should still emit valid normalized IDR.
	idrPayload := []byte{0x65, 0x88, 0x84}
	out, isKey := proc.ProcessFrame(append([]byte{0x00, 0x00, 0x01}, idrPayload...))
	if !isKey {
		t.Fatalf("expected IDR without cached SPS/PPS to still report keyframe")
	}
	wantIDR := append([]byte{0x00, 0x00, 0x00, 0x01}, idrPayload...)
	if !bytes.Equal(out, wantIDR) {
		t.Fatalf("unexpected IDR output without cache: got %x, want %x", out, wantIDR)
	}

	// Cache SPS/PPS, then send non-IDR P-frame (type 1); must not inject SPS/PPS.
	proc.ProcessFrame([]byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xe0, 0x1f})
	proc.ProcessFrame([]byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xce, 0x3c, 0x80})

	pFramePayload := []byte{0x41, 0x9a, 0x24, 0x6c}
	out, isKey = proc.ProcessFrame(append([]byte{0x00, 0x00, 0x01}, pFramePayload...))
	if isKey {
		t.Fatalf("expected P-frame (type 1) not to be keyframe")
	}
	wantP := append([]byte{0x00, 0x00, 0x00, 0x01}, pFramePayload...)
	if !bytes.Equal(out, wantP) {
		t.Fatalf("unexpected P-frame output: got %x, want %x", out, wantP)
	}
}

func TestH264Processor_PassThroughWhenAlreadyNormalized(t *testing.T) {
	var proc H264Processor

	// Inline SPS + PPS + IDR, all with 4-byte start codes, needs no injection or
	// normalization, so the frame must be returned unchanged (no second copy).
	spsPayload := []byte{0x67, 0x42, 0xe0, 0x1f}
	ppsPayload := []byte{0x68, 0xce, 0x3c, 0x80}
	idrPayload := []byte{0x65, 0x88, 0x84, 0x21, 0xa0}

	frame := make([]byte, 0, 64)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, spsPayload...)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, ppsPayload...)
	frame = append(frame, 0x00, 0x00, 0x00, 0x01)
	frame = append(frame, idrPayload...)

	out, isKey := proc.ProcessFrame(frame)
	if !isKey {
		t.Fatalf("expected keyframe")
	}
	if !bytes.Equal(out, frame) {
		t.Fatalf("expected byte-identical pass-through:\ngot:  %x\nwant: %x", out, frame)
	}

	// A following non-IDR P-frame (4-byte start code) must also pass through.
	pFrame := append([]byte{0x00, 0x00, 0x00, 0x01}, []byte{0x41, 0x9a, 0x24, 0x6c}...)
	out, isKey = proc.ProcessFrame(pFrame)
	if isKey {
		t.Fatalf("expected P-frame not to be keyframe")
	}
	if !bytes.Equal(out, pFrame) {
		t.Fatalf("expected P-frame pass-through: got %x, want %x", out, pFrame)
	}
}

func TestH264Processor_EmptyAndMalformedBuffers(t *testing.T) {
	var proc H264Processor
	proc.ProcessFrame([]byte{0x00, 0x00, 0x00, 0x01, 0x67, 0x42, 0xe0, 0x1f})
	proc.ProcessFrame([]byte{0x00, 0x00, 0x00, 0x01, 0x68, 0xce, 0x3c, 0x80})

	cases := []struct {
		name string
		in   []byte
	}{
		{name: "nil", in: nil},
		{name: "empty", in: []byte{}},
		{name: "too_short", in: []byte{0x00, 0x00}},
		{name: "no_start_code", in: []byte{0x65, 0x88, 0x84, 0x21}},
		{name: "bare_4byte_start_code", in: []byte{0x00, 0x00, 0x00, 0x01}},
		{name: "bare_3byte_start_code", in: []byte{0x00, 0x00, 0x01}},
		{name: "consecutive_empty_start_codes", in: []byte{0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x01}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, isKey := proc.ProcessFrame(tc.in)
			if isKey {
				t.Fatalf("expected malformed buffer %q not to be keyframe", tc.name)
			}
			if len(out) != 0 {
				t.Fatalf("expected empty output for %q, got %x", tc.name, out)
			}
		})
	}
}
