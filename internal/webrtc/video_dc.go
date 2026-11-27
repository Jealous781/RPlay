package webrtc

import "encoding/binary"

const (
	videoChunkMagic      uint8 = 0x52 // 'R'
	videoChunkHeaderSize       = 12
	videoChunkMaxPayload       = 16384 // Fits well within browser/Pion SCTP DataChannel limits
	videoDCMaxBuffered         = 1 << 20
	videoFlagKeyframe    uint8 = 1 << 0
	videoFlagHDR         uint8 = 1 << 1
)

// buildVideoChunks fragments an Annex-B video frame into <=16 KiB binary packets
// with a 12-byte little-endian framing header for the `"video"` DataChannel:
//
//	[0]     magic (0x52)
//	[1]     flags (bit 0 = keyframe, bit 1 = HDR10)
//	[2..3]  frameID (uint16 LE)
//	[4..5]  chunkIndex (uint16 LE)
//	[6..7]  chunkCount (uint16 LE)
//	[8..11] timestampMs (uint32 LE)
func buildVideoChunks(frame []byte, frameID uint16, timestampMs uint32, isKeyframe, hdr bool, maxPayload int) [][]byte {
	if len(frame) == 0 {
		return nil
	}
	if maxPayload <= 0 {
		maxPayload = videoChunkMaxPayload
	}

	var flags uint8
	if isKeyframe {
		flags |= videoFlagKeyframe
	}
	if hdr {
		flags |= videoFlagHDR
	}

	chunkCount := (len(frame) + maxPayload - 1) / maxPayload
	if chunkCount > 0xFFFF {
		return nil
	}

	chunks := make([][]byte, 0, chunkCount)
	for i := 0; i < chunkCount; i++ {
		start := i * maxPayload
		end := start + maxPayload
		if end > len(frame) {
			end = len(frame)
		}
		payload := frame[start:end]

		pkt := make([]byte, videoChunkHeaderSize+len(payload))
		pkt[0] = videoChunkMagic
		pkt[1] = flags
		binary.LittleEndian.PutUint16(pkt[2:4], frameID)
		binary.LittleEndian.PutUint16(pkt[4:6], uint16(i))
		binary.LittleEndian.PutUint16(pkt[6:8], uint16(chunkCount))
		binary.LittleEndian.PutUint32(pkt[8:12], timestampMs)
		copy(pkt[videoChunkHeaderSize:], payload)
		chunks = append(chunks, pkt)
	}
	return chunks
}
