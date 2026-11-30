package webrtc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"rplay/internal/protocol"
	"rplay/internal/remoteplay"
)

// fakeEngine is a Remote Play engine that records what the manager does to it
// and lets a test fire engine events on demand.
type fakeEngine struct {
	mu       sync.Mutex
	configs  []remoteplay.SessionConfig
	sessions []*fakeSession
}

type fakeSession struct {
	cb      remoteplay.SessionCallbacks
	states  chan protocol.ControllerState
	stopped atomic.Bool

	mu         sync.Mutex
	pins       []string
	keyboard   []string
	congestion []float64
}

func (e *fakeEngine) Name() string { return "fake" }

func (e *fakeEngine) Discover(context.Context, time.Duration, ...string) ([]protocol.DiscoveredConsole, error) {
	return nil, nil
}

func (e *fakeEngine) Wakeup(context.Context, string, []byte, protocol.ConsoleType) error { return nil }

func (e *fakeEngine) Register(context.Context, protocol.RegisterRequest) (*protocol.RegisteredCredentials, error) {
	return nil, errors.New("not implemented")
}

func (e *fakeEngine) StartSession(_ context.Context, cfg remoteplay.SessionConfig, cb remoteplay.SessionCallbacks) (remoteplay.Session, error) {
	s := &fakeSession{cb: cb, states: make(chan protocol.ControllerState, 256)}
	e.mu.Lock()
	e.configs = append(e.configs, cfg)
	e.sessions = append(e.sessions, s)
	e.mu.Unlock()
	return s, nil
}

func (e *fakeEngine) started() []*fakeSession {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*fakeSession(nil), e.sessions...)
}

func (s *fakeSession) SetControllerState(state protocol.ControllerState) {
	select {
	case s.states <- state:
	default:
	}
}
func (s *fakeSession) SetMicMuted(bool) error  { return nil }
func (s *fakeSession) SendMicPCM([]byte) error { return nil }
func (s *fakeSession) RequestKeyframe()        {}
func (s *fakeSession) SetClientCongestion(loss float64) {
	s.mu.Lock()
	s.congestion = append(s.congestion, loss)
	s.mu.Unlock()
}
func (s *fakeSession) SendSleep() error { return nil }
func (s *fakeSession) Stop() error      { s.stopped.Store(true); return nil }

func (s *fakeSession) SetLoginPIN(pin string) error {
	s.mu.Lock()
	s.pins = append(s.pins, pin)
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) KeyboardSetText(text string) error {
	s.mu.Lock()
	s.keyboard = append(s.keyboard, "text:"+text)
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) KeyboardAccept() error {
	s.mu.Lock()
	s.keyboard = append(s.keyboard, "accept")
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) KeyboardReject() error {
	s.mu.Lock()
	s.keyboard = append(s.keyboard, "reject")
	s.mu.Unlock()
	return nil
}

func (s *fakeSession) Stats() remoteplay.StreamStats {
	return remoteplay.StreamStats{BitrateMbps: 12.5, PacketLossPct: 0.5, FramesLost: 3, FramesRecovered: 7, RTTMs: 4}
}

func (s *fakeSession) recorded() (pins, keyboard []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.pins...), append([]string(nil), s.keyboard...)
}

// waitForButtons waits until the engine receives a controller state with
// exactly these buttons, skipping the neutral states the manager injects.
func (s *fakeSession) waitForButtons(t *testing.T, buttons uint32) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case state := <-s.states:
			if state.Buttons == buttons {
				return
			}
		case <-deadline:
			t.Fatalf("engine never received buttons %#x", buttons)
		}
	}
}

const testConsoleID = "console-test"

var (
	testConsole  = protocol.ConsoleRecord{ID: testConsoleID, Name: "Test PS5", Host: "192.0.2.10", Type: protocol.ConsolePS5}
	testSettings = protocol.StreamSettings{Resolution: "720p", FPS: 60, Codec: "h264"}
)

func newTestManager(t *testing.T, grace time.Duration) (*Manager, *fakeEngine) {
	t.Helper()
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("listen udp4: %v", err)
	}
	tcpLn, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		_ = udpConn.Close()
		t.Fatalf("listen tcp4: %v", err)
	}
	engine := &fakeEngine{}
	mgr, err := NewManager(ManagerConfig{
		UDPConn:         udpConn,
		TCPListener:     tcpLn,
		GracePeriod:     grace,
		IncludeLoopback: true,
	}, engine)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })
	return mgr, engine
}

// testClient plays the browser: one PeerConnection plus whichever signaling
// connection (connID) currently speaks for it.
type testClient struct {
	t      *testing.T
	mgr    *Manager
	connID string

	pc          *webrtc.PeerConnection
	input       *webrtc.DataChannel
	control     *webrtc.DataChannel
	inputOpen   chan struct{}
	controlOpen chan struct{}
	connected   chan struct{}

	mu        sync.Mutex
	sessionID string
	statuses  []SignalingEvent
	answers   int
	resets    int
	control_  []map[string]any // JSON messages received on the control channel
	notify    chan struct{}
}

func newTestClient(t *testing.T, mgr *Manager, connID string) *testClient {
	t.Helper()
	c := &testClient{
		t:           t,
		mgr:         mgr,
		connID:      connID,
		inputOpen:   make(chan struct{}),
		controlOpen: make(chan struct{}),
		connected:   make(chan struct{}, 8),
		notify:      make(chan struct{}, 64),
	}

	media := &webrtc.MediaEngine{}
	if err := media.RegisterDefaultCodecs(); err != nil {
		t.Fatalf("register codecs: %v", err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(media), webrtc.WithSettingEngine(se)).
		NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("new client peer connection: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	c.pc = pc

	for _, kind := range []webrtc.RTPCodecType{webrtc.RTPCodecTypeVideo, webrtc.RTPCodecTypeAudio} {
		if _, err := pc.AddTransceiverFromKind(kind, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatalf("add transceiver: %v", err)
		}
	}

	unordered, noRetransmits := false, uint16(0)
	c.input, err = pc.CreateDataChannel("input", &webrtc.DataChannelInit{Ordered: &unordered, MaxRetransmits: &noRetransmits})
	if err != nil {
		t.Fatalf("create input channel: %v", err)
	}
	var openOnce sync.Once
	c.input.OnOpen(func() { openOnce.Do(func() { close(c.inputOpen) }) })
	c.control, err = pc.CreateDataChannel("control", nil)
	if err != nil {
		t.Fatalf("create control channel: %v", err)
	}
	var controlOnce sync.Once
	c.control.OnOpen(func() { controlOnce.Do(func() { close(c.controlOpen) }) })
	c.control.OnMessage(func(msg webrtc.DataChannelMessage) {
		var decoded map[string]any
		if err := json.Unmarshal(msg.Data, &decoded); err != nil {
			return
		}
		c.mu.Lock()
		c.control_ = append(c.control_, decoded)
		c.mu.Unlock()
		select {
		case c.notify <- struct{}{}:
		default:
		}
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			select {
			case c.connected <- struct{}{}:
			default:
			}
		}
	})
	return c
}

// send is the signaling callback handed to the manager for this client.
func (c *testClient) send(ev SignalingEvent) {
	switch ev.Type {
	case "answer":
		if err := c.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: ev.SDPAnswer}); err != nil {
			c.t.Errorf("set remote description: %v", err)
		}
		c.mu.Lock()
		c.sessionID = ev.SessionID
		c.answers++
		c.mu.Unlock()
	case "ice":
		if ev.Candidate != nil {
			_ = c.pc.AddICECandidate(*ev.Candidate)
		}
	case "reset":
		c.mu.Lock()
		c.resets++
		c.mu.Unlock()
	case "status":
		c.mu.Lock()
		c.statuses = append(c.statuses, ev)
		c.mu.Unlock()
	}
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// offer creates a complete (non-trickle) offer so no client candidates need relaying.
func (c *testClient) offer(iceRestart bool) string {
	c.t.Helper()
	var opts *webrtc.OfferOptions
	if iceRestart {
		opts = &webrtc.OfferOptions{ICERestart: true}
	}
	offer, err := c.pc.CreateOffer(opts)
	if err != nil {
		c.t.Fatalf("create offer: %v", err)
	}
	gathered := webrtc.GatheringCompletePromise(c.pc)
	if err := c.pc.SetLocalDescription(offer); err != nil {
		c.t.Fatalf("set local description: %v", err)
	}
	select {
	case <-gathered:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("ICE gathering did not complete")
	}
	return c.pc.LocalDescription().SDP
}

// placeholderOffer stands in for an SDP offer in requests the manager must
// refuse before it reads the offer. A real one would leave the client's Pion
// PeerConnection with an unanswered local offer, which Pion cannot re-offer over.
const placeholderOffer = "placeholder-offer"

func (c *testClient) startRequest(sdpOffer string, mutate func(*StartRequest)) StartRequest {
	req := StartRequest{
		Console:  testConsole,
		Settings: testSettings,
		SDPOffer: sdpOffer,
		ConnID:   c.connID,
		Owner:    Owner{Login: c.connID + "@example.com"},
		Send:     c.send,
	}
	if mutate != nil {
		mutate(&req)
	}
	return req
}

// start begins a session and waits until media and the input channel are up.
func (c *testClient) start(mutate func(*StartRequest)) {
	c.t.Helper()
	if err := c.mgr.HandleStart(context.Background(), c.startRequest(c.offer(false), mutate)); err != nil {
		c.t.Fatalf("HandleStart(%s): %v", c.connID, err)
	}
	c.waitConnected()
	select {
	case <-c.inputOpen:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("input channel never opened")
	}
}

func (c *testClient) waitConnected() {
	c.t.Helper()
	select {
	case <-c.connected:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("peer connection for %s never connected", c.connID)
	}
}

func (c *testClient) id() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sessionID
}

func (c *testClient) sawStatus(state string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ev := range c.statuses {
		if ev.State == state {
			return true
		}
	}
	return false
}

func (c *testClient) waitStatus(state string) {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for !c.sawStatus(state) {
		select {
		case <-c.notify:
		case <-deadline:
			c.t.Fatalf("%s never received status %q", c.connID, state)
		}
	}
}

// waitControl waits for a control-channel message of the given type that
// satisfies match (nil matches any) and returns it.
func (c *testClient) waitControl(msgType string, match func(map[string]any) bool) map[string]any {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		c.mu.Lock()
		for _, msg := range c.control_ {
			if msg["type"] == msgType && (match == nil || match(msg)) {
				c.mu.Unlock()
				return msg
			}
		}
		c.mu.Unlock()
		select {
		case <-c.notify:
		case <-deadline:
			c.t.Fatalf("%s never received a matching %q control message", c.connID, msgType)
		}
	}
}

func (c *testClient) sendControl(payload string) {
	c.t.Helper()
	select {
	case <-c.controlOpen:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("control channel never opened")
	}
	if err := c.control.SendText(payload); err != nil {
		c.t.Fatalf("send control: %v", err)
	}
}

func (c *testClient) press(buttons uint32, seq uint16) {
	c.t.Helper()
	frame := protocol.EncodeInputFrame(protocol.ControllerState{Seq: seq, Buttons: buttons})
	if err := c.input.Send(frame[:]); err != nil {
		c.t.Fatalf("send input: %v", err)
	}
}

func currentPC(m *Manager) *webrtc.PeerConnection {
	cs := m.getSession(testConsoleID)
	if cs == nil {
		return nil
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.pc
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStartDeliversInput(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)

	if client.id() == "" {
		t.Fatalf("answer carried no session ID")
	}
	client.press(protocol.ButtonCross, 1)
	engine.started()[0].waitForButtons(t, protocol.ButtonCross)

	sessions := mgr.Sessions()
	if len(sessions) != 1 || sessions[0].ConsoleID != testConsoleID || sessions[0].State != "streaming" ||
		!sessions[0].Attached || sessions[0].Owner != "conn-a@example.com" {
		t.Fatalf("unexpected sessions snapshot: %+v", sessions)
	}
}

// A dropped WebSocket must not cost the client its PeerConnection: resuming on a
// new signaling connection keeps the same data channels working.
func TestResumeAfterSignalingDropKeepsInputWorking(t *testing.T) {
	mgr, engine := newTestManager(t, 400*time.Millisecond)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)
	pcBefore := currentPC(mgr)

	mgr.HandleDisconnect(testConsoleID, "conn-a")
	if s := mgr.Sessions(); len(s) != 1 || s[0].Attached || s[0].State != "reconnecting" {
		t.Fatalf("after signaling drop, sessions = %+v", s)
	}

	if err := mgr.HandleResume(testConsoleID, "conn-b", "not-the-session-id", client.send); !errors.Is(err, ErrNotSessionOwner) {
		t.Fatalf("resume with wrong session ID: err = %v, want ErrNotSessionOwner", err)
	}
	if err := mgr.HandleResume(testConsoleID, "conn-b", client.id(), client.send); err != nil {
		t.Fatalf("HandleResume: %v", err)
	}
	client.waitStatus("streaming")

	if currentPC(mgr) != pcBefore {
		t.Fatalf("resume replaced the server PeerConnection")
	}
	client.press(protocol.ButtonTriangle, 2)
	engine.started()[0].waitForButtons(t, protocol.ButtonTriangle)

	// The grace timer started by the drop must have been cancelled.
	time.Sleep(700 * time.Millisecond)
	if s := mgr.Sessions(); len(s) != 1 || !s[0].Attached || s[0].State != "streaming" {
		t.Fatalf("session did not survive past the grace period after resume: %+v", s)
	}
	if engine.started()[0].stopped.Load() {
		t.Fatalf("engine session was stopped despite a successful resume")
	}

	// The old connection is no longer the owner.
	mgr.HandleStop(testConsoleID, "conn-a")
	if len(mgr.Sessions()) != 1 {
		t.Fatalf("stop from the superseded signaling connection ended the session")
	}
}

func TestICERestartOnNewSignalingConnectionReusesPeerConnection(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)
	pcBefore := currentPC(mgr)
	mgr.HandleDisconnect(testConsoleID, "conn-a")

	if err := mgr.HandleICERestart(testConsoleID, "conn-b", "", placeholderOffer, client.send); !errors.Is(err, ErrNotSessionOwner) {
		t.Fatalf("ICE restart without session ID from a new connection: err = %v, want ErrNotSessionOwner", err)
	}
	if err := mgr.HandleICERestart(testConsoleID, "conn-b", client.id(), client.offer(true), client.send); err != nil {
		t.Fatalf("HandleICERestart: %v", err)
	}
	if currentPC(mgr) != pcBefore {
		t.Fatalf("ICE restart replaced the server PeerConnection")
	}
	client.mu.Lock()
	answers, resets := client.answers, client.resets
	client.mu.Unlock()
	if answers != 2 || resets != 0 {
		t.Fatalf("answers = %d, resets = %d; want 2 and 0", answers, resets)
	}

	waitFor(t, "peer connection to be connected after ICE restart", func() bool {
		return client.pc.ConnectionState() == webrtc.PeerConnectionStateConnected &&
			pcBefore.ConnectionState() == webrtc.PeerConnectionStateConnected
	})
	client.press(protocol.ButtonSquare, 3)
	engine.started()[0].waitForButtons(t, protocol.ButtonSquare)
}

func TestSecondDeviceNeedsExplicitTakeover(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	first := newTestClient(t, mgr, "conn-a")
	first.start(func(r *StartRequest) { r.Owner = Owner{Login: "alice@example.com", Name: "Alice"} })

	second := newTestClient(t, mgr, "conn-b")
	err := mgr.HandleStart(context.Background(), second.startRequest(placeholderOffer, nil))
	var busy *BusyError
	if !errors.As(err, &busy) || busy.Owner != "Alice" {
		t.Fatalf("second start without takeover: err = %v, want BusyError owned by Alice", err)
	}
	if first.sawStatus("superseded") {
		t.Fatalf("first client was superseded by a refused start")
	}

	second.start(func(r *StartRequest) { r.Takeover = true })
	first.waitStatus("superseded")
	if len(engine.started()) != 1 {
		t.Fatalf("takeover with identical settings restarted the engine session")
	}
	second.press(protocol.ButtonCircle, 1)
	engine.started()[0].waitForButtons(t, protocol.ButtonCircle)

	// The first client's recovery attempts must not steal the session back.
	if err := mgr.HandleICERestart(testConsoleID, "conn-a", "", placeholderOffer, first.send); !errors.Is(err, ErrNotSessionOwner) {
		t.Fatalf("ICE restart from the superseded client: err = %v, want ErrNotSessionOwner", err)
	}
	staleStart := first.startRequest(placeholderOffer, func(r *StartRequest) { r.SessionID = "stale" })
	if err := mgr.HandleStart(context.Background(), staleStart); !errors.As(err, &busy) {
		t.Fatalf("start from the superseded client: err = %v, want BusyError", err)
	}
	mgr.HandleStop(testConsoleID, "conn-a")
	if s := mgr.Sessions(); len(s) != 1 || s[0].Owner != "conn-b@example.com" {
		t.Fatalf("after takeover, sessions = %+v", s)
	}
}

func TestOrphanedSessionCanBeAdoptedWithoutTakeover(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	first := newTestClient(t, mgr, "conn-a")
	first.start(nil)
	mgr.HandleDisconnect(testConsoleID, "conn-a")

	second := newTestClient(t, mgr, "conn-b")
	second.start(nil)
	if len(engine.started()) != 1 {
		t.Fatalf("adopting an orphaned session restarted the engine session")
	}
	second.press(protocol.ButtonL1, 1)
	engine.started()[0].waitForButtons(t, protocol.ButtonL1)
}

func TestDifferentSettingsRestartTheEngineSession(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	first := newTestClient(t, mgr, "conn-a")
	first.start(nil)
	mgr.HandleDisconnect(testConsoleID, "conn-a")

	second := newTestClient(t, mgr, "conn-b")
	second.start(func(r *StartRequest) { r.Settings.Resolution = "1080p" })

	started := engine.started()
	if len(started) != 2 {
		t.Fatalf("engine sessions started = %d, want 2", len(started))
	}
	if !started[0].stopped.Load() || started[1].stopped.Load() {
		t.Fatalf("expected the first engine session stopped and the second running")
	}
	if s := mgr.Sessions(); len(s) != 1 || s[0].Settings.Resolution != "1080p" {
		t.Fatalf("sessions = %+v", s)
	}
}

func TestGraceExpiryEndsSession(t *testing.T) {
	mgr, engine := newTestManager(t, 200*time.Millisecond)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)

	mgr.HandleDisconnect(testConsoleID, "conn-a")
	waitFor(t, "session to end after the grace period", func() bool { return len(mgr.Sessions()) == 0 })
	waitFor(t, "engine session to be stopped", func() bool { return engine.started()[0].stopped.Load() })

	if err := mgr.HandleResume(testConsoleID, "conn-b", client.id(), client.send); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("resume after expiry: err = %v, want ErrSessionNotFound", err)
	}
}

// When the console ends the session, the engine session must still be stopped
// so its threads and memory are released.
func TestTerminalEngineEventReleasesEngineSession(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)

	session := engine.started()[0]
	session.cb.OnEvent("ended", "console entered sleep")

	client.waitStatus("ended")
	waitFor(t, "engine session to be stopped", func() bool { return session.stopped.Load() })
	if len(mgr.Sessions()) != 0 {
		t.Fatalf("session still listed after the console ended it")
	}
}

func TestSameStreamSettings(t *testing.T) {
	base := protocol.StreamSettings{Resolution: "1080p", FPS: 60, Codec: "h264"}
	same := []protocol.StreamSettings{
		{},
		{Resolution: "1080P", FPS: 0, Codec: " H264 "},
		{Resolution: "1080p", FPS: 60, Codec: "h264", HDR: true}, // HDR is meaningless for H.264
	}
	for _, s := range same {
		if !sameStreamSettings(base, s) {
			t.Errorf("expected %+v to match %+v", s, base)
		}
	}
	different := []protocol.StreamSettings{
		{Resolution: "720p", FPS: 60, Codec: "h264"},
		{Resolution: "1080p", FPS: 30, Codec: "h264"},
		{Resolution: "1080p", FPS: 60, Codec: "h265"},
		{Resolution: "1080p", FPS: 60, Codec: "h264", Bitrate: 15000},
	}
	for _, s := range different {
		if sameStreamSettings(base, s) {
			t.Errorf("expected %+v to differ from %+v", s, base)
		}
	}
	if sameStreamSettings(
		protocol.StreamSettings{Codec: "h265"},
		protocol.StreamSettings{Codec: "h265", HDR: true},
	) {
		t.Errorf("HDR must matter for H.265")
	}
}

// The console asks for the profile's passcode before it streams. The request
// reaches the browser, the answer reaches the engine, and a browser that
// attaches later is told about a request that is still open.
func TestLoginPINRequestIsRelayedAndReplayed(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	first := newTestClient(t, mgr, "conn-a")
	first.start(nil)
	session := engine.started()[0]

	session.cb.OnLoginPINRequest(false)
	first.waitControl("loginPinRequest", func(m map[string]any) bool { return m["incorrect"] == false })

	first.sendControl(`{"type":"loginPin","pin":"1234"}`)
	waitFor(t, "engine to receive the PIN", func() bool {
		pins, _ := session.recorded()
		return len(pins) == 1 && pins[0] == "1234"
	})

	// Wrong PIN: the console asks again. This time nobody is attached yet.
	session.cb.OnLoginPINRequest(true)
	first.waitControl("loginPinRequest", func(m map[string]any) bool { return m["incorrect"] == true })
	mgr.HandleDisconnect(testConsoleID, "conn-a")

	second := newTestClient(t, mgr, "conn-b")
	second.start(nil)
	second.waitControl("loginPinRequest", func(m map[string]any) bool { return m["incorrect"] == true })

	// Once the console streams, the prompt is settled and must not be replayed.
	session.cb.OnEvent("streaming", "")
	mgr.HandleDisconnect(testConsoleID, "conn-b")
	third := newTestClient(t, mgr, "conn-c")
	third.start(nil)
	third.waitControl("stats", nil) // proves the control channel is delivering
	third.mu.Lock()
	defer third.mu.Unlock()
	for _, msg := range third.control_ {
		if msg["type"] == "loginPinRequest" {
			t.Fatalf("a settled PIN request was replayed: %v", msg)
		}
	}
}

func TestKeyboardIsRelayedBothWays(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)
	session := engine.started()[0]

	session.cb.OnKeyboard(remoteplay.KeyboardEvent{Kind: remoteplay.KeyboardOpen})
	client.waitControl("keyboard", func(m map[string]any) bool { return m["event"] == "open" })
	session.cb.OnKeyboard(remoteplay.KeyboardEvent{Kind: remoteplay.KeyboardText, Text: "hel"})
	client.waitControl("keyboard", func(m map[string]any) bool { return m["event"] == "text" && m["text"] == "hel" })

	client.sendControl(`{"type":"keyboard","action":"text","text":"hello"}`)
	client.sendControl(`{"type":"keyboard","action":"accept"}`)
	client.sendControl(`{"type":"keyboard","action":"reject"}`)
	client.sendControl(`{"type":"keyboard","action":"text","text":"` + strings.Repeat("x", maxKeyboardText+1) + `"}`)
	client.sendControl(`{"type":"keyboard","action":"text","text":"after"}`)
	waitFor(t, "engine to receive the keyboard actions", func() bool {
		_, keyboard := session.recorded()
		return len(keyboard) == 4
	})
	_, keyboard := session.recorded()
	want := []string{"text:hello", "accept", "reject", "text:after"} // the oversized text is dropped
	for i := range want {
		if keyboard[i] != want[i] {
			t.Fatalf("keyboard actions = %v, want %v", keyboard, want)
		}
	}

	// An open text field is replayed to a browser that attaches later.
	mgr.HandleDisconnect(testConsoleID, "conn-a")
	second := newTestClient(t, mgr, "conn-b")
	second.start(nil)
	second.waitControl("keyboard", func(m map[string]any) bool { return m["event"] == "open" && m["text"] == "hel" })

	session.cb.OnKeyboard(remoteplay.KeyboardEvent{Kind: remoteplay.KeyboardClose})
	second.waitControl("keyboard", func(m map[string]any) bool { return m["event"] == "close" })
}

func TestConsoleStatsReachTheBrowser(t *testing.T) {
	mgr, _ := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)

	stats := client.waitControl("stats", nil)
	want := map[string]any{
		"bitrateKbps":     float64(12500),
		"packetLossPct":   0.5,
		"framesLost":      float64(3),
		"framesRecovered": float64(7),
		"rttMs":           float64(4),
	}
	for key, value := range want {
		if stats[key] != value {
			t.Errorf("stats[%q] = %v, want %v (full message %v)", key, stats[key], value, stats)
		}
	}
}

// The dead-man timer zeroes the controller when input stops, but never while
// input keeps arriving.
func TestDeadmanTimer(t *testing.T) {
	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(nil)
	session := engine.started()[0]

	// Steady input for longer than the timeout: no neutral state in between.
	stop := time.Now().Add(3 * inputDeadmanTimeout)
	seq := uint16(1)
	client.press(protocol.ButtonCross, seq)
	session.waitForButtons(t, protocol.ButtonCross)
	for time.Now().Before(stop) {
		seq++
		client.press(protocol.ButtonCross, seq)
		time.Sleep(inputDeadmanTimeout / 10)
	}
	for drained := false; !drained; {
		select {
		case state := <-session.states:
			if state.Buttons != protocol.ButtonCross {
				t.Fatalf("controller was zeroed while input was still arriving: %+v", state)
			}
		default:
			drained = true
		}
	}

	// Input stops: the controller is zeroed after the timeout, not before.
	stoppedAt := time.Now()
	session.waitForButtons(t, 0)
	if waited := time.Since(stoppedAt); waited < inputDeadmanTimeout*8/10 {
		t.Fatalf("controller zeroed after %s, before the %s timeout", waited, inputDeadmanTimeout)
	}
}

func TestAutoResolutionSettingsAndInitialBandwidth(t *testing.T) {
	if !sameStreamSettings(
		protocol.StreamSettings{Resolution: "auto", FPS: 60},
		protocol.StreamSettings{Resolution: "AUTO", FPS: 60},
	) {
		t.Fatalf("expected case-insensitive auto settings to match")
	}
	if sameStreamSettings(
		protocol.StreamSettings{Resolution: "auto", FPS: 60},
		protocol.StreamSettings{Resolution: "1080p", FPS: 60},
	) {
		t.Fatalf("auto must not match fixed 1080p")
	}

	mgr, engine := newTestManager(t, time.Minute)
	client := newTestClient(t, mgr, "conn-a")
	client.start(func(req *StartRequest) {
		req.Settings.Resolution = "auto"
		req.InitialBandwidthKbps = 11200
	})

	engine.mu.Lock()
	defer engine.mu.Unlock()
	if len(engine.configs) != 1 {
		t.Fatalf("started %d sessions, want 1", len(engine.configs))
	}
	if engine.configs[0].Settings.Resolution != "auto" {
		t.Errorf("resolution = %q, want auto", engine.configs[0].Settings.Resolution)
	}
	if engine.configs[0].InitialBandwidthKbps != 11200 {
		t.Errorf("InitialBandwidthKbps = %d, want 11200", engine.configs[0].InitialBandwidthKbps)
	}
}
