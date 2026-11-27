package protocol

import (
	"encoding/binary"
	"fmt"
)

func clampTouchCoord(v, max uint16) uint16 {
	if v > max {
		return max
	}
	return v
}

// EncodeInputFrame encodes a canonical ControllerState into the 42-byte little-endian binary frame.
func EncodeInputFrame(state ControllerState) [InputFrameSize]byte {
	var buf [InputFrameSize]byte

	var flags uint8
	if state.Touches[0].Active || state.Touches[1].Active {
		flags |= FlagHasTouch
	}
	if state.HasIMU {
		flags |= FlagHasIMU
	}

	buf[0] = InputFrameVersion
	buf[1] = flags
	binary.LittleEndian.PutUint16(buf[2:4], state.Seq)
	binary.LittleEndian.PutUint32(buf[4:8], state.Buttons)

	binary.LittleEndian.PutUint16(buf[8:10], uint16(state.LX))
	binary.LittleEndian.PutUint16(buf[10:12], uint16(state.LY))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(state.RX))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(state.RY))

	buf[16] = state.L2
	buf[17] = state.R2

	encodeTouchPoint(buf[18:24], state.Touches[0])
	encodeTouchPoint(buf[24:30], state.Touches[1])

	binary.LittleEndian.PutUint16(buf[30:32], uint16(state.GyroX))
	binary.LittleEndian.PutUint16(buf[32:34], uint16(state.GyroY))
	binary.LittleEndian.PutUint16(buf[34:36], uint16(state.GyroZ))

	binary.LittleEndian.PutUint16(buf[36:38], uint16(state.AccelX))
	binary.LittleEndian.PutUint16(buf[38:40], uint16(state.AccelY))
	binary.LittleEndian.PutUint16(buf[40:42], uint16(state.AccelZ))

	return buf
}

func encodeTouchPoint(dst []byte, tp TouchPoint) {
	dst[0] = tp.ID
	if tp.Active {
		dst[1] = 1
	} else {
		dst[1] = 0
	}
	binary.LittleEndian.PutUint16(dst[2:4], clampTouchCoord(tp.X, TouchpadWidth))
	binary.LittleEndian.PutUint16(dst[4:6], clampTouchCoord(tp.Y, TouchpadHeight))
}

// DecodeInputFrame decodes a 42-byte little-endian binary frame into a ControllerState.
func DecodeInputFrame(buf []byte) (ControllerState, error) {
	if len(buf) != InputFrameSize {
		return ControllerState{}, fmt.Errorf("invalid input frame length: got %d, want %d", len(buf), InputFrameSize)
	}
	if buf[0] != InputFrameVersion {
		return ControllerState{}, fmt.Errorf("unsupported input frame version: got %d, want %d", buf[0], InputFrameVersion)
	}

	flags := buf[1]
	state := ControllerState{
		Seq:     binary.LittleEndian.Uint16(buf[2:4]),
		Buttons: binary.LittleEndian.Uint32(buf[4:8]),
		LX:      int16(binary.LittleEndian.Uint16(buf[8:10])),
		LY:      int16(binary.LittleEndian.Uint16(buf[10:12])),
		RX:      int16(binary.LittleEndian.Uint16(buf[12:14])),
		RY:      int16(binary.LittleEndian.Uint16(buf[14:16])),
		L2:      buf[16],
		R2:      buf[17],
		Touches: [2]TouchPoint{
			decodeTouchPoint(buf[18:24]),
			decodeTouchPoint(buf[24:30]),
		},
		HasIMU: (flags & FlagHasIMU) != 0,
		GyroX:  int16(binary.LittleEndian.Uint16(buf[30:32])),
		GyroY:  int16(binary.LittleEndian.Uint16(buf[32:34])),
		GyroZ:  int16(binary.LittleEndian.Uint16(buf[34:36])),
		AccelX: int16(binary.LittleEndian.Uint16(buf[36:38])),
		AccelY: int16(binary.LittleEndian.Uint16(buf[38:40])),
		AccelZ: int16(binary.LittleEndian.Uint16(buf[40:42])),
	}

	return state, nil
}

func decodeTouchPoint(src []byte) TouchPoint {
	return TouchPoint{
		ID:     src[0],
		Active: src[1] != 0,
		X:      clampTouchCoord(binary.LittleEndian.Uint16(src[2:4]), TouchpadWidth),
		Y:      clampTouchCoord(binary.LittleEndian.Uint16(src[4:6]), TouchpadHeight),
	}
}
