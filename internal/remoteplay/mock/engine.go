package mock

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

const (
	mockVideoFPS       = 30
	mockAudioInterval  = 20 * time.Millisecond
	mockRumbleThrottle = 300 * time.Millisecond
	mockWidthMBs       = 4 // 64 px
	mockHeightMBs      = 4 // 64 px
	mockTotalMBs       = mockWidthMBs * mockHeightMBs
)

var silentOpusFrame = []byte{0xf8, 0xff, 0xfe}

type engine struct{}

// NewEngine returns a deterministic mock Remote Play engine for development and testing.
func NewEngine() remoteplay.Engine {
	return &engine{}
}

func (e *engine) Name() string {
	return "mock"
}

func (e *engine) Discover(ctx context.Context, _ time.Duration) ([]protocol.DiscoveredConsole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return []protocol.DiscoveredConsole{
		{
			Name:      "Living Room PS5 [Mock]",
			Host:      "192.168.1.50",
			Type:      protocol.ConsolePS5,
			HostID:    "MOCK-PS5-0001",
			SystemVer: "09.60.00",
			Status:    protocol.StatusReady,
		},
	}, nil
}

func (e *engine) Wakeup(ctx context.Context, _ string, _ []byte, _ protocol.ConsoleType) error {
	return ctx.Err()
}

func (e *engine) Register(ctx context.Context, req protocol.RegisterRequest) (*protocol.RegisteredCredentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := req.Name
	if name == "" {
		name = "Living Room PS5 [Mock]"
	}
	consoleType := req.Type
	if consoleType == "" {
		consoleType = protocol.ConsolePS5
	}
	return &protocol.RegisteredCredentials{
		ConsoleName: name,
		HostID:      "MOCK-PS5-0001",
		Type:        consoleType,
		RegistKey:   []byte("mock-regist-key"),
		RPKey:       []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
	}, nil
}

func (e *engine) StartSession(ctx context.Context, cfg remoteplay.SessionConfig, cb remoteplay.SessionCallbacks) (remoteplay.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Settings.Codec), "h265") {
		return nil, errors.New("mock engine synthesizes H.264 only; select H.264 in --mock mode or connect a PS5 for HEVC/HDR")
	}

	s := &session{
		cb:         cb,
		spsNAL:     buildSPSNAL(),
		ppsNAL:     buildPPSNAL(),
		stopCh:     make(chan struct{}),
		keyframeCh: make(chan struct{}, 1),
	}

	s.wg.Add(2)
	go s.runVideoLoop()
	go s.runAudioLoop()

	if s.cb.OnEvent != nil {
		s.cb.OnEvent("streaming", "mock session active")
	}

	return s, nil
}

type session struct {
	cb         remoteplay.SessionCallbacks
	spsNAL     []byte
	ppsNAL     []byte
	stopCh     chan struct{}
	keyframeCh chan struct{}
	stopOnce   sync.Once
	endOnce    sync.Once
	wg         sync.WaitGroup

	mu         sync.Mutex
	lastState  protocol.ControllerState
	lastRumble time.Time
}

func (s *session) SetControllerState(state protocol.ControllerState) {
	var emitRumble bool

	s.mu.Lock()
	s.lastState = state
	if state.L2 > 200 && state.R2 > 200 {
		now := time.Now()
		if s.lastRumble.IsZero() || now.Sub(s.lastRumble) >= mockRumbleThrottle {
			s.lastRumble = now
			emitRumble = true
		}
	}
	s.mu.Unlock()

	if emitRumble && s.cb.OnRumble != nil {
		select {
		case <-s.stopCh:
			return
		default:
			s.cb.OnRumble(180, 120)
		}
	}
}

func (s *session) SetMicMuted(_ bool) error {
	return nil
}

func (s *session) SendMicPCM(_ []byte) error {
	return nil
}

func (s *session) RequestKeyframe() {
	select {
	case <-s.stopCh:
		return
	default:
	}
	select {
	case s.keyframeCh <- struct{}{}:
	default:
	}
}

func (s *session) SendSleep() error {
	s.shutdown("ended", "console entered sleep")
	return nil
}

func (s *session) Stop() error {
	s.shutdown("ended", "session stopped")
	return nil
}

func (s *session) shutdown(state, reason string) {
	s.stopOnce.Do(func() {
		close(s.stopCh)
	})
	s.wg.Wait()
	s.endOnce.Do(func() {
		if s.cb.OnEvent != nil {
			s.cb.OnEvent(state, reason)
		}
	})
}

func (s *session) runVideoLoop() {
	defer s.wg.Done()

	var idrSeq uint32
	var frameSinceIDR uint32

	emitIDR := func() {
		select {
		case <-s.stopCh:
			return
		default:
		}
		if s.cb.OnVideoSample != nil {
			idrNAL := buildIDRSliceNAL(idrSeq)
			sample := make([]byte, 0, len(s.spsNAL)+len(s.ppsNAL)+len(idrNAL))
			sample = append(sample, s.spsNAL...)
			sample = append(sample, s.ppsNAL...)
			sample = append(sample, idrNAL...)
			s.cb.OnVideoSample(sample, true)
		}
		idrSeq++
		frameSinceIDR = 0
	}

	emitPSkip := func() {
		select {
		case <-s.stopCh:
			return
		default:
		}
		frameSinceIDR++
		if frameSinceIDR >= mockVideoFPS {
			emitIDR()
			return
		}
		if s.cb.OnVideoSample != nil {
			sample := buildPSkipSliceNAL(frameSinceIDR)
			s.cb.OnVideoSample(sample, false)
		}
	}

	// Emit an initial keyframe immediately so the receiver initializes SPS/PPS right away.
	emitIDR()

	ticker := time.NewTicker(time.Second / mockVideoFPS)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-s.keyframeCh:
			emitIDR()
		case <-ticker.C:
			select {
			case <-s.keyframeCh:
				emitIDR()
			default:
				emitPSkip()
			}
		}
	}
}

func (s *session) runAudioLoop() {
	defer s.wg.Done()

	ticker := time.NewTicker(mockAudioInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			select {
			case <-s.stopCh:
				return
			default:
			}
			if s.cb.OnAudioOpus != nil {
				pkt := make([]byte, len(silentOpusFrame))
				copy(pkt, silentOpusFrame)
				s.cb.OnAudioOpus(pkt, 2, 48000)
			}
		}
	}
}

// H.264 Constrained Baseline Level 3.0 64x64 RBSP / Annex-B generator.

type bitWriter struct {
	buf  []byte
	curr byte
	bits uint8
}

func (w *bitWriter) writeBit(b uint32) {
	if b&1 != 0 {
		w.curr |= 1 << (7 - w.bits)
	}
	w.bits++
	if w.bits == 8 {
		w.buf = append(w.buf, w.curr)
		w.curr = 0
		w.bits = 0
	}
}

func (w *bitWriter) writeBits(val uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		w.writeBit((val >> uint(i)) & 1)
	}
}

func (w *bitWriter) writeUE(val uint32) {
	codeNum := val + 1
	numBits := 0
	for tmp := codeNum; tmp > 0; tmp >>= 1 {
		numBits++
	}
	w.writeBits(0, numBits-1)
	w.writeBits(codeNum, numBits)
}

func (w *bitWriter) writeSE(val int32) {
	var codeNum uint32
	if val <= 0 {
		codeNum = uint32(-2 * val)
	} else {
		codeNum = uint32(2*val - 1)
	}
	w.writeUE(codeNum)
}

func (w *bitWriter) byteAlignZero() {
	if w.bits > 0 {
		w.writeBits(0, int(8-w.bits))
	}
}

func (w *bitWriter) writeRawByte(b byte) {
	w.byteAlignZero()
	w.buf = append(w.buf, b)
}

func (w *bitWriter) writeTrailingBits() {
	w.writeBit(1)
	w.byteAlignZero()
}

func wrapAnnexBNAL(nalHeader byte, rbsp []byte) []byte {
	out := make([]byte, 0, 5+len(rbsp)+8)
	out = append(out, 0x00, 0x00, 0x00, 0x01, nalHeader)

	zeroCount := 0
	for _, b := range rbsp {
		if zeroCount == 2 && b <= 0x03 {
			out = append(out, 0x03)
			zeroCount = 0
		}
		out = append(out, b)
		if b == 0x00 {
			zeroCount++
		} else {
			zeroCount = 0
		}
	}
	return out
}

func buildSPSNAL() []byte {
	var w bitWriter
	w.writeBits(66, 8)                      // profile_idc: Baseline
	w.writeBits(0xC0, 8)                    // constraint_set0_flag=1, constraint_set1_flag=1 (Constrained Baseline)
	w.writeBits(30, 8)                      // level_idc: 3.0
	w.writeUE(0)                            // seq_parameter_set_id
	w.writeUE(2)                            // log2_max_frame_num_minus4 -> 6-bit frame_num
	w.writeUE(0)                            // pic_order_cnt_type
	w.writeUE(2)                            // log2_max_pic_order_cnt_lsb_minus4 -> 6-bit pic_order_cnt_lsb
	w.writeUE(1)                            // max_num_ref_frames
	w.writeBit(0)                           // gaps_in_frame_num_value_allowed_flag
	w.writeUE(uint32(mockWidthMBs - 1))     // pic_width_in_mbs_minus1 = 3 (64 px)
	w.writeUE(uint32(mockHeightMBs - 1))    // pic_height_in_map_units_minus1 = 3 (64 px)
	w.writeBit(1)                           // frame_mbs_only_flag
	w.writeBit(0)                           // direct_8x8_inference_flag
	w.writeBit(0)                           // frame_cropping_flag
	w.writeBit(0)                           // vui_parameters_present_flag
	w.writeTrailingBits()
	return wrapAnnexBNAL(0x67, w.buf)
}

func buildPPSNAL() []byte {
	var w bitWriter
	w.writeUE(0)     // pic_parameter_set_id
	w.writeUE(0)     // seq_parameter_set_id
	w.writeBit(0)    // entropy_coding_mode_flag (CAVLC)
	w.writeBit(0)    // bottom_field_pic_order_in_frame_present_flag
	w.writeUE(0)     // num_slice_groups_minus1
	w.writeUE(0)     // num_ref_idx_l0_default_active_minus1
	w.writeUE(0)     // num_ref_idx_l1_default_active_minus1
	w.writeBit(0)    // weighted_pred_flag
	w.writeBits(0, 2) // weighted_bipred_idc
	w.writeSE(0)     // pic_init_qp_minus26
	w.writeSE(0)     // pic_init_qs_minus26
	w.writeSE(0)     // chroma_qp_index_offset
	w.writeBit(0)    // deblocking_filter_control_present_flag
	w.writeBit(0)    // constrained_intra_pred_flag
	w.writeBit(0)    // redundant_pic_cnt_present_flag
	w.writeTrailingBits()
	return wrapAnnexBNAL(0x68, w.buf)
}

func buildIDRSliceNAL(idrSeq uint32) []byte {
	var w bitWriter
	w.writeUE(0)                 // first_mb_in_slice
	w.writeUE(7)                 // slice_type: I (all macroblocks in slice are I)
	w.writeUE(0)                 // pic_parameter_set_id
	w.writeBits(0, 6)            // frame_num (6 bits)
	w.writeUE(idrSeq & 0xFFFF)   // idr_pic_id
	w.writeBits(0, 6)            // pic_order_cnt_lsb (6 bits)
	w.writeBit(0)                // no_output_of_prior_pics_flag
	w.writeBit(0)                // long_term_reference_flag
	w.writeSE(0)                 // slice_qp_delta

	lumaBase := byte(0x28 + ((idrSeq * 17) % 0x90))
	cbVal := byte(0x70 + ((idrSeq * 7) % 0x30))
	crVal := byte(0x90 - ((idrSeq * 7) % 0x30))

	for mb := 0; mb < mockTotalMBs; mb++ {
		w.writeUE(25) // mb_type = I_PCM
		w.byteAlignZero()

		mbLuma := byte(int(lumaBase) + (mb%4)*8)
		for i := 0; i < 256; i++ {
			w.writeRawByte(mbLuma)
		}
		for i := 0; i < 64; i++ {
			w.writeRawByte(cbVal)
		}
		for i := 0; i < 64; i++ {
			w.writeRawByte(crVal)
		}
	}

	w.writeTrailingBits()
	return wrapAnnexBNAL(0x65, w.buf)
}

func buildPSkipSliceNAL(frameSinceIDR uint32) []byte {
	var w bitWriter
	w.writeUE(0)                           // first_mb_in_slice
	w.writeUE(5)                           // slice_type: P (all macroblocks in slice are P)
	w.writeUE(0)                           // pic_parameter_set_id
	w.writeBits(1, 6)                      // frame_num = 1 (prior ref was IDR frame_num=0; this slice is non-ref)
	w.writeBits((frameSinceIDR*2)&0x3F, 6) // pic_order_cnt_lsb (6 bits)
	w.writeBit(0)                          // num_ref_idx_active_override_flag
	w.writeBit(0)                          // ref_pic_list_modification_flag_l0
	w.writeSE(0)                           // slice_qp_delta
	w.writeUE(mockTotalMBs)                // mb_skip_run = 16 (skip all macroblocks)
	w.writeTrailingBits()
	return wrapAnnexBNAL(0x01, w.buf) // nal_ref_idc=0, nal_unit_type=1
}
