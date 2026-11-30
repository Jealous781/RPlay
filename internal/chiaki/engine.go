//go:build chiaki

package chiaki

/*
#cgo CFLAGS: -I${SRCDIR}/../../build/chiaki-src/lib/include -I${SRCDIR}/../../third_party/chiaki-ng/lib/include -I${SRCDIR}/../../build/chiaki/lib/include
#cgo LDFLAGS: -L${SRCDIR}/../../build/chiaki/stage-lib -Wl,--start-group -lchiaki -lcurl -ljerasure -lgf_complete -lprotobuf-nanopb -Wl,--end-group -lopus -ljson-c -lminiupnpc -levent -lssl -lcrypto -lz -lm -lpthread
#include "bridge.h"
#include <stdlib.h>
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

var (
	initOnce sync.Once
	initErr  error

	sessionsMu sync.RWMutex
	nextHandle atomic.Uintptr
	sessions   = make(map[uintptr]*session)
)

// Available reports whether the binary was compiled with libchiaki CGo support.
func Available() bool {
	return true
}

// SetLogLevel selects how much libchiaki prints (see LogLevels). It applies to
// sessions, discovery and pairing started afterwards.
func SetLogLevel(level string) error {
	mask, err := ParseLogLevel(level)
	if err != nil {
		return err
	}
	C.rplay_set_log_mask(C.int(mask))
	return nil
}

// NewEngine initializes libchiaki global state and returns the real libchiaki remoteplay.Engine.
func NewEngine() (remoteplay.Engine, error) {
	initOnce.Do(func() {
		if code := C.rplay_chiaki_global_init(); code != C.CHIAKI_ERR_SUCCESS {
			initErr = chiakiError("chiaki_lib_init", code)
		}
	})
	if initErr != nil {
		return nil, initErr
	}
	return &engine{}, nil
}

type engine struct{}

func (e *engine) Name() string {
	return "chiaki-ng"
}

func (e *engine) Discover(ctx context.Context, timeout time.Duration, hosts ...string) ([]protocol.DiscoveredConsole, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	// Hosts are handed to C as one comma-separated string; anything that could
	// not be a host name or address is dropped rather than passed through.
	var extra []string
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h != "" && !strings.ContainsAny(h, ", \t\r\n\x00") {
			extra = append(extra, h)
		}
	}
	var cExtraHosts *C.char
	if len(extra) > 0 {
		cExtraHosts = C.CString(strings.Join(extra, ","))
		defer C.free(unsafe.Pointer(cExtraHosts))
	}

	var cErr C.ChiakiErrorCode
	d := C.rplay_discovery_start(cExtraHosts, &cErr)
	if d == nil {
		return nil, chiakiError("discovery start", cErr)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	var canceled error
	select {
	case <-timer.C:
	case <-ctx.Done():
		canceled = ctx.Err()
	}

	var cHosts *C.RPlayDiscoveredHost
	var count C.size_t
	C.rplay_discovery_finish(d, &cHosts, &count)
	defer C.rplay_discovery_free_hosts(cHosts, count)

	if canceled != nil {
		return nil, canceled
	}

	n := int(count)
	if n == 0 || cHosts == nil {
		return nil, nil
	}

	slice := unsafe.Slice(cHosts, n)
	out := make([]protocol.DiscoveredConsole, 0, n)
	for i := range slice {
		h := &slice[i]
		consoleType := protocol.ConsolePS4
		if bool(h.is_ps5) {
			consoleType = protocol.ConsolePS5
		}
		status := protocol.StatusUnknown
		switch h.state {
		case 1:
			status = protocol.StatusReady
		case 2:
			status = protocol.StatusStandby
		}
		name := C.GoString(h.host_name)
		hostAddr := C.GoString(h.host_addr)
		if name == "" {
			name = hostAddr
		}
		out = append(out, protocol.DiscoveredConsole{
			Name:      name,
			Host:      hostAddr,
			Type:      consoleType,
			HostID:    C.GoString(h.host_id),
			SystemVer: C.GoString(h.system_version),
			Status:    status,
		})
	}
	return out, nil
}

func (e *engine) Wakeup(ctx context.Context, host string, registKey []byte, consoleType protocol.ConsoleType) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return errors.New("wakeup host is required")
	}

	// Chiaki stores rp_regist_key as ASCII hex characters zero-padded to 16 bytes;
	// wakeup sends the parsed 64-bit credential integer.
	trimmed := bytes.TrimRight(registKey, "\x00")
	if idx := bytes.IndexByte(trimmed, 0); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	keyStr := strings.TrimSpace(string(trimmed))
	if keyStr == "" {
		return errors.New("registKey is empty")
	}
	cred, err := strconv.ParseUint(keyStr, 16, 64)
	if err != nil {
		return fmt.Errorf("invalid registKey for wakeup: %w", err)
	}

	cHost := C.CString(host)
	defer C.free(unsafe.Pointer(cHost))

	code := C.rplay_wakeup(cHost, C.uint64_t(cred), C.bool(consoleType == protocol.ConsolePS5))
	if code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("wakeup", code)
	}
	return nil
}

func (e *engine) Register(ctx context.Context, req protocol.RegisterRequest) (*protocol.RegisteredCredentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		return nil, errors.New("registration host is required")
	}

	accountID, err := base64.StdEncoding.DecodeString(strings.TrimSpace(req.PSNAccountID))
	if err != nil {
		return nil, fmt.Errorf("decode psnAccountId: %w", err)
	}
	if len(accountID) != C.CHIAKI_PSN_ACCOUNT_ID_SIZE {
		return nil, fmt.Errorf("psnAccountId must decode to %d bytes, got %d", int(C.CHIAKI_PSN_ACCOUNT_ID_SIZE), len(accountID))
	}

	pinStr := strings.TrimSpace(req.PIN)
	pin64, err := strconv.ParseUint(pinStr, 10, 32)
	if err != nil || pin64 > 99999999 {
		return nil, errors.New("pin must be an 8-digit decimal number")
	}

	target := C.ChiakiTarget(C.CHIAKI_TARGET_PS4_10)
	if req.Type == protocol.ConsolePS5 {
		target = C.ChiakiTarget(C.CHIAKI_TARGET_PS5_1)
	}

	cHost := C.CString(host)
	defer C.free(unsafe.Pointer(cHost))

	var cErr C.ChiakiErrorCode
	r := C.rplay_regist_start(target, cHost, (*C.uint8_t)(unsafe.Pointer(&accountID[0])), C.uint32_t(pin64), &cErr)
	if r == nil {
		return nil, chiakiError("regist start", cErr)
	}
	defer C.rplay_regist_fini(r)

	resCh := make(chan C.RPlayRegistResult, 1)
	go func() {
		var res C.RPlayRegistResult
		C.rplay_regist_wait(r, &res)
		resCh <- res
	}()

	var res C.RPlayRegistResult
	select {
	case res = <-resCh:
	case <-ctx.Done():
		C.rplay_regist_cancel(r)
		<-resCh
		return nil, ctx.Err()
	}

	if res.status == 1 {
		return nil, context.Canceled
	}
	if res.status != 0 {
		return nil, errors.New("console registration failed (check PIN, PSN account ID, and Remote Play pairing mode)")
	}

	macBytes := C.GoBytes(unsafe.Pointer(&res.server_mac[0]), 6)
	hostID := fmt.Sprintf("%02x%02x%02x%02x%02x%02x",
		macBytes[0], macBytes[1], macBytes[2], macBytes[3], macBytes[4], macBytes[5])

	nickRaw := C.GoBytes(unsafe.Pointer(&res.server_nickname[0]), C.int(unsafe.Sizeof(res.server_nickname)))
	if idx := bytes.IndexByte(nickRaw, 0); idx >= 0 {
		nickRaw = nickRaw[:idx]
	}
	consoleName := strings.TrimSpace(string(nickRaw))
	if consoleName == "" {
		consoleName = strings.TrimSpace(req.Name)
	}
	if consoleName == "" {
		consoleName = host
	}

	consoleType := protocol.ConsolePS4
	if bool(res.is_ps5) {
		consoleType = protocol.ConsolePS5
	}

	registKey := C.GoBytes(unsafe.Pointer(&res.rp_regist_key[0]), C.CHIAKI_SESSION_AUTH_SIZE)
	rpKey := C.GoBytes(unsafe.Pointer(&res.rp_key[0]), 0x10)

	return &protocol.RegisteredCredentials{
		ConsoleName: consoleName,
		HostID:      hostID,
		Type:        consoleType,
		RegistKey:   registKey,
		RPKey:       rpKey,
	}, nil
}

func (e *engine) StartSession(ctx context.Context, cfg remoteplay.SessionConfig, cb remoteplay.SessionCallbacks) (remoteplay.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	host := strings.TrimSpace(cfg.Console.Host)
	if host == "" {
		return nil, errors.New("console host is required")
	}

	registKeyBytes, err := hex.DecodeString(strings.TrimSpace(cfg.Console.RegistKey))
	if err != nil || len(registKeyBytes) == 0 || len(registKeyBytes) > C.CHIAKI_SESSION_AUTH_SIZE {
		return nil, errors.New("invalid hex registKey in console record")
	}
	rpKeyBytes, err := hex.DecodeString(strings.TrimSpace(cfg.Console.RPKey))
	if err != nil || len(rpKeyBytes) != 0x10 {
		return nil, errors.New("invalid hex 16-byte rpKey in console record")
	}

	isPS5 := cfg.Console.Type == protocol.ConsolePS5
	resKey := strings.ToLower(strings.TrimSpace(cfg.Settings.Resolution))
	adaptiveRes := isPS5 && resKey == "auto"

	resPreset := C.CHIAKI_VIDEO_RESOLUTION_PRESET_1080p
	switch resKey {
	case "360p":
		resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_360p
	case "540p":
		resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_540p
	case "720p":
		resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_720p
	case "1080p", "":
		resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_1080p
	case "auto":
		if isPS5 {
			// Start with the 1080p ceiling and advertise the full ladder so PS5 can resize on the fly.
			resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_1080p
		} else {
			resPreset = C.CHIAKI_VIDEO_RESOLUTION_PRESET_720p
		}
	}

	fpsPreset := C.CHIAKI_VIDEO_FPS_PRESET_60
	if cfg.Settings.FPS == 30 {
		fpsPreset = C.CHIAKI_VIDEO_FPS_PRESET_30
	}

	codec := C.CHIAKI_CODEC_H264
	if strings.EqualFold(strings.TrimSpace(cfg.Settings.Codec), "h265") {
		if cfg.Settings.HDR {
			codec = C.CHIAKI_CODEC_H265_HDR
		} else {
			codec = C.CHIAKI_CODEC_H265
		}
	}

	handle := registerNewHandle()
	s := &session{
		handle:    handle,
		cb:        cb,
		videoCh:   make(chan videoSample, 8),
		audioCh:   make(chan audioSample, 16),
		rumbleCh:  make(chan rumbleEvent, 16),
		triggerCh: make(chan triggerEffectEvent, 16),
		ledCh:     make(chan ledEvent, 8),
		eventCh:   make(chan sessionEvent, 32),
		pinCh:     make(chan bool, 4),
		keyCh:     make(chan remoteplay.KeyboardEvent, 32),
		doneCh:    make(chan struct{}),
		micMuted:  true,
	}

	sessionsMu.Lock()
	sessions[handle] = s
	sessionsMu.Unlock()

	s.startDispatchers()

	cHost := C.CString(host)
	defer C.free(unsafe.Pointer(cHost))
	cRegistKey := C.CBytes(registKeyBytes)
	defer C.free(cRegistKey)
	cMorning := C.CBytes(rpKeyBytes)
	defer C.free(cMorning)

	var cCfg C.RPlaySessionConfig
	cCfg.ps5 = C.bool(isPS5)
	cCfg.host = cHost
	cCfg.regist_key = (*C.char)(cRegistKey)
	cCfg.regist_key_len = C.size_t(len(registKeyBytes))
	cCfg.morning = (*C.uint8_t)(cMorning)
	cCfg.resolution_preset = C.int(resPreset)
	cCfg.fps_preset = C.int(fpsPreset)
	if cfg.Settings.Bitrate > 0 {
		cCfg.bitrate = C.uint(cfg.Settings.Bitrate)
	} else if adaptiveRes && cfg.InitialBandwidthKbps > 0 {
		// Seed LaunchSpec bwKbpsSent with 85% of the pre-stream probe, clamped to [2000, 15000] kbps.
		bw := (cfg.InitialBandwidthKbps * 85) / 100
		if bw < 2000 {
			bw = 2000
		} else if bw > 15000 {
			bw = 15000
		}
		cCfg.bitrate = C.uint(bw)
	}
	cCfg.codec = C.int(codec)
	cCfg.enable_dualsense = C.bool(isPS5)
	cCfg.enable_keyboard = C.bool(cfg.Settings.Keyboard)
	cCfg.adaptive_resolutions = C.bool(adaptiveRes)

	var cErr C.ChiakiErrorCode
	cSess := C.rplay_session_start(C.uintptr_t(handle), &cCfg, &cErr)
	if cSess == nil {
		unregisterSession(handle)
		close(s.doneCh)
		return nil, chiakiError("session start", cErr)
	}

	s.ctrlMu.Lock()
	s.cSession = cSess
	s.ctrlMu.Unlock()

	if err := ctx.Err(); err != nil {
		_ = s.Stop()
		return nil, err
	}

	return s, nil
}

type videoSample struct {
	nal        []byte
	isKeyframe bool
}

type audioSample struct {
	opus       []byte
	channels   int
	sampleRate int
}

type rumbleEvent struct {
	left  uint8
	right uint8
}

type triggerEffectEvent struct {
	leftMode    uint8
	leftParams  [10]byte
	rightMode   uint8
	rightParams [10]byte
}

type ledEvent struct {
	r uint8
	g uint8
	b uint8
}

type sessionEvent struct {
	state  string
	reason string
}

type session struct {
	handle    uintptr
	cb        remoteplay.SessionCallbacks
	videoCh   chan videoSample
	audioCh   chan audioSample
	rumbleCh  chan rumbleEvent
	triggerCh chan triggerEffectEvent
	ledCh     chan ledEvent
	eventCh   chan sessionEvent
	pinCh     chan bool
	keyCh     chan remoteplay.KeyboardEvent
	doneCh    chan struct{}

	// idrPending is set while a keyframe request for a dropped frame is in flight.
	idrPending atomic.Bool

	ctrlMu   sync.RWMutex
	cSession *C.RPlaySession
	stopped  bool

	// micMu guards the mic toggle state. SetControllerState only holds ctrlMu
	// for reading, and the input DataChannel and dead-man timer call it
	// concurrently, so these fields need their own lock.
	micMu    sync.Mutex
	micMuted bool
	prevMic  bool

	stopOnce sync.Once
}

func (s *session) startDispatchers() {
	go func() {
		for {
			select {
			case <-s.doneCh:
				return
			case v := <-s.videoCh:
				if s.cb.OnVideoSample != nil {
					s.cb.OnVideoSample(v.nal, v.isKeyframe)
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-s.doneCh:
				return
			case a := <-s.audioCh:
				if s.cb.OnAudioOpus != nil {
					s.cb.OnAudioOpus(a.opus, a.channels, a.sampleRate)
				}
			}
		}
	}()

	go func() {
		for {
			select {
			case <-s.doneCh:
				return
			case r := <-s.rumbleCh:
				if s.cb.OnRumble != nil {
					s.cb.OnRumble(r.left, r.right)
				}
			case t := <-s.triggerCh:
				if s.cb.OnTriggerEffects != nil {
					s.cb.OnTriggerEffects(t.leftMode, t.leftParams, t.rightMode, t.rightParams)
				}
			case l := <-s.ledCh:
				if s.cb.OnLED != nil {
					s.cb.OnLED(l.r, l.g, l.b)
				}
			case ev := <-s.eventCh:
				if s.cb.OnEvent != nil {
					s.cb.OnEvent(ev.state, ev.reason)
				}
			case incorrect := <-s.pinCh:
				if s.cb.OnLoginPINRequest != nil {
					s.cb.OnLoginPINRequest(incorrect)
				}
			case ev := <-s.keyCh:
				if s.cb.OnKeyboard != nil {
					s.cb.OnKeyboard(ev)
				}
			}
		}
	}()
}

func (s *session) SetControllerState(state protocol.ControllerState) {
	var cs C.ChiakiControllerState
	C.chiaki_controller_state_set_idle(&cs)

	var buttons uint32
	if state.Buttons&protocol.ButtonCross != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_CROSS)
	}
	if state.Buttons&protocol.ButtonCircle != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_MOON)
	}
	if state.Buttons&protocol.ButtonSquare != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_BOX)
	}
	if state.Buttons&protocol.ButtonTriangle != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_PYRAMID)
	}
	if state.Buttons&protocol.ButtonDpadUp != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_DPAD_UP)
	}
	if state.Buttons&protocol.ButtonDpadDown != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_DPAD_DOWN)
	}
	if state.Buttons&protocol.ButtonDpadLeft != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_DPAD_LEFT)
	}
	if state.Buttons&protocol.ButtonDpadRight != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_DPAD_RIGHT)
	}
	if state.Buttons&protocol.ButtonL1 != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_L1)
	}
	if state.Buttons&protocol.ButtonR1 != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_R1)
	}
	if state.Buttons&protocol.ButtonL3 != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_L3)
	}
	if state.Buttons&protocol.ButtonR3 != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_R3)
	}
	if state.Buttons&protocol.ButtonOptions != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_OPTIONS)
	}
	if state.Buttons&protocol.ButtonShare != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_SHARE)
	}
	if state.Buttons&protocol.ButtonPS != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_PS)
	}
	if state.Buttons&protocol.ButtonTouchpad != 0 {
		buttons |= uint32(C.CHIAKI_CONTROLLER_BUTTON_TOUCHPAD)
	}
	cs.buttons = C.uint32_t(buttons)

	l2 := state.L2
	if state.Buttons&protocol.ButtonL2 != 0 && l2 == 0 {
		l2 = 255
	}
	r2 := state.R2
	if state.Buttons&protocol.ButtonR2 != 0 && r2 == 0 {
		r2 = 255
	}
	cs.l2_state = C.uint8_t(l2)
	cs.r2_state = C.uint8_t(r2)

	cs.left_x = C.int16_t(state.LX)
	cs.left_y = C.int16_t(state.LY)
	cs.right_x = C.int16_t(state.RX)
	cs.right_y = C.int16_t(state.RY)

	for i := 0; i < 2; i++ {
		tp := state.Touches[i]
		if tp.Active {
			x := tp.X
			if x > protocol.TouchpadWidth {
				x = protocol.TouchpadWidth
			}
			y := tp.Y
			if y > protocol.TouchpadHeight {
				y = protocol.TouchpadHeight
			}
			cs.touches[i].id = C.int8_t(tp.ID & 0x7f)
			cs.touches[i].x = C.uint16_t(x)
			cs.touches[i].y = C.uint16_t(y)
		} else {
			cs.touches[i].id = -1
			cs.touches[i].x = 0
			cs.touches[i].y = 0
		}
	}

	if state.HasIMU {
		cs.gyro_x = C.float(clampFloat(float32(state.GyroX)/1024.0, -30.0, 30.0))
		cs.gyro_y = C.float(clampFloat(float32(state.GyroY)/1024.0, -30.0, 30.0))
		cs.gyro_z = C.float(clampFloat(float32(state.GyroZ)/1024.0, -30.0, 30.0))
		cs.accel_x = C.float(clampFloat(float32(state.AccelX)/8192.0, -5.0, 5.0))
		cs.accel_y = C.float(clampFloat(float32(state.AccelY)/8192.0, -5.0, 5.0))
		cs.accel_z = C.float(clampFloat(float32(state.AccelZ)/8192.0, -5.0, 5.0))
	}

	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return
	}

	C.rplay_session_set_controller_state(s.cSession, &cs)

	micPressed := state.Buttons&protocol.ButtonMicMute != 0
	s.micMu.Lock()
	defer s.micMu.Unlock()
	if micPressed && !s.prevMic {
		s.micMuted = !s.micMuted
		C.rplay_session_toggle_mic(s.cSession, C.bool(s.micMuted))
	}
	s.prevMic = micPressed
}

func (s *session) SetMicMuted(muted bool) error {
	s.ctrlMu.Lock()
	defer s.ctrlMu.Unlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	s.micMu.Lock()
	s.micMuted = muted
	s.micMu.Unlock()
	if code := C.rplay_session_toggle_mic(s.cSession, C.bool(muted)); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("toggle mic", code)
	}
	return nil
}

func (s *session) SendMicPCM(monoPCM []byte) error {
	if len(monoPCM) < 960 {
		return nil
	}
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	s.micMu.Lock()
	muted := s.micMuted
	s.micMu.Unlock()
	if s.stopped || s.cSession == nil || muted {
		return nil
	}
	cBuf := C.CBytes(monoPCM)
	defer C.free(cBuf)
	if code := C.rplay_session_send_mic_pcm(s.cSession, (*C.uint8_t)(cBuf), C.size_t(len(monoPCM))); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("send mic pcm", code)
	}
	return nil
}

func (s *session) RequestKeyframe() {
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return
	}
	C.rplay_session_request_keyframe(s.cSession)
}

func (s *session) SetClientCongestion(loss float64) {
	if loss < 0 {
		loss = 0
	} else if loss > 1 {
		loss = 1
	}
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return
	}
	C.rplay_session_set_client_congestion(s.cSession, C.double(loss))
}

func (s *session) SendSleep() error {
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	if code := C.rplay_session_goto_sleep(s.cSession); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("goto sleep", code)
	}
	return nil
}

func (s *session) SetLoginPIN(pin string) error {
	pin = strings.TrimSpace(pin)
	if pin == "" || len(pin) > 16 || strings.Trim(pin, "0123456789") != "" {
		return errors.New("login PIN must be 1 to 16 digits")
	}
	cPin := C.CString(pin)
	defer C.free(unsafe.Pointer(cPin))

	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	if code := C.rplay_session_set_login_pin(s.cSession, cPin); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("set login pin", code)
	}
	return nil
}

func (s *session) KeyboardSetText(text string) error {
	if strings.ContainsRune(text, 0) {
		return errors.New("keyboard text must not contain NUL")
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))

	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	if code := C.rplay_session_keyboard_set_text(s.cSession, cText); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("keyboard set text", code)
	}
	return nil
}

func (s *session) KeyboardAccept() error {
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	if code := C.rplay_session_keyboard_accept(s.cSession); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("keyboard accept", code)
	}
	return nil
}

func (s *session) KeyboardReject() error {
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return errors.New("session is stopped")
	}
	if code := C.rplay_session_keyboard_reject(s.cSession); code != C.CHIAKI_ERR_SUCCESS {
		return chiakiError("keyboard reject", code)
	}
	return nil
}

func (s *session) Stats() remoteplay.StreamStats {
	s.ctrlMu.RLock()
	defer s.ctrlMu.RUnlock()
	if s.stopped || s.cSession == nil {
		return remoteplay.StreamStats{}
	}
	var st C.RPlayStreamStats
	C.rplay_session_get_stats(s.cSession, &st)
	return remoteplay.StreamStats{
		BitrateMbps:     float64(st.bitrate_mbps),
		PacketLossPct:   float64(st.packet_loss) * 100,
		FramesLost:      uint64(st.frames_lost),
		FramesRecovered: uint64(st.frames_recovered),
		RTTMs:           float64(st.rtt_us) / 1000,
	}
}

func (s *session) Stop() error {
	s.stopOnce.Do(func() {
		s.ctrlMu.Lock()
		s.stopped = true
		cs := s.cSession
		s.cSession = nil
		s.ctrlMu.Unlock()

		if cs != nil {
			C.rplay_session_stop_and_free(cs)
		}
		unregisterSession(s.handle)
		close(s.doneCh)
	})
	return nil
}

//export goOnVideoSample
func goOnVideoSample(handle C.uintptr_t, buf unsafe.Pointer, size C.size_t, isKeyframe C.bool) {
	if buf == nil || size == 0 {
		return
	}
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	data := C.GoBytes(buf, C.int(size))
	select {
	case s.videoCh <- videoSample{nal: data, isKeyframe: bool(isKeyframe)}:
	default:
		// The frame is lost and every later frame references it. PlayStation
		// streams carry no periodic keyframes, so ask for one. This runs on a
		// Takion thread, which must not block: the request goes to a goroutine,
		// and at most one is outstanding.
		if s.idrPending.CompareAndSwap(false, true) {
			go func() {
				defer s.idrPending.Store(false)
				s.RequestKeyframe()
			}()
		}
	}
}

//export goOnAudioOpus
func goOnAudioOpus(handle C.uintptr_t, buf unsafe.Pointer, size C.size_t, channels C.int, sampleRate C.int) {
	if buf == nil || size == 0 {
		return
	}
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	data := C.GoBytes(buf, C.int(size))
	select {
	case s.audioCh <- audioSample{opus: data, channels: int(channels), sampleRate: int(sampleRate)}:
	default:
	}
}

//export goOnRumble
func goOnRumble(handle C.uintptr_t, left C.uint8_t, right C.uint8_t) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	select {
	case s.rumbleCh <- rumbleEvent{left: uint8(left), right: uint8(right)}:
	default:
	}
}

//export goOnTriggerEffects
func goOnTriggerEffects(handle C.uintptr_t, leftMode C.uint8_t, leftBuf unsafe.Pointer, rightMode C.uint8_t, rightBuf unsafe.Pointer) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	var leftParams, rightParams [10]byte
	if leftBuf != nil {
		copy(leftParams[:], (*[10]byte)(leftBuf)[:])
	}
	if rightBuf != nil {
		copy(rightParams[:], (*[10]byte)(rightBuf)[:])
	}
	select {
	case s.triggerCh <- triggerEffectEvent{
		leftMode:    uint8(leftMode),
		leftParams:  leftParams,
		rightMode:   uint8(rightMode),
		rightParams: rightParams,
	}:
	default:
	}
}

//export goOnLED
func goOnLED(handle C.uintptr_t, r C.uint8_t, g C.uint8_t, b C.uint8_t) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	select {
	case s.ledCh <- ledEvent{r: uint8(r), g: uint8(g), b: uint8(b)}:
	default:
	}
}

//export goOnLoginPinRequest
func goOnLoginPinRequest(handle C.uintptr_t, incorrect C.bool) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	select {
	case s.pinCh <- bool(incorrect):
	default:
	}
}

//export goOnKeyboard
func goOnKeyboard(handle C.uintptr_t, kind C.int, text *C.char) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	ev := remoteplay.KeyboardEvent{Text: C.GoString(text)}
	switch int(kind) {
	case 0:
		ev.Kind = remoteplay.KeyboardOpen
	case 1:
		ev.Kind = remoteplay.KeyboardText
	default:
		ev.Kind = remoteplay.KeyboardClose
	}
	select {
	case s.keyCh <- ev:
	default:
	}
}

//export goOnEvent
func goOnEvent(handle C.uintptr_t, state *C.char, reason *C.char) {
	s := lookupSession(uintptr(handle))
	if s == nil {
		return
	}
	ev := sessionEvent{
		state:  C.GoString(state),
		reason: C.GoString(reason),
	}
	select {
	case s.eventCh <- ev:
	default:
	}
}

func registerNewHandle() uintptr {
	for {
		h := nextHandle.Add(1)
		if h != 0 {
			return h
		}
	}
}

func lookupSession(handle uintptr) *session {
	sessionsMu.RLock()
	s := sessions[handle]
	sessionsMu.RUnlock()
	return s
}

func unregisterSession(handle uintptr) {
	sessionsMu.Lock()
	delete(sessions, handle)
	sessionsMu.Unlock()
}

func chiakiError(op string, code C.ChiakiErrorCode) error {
	return fmt.Errorf("%s failed: %s (code %d)", op, C.GoString(C.chiaki_error_string(code)), int(code))
}

func clampFloat(v, min, max float32) float32 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}
