package webrtc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
	disconnectGracePeriod = 20 * time.Second
	inputDeadmanTimeout   = 500 * time.Millisecond
)

// ErrSessionNotFound is returned when an operation targets a console without an active session.
var ErrSessionNotFound = errors.New("webrtc session not found")

// SignalingEvent represents an outbound WebSocket signaling message sent to the browser.
type SignalingEvent struct {
	Type      string                   `json:"type"`
	SDPAnswer string                   `json:"sdpAnswer,omitempty"`
	SessionID string                   `json:"sessionId,omitempty"`
	Candidate *webrtc.ICECandidateInit `json:"candidate,omitempty"`
	State     string                   `json:"state,omitempty"`
	Message   string                   `json:"message,omitempty"`
}

type controlClientMessage struct {
	Type    string `json:"type"`
	TS      int64  `json:"ts,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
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
// across consoles, including 20-second disconnect grace periods.
type Manager struct {
	api        *webrtc.API
	iceServers []webrtc.ICEServer
	udpConn    net.PacketConn
	tcpLn      net.Listener
	rpEngine   remoteplay.Engine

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
	rpSession  remoteplay.Session
	sessionCtx context.Context
	cancelCtx  context.CancelFunc

	isHEVC         bool
	h264           *H264Processor
	h265           *H265Processor
	videoTrack     *webrtc.TrackLocalStaticSample
	audioTrack     *webrtc.TrackLocalStaticSample

	pc             *webrtc.PeerConnection
	connID         string
	send           func(SignalingEvent)
	controlDC      *webrtc.DataChannel
	videoDC        *webrtc.DataChannel
	pendingICE     []webrtc.ICECandidateInit
	videoStartedAt time.Time
	videoFrameSeq  uint16

	graceTimer   *time.Timer
	graceGen     uint64
	deadmanTimer *time.Timer
	deadmanGen   uint64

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

// HandleStart starts a new Remote Play session for the console or reattaches
// a new PeerConnection to an existing session (for example during the 20s grace period).
func (m *Manager) HandleStart(
	ctx context.Context,
	console protocol.ConsoleRecord,
	settings protocol.StreamSettings,
	sdpOffer string,
	connID string,
	send func(SignalingEvent),
) error {
	if sdpOffer == "" {
		return errors.New("sdpOffer is required")
	}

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
			return m.reattachSession(existing, connID, sdpOffer, send)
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

	cs := &consoleSession{
		id:             uuid.NewString(),
		consoleID:      console.ID,
		settings:       settings,
		sessionCtx:     sessionCtx,
		cancelCtx:      cancelCtx,
		isHEVC:         isHEVC,
		h264:           &H264Processor{},
		h265:           &H265Processor{},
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
	}

	rpSession, err := m.rpEngine.StartSession(sessionCtx, remoteplay.SessionConfig{
		Console:  console,
		Settings: settings,
	}, cb)
	close(startupDone)
	if err != nil {
		cancelCtx()
		return fmt.Errorf("start remote play session: %w", err)
	}

	cs.mu.Lock()
	cs.rpSession = rpSession
	cs.mu.Unlock()

	if err := m.attachPeerConnection(cs, connID, sdpOffer, send); err != nil {
		cs.stopAndClose(true)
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

func (m *Manager) reattachSession(
	cs *consoleSession,
	connID string,
	sdpOffer string,
	send func(SignalingEvent),
) error {
	if send != nil {
		send(SignalingEvent{Type: "status", State: "connecting"})
	}
	if err := m.attachPeerConnection(cs, connID, sdpOffer, send); err != nil {
		return err
	}
	cs.mu.Lock()
	rp := cs.rpSession
	cs.mu.Unlock()
	if rp != nil {
		rp.RequestKeyframe()
	}
	return nil
}

// HandleICERestart performs an ICE restart on an active PeerConnection or
// attaches a fresh PeerConnection to a session still inside its grace period.
func (m *Manager) HandleICERestart(
	consoleID string,
	connID string,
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
	cs.cancelGraceLocked()
	canRenegotiate := cs.pc != nil &&
		cs.connID == connID &&
		cs.pc.ConnectionState() != webrtc.PeerConnectionStateClosed &&
		cs.pc.ConnectionState() != webrtc.PeerConnectionStateFailed
	pc := cs.pc
	rp := cs.rpSession
	if send != nil {
		cs.send = send
	}
	activeSend := cs.send
	sessionID := cs.id
	cs.mu.Unlock()

	if !canRenegotiate {
		if err := m.attachPeerConnection(cs, connID, sdpOffer, activeSend); err != nil {
			return err
		}
		if rp != nil {
			rp.RequestKeyframe()
		}
		return nil
	}

	answerSDP, err := negotiateOffer(pc, sdpOffer)
	if err != nil {
		return err
	}
	cs.flushPendingICELocked(pc)

	if activeSend != nil {
		activeSend(SignalingEvent{
			Type:      "answer",
			SDPAnswer: answerSDP,
			SessionID: sessionID,
		})
	}
	if rp != nil {
		rp.RequestKeyframe()
	}
	return nil
}

// HandleICECandidate adds a trickled ICE candidate from the browser to the active PeerConnection.
func (m *Manager) HandleICECandidate(consoleID string, connID string, candidate webrtc.ICECandidateInit) error {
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
	cs.controlDC = nil
	cs.videoDC = nil
	cs.connID = connID
	cs.send = send
	cs.pendingICE = nil
	cs.cancelGraceLocked()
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

	if videoSender != nil {
		go readVideoRTCP(videoSender, rp)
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
		iceMu.Lock()
		if !answerSent {
			bufferedLocalICE = append(bufferedLocalICE, cand)
			iceMu.Unlock()
			return
		}
		iceMu.Unlock()
		cs.emitIfActive(connID, SignalingEvent{
			Type:      "ice",
			Candidate: &cand,
		})
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			cs.mu.Lock()
			if cs.stopped || cs.connID != connID {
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
			if cs.stopped || cs.connID != connID {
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
					Message: "connection interrupted; waiting up to 20s for reconnect",
				})
			}
		}
	})

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		cs.attachDataChannel(dc, connID)
	})

	answerSDP, err := negotiateOffer(pc, sdpOffer)
	if err != nil {
		_ = pc.Close()
		cs.mu.Lock()
		if cs.pc == pc {
			cs.pc = nil
		}
		cs.mu.Unlock()
		return err
	}
	cs.flushPendingICELocked(pc)

	if send != nil {
		send(SignalingEvent{
			Type:      "answer",
			SDPAnswer: answerSDP,
			SessionID: sessionID,
		})
	}

	iceMu.Lock()
	answerSent = true
	queuedICE := bufferedLocalICE
	bufferedLocalICE = nil
	iceMu.Unlock()

	for i := range queuedICE {
		cand := queuedICE[i]
		cs.emitIfActive(connID, SignalingEvent{
			Type:      "ice",
			Candidate: &cand,
		})
	}
	return nil
}

func negotiateOffer(pc *webrtc.PeerConnection, sdpOffer string) (string, error) {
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

func (cs *consoleSession) flushPendingICELocked(pc *webrtc.PeerConnection) {
	cs.mu.Lock()
	pending := cs.pendingICE
	cs.pendingICE = nil
	cs.mu.Unlock()

	for _, cand := range pending {
		_ = pc.AddICECandidate(cand)
	}
}

func (cs *consoleSession) attachDataChannel(dc *webrtc.DataChannel, connID string) {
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
			if cs.stopped || cs.connID != connID || cs.rpSession == nil {
				cs.mu.Unlock()
				return
			}
			rp := cs.rpSession
			cs.resetDeadmanLocked(connID)
			cs.mu.Unlock()

			rp.SetControllerState(state)
		})

		dc.OnClose(func() {
			cs.mu.Lock()
			if !cs.stopped && cs.connID == connID {
				cs.zeroControllerLocked()
			}
			cs.mu.Unlock()
		})

	case "control":
		dc.OnOpen(func() {
			cs.mu.Lock()
			if !cs.stopped && cs.connID == connID {
				cs.controlDC = dc
			}
			cs.mu.Unlock()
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
			if cs.stopped || cs.connID != connID {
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
			}
		})

	case "mic":
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if len(msg.Data) < 960 {
				return
			}
			cs.mu.Lock()
			if cs.stopped || cs.connID != connID || cs.rpSession == nil {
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
			if cs.stopped || cs.connID != connID {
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

func (cs *consoleSession) resetDeadmanLocked(connID string) {
	cs.deadmanGen++
	gen := cs.deadmanGen
	if cs.deadmanTimer != nil {
		cs.deadmanTimer.Stop()
	}
	cs.deadmanTimer = time.AfterFunc(inputDeadmanTimeout, func() {
		cs.onDeadmanTimeout(connID, gen)
	})
}

func (cs *consoleSession) onDeadmanTimeout(connID string, gen uint64) {
	cs.mu.Lock()
	if cs.stopped || cs.connID != connID || cs.deadmanGen != gen {
		cs.mu.Unlock()
		return
	}
	rp := cs.rpSession
	cs.mu.Unlock()

	if rp != nil {
		rp.SetControllerState(protocol.ControllerState{})
	}
}

func (cs *consoleSession) zeroControllerLocked() {
	cs.deadmanGen++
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
	cs.graceTimer = time.AfterFunc(disconnectGracePeriod, func() {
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
		send(SignalingEvent{
			Type:    "status",
			State:   "ended",
			Message: "disconnect grace period expired",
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
	send := cs.send
	cs.mu.Unlock()

	if terminal {
		m.mu.Lock()
		if m.sessions[consoleID] == cs {
			delete(m.sessions, consoleID)
		}
		m.mu.Unlock()
		cs.stopAndClose(false)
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
	if !isKeyframe && dc.BufferedAmount() > videoDCMaxBuffered {
		cs.mu.Unlock()
		return
	}
	cs.videoFrameSeq++
	frameID := cs.videoFrameSeq
	timestampMs := uint32(time.Since(cs.videoStartedAt).Milliseconds())
	hdr := cs.settings.HDR
	cs.mu.Unlock()

	chunks := buildVideoChunks(frame, frameID, timestampMs, isKeyframe, hdr, videoChunkMaxPayload)
	for _, chunk := range chunks {
		if err := dc.Send(chunk); err != nil {
			return
		}
	}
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

func (cs *consoleSession) emitIfActive(connID string, ev SignalingEvent) {
	cs.mu.Lock()
	if cs.stopped || cs.connID != connID || cs.send == nil {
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

func readVideoRTCP(sender *webrtc.RTPSender, rp remoteplay.Session) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			return
		}
		if rp == nil {
			continue
		}
		for _, pkt := range pkts {
			switch pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				rp.RequestKeyframe()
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
