package webrtc

import "sync"

// H265Processor parses Annex-B HEVC/H.265 frames, caches the latest VPS (32),
// SPS (33), and PPS (34) NAL units, and ensures every IRAP keyframe (NAL types
// 16..21) has VPS, SPS, and PPS prepended with 4-byte start codes so WebCodecs
// VideoDecoder can synchronize cleanly without an external HVCC extradata box.
type H265Processor struct {
	mu  sync.Mutex
	vps []byte
	sps []byte
	pps []byte
}

// ProcessFrame normalizes Annex-B start codes to 4 bytes, updates cached
// VPS/SPS/PPS parameter sets, and injects missing parameter sets before the
// first IRAP slice in a keyframe.
func (p *H265Processor) ProcessFrame(annexB []byte) (out []byte, isKeyframe bool) {
	nals, allStartCodes4 := parseAnnexBNALs(annexB)
	if len(nals) == 0 {
		return nil, false
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	needsWork := !allStartCodes4
	probeKeyframe := false
	probeVPS := false
	probeSPS := false
	probePPS := false

	for _, nal := range nals {
		if len(nal) < 2 {
			continue
		}
		switch hevcNALType(nal) {
		case 32: // VPS
			p.vps = withStartCode4(nal)
			if !probeKeyframe {
				probeVPS = true
			}
		case 33: // SPS
			p.sps = withStartCode4(nal)
			if !probeKeyframe {
				probeSPS = true
			}
		case 34: // PPS
			p.pps = withStartCode4(nal)
			if !probeKeyframe {
				probePPS = true
			}
		default:
			if isHEVCIRAP(hevcNALType(nal)) {
				probeKeyframe = true
				if !needsWork &&
					((!probeVPS && len(p.vps) > 0) ||
						(!probeSPS && len(p.sps) > 0) ||
						(!probePPS && len(p.pps) > 0)) {
					needsWork = true
				}
			}
		}
	}

	if !needsWork {
		return annexB, probeKeyframe
	}

	out = make([]byte, 0, len(annexB)+len(p.vps)+len(p.sps)+len(p.pps)+16)
	seenVPSBeforeIRAP := false
	seenSPSBeforeIRAP := false
	seenPPSBeforeIRAP := false
	injectedParams := false

	for _, nal := range nals {
		if len(nal) >= 2 {
			switch nt := hevcNALType(nal); {
			case nt == 32:
				if !isKeyframe {
					seenVPSBeforeIRAP = true
				}
			case nt == 33:
				if !isKeyframe {
					seenSPSBeforeIRAP = true
				}
			case nt == 34:
				if !isKeyframe {
					seenPPSBeforeIRAP = true
				}
			case isHEVCIRAP(nt):
				isKeyframe = true
				if !injectedParams {
					if !seenVPSBeforeIRAP && len(p.vps) > 0 {
						out = append(out, p.vps...)
						seenVPSBeforeIRAP = true
					}
					if !seenSPSBeforeIRAP && len(p.sps) > 0 {
						out = append(out, p.sps...)
						seenSPSBeforeIRAP = true
					}
					if !seenPPSBeforeIRAP && len(p.pps) > 0 {
						out = append(out, p.pps...)
						seenPPSBeforeIRAP = true
					}
					injectedParams = true
				}
			}
		}

		out = append(out, annexBStartCode4...)
		out = append(out, nal...)
	}

	return out, isKeyframe
}

// Reset clears cached VPS, SPS, and PPS parameter sets.
func (p *H265Processor) Reset() {
	p.mu.Lock()
	p.vps = nil
	p.sps = nil
	p.pps = nil
	p.mu.Unlock()
}

func hevcNALType(nal []byte) uint8 {
	return (nal[0] >> 1) & 0x3F
}

func isHEVCIRAP(nalType uint8) bool {
	return nalType >= 16 && nalType <= 21
}
