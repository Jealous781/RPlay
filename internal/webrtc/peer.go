package webrtc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

const (
	defaultGracePeriod  = 20 * time.Second
	inputDeadmanTimeout = 500 * time.Millisecond
	// statsInterval is how often console-side stream statistics go to the browser.
	statsInterval = time.Second
	// maxKeyboardText bounds text relayed to the console's text field.
	maxKeyboardText = 4096
)

var (
	// ErrSessionNotFound is returned when an operation targets a console without an active session.
	ErrSessionNotFound = errors.New("webrtc session not found")
	// ErrNotSessionOwner is returned when a signaling connection tries to resume or
	// renegotiate a session that belongs to another connection.
	ErrNotSessionOwner = errors.New("session is active on another connection")
)

// BusyError is returned by HandleStart when the console already has a live
// session owned by another connection and the caller did not ask to take it over.
type BusyError struct {
	Owner string
}

func (e *BusyError) Error() string {
	if e.Owner != "" {
		return "console is in use by " + e.Owner
	}
	return "console is in use on another device"
}

// Owner identifies who started, or last took over, a session.
type Owner struct {
	Login string
	Name  string
}

// Display returns the most readable form of the owner, or "" when unknown.
func (o Owner) Display() string {
	if o.Name != "" {
		return o.Name
	}
	return o.Login
}

// StartRequest carries a browser's request to start streaming a console.
type StartRequest struct {
	Console              protocol.ConsoleRecord
	Settings             protocol.StreamSettings
	InitialBandwidthKbps int
	SDPOffer             string
	// ConnID identifies the signaling (WebSocket) connection making the request.
	ConnID string
	// SessionID is set by a client re-attaching to a session it already owns.
	SessionID string
	// Takeover lets the caller claim a session that another connection is using.
	Takeover bool
	Owner    Owner
	Send     func(SignalingEvent)
}

// SignalingEvent represents an outbound WebSocket signaling message sent to the browser.
type SignalingEvent struct {
	Type      string                   `json:"type"`
	SDPAnswer string                   `json:"sdpAnswer,omitempty"`
	SessionID string                   `json:"sessionId,omitempty"`
	Resumed   bool                     `json:"resumed,omitempty"`
	Candidate *webrtc.ICECandidateInit `json:"candidate,omitempty"`
	State     string                   `json:"state,omitempty"`
	Message   string                   `json:"message,omitempty"`
}

type controlClientMessage struct {
	Type    string `json:"type"`
	TS      int64  `json:"ts,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
	// PIN answers a loginPinRequest.
	PIN string `json:"pin,omitempty"`
	// Action and Text drive the console's text field: "text", "accept" or "reject".
	Action string `json:"action,omitempty"`
	Text   string `json:"text,omitempty"`
}

// controlLoginPINRequest tells the browser the console profile wants its passcode.
type controlLoginPINRequest struct {
	Type      string `json:"type"`
	Incorrect bool   `json:"incorrect"`
}

// controlKeyboardMessage mirrors the console's text field: event is "open", "text" or "close".
type controlKeyboardMessage struct {
	Type  string `json:"type"`
	Event string `json:"event"`
	Text  string `json:"text"`
}

// controlStatsMessage carries console → server stream statistics for the HUD.
type controlStatsMessage struct {
	Type            string  `json:"type"`
	BitrateKbps     int     `json:"bitrateKbps"`
	PacketLossPct   float64 `json:"packetLossPct"`
	FramesLost      uint64  `json:"framesLost"`
	FramesRecovered uint64  `json:"framesRecovered"`
	RTTMs           float64 `json:"rttMs"`
}

type controlPongMessage struct {
	Type string `json:"type"`
	TS   int64  `json:"ts"`
}

type controlRumbleMessage struct {
	Type  string `json:"type"`
	Left  uint8  `json:"left"`
	Right uint8  `json:"right"`
}

type controlTriggerMessage struct {
	Type   string `json:"type"`
	Side   string `json:"side"`
	Mode   uint8  `json:"mode"`
	Params []int  `json:"params"`
}

type controlLEDMessage struct {
	Type string `json:"type"`
	R    uint8  `json:"r"`
	G    uint8  `json:"g"`
	B    uint8  `json:"b"`
}

// Manager coordinates active WebRTC PeerConnections and Remote Play sessions
// across consoles, including the grace period that follows a disconnect.
type Manager struct {
	api        *webrtc.API
	iceServers []webrtc.ICEServer
	directUDP  bool
	udpConn    net.PacketConn
	tcpLn      net.Listener
	rpEngine   remoteplay.Engine
	// gracePeriod is how long a session outlives its last working connection.
	gracePeriod time.Duration

	mu       sync.Mutex
	sessions map[string]*consoleSession
	starting map[string]chan struct{}
	closed   bool
}

type consoleSession struct {
	mu sync.Mutex

	id         string
	consoleID  string
	settings   protocol.StreamSettings
	owner      Owner
	startedAt  time.Time
	rpSession  remoteplay.Session
	sessionCtx context.Context
	cancelCtx  context.CancelFunc

	isHEVC     bool
	h264       *H264Processor
	h265       *H265Processor
	congestion *clientCongestionEstimator
	videoTrack *webrtc.TrackLocalStaticSample
	audioTrack *webrtc.TrackLocalStaticSample

	pc *webrtc.PeerConnection
	// pcGen counts PeerConnection attachments. Callbacks from a PeerConnection
	// capture the generation they belong to and are ignored once it is replaced.
	pcGen uint64
	// connID is the signaling connection that currently owns the session. It
	// changes when a client reconnects its WebSocket while pc stays the same.
	connID string
	// send delivers signaling events to the owner; nil while no connection owns
	// the session (the grace period after a disconnect).
	send           func(SignalingEvent)
	controlDC      *webrtc.DataChannel
	videoDC        *webrtc.DataChannel
	pendingICE     []webrtc.ICECandidateInit
	videoStartedAt time.Time
	videoFrameSeq  uint16

	graceTimer *time.Timer
	graceGen   uint64
	// The input dead-man timer. Input arrives about 120 times a second, so one
	// timer is re-armed rather than a new one allocated per frame. A firing
	// timer zeroes the controller only if no input arrived for the full timeout.
	deadmanTimer   *time.Timer
	deadmanArmed   bool
	deadmanPCGen   uint64
	deadmanInputAt time.Time

	// Prompts the console is waiting on. They are replayed whenever a control
	// channel opens, so a browser that connects or reconnects after the console
	// asked still sees them.
	pinRequested bool
	pinIncorrect bool
	keyboardOpen bool
	keyboardText string

	stopped bool
}

// Close tears down all active Remote Play sessions, PeerConnections, and ICE listeners.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	toClose := make([]*consoleSession, 0, len(m.sessions))
	for id, cs := range m.sessions {
		toClose = append(toClose, cs)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, cs := range toClose {
		cs.stopAndClose(true)
	}

	var errs []error
	if m.udpConn != nil {
		if err := m.udpConn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if m.tcpLn != nil {
		if err := m.tcpLn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// HandleStart starts a new Remote Play session for the console, or attaches a
// new PeerConnection to the existing one. An existing session is only handed to
// a different connection when its owner is gone (grace period), the caller
// proves ownership with the session ID, or the caller asks to take it over.
func (m *Manager) HandleStart(ctx context.Context, req StartRequest) error {
	if req.SDPOffer == "" {
		return errors.New("sdpOffer is required")
	}
	console := req.Console
	settings := req.Settings
	send := req.Send

	// Serialize concurrent start attempts for the same console ID.
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return errors.New("webrtc manager is closed")
		}
		if waitCh, busy := m.starting[console.ID]; busy {
			m.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		existing := m.sessions[console.ID]
		if existing != nil && !existing.isStopped() {
			m.mu.Unlock()
			reuse, err := admitToExisting(existing, req)
			if err != nil {
				return err
			}
			if reuse {
				return m.reattachSession(existing, req)
			}
			// Stream settings are fixed for the life of a Remote Play session, so
			// a request for different ones ends this session and starts another.
			m.removeSession(console.ID, existing)
			existing.stopAndClose(true)
			continue
		}
		doneCh := make(chan struct{})
		m.starting[console.ID] = doneCh
		m.mu.Unlock()

		defer func() {
			m.mu.Lock()
			delete(m.starting, console.ID)
			close(doneCh)
			m.mu.Unlock()
		}()
		break
	}

	isHEVC := strings.EqualFold(strings.TrimSpace(settings.Codec), "h265")
	if isHEVC && console.Type != protocol.ConsolePS5 {
		return errors.New("HEVC (H.265) / HDR streaming is only supported on PS5 consoles")
	}

	var videoTrack *webrtc.TrackLocalStaticSample
	var err error
	if !isHEVC {
		videoTrack, err = webrtc.NewTrackLocalStaticSample(
			webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264},
			"video",
			"rplay-"+console.ID,
		)
		if err != nil {
			return fmt.Errorf("create video track: %w", err)
		}
	}

	audioTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeOpus,
			ClockRate: 48000,
			Channels:  2,
		},
		"audio",
		"rplay-"+console.ID,
	)
	if err != nil {
		return fmt.Errorf("create audio track: %w", err)
	}

	if send != nil {
		send(SignalingEvent{Type: "status", State: "connecting"})
	}

	sessionCtx, cancelCtx := context.WithCancel(context.Background())
	// If the caller's WebSocket closes while StartSession is still dialing, cancel startup.
	startupDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancelCtx()
		case <-startupDone:
		}
	}()

	frameDuration := time.Second / 60
	if settings.FPS == 30 {
		frameDuration = time.Second / 30
	}
	var lastVideoAt time.Time

	adaptive := console.Type == protocol.ConsolePS5 && strings.EqualFold(strings.TrimSpace(settings.Resolution), "auto")

	cs := &consoleSession{
		id:             uuid.NewString(),
		consoleID:      console.ID,
		settings:       settings,
		owner:          req.Owner,
		startedAt:      time.Now(),
		sessionCtx:     sessionCtx,
		cancelCtx:      cancelCtx,
		isHEVC:         isHEVC,
		h264:           &H264Processor{},
		h265:           &H265Processor{},
		congestion:     newClientCongestionEstimator(adaptive),
		videoTrack:     videoTrack,
		audioTrack:     audioTrack,
		videoStartedAt: time.Now(),
	}

	cb := remoteplay.SessionCallbacks{
		OnVideoSample: func(nal []byte, _ bool) {
			if cs.isStopped() {
				return
			}
			if cs.isHEVC {
				out, isKeyframe := cs.h265.ProcessFrame(nal)
				if len(out) == 0 {
					return
				}
				cs.sendVideoDataChannel(out, isKeyframe)
				return
			}
			out, _ := cs.h264.ProcessFrame(nal)
			if len(out) == 0 || cs.videoTrack == nil {
				return
			}
			now := time.Now()
			dur := frameDuration
			if !lastVideoAt.IsZero() {
				dur = now.Sub(lastVideoAt)
				if dur < 2*time.Millisecond {
					dur = 2 * time.Millisecond
				} else if dur > 250*time.Millisecond {
					dur = frameDuration
				}
			}
			lastVideoAt = now

			_ = cs.videoTrack.WriteSample(media.Sample{
				Data:     out,
				Duration: dur,
			})
		},
		OnAudioOpus: func(opus []byte, _ int, _ int) {
			if len(opus) == 0 || cs.isStopped() {
				return
			}
			_ = cs.audioTrack.WriteSample(media.Sample{
				Data:     opus,
				Duration: opusPacketDuration(opus),
			})
		},
		OnRumble: func(left, right uint8) {
			cs.sendRumble(left, right)
		},
		OnTriggerEffects: func(leftMode uint8, leftParams [10]byte, rightMode uint8, rightParams [10]byte) {
			cs.sendTriggerEffects(leftMode, leftParams, rightMode, rightParams)
		},
		OnLED: func(r, g, b uint8) {
			cs.sendLED(r, g, b)
		},
		OnEvent: func(state string, reason string) {
			m.handleRemotePlayEvent(console.ID, cs, state, reason)
		},
		OnLoginPINRequest: func(incorrect bool) {
			cs.mu.Lock()
			cs.pinRequested = true
			cs.pinIncorrect = incorrect
			cs.mu.Unlock()
			cs.sendControlJSON(controlLoginPINRequest{Type: "loginPinRequest", Incorrect: incorrect})
		},
		OnKeyboard: func(ev remoteplay.KeyboardEvent) {
			cs.mu.Lock()
			switch ev.Kind {
			case remoteplay.KeyboardOpen:
				cs.keyboardOpen = true
				cs.keyboardText = ev.Text
			case remoteplay.KeyboardText:
				cs.keyboardText = ev.Text
			default:
				cs.keyboardOpen = false
				cs.keyboardText = ""
			}
			cs.mu.Unlock()
			cs.sendControlJSON(controlKeyboardMessage{Type: "keyboard", Event: ev.Kind, Text: ev.Text})
		},
	}

	rpSession, err := m.rpEngine.StartSession(sessionCtx, remoteplay.SessionConfig{
		Console:              console,
		Settings:             settings,
		InitialBandwidthKbps: req.InitialBandwidthKbps,
	}, cb)
	close(startupDone)
	if err != nil {
		cancelCtx()
		return fmt.Errorf("start remote play session: %w", err)
	}

	cs.mu.Lock()
	cs.rpSession = rpSession
	endedDuringStartup := cs.stopped
	cs.mu.Unlock()
	if endedDuringStartup {
		// The engine reported a terminal event before the session was registered;
		// nothing else holds it, so release it here.
		_ = rpSession.Stop()
		return errors.New("remote play session ended during startup")
	}
	go cs.runStatsLoop()

	if err := m.attachPeerConnection(cs, req.ConnID, req.SDPOffer, send, false); err != nil {
		cs.stopAndClose(true)
		// stopAndClose is a no-op if a terminal event already stopped the session.
		_ = rpSession.Stop()
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cs.stopAndClose(true)
		return errors.New("webrtc manager is closed")
	}
	m.sessions[console.ID] = cs
	m.mu.Unlock()

	return nil
}

// admitToExisting decides whether req may use the console's live session.
// It returns reuse=false with a nil error when the caller is allowed in but
// asked for different stream settings, so the session has to be restarted.
func admitToExisting(cs *consoleSession, req StartRequest) (reuse bool, err error) {
	cs.mu.Lock()
	sameOwner := req.SessionID != "" && req.SessionID == cs.id
	sameConn := cs.send != nil && cs.connID == req.ConnID
	orphaned := cs.send == nil
	prevSend := cs.send
	prevOwner := cs.owner
	sameSettings := sameStreamSettings(cs.settings, req.Settings)
	cs.mu.Unlock()

	if !sameOwner && !sameConn && !orphaned {
		if !req.Takeover {
			return false, &BusyError{Owner: prevOwner.Display()}
		}
		prevSend(SignalingEvent{
			Type:    "status",
			State:   "superseded",
			Message: "This session was taken over from another device",
		})
	}
	return sameSettings, nil
}

// sameStreamSettings reports whether two settings produce the same stream,
// applying the defaults the engines use for empty fields.
func sameStreamSettings(a, b protocol.StreamSettings) bool {
	norm := func(s protocol.StreamSettings) protocol.StreamSettings {
		s.Codec = strings.ToLower(strings.TrimSpace(s.Codec))
		if s.Codec != "h265" {
			s.Codec = "h264"
			s.HDR = false
		}
		s.Resolution = strings.ToLower(strings.TrimSpace(s.Resolution))
		if s.Resolution == "" {
			s.Resolution = "1080p"
		}
		if s.FPS != 30 {
			s.FPS = 60
		}
		if s.Bitrate < 0 {
			s.Bitrate = 0
		}
		return s
	}
	// Keyboard is compared as-is: it is negotiated when the session connects.
	return norm(a) == norm(b)
}

func (m *Manager) removeSession(consoleID string, cs *consoleSession) {
	m.mu.Lock()
	if m.sessions[consoleID] == cs {
		delete(m.sessions, consoleID)
	}
	m.mu.Unlock()
}

func (m *Manager) reattachSession(cs *consoleSession, req StartRequest) error {
	if req.Send != nil {
		req.Send(SignalingEvent{Type: "status", State: "connecting"})
	}
	if err := m.attachPeerConnection(cs, req.ConnID, req.SDPOffer, req.Send, true); err != nil {
		return err
	}
	cs.mu.Lock()
	cs.owner = req.Owner
	rp := cs.rpSession
	cs.mu.Unlock()
	if rp != nil {
		rp.RequestKeyframe()
	}
	return nil
}

// HandleResume re-associates a new signaling connection with a session the
// client already owns, identified by the session ID from its answer. The
// PeerConnection is left untouched: media and data channels run over WebRTC and
// usually survive a dropped WebSocket.
func (m *Manager) HandleResume(consoleID, connID, sessionID string, send func(SignalingEvent)) error {
	cs := m.getSession(consoleID)
	if cs == nil || cs.isStopped() {
		return ErrSessionNotFound
	}

	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		return ErrSessionNotFound
	}
	if sessionID == "" || sessionID != cs.id {
		cs.mu.Unlock()
		return ErrNotSessionOwner
	}
	cs.connID = connID
	cs.send = send
	connected := cs.pc != nil && cs.pc.ConnectionState() == webrtc.PeerConnectionStateConnected
	if connected {
		cs.cancelGraceLocked()
	}
	cs.mu.Unlock()

	if send != nil {
		if connected {
			send(SignalingEvent{Type: "status", State: "streaming"})
		} else {
			send(SignalingEvent{Type: "status", State: "grace", Message: "waiting for media to reconnect"})
		}
	}
	return nil
}

// HandleICERestart renegotiates the session's existing PeerConnection with a
// fresh offer from its owner. If that PeerConnection is already gone it asks
// the client to rebuild its side with a "reset" event instead.
func (m *Manager) HandleICERestart(
	consoleID string,
	connID string,
	sessionID string,
	sdpOffer string,
	send func(SignalingEvent),
) error {
	if sdpOffer == "" {
		return errors.New("sdpOffer is required")
	}

	cs := m.getSession(consoleID)
	if cs == nil || cs.isStopped() {
		return ErrSessionNotFound
	}

	cs.mu.Lock()
	if cs.connID != connID && (sessionID == "" || sessionID != cs.id) {
		cs.mu.Unlock()
		return ErrNotSessionOwner
	}
	cs.connID = connID
	if send != nil {
		cs.send = send
	}
	pc := cs.pc
	alive := false
	if pc != nil {
		switch pc.ConnectionState() {
		case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateFailed:
		case webrtc.PeerConnectionStateConnected:
			// No state change will follow if the restart succeeds, so a grace
			// timer started by a dropped WebSocket has to be cancelled here.
			cs.cancelGraceLocked()
			alive = true
		default:
			alive = true
		}
	}
	rp := cs.rpSession
	activeSend := cs.send
	ownSessionID := cs.id
	cs.mu.Unlock()

	if !alive {
		if activeSend != nil {
			activeSend(SignalingEvent{Type: "reset"})
		}
		return nil
	}

	answerSDP, err := m.negotiateOffer(pc, sdpOffer)
	if err != nil {
		return err
	}
	cs.flushPendingICE(pc)

	if activeSend != nil {
		activeSend(SignalingEvent{
			Type:      "answer",
			SDPAnswer: answerSDP,
			SessionID: ownSessionID,
			Resumed:   true,
		})
	}
	if rp != nil {
		rp.RequestKeyframe()
	}
	return nil
}

// Sessions returns a snapshot of the live sessions for display. It never
// includes the session ID, which acts as the owner's resume credential.
func (m *Manager) Sessions() []protocol.SessionInfo {
	m.mu.Lock()
	list := make([]*consoleSession, 0, len(m.sessions))
	for _, cs := range m.sessions {
		list = append(list, cs)
	}
	m.mu.Unlock()

	out := make([]protocol.SessionInfo, 0, len(list))
	for _, cs := range list {
		cs.mu.Lock()
		if cs.stopped {
			cs.mu.Unlock()
			continue
		}
		state := "connecting"
		switch {
		case cs.graceTimer != nil:
			state = "reconnecting"
		case cs.pc != nil && cs.pc.ConnectionState() == webrtc.PeerConnectionStateConnected:
			state = "streaming"
		}
		out = append(out, protocol.SessionInfo{
			ConsoleID: cs.consoleID,
			State:     state,
			Attached:  cs.send != nil,
			Owner:     cs.owner.Display(),
			StartedAt: cs.startedAt,
			Settings:  cs.settings,
		})
		cs.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConsoleID < out[j].ConsoleID })
	return out
}

// HandleICECandidate adds a trickled ICE candidate from the browser to the active PeerConnection.
func (m *Manager) HandleICECandidate(consoleID string, connID string, candidate webrtc.ICECandidateInit) error {
	if m.directUDP && candidate.Candidate != "" && !directCandidate(candidate.Candidate) {
		return nil
	}
	cs := m.getSession(consoleID)
	if cs == nil {
		return nil
	}

	cs.mu.Lock()
	if cs.stopped || cs.connID != connID || cs.pc == nil {
		cs.mu.Unlock()
		return nil
	}
	if cs.pc.RemoteDescription() == nil {
		cs.pendingICE = append(cs.pendingICE, candidate)
		cs.mu.Unlock()
		return nil
	}
	pc := cs.pc
	cs.mu.Unlock()

	return pc.AddICECandidate(candidate)
}

// HandleDisconnect handles an unexpected WebSocket disconnect by zeroing controller state
// immediately and keeping the Remote Play session alive for the 20-second grace period.
func (m *Manager) HandleDisconnect(consoleID string, connID string) {
	cs := m.getSession(consoleID)
	if cs == nil {
		return
	}

	cs.mu.Lock()
	defer cs.mu.Unlock()

	if cs.stopped || cs.connID != connID {
		return
	}
	cs.send = nil
	cs.zeroControllerLocked()
	cs.startGraceLocked(m)
}

// HandleStop immediately terminates the Remote Play session and PeerConnection for a console.
func (m *Manager) HandleStop(consoleID string, connID string) {
	m.mu.Lock()
	cs := m.sessions[consoleID]
	if cs == nil {
		m.mu.Unlock()
		return
	}
	cs.mu.Lock()
	// Ignore stop from a superseded WebSocket unless connID is empty (forced teardown).
	if connID != "" && cs.connID != "" && cs.connID != connID {
		cs.mu.Unlock()
		m.mu.Unlock()
		return
	}
	send := cs.send
	cs.mu.Unlock()

	delete(m.sessions, consoleID)
	m.mu.Unlock()

	cs.stopAndClose(true)
	if send != nil {
		send(SignalingEvent{Type: "status", State: "ended"})
	}
}

// HasSession reports whether the console has a live session, which implies the
// console is powered on.
func (m *Manager) HasSession(consoleID string) bool {
	cs := m.getSession(consoleID)
	return cs != nil && !cs.isStopped()
}

func (m *Manager) getSession(consoleID string) *consoleSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[consoleID]
}

func (m *Manager) attachPeerConnection(
	cs *consoleSession,
	connID string,
	sdpOffer string,
	send func(SignalingEvent),
	resumed bool,
) error {
	pc, err := m.api.NewPeerConnection(webrtc.Configuration{
		ICEServers: m.iceServers,
	})
	if err != nil {
		return fmt.Errorf("create peer connection: %w", err)
	}

	var videoSender *webrtc.RTPSender
	if cs.videoTrack != nil {
		videoSender, err = pc.AddTrack(cs.videoTrack)
		if err != nil {
			_ = pc.Close()
			return fmt.Errorf("add video track: %w", err)
		}
	}
	audioSender, err := pc.AddTrack(cs.audioTrack)
	if err != nil {
		_ = pc.Close()
		return fmt.Errorf("add audio track: %w", err)
	}

	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		_ = pc.Close()
		return errors.New("session is stopped")
	}
	oldPC := cs.pc
	oldControlDC := cs.controlDC
	oldVideoDC := cs.videoDC
	cs.pc = pc
	cs.pcGen++
	gen := cs.pcGen
	cs.controlDC = nil
	cs.videoDC = nil
	cs.connID = connID
	cs.send = send
	cs.pendingICE = nil
	cs.cancelGraceLocked()
	if m.directUDP {
		cs.startGraceLocked(m)
	}
	cs.zeroControllerLocked()
	sessionID := cs.id
	rp := cs.rpSession
	cs.mu.Unlock()

	if oldControlDC != nil {
		_ = oldControlDC.Close()
	}
	if oldVideoDC != nil {
		_ = oldVideoDC.Close()
	}
	if oldPC != nil {
		_ = oldPC.Close()
	}

	cs.congestion.ResetWindow()
	if rp != nil {
		rp.SetClientCongestion(0)
	}

	if videoSender != nil {
		go readVideoRTCP(videoSender, rp, cs.congestion)
	}
	go drainAudioRTCP(audioSender)

	var iceMu sync.Mutex
	var answerSent bool
	var bufferedLocalICE []webrtc.ICECandidateInit

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		cand := c.ToJSON()
		if m.directUDP && !directCandidate(cand.Candidate) {
			return
		}
		iceMu.Lock()
		if !answerSent {
			bufferedLocalICE = append(bufferedLocalICE, cand)
			iceMu.Unlock()
			return
		}
		iceMu.Unlock()
		cs.emitIfActive(gen, SignalingEvent{
			Type:      "ice",
			Candidate: &cand,
		})
	})

	iceTransport := pc.SCTP().Transport().ICETransport()
	if m.directUDP {
		iceTransport.OnSelectedCandidatePairChange(func(pair *webrtc.ICECandidatePair) {
			if !directPair(pair) {
				go m.rejectDirectPair(cs, pc, gen)
			}
		})
	}
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if m.directUDP && pc.ConnectionState() != state {
			return
		}
		switch state {
		case webrtc.PeerConnectionStateConnected:
			if m.directUDP {
				pair, err := iceTransport.GetSelectedCandidatePair()
				if err != nil || !directPair(pair) {
					m.rejectDirectPair(cs, pc, gen)
					return
				}
			}
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen {
				cs.mu.Unlock()
				return
			}
			cs.cancelGraceLocked()
			activeSend := cs.send
			cs.mu.Unlock()
			if activeSend != nil {
				activeSend(SignalingEvent{Type: "status", State: "streaming"})
			}
			if rp != nil {
				rp.RequestKeyframe()
			}
		case webrtc.PeerConnectionStateDisconnected,
			webrtc.PeerConnectionStateFailed,
			webrtc.PeerConnectionStateClosed:
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen {
				cs.mu.Unlock()
				return
			}
			cs.zeroControllerLocked()
			cs.startGraceLocked(m)
			activeSend := cs.send
			cs.mu.Unlock()
			if activeSend != nil {
				activeSend(SignalingEvent{
					Type:    "status",
					State:   "grace",
					Message: fmt.Sprintf("connection interrupted; waiting up to %s for reconnect", m.gracePeriod),
				})
			}
		}
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		cs.attachDataChannel(dc, gen)
	})

	answerSDP, err := m.negotiateOffer(pc, sdpOffer)
	if err != nil {
		_ = pc.Close()
		cs.mu.Lock()
		if cs.pc == pc {
			cs.pc = nil
		}
		cs.mu.Unlock()
		return err
	}
	cs.flushPendingICE(pc)

	if send != nil {
		send(SignalingEvent{
			Type:      "answer",
			SDPAnswer: answerSDP,
			SessionID: sessionID,
			Resumed:   resumed,
		})
	}

	iceMu.Lock()
	answerSent = true
	queuedICE := bufferedLocalICE
	bufferedLocalICE = nil
	iceMu.Unlock()

	for i := range queuedICE {
		cand := queuedICE[i]
		cs.emitIfActive(gen, SignalingEvent{
			Type:      "ice",
			Candidate: &cand,
		})
	}
	return nil
}

func (m *Manager) negotiateOffer(pc *webrtc.PeerConnection, sdpOffer string) (string, error) {
	if m.directUDP {
		filtered, err := directOffer(sdpOffer)
		if err != nil {
			return "", fmt.Errorf("parse direct UDP offer: %w", err)
		}
		sdpOffer = filtered
	}
	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdpOffer,
	}
	if err := pc.SetRemoteDescription(offer); err != nil {
		return "", fmt.Errorf("set remote description: %w", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", fmt.Errorf("create answer: %w", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		return "", fmt.Errorf("set local description: %w", err)
	}

	localDesc := pc.LocalDescription()
	if localDesc == nil {
		return answer.SDP, nil
	}
	return localDesc.SDP, nil
}

func (cs *consoleSession) flushPendingICE(pc *webrtc.PeerConnection) {
	cs.mu.Lock()
	pending := cs.pendingICE
	cs.pendingICE = nil
	cs.mu.Unlock()

	for _, cand := range pending {
		_ = pc.AddICECandidate(cand)
	}
}

func (cs *consoleSession) attachDataChannel(dc *webrtc.DataChannel, gen uint64) {
	switch dc.Label() {
	case "input":
		var seqMu sync.Mutex
		var hasLastSeq bool
		var lastSeq uint16

		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			state, err := protocol.DecodeInputFrame(msg.Data)
			if err != nil {
				return
			}

			seqMu.Lock()
			if hasLastSeq && int16(state.Seq-lastSeq) <= 0 {
				seqMu.Unlock()
				return
			}
			hasLastSeq = true
			lastSeq = state.Seq
			seqMu.Unlock()

			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen || cs.rpSession == nil {
				cs.mu.Unlock()
				return
			}
			rp := cs.rpSession
			cs.resetDeadmanLocked(gen)
			cs.mu.Unlock()

			rp.SetControllerState(state)
		})

		dc.OnClose(func() {
			cs.mu.Lock()
			if !cs.stopped && cs.pcGen == gen {
				cs.zeroControllerLocked()
			}
			cs.mu.Unlock()
		})

	case "control":
		dc.OnOpen(func() {
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen {
				cs.mu.Unlock()
				return
			}
			cs.controlDC = dc
			pinRequested, pinIncorrect := cs.pinRequested, cs.pinIncorrect
			keyboardOpen, keyboardText := cs.keyboardOpen, cs.keyboardText
			cs.mu.Unlock()

			if pinRequested {
				cs.sendControlJSON(controlLoginPINRequest{Type: "loginPinRequest", Incorrect: pinIncorrect})
			}
			if keyboardOpen {
				cs.sendControlJSON(controlKeyboardMessage{Type: "keyboard", Event: remoteplay.KeyboardOpen, Text: keyboardText})
			}
		})

		dc.OnClose(func() {
			cs.mu.Lock()
			if cs.controlDC == dc {
				cs.controlDC = nil
			}
			cs.mu.Unlock()
		})

		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			var req controlClientMessage
			if err := json.Unmarshal(msg.Data, &req); err != nil {
				return
			}
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen {
				cs.mu.Unlock()
				return
			}
			rp := cs.rpSession
			cs.mu.Unlock()

			switch req.Type {
			case "keyframe":
				if rp != nil {
					rp.RequestKeyframe()
				}
			case "sleep":
				if rp != nil {
					_ = rp.SendSleep()
				}
			case "ping":
				payload, err := json.Marshal(controlPongMessage{
					Type: "pong",
					TS:   req.TS,
				})
				if err == nil {
					_ = dc.SendText(string(payload))
				}
			case "mic":
				if rp != nil && req.Enabled != nil {
					_ = rp.SetMicMuted(!*req.Enabled)
				}
			case "loginPin":
				if rp == nil || req.PIN == "" {
					break
				}
				// The console answers with "streaming" or another request.
				cs.mu.Lock()
				cs.pinRequested = false
				cs.mu.Unlock()
				_ = rp.SetLoginPIN(req.PIN)
			case "keyboard":
				if rp == nil {
					break
				}
				switch req.Action {
				case "text":
					if len(req.Text) <= maxKeyboardText {
						_ = rp.KeyboardSetText(req.Text)
					}
				case "accept":
					_ = rp.KeyboardAccept()
				case "reject":
					_ = rp.KeyboardReject()
				}
			}
		})

	case "mic":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if len(msg.Data) < 960 {
				return
			}
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen || cs.rpSession == nil {
				cs.mu.Unlock()
				return
			}
			rp := cs.rpSession
			cs.mu.Unlock()

			_ = rp.SendMicPCM(msg.Data)
		})

	case "video":
		dc.OnOpen(func() {
			cs.mu.Lock()
			if cs.stopped || cs.pcGen != gen {
				cs.mu.Unlock()
				return
			}
			cs.videoDC = dc
			rp := cs.rpSession
			cs.mu.Unlock()

			if rp != nil {
				rp.RequestKeyframe()
			}
		})

		dc.OnClose(func() {
			cs.mu.Lock()
			if cs.videoDC == dc {
				cs.videoDC = nil
			}
			cs.mu.Unlock()
		})
	}
}

func (cs *consoleSession) resetDeadmanLocked(pcGen uint64) {
	cs.deadmanArmed = true
	cs.deadmanPCGen = pcGen
	cs.deadmanInputAt = time.Now()
	if cs.deadmanTimer == nil {
		cs.deadmanTimer = time.AfterFunc(inputDeadmanTimeout, cs.onDeadmanTimeout)
		return
	}
	cs.deadmanTimer.Reset(inputDeadmanTimeout)
}

func (cs *consoleSession) onDeadmanTimeout() {
	cs.mu.Lock()
	if cs.stopped || !cs.deadmanArmed || cs.pcGen != cs.deadmanPCGen {
		cs.mu.Unlock()
		return
	}
	// A timer that fired just as new input re-armed it must not zero the controller.
	if quiet := time.Since(cs.deadmanInputAt); quiet < inputDeadmanTimeout {
		cs.mu.Unlock()
		return
	}
	cs.deadmanArmed = false
	rp := cs.rpSession
	cs.mu.Unlock()

	if rp != nil {
		rp.SetControllerState(protocol.ControllerState{})
	}
}

func (cs *consoleSession) zeroControllerLocked() {
	cs.deadmanArmed = false
	if cs.deadmanTimer != nil {
		cs.deadmanTimer.Stop()
	}
	if cs.rpSession != nil {
		cs.rpSession.SetControllerState(protocol.ControllerState{})
	}
}

func (cs *consoleSession) startGraceLocked(m *Manager) {
	if cs.stopped || cs.graceTimer != nil {
		return
	}
	cs.graceGen++
	gen := cs.graceGen
	consoleID := cs.consoleID
	cs.graceTimer = time.AfterFunc(m.gracePeriod, func() {
		m.expireGrace(consoleID, cs, gen)
	})
}

func (cs *consoleSession) cancelGraceLocked() {
	cs.graceGen++
	if cs.graceTimer != nil {
		cs.graceTimer.Stop()
		cs.graceTimer = nil
	}
}

func (m *Manager) expireGrace(consoleID string, cs *consoleSession, gen uint64) {
	cs.mu.Lock()
	if cs.stopped || cs.graceGen != gen {
		cs.mu.Unlock()
		return
	}
	cs.graceTimer = nil
	send := cs.send
	cs.mu.Unlock()

	m.mu.Lock()
	if m.sessions[consoleID] == cs {
		delete(m.sessions, consoleID)
	}
	m.mu.Unlock()

	cs.stopAndClose(true)
	if send != nil {
		message := "disconnect grace period expired"
		if m.directUDP {
			message = directConnectionFailed
		}
		send(SignalingEvent{
			Type:    "status",
			State:   "ended",
			Message: message,
		})
	}
}

func (m *Manager) handleRemotePlayEvent(consoleID string, cs *consoleSession, state string, reason string) {
	normalized := state
	terminal := false
	switch state {
	case "ended", "closed", "disconnected", "stopped":
		normalized = "ended"
		terminal = true
	case "error", "failed":
		normalized = "error"
		terminal = true
	}

	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		return
	}
	if state == "streaming" {
		// The console only starts streaming once any login PIN was accepted.
		cs.pinRequested = false
	}
	send := cs.send
	rp := cs.rpSession
	cs.mu.Unlock()

	if terminal {
		m.removeSession(consoleID, cs)
		cs.stopAndClose(false)
		if rp != nil {
			// The engine session has ended but still holds threads and memory
			// until Stop joins it. Stop must not run on this goroutine: engines
			// may deliver the event from inside their own shutdown path.
			go func() { _ = rp.Stop() }()
		}
	}

	if send != nil {
		send(SignalingEvent{
			Type:    "status",
			State:   normalized,
			Message: reason,
		})
	}
}

func (cs *consoleSession) sendVideoDataChannel(frame []byte, isKeyframe bool) {
	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		return
	}
	dc := cs.videoDC
	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		cs.mu.Unlock()
		return
	}
	// Number every frame, including ones dropped below, so the browser sees the
	// gap and waits for (and asks for) a keyframe instead of decoding garbage.
	cs.videoFrameSeq++
	frameID := cs.videoFrameSeq
	buffered := dc.BufferedAmount()
	if !isKeyframe && buffered > videoDCMaxBuffered {
		cs.mu.Unlock()
		cs.congestion.ObserveDCFrame(false, buffered)
		return
	}
	timestampMs := uint32(time.Since(cs.videoStartedAt).Milliseconds())
	hdr := cs.settings.HDR
	cs.mu.Unlock()

	chunks := buildVideoChunks(frame, frameID, timestampMs, isKeyframe, hdr, videoChunkMaxPayload)
	for _, chunk := range chunks {
		if err := dc.Send(chunk); err != nil {
			return
		}
	}
	cs.congestion.ObserveDCFrame(true, buffered)
}

func (cs *consoleSession) sendControlJSON(msg any) {
	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		return
	}
	dc := cs.controlDC
	cs.mu.Unlock()

	if dc == nil || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return
	}
	_ = dc.SendText(string(payload))
}

// runStatsLoop relays console-side stream statistics to the browser while the
// session lives and a control channel is open.
func (cs *consoleSession) runStatsLoop() {
	ticker := time.NewTicker(statsInterval)
	defer ticker.Stop()
	for {
		select {
		case <-cs.sessionCtx.Done():
			return
		case <-ticker.C:
		}

		cs.mu.Lock()
		rp := cs.rpSession
		listening := !cs.stopped && cs.controlDC != nil
		cs.mu.Unlock()
		if rp == nil || !listening {
			continue
		}

		st := rp.Stats()
		if loss, changed := cs.congestion.Step(st.BitrateMbps); changed {
			rp.SetClientCongestion(loss)
		}
		cs.sendControlJSON(controlStatsMessage{
			Type:            "stats",
			BitrateKbps:     int(st.BitrateMbps*1000 + 0.5),
			PacketLossPct:   float64(int(st.PacketLossPct*100+0.5)) / 100,
			FramesLost:      st.FramesLost,
			FramesRecovered: st.FramesRecovered,
			RTTMs:           float64(int(st.RTTMs*10+0.5)) / 10,
		})
	}
}

func (cs *consoleSession) sendRumble(left, right uint8) {
	cs.sendControlJSON(controlRumbleMessage{
		Type:  "rumble",
		Left:  left,
		Right: right,
	})
}

func (cs *consoleSession) sendTriggerEffects(leftMode uint8, leftParams [10]byte, rightMode uint8, rightParams [10]byte) {
	sendSide := func(side string, mode uint8, raw [10]byte) {
		params := make([]int, len(raw))
		for i, b := range raw {
			params[i] = int(b)
		}
		cs.sendControlJSON(controlTriggerMessage{
			Type:   "adaptiveTrigger",
			Side:   side,
			Mode:   mode,
			Params: params,
		})
	}
	sendSide("left", leftMode, leftParams)
	sendSide("right", rightMode, rightParams)
}

func (cs *consoleSession) sendLED(r, g, b uint8) {
	cs.sendControlJSON(controlLEDMessage{
		Type: "led",
		R:    r,
		G:    g,
		B:    b,
	})
}

func (cs *consoleSession) emitIfActive(gen uint64, ev SignalingEvent) {
	cs.mu.Lock()
	if cs.stopped || cs.pcGen != gen || cs.send == nil {
		cs.mu.Unlock()
		return
	}
	send := cs.send
	cs.mu.Unlock()

	send(ev)
}

// opusPacketDuration computes the exact playback duration of an Opus packet from its RFC 6716 TOC byte.
// PS4/PS5 Remote Play sends 10 ms (480 samples @ 48 kHz) Opus frames rather than 20 ms.
func opusPacketDuration(opus []byte) time.Duration {
	if len(opus) == 0 {
		return 10 * time.Millisecond
	}
	toc := opus[0]
	config := toc >> 3

	var frameDur time.Duration
	switch {
	case config >= 16: // CELT-only (configs 16..31)
		switch config & 0x03 {
		case 0:
			frameDur = 2500 * time.Microsecond
		case 1:
			frameDur = 5 * time.Millisecond
		case 2:
			frameDur = 10 * time.Millisecond
		default:
			frameDur = 20 * time.Millisecond
		}
	case config >= 12: // Hybrid (configs 12..15)
		if (config & 0x01) == 0 {
			frameDur = 10 * time.Millisecond
		} else {
			frameDur = 20 * time.Millisecond
		}
	default: // SILK-only (configs 0..11)
		switch config & 0x03 {
		case 0:
			frameDur = 10 * time.Millisecond
		case 1:
			frameDur = 20 * time.Millisecond
		case 2:
			frameDur = 40 * time.Millisecond
		default:
			frameDur = 60 * time.Millisecond
		}
	}

	frames := 1
	switch toc & 0x03 {
	case 1, 2:
		frames = 2
	case 3:
		if len(opus) >= 2 {
			if n := int(opus[1] & 0x3f); n > 0 {
				frames = n
			}
		}
	}
	return time.Duration(frames) * frameDur
}

func (cs *consoleSession) isStopped() bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.stopped
}

func (cs *consoleSession) stopAndClose(stopRP bool) {
	cs.mu.Lock()
	if cs.stopped {
		cs.mu.Unlock()
		return
	}
	cs.stopped = true
	cs.cancelGraceLocked()
	cs.zeroControllerLocked()
	pc := cs.pc
	dc := cs.controlDC
	vdc := cs.videoDC
	rp := cs.rpSession
	cancel := cs.cancelCtx
	cs.pc = nil
	cs.controlDC = nil
	cs.videoDC = nil
	cs.send = nil
	cs.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if vdc != nil {
		_ = vdc.Close()
	}
	if dc != nil {
		_ = dc.Close()
	}
	if pc != nil {
		_ = pc.Close()
	}
	if stopRP && rp != nil {
		_ = rp.Stop()
	}
}

func readVideoRTCP(sender *webrtc.RTPSender, rp remoteplay.Session, congestion *clientCongestionEstimator) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			return
		}
		for _, pkt := range pkts {
			switch p := pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if rp != nil {
					rp.RequestKeyframe()
				}
			case *rtcp.ReceiverReport:
				for _, rep := range p.Reports {
					congestion.ObserveRTCPLoss(rep.FractionLost)
				}
			case *rtcp.ReceiverEstimatedMaximumBitrate:
				congestion.ObserveREMB(p.Bitrate)
			}
		}
	}
}

func drainAudioRTCP(sender *webrtc.RTPSender) {
	for {
		if _, _, err := sender.ReadRTCP(); err != nil {
			return
		}
	}
}
