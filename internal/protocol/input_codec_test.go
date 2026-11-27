package protocol

import (
	"bytes"
	"reflect"
	"testing"
)

func TestInputCodecGoldenVector(t *testing.T) {
	state := ControllerState{
		Seq:     0x1234,
		Buttons: ButtonCross | ButtonOptions | ButtonTouchpad,
		LX:      -12345,
		LY:      32767,
		RX:      -32768,
		RY:      258,
		L2:      210,
		R2:      45,
		Touches: [2]TouchPoint{
			{ID: 7, Active: true, X: 1920, Y: 943},
			{ID: 12, Active: false, X: 500, Y: 120},
		},
		HasIMU: true,
		GyroX:  -500,
		GyroY:  1024,
		GyroZ:  -1,
		AccelX: 16384,
		AccelY: -16384,
		AccelZ: 42,
	}

	golden := []byte{
		// [0] version, [1] flags (FlagHasTouch | FlagHasIMU)
		0x01, 0x03,
		// [2..3] seq (0x1234 LE)
		0x34, 0x12,
		// [4..7] buttons (0x00024001 LE)
		0x01, 0x40, 0x02, 0x00,
		// [8..15] lx=-12345, ly=32767, rx=-32768, ry=258 (LE)
		0xc7, 0xcf, 0xff, 0x7f, 0x00, 0x80, 0x02, 0x01,
		// [16..17] l2=210, r2=45
		0xd2, 0x2d,
		// [18..23] touch0: id=7, active=1, x=1920 (0x0780), y=943 (0x03AF)
		0x07, 0x01, 0x80, 0x07, 0xaf, 0x03,
		// [24..29] touch1: id=12, active=0, x=500 (0x01F4), y=120 (0x0078)
		0x0c, 0x00, 0xf4, 0x01, 0x78, 0x00,
		// [30..35] gyroX=-500 (0xFE0C), gyroY=1024 (0x0400), gyroZ=-1 (0xFFFF)
		0x0c, 0xfe, 0x00, 0x04, 0xff, 0xff,
		// [36..41] accelX=16384 (0x4000), accelY=-16384 (0xC000), accelZ=42 (0x002A)
		0x00, 0x40, 0x00, 0xc0, 0x2a, 0x00,
	}

	if len(golden) != InputFrameSize {
		t.Fatalf("golden literal length = %d, want %d", len(golden), InputFrameSize)
	}

	encoded := EncodeInputFrame(state)
	if !bytes.Equal(encoded[:], golden) {
		t.Fatalf("EncodeInputFrame mismatch:\ngot:  %x\nwant: %x", encoded[:], golden)
	}

	decoded, err := DecodeInputFrame(golden)
	if err != nil {
		t.Fatalf("DecodeInputFrame returned unexpected error: %v", err)
	}
	if !reflect.DeepEqual(decoded, state) {
		t.Fatalf("DecodeInputFrame mismatch:\ngot:  %+v\nwant: %+v", decoded, state)
	}
}

func TestInputCodecRoundTripAndClamp(t *testing.T) {
	cases := []struct {
		name      string
		in        ControllerState
		wantFlags uint8
		wantOut   ControllerState
	}{
		{
			name:      "zero state",
			in:        ControllerState{},
			wantFlags: 0,
			wantOut:   ControllerState{},
		},
		{
			name: "touch1 only with clamping",
			in: ControllerState{
				Seq:     99,
				Buttons: ButtonPS | ButtonR2,
				Touches: [2]TouchPoint{
					{ID: 0, Active: false, X: 3000, Y: 1500},
					{ID: 3, Active: true, X: 9999, Y: 2000},
				},
			},
			wantFlags: FlagHasTouch,
			wantOut: ControllerState{
				Seq:     99,
				Buttons: ButtonPS | ButtonR2,
				Touches: [2]TouchPoint{
					{ID: 0, Active: false, X: TouchpadWidth, Y: TouchpadHeight},
					{ID: 3, Active: true, X: TouchpadWidth, Y: TouchpadHeight},
				},
			},
		},
		{
			name: "imu only",
			in: ControllerState{
				Seq:    65535,
				HasIMU: true,
				GyroX:  111,
				GyroY:  -222,
				GyroZ:  333,
				AccelX: -444,
				AccelY: 555,
				AccelZ: -666,
			},
			wantFlags: FlagHasIMU,
			wantOut: ControllerState{
				Seq:    65535,
				HasIMU: true,
				GyroX:  111,
				GyroY:  -222,
				GyroZ:  333,
				AccelX: -444,
				AccelY: 555,
				AccelZ: -666,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded := EncodeInputFrame(tc.in)
			if encoded[0] != InputFrameVersion {
				t.Fatalf("version byte = %d, want %d", encoded[0], InputFrameVersion)
			}
			if encoded[1] != tc.wantFlags {
				t.Fatalf("flags byte = 0x%02x, want 0x%02x", encoded[1], tc.wantFlags)
			}
			decoded, err := DecodeInputFrame(encoded[:])
			if err != nil {
				t.Fatalf("DecodeInputFrame failed: %v", err)
			}
			if !reflect.DeepEqual(decoded, tc.wantOut) {
				t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, tc.wantOut)
			}
		})
	}
}

func TestInputCodecErrors(t *testing.T) {
	short := make([]byte, InputFrameSize-1)
	short[0] = InputFrameVersion

	oversized := make([]byte, InputFrameSize+1)
	oversized[0] = InputFrameVersion

	wrongVerZero := make([]byte, InputFrameSize)
	wrongVerTwo := make([]byte, InputFrameSize)
	wrongVerTwo[0] = 2

	tests := []struct {
		name string
		buf  []byte
	}{
		{name: "nil buffer", buf: nil},
		{name: "empty buffer", buf: []byte{}},
		{name: "short buffer", buf: short},
		{name: "oversized buffer", buf: oversized},
		{name: "version zero", buf: wrongVerZero},
		{name: "version two", buf: wrongVerTwo},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeInputFrame(tc.buf); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
