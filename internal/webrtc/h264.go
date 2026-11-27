package webrtc

import "sync"

var annexBStartCode4 = []byte{0x00, 0x00, 0x00, 0x01}

// H264Processor parses Annex-B H.264 frames, caches the latest SPS (NAL type 7)
// and PPS (NAL type 8), and ensures every IDR keyframe (NAL type 5) has SPS and
// PPS prepended with 4-byte start codes so hardware decoders (e.g. iOS Safari)
// never black-screen after missed parameter sets or stream reattachment.
type H264Processor struct {
	mu  sync.Mutex
	sps []byte
	pps []byte
}

// ProcessFrame normalizes Annex-B NAL start codes to 4 bytes, updates cached
// SPS/PPS parameter sets, and injects missing SPS/PPS immediately before the
// first IDR NAL unit in a keyframe.
func (p *H264Processor) ProcessFrame(annexB []byte) (out []byte, isKeyframe bool) {
	nals, allStartCodes4 := parseAnnexBNALs(annexB)
	if len(nals) == 0 {
		return nil, false
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// Probe pass: refresh the SPS/PPS cache and decide whether the frame needs
	// re-encoding (a 3-byte start code, or parameter injection before an IDR).
	needsWork := !allStartCodes4
	probeKeyframe := false
	probeSPS := false
	probePPS := false

	for _, nal := range nals {
		switch nal[0] & 0x1F {
		case 7: // SPS
			p.sps = withStartCode4(nal)
			if !probeKeyframe {
				probeSPS = true
			}
		case 8: // PPS
			p.pps = withStartCode4(nal)
			if !probeKeyframe {
				probePPS = true
			}
		case 5: // IDR slice
			probeKeyframe = true
			if !needsWork &&
				((!probeSPS && len(p.sps) > 0) || (!probePPS && len(p.pps) > 0)) {
				needsWork = true
			}
		}
	}

	// Fast path: already 4-byte start-coded with no injection needed, so the
	// re-encode would be byte-identical. Return the input as-is (no second copy).
	if !needsWork {
		return annexB, probeKeyframe
	}

	out = make([]byte, 0, len(annexB)+len(p.sps)+len(p.pps)+16)
	seenSPSBeforeIDR := false
	seenPPSBeforeIDR := false
	injectedParams := false

	for _, nal := range nals {
		switch nal[0] & 0x1F {
		case 7: // SPS
			if !isKeyframe {
				seenSPSBeforeIDR = true
			}
		case 8: // PPS
			if !isKeyframe {
				seenPPSBeforeIDR = true
			}
		case 5: // IDR slice
			isKeyframe = true
			if !injectedParams {
				if !seenSPSBeforeIDR && len(p.sps) > 0 {
					out = append(out, p.sps...)
					seenSPSBeforeIDR = true
				}
				if !seenPPSBeforeIDR && len(p.pps) > 0 {
					out = append(out, p.pps...)
					seenPPSBeforeIDR = true
				}
				injectedParams = true
			}
		}

		out = append(out, annexBStartCode4...)
		out = append(out, nal...)
	}

	return out, isKeyframe
}

// Reset clears cached SPS and PPS parameter sets.
func (p *H264Processor) Reset() {
	p.mu.Lock()
	p.sps = nil
	p.pps = nil
	p.mu.Unlock()
}

func withStartCode4(nal []byte) []byte {
	buf := make([]byte, 4+len(nal))
	copy(buf, annexBStartCode4)
	copy(buf[4:], nal)
	return buf
}

// parseAnnexBNALs splits an Annex-B byte stream into raw NAL unit payloads
// delimited by 4-byte (00 00 00 01) or 3-byte (00 00 01) start codes. The
// returned bool reports whether every start code is already 4 bytes.
func parseAnnexBNALs(data []byte) (nals [][]byte, allStartCodes4 bool) {
	allStartCodes4 = true
	idx, scLen := findStartCode(data, 0)
	for idx >= 0 {
		if scLen == 3 {
			allStartCodes4 = false
		}
		payloadStart := idx + scLen
		nextIdx, nextSCLen := findStartCode(data, payloadStart)
		payloadEnd := len(data)
		if nextIdx >= 0 {
			payloadEnd = nextIdx
		}
		if payloadStart < payloadEnd {
			nals = append(nals, data[payloadStart:payloadEnd])
		}
		idx, scLen = nextIdx, nextSCLen
	}
	return nals, allStartCodes4
}

// findStartCode locates the next 4-byte or 3-byte Annex-B start code at or
// after offset from. Checking 4-byte before 3-byte prevents the leading 0x00
// of a 4-byte start code from being absorbed into the preceding NAL payload.
func findStartCode(data []byte, from int) (idx int, scLen int) {
	n := len(data)
	for i := from; i+2 < n; i++ {
		if data[i] == 0x00 && data[i+1] == 0x00 {
			if i+3 < n && data[i+2] == 0x00 && data[i+3] == 0x01 {
				return i, 4
			}
			if data[i+2] == 0x01 {
				return i, 3
			}
		}
	}
	return -1, 0
}
