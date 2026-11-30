package webrtc

import (
	"math"
	"sync"
)

const (
	congestionLossThreshold = 0.015
	congestionBurstFloor    = 0.04
	congestionMinReport     = 0.02
	congestionMaxReport     = 0.20
	congestionDecayFactor   = 0.65
	congestionZeroCutoff    = 0.005
)

// clientCongestionEstimator converts WebRTC server -> browser feedback (RTCP
// ReceiverReports, REMB estimates, and HEVC DataChannel buffer drops) into a
// smoothed packet-loss signal (0..0.20) for PS5 adaptive resize sessions.
type clientCongestionEstimator struct {
	mu              sync.Mutex
	enabled         bool
	rtcpLoss        float64
	rembBps         float64
	dcSent          uint64
	dcDropped       uint64
	dcMaxBuffered   uint64
	currentLoss     float64
	lastReported    float64
	congestedStreak int
}

func newClientCongestionEstimator(enabled bool) *clientCongestionEstimator {
	return &clientCongestionEstimator{enabled: enabled}
}

func (e *clientCongestionEstimator) ObserveRTCPLoss(fractionLost uint8) {
	if e == nil || !e.enabled {
		return
	}
	loss := float64(fractionLost) / 256.0
	e.mu.Lock()
	if loss > e.rtcpLoss {
		e.rtcpLoss = loss
	}
	e.mu.Unlock()
}

func (e *clientCongestionEstimator) ObserveREMB(bitrateBps float32) {
	if e == nil || !e.enabled || bitrateBps <= 0 {
		return
	}
	e.mu.Lock()
	if e.rembBps == 0 || float64(bitrateBps) < e.rembBps {
		e.rembBps = float64(bitrateBps)
	}
	e.mu.Unlock()
}

func (e *clientCongestionEstimator) ObserveDCFrame(sent bool, buffered uint64) {
	if e == nil || !e.enabled {
		return
	}
	e.mu.Lock()
	if sent {
		e.dcSent++
	} else {
		e.dcDropped++
	}
	if buffered > e.dcMaxBuffered {
		e.dcMaxBuffered = buffered
	}
	e.mu.Unlock()
}

func (e *clientCongestionEstimator) ResetWindow() {
	if e == nil || !e.enabled {
		return
	}
	e.mu.Lock()
	e.rtcpLoss = 0
	e.rembBps = 0
	e.dcSent = 0
	e.dcDropped = 0
	e.dcMaxBuffered = 0
	e.congestedStreak = 0
	e.currentLoss = 0
	e.mu.Unlock()
}

// Step evaluates the last interval's downstream signals against the console's
// current video bitrate and reports whether the smoothed congestion changed.
func (e *clientCongestionEstimator) Step(consoleBitrateMbps float64) (loss float64, changed bool) {
	if e == nil || !e.enabled {
		return 0, false
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	instant := e.rtcpLoss

	totalDC := e.dcSent + e.dcDropped
	if totalDC > 0 && e.dcDropped > 0 {
		dropRate := float64(e.dcDropped) / float64(totalDC)
		if dropRate > instant {
			instant = dropRate
		}
	} else if e.dcMaxBuffered > videoDCMaxBuffered/2 && instant < congestionMinReport {
		instant = congestionMinReport
	}

	if e.rembBps > 0 && consoleBitrateMbps > 1.0 {
		consoleBps := consoleBitrateMbps * 1e6
		if e.rembBps < consoleBps*0.80 {
			deficit := (consoleBps - e.rembBps) / consoleBps
			mapped := 0.02 + deficit*0.14
			if mapped > instant {
				instant = mapped
			}
		}
	}

	e.rtcpLoss = 0
	e.rembBps = 0
	e.dcSent = 0
	e.dcDropped = 0
	e.dcMaxBuffered = 0

	if instant >= congestionLossThreshold {
		e.congestedStreak++
		if e.congestedStreak >= 2 || instant >= congestionBurstFloor {
			target := instant
			if target < congestionMinReport {
				target = congestionMinReport
			}
			if target > congestionMaxReport {
				target = congestionMaxReport
			}
			if e.currentLoss == 0 {
				e.currentLoss = target
			} else {
				e.currentLoss = e.currentLoss*0.5 + target*0.5
			}
			if e.currentLoss < congestionMinReport {
				e.currentLoss = congestionMinReport
			}
		}
	} else {
		e.congestedStreak = 0
		if e.currentLoss > 0 {
			e.currentLoss *= congestionDecayFactor
			if e.currentLoss < congestionZeroCutoff {
				e.currentLoss = 0
			}
		}
	}

	changed = math.Abs(e.currentLoss-e.lastReported) >= 0.002 ||
		(e.currentLoss == 0 && e.lastReported != 0)
	if changed {
		e.lastReported = e.currentLoss
	}
	return e.currentLoss, changed
}
