package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	pion "github.com/pion/webrtc/v4"

	"rplay/internal/protocol"
	"rplay/internal/webrtc"
)

// These tests drive the real HTTP and WebSocket handlers with a WebRTC client,
// against the mock console: the same path a browser takes, minus the browser.

type e2eServer struct {
	t         *testing.T
	srv       *httptest.Server
	consoleID string
}

func newE2EServer(t *testing.T) *e2eServer {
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

	var mgr *webrtc.Manager
	handler, _ := newTestHandler(t, func(o *Options) {
		mgr, err = webrtc.NewManager(webrtc.ManagerConfig{
			UDPConn:         udpConn,
			TCPListener:     tcpLn,
			GracePeriod:     30 * time.Second,
			IncludeLoopback: true,
		}, o.Engine)
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		o.WebRTC = mgr
	})
	srv := httptest.NewServer(handler)
	t.Cleanup(func() {
		srv.Close()
		_ = mgr.Close()
	})

	e := &e2eServer{t: t, srv: srv}
	var registered protocol.ConsoleRecord
	e.postJSON("/api/consoles/register", registerBody, &registered)
	e.consoleID = registered.ID
	return e
}

func (e *e2eServer) postJSON(path, body string, out any) {
	e.t.Helper()
	resp, err := http.Post(e.srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		e.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("POST %s: status %d", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		e.t.Fatalf("POST %s: decode: %v", path, err)
	}
}

func (e *e2eServer) sessions() []protocol.SessionInfo {
	e.t.Helper()
	resp, err := http.Get(e.srv.URL + "/api/sessions")
	if err != nil {
		e.t.Fatalf("GET /api/sessions: %v", err)
	}
	defer resp.Body.Close()
	var out []protocol.SessionInfo
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		e.t.Fatalf("decode sessions: %v", err)
	}
	return out
}

func (e *e2eServer) waitSessions(what string, cond func([]protocol.SessionInfo) bool) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := e.sessions()
		if cond(got) {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s; sessions = %+v", what, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// e2eClient is one browser: a PeerConnection plus its current WebSocket.
type e2eClient struct {
	t     *testing.T
	e     *e2eServer
	pc    *pion.PeerConnection
	ws    *websocket.Conn
	ctl   *pion.DataChannel
	input *pion.DataChannel

	mu        sync.Mutex
	sessionID string
	statuses  []string
	control   []map[string]any
	videoRTP  int
	notify    chan struct{}
	ctlOpen   chan struct{}
	inputOpen chan struct{}
}

func (e *e2eServer) newClient() *e2eClient {
	e.t.Helper()
	media := &pion.MediaEngine{}
	if err := media.RegisterDefaultCodecs(); err != nil {
		e.t.Fatalf("register codecs: %v", err)
	}
	se := pion.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	pc, err := pion.NewAPI(pion.WithMediaEngine(media), pion.WithSettingEngine(se)).
		NewPeerConnection(pion.Configuration{})
	if err != nil {
		e.t.Fatalf("new peer connection: %v", err)
	}
	c := &e2eClient{
		t: e.t, e: e, pc: pc,
		notify:    make(chan struct{}, 256),
		ctlOpen:   make(chan struct{}),
		inputOpen: make(chan struct{}),
	}
	e.t.Cleanup(func() {
		_ = pc.Close()
		if c.ws != nil {
			_ = c.ws.CloseNow()
		}
	})

	for _, kind := range []pion.RTPCodecType{pion.RTPCodecTypeVideo, pion.RTPCodecTypeAudio} {
		if _, err := pc.AddTransceiverFromKind(kind, pion.RTPTransceiverInit{Direction: pion.RTPTransceiverDirectionRecvonly}); err != nil {
			e.t.Fatalf("add transceiver: %v", err)
		}
	}
	c.input, err = pc.CreateDataChannel("input", nil)
	if err != nil {
		e.t.Fatalf("create input channel: %v", err)
	}
	var inputOnce sync.Once
	c.input.OnOpen(func() { inputOnce.Do(func() { close(c.inputOpen) }) })
	c.ctl, err = pc.CreateDataChannel("control", nil)
	if err != nil {
		e.t.Fatalf("create control channel: %v", err)
	}
	var once sync.Once
	c.ctl.OnOpen(func() { once.Do(func() { close(c.ctlOpen) }) })
	c.ctl.OnMessage(func(msg pion.DataChannelMessage) {
		var decoded map[string]any
		if json.Unmarshal(msg.Data, &decoded) == nil {
			c.mu.Lock()
			c.control = append(c.control, decoded)
			c.mu.Unlock()
			c.wake()
		}
	})
	pc.OnTrack(func(track *pion.TrackRemote, _ *pion.RTPReceiver) {
		if track.Kind() != pion.RTPCodecTypeVideo {
			return
		}
		for {
			if _, _, err := track.ReadRTP(); err != nil {
				return
			}
			c.mu.Lock()
			c.videoRTP++
			c.mu.Unlock()
			c.wake()
		}
	})
	return c
}

func (c *e2eClient) wake() {
	select {
	case c.notify <- struct{}{}:
	default:
	}
}

// videoPackets reads the counter safely; the Pion onTrack goroutine increments
// it while the test goroutine is running.
func (c *e2eClient) videoPackets() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.videoRTP
}

// dial opens a new signaling WebSocket and starts reading from it.
func (c *e2eClient) dial() {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(c.e.srv.URL, "http") + "/ws/session/" + c.e.consoleID
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		c.t.Fatalf("dial signaling: %v", err)
	}
	ws.SetReadLimit(1 << 20)
	c.ws = ws
	go c.readLoop(ws)
}

func (c *e2eClient) readLoop(ws *websocket.Conn) {
	for {
		_, data, err := ws.Read(context.Background())
		if err != nil {
			return
		}
		var msg struct {
			Type      string                 `json:"type"`
			SDPAnswer string                 `json:"sdpAnswer"`
			SessionID string                 `json:"sessionId"`
			Candidate *pion.ICECandidateInit `json:"candidate"`
			State     string                 `json:"state"`
		}
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "answer":
			if err := c.pc.SetRemoteDescription(pion.SessionDescription{Type: pion.SDPTypeAnswer, SDP: msg.SDPAnswer}); err != nil {
				c.t.Errorf("set remote description: %v", err)
			}
			c.mu.Lock()
			c.sessionID = msg.SessionID
			c.mu.Unlock()
		case "ice":
			if msg.Candidate != nil {
				_ = c.pc.AddICECandidate(*msg.Candidate)
			}
		case "status":
			c.mu.Lock()
			c.statuses = append(c.statuses, msg.State)
			c.mu.Unlock()
		}
		c.wake()
	}
}

func (c *e2eClient) send(msg map[string]any) {
	c.t.Helper()
	data, _ := json.Marshal(msg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		c.t.Fatalf("write signaling: %v", err)
	}
}

// offer returns a complete offer; Pion can only make one while no earlier offer is pending.
func (c *e2eClient) offer() string {
	c.t.Helper()
	offer, err := c.pc.CreateOffer(nil)
	if err != nil {
		c.t.Fatalf("create offer: %v", err)
	}
	gathered := pion.GatheringCompletePromise(c.pc)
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

func (c *e2eClient) start(sdp string, extra map[string]any) {
	msg := map[string]any{
		"type":     "start",
		"settings": map[string]any{"resolution": "720p", "fps": 60, "codec": "h264"},
		"sdpOffer": sdp,
	}
	for k, v := range extra {
		msg[k] = v
	}
	c.send(msg)
}

func (c *e2eClient) waitFor(what string, cond func() bool) {
	c.t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		c.mu.Lock()
		ok := cond()
		c.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-c.notify:
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			c.mu.Lock()
			defer c.mu.Unlock()
			c.t.Fatalf("timed out waiting for %s (statuses %v, video packets %d, control %v)",
				what, c.statuses, c.videoRTP, c.control)
		}
	}
}

func (c *e2eClient) sawStatus(state string) func() bool {
	return func() bool {
		for _, s := range c.statuses {
			if s == state {
				return true
			}
		}
		return false
	}
}

func (c *e2eClient) sawControl(msgType string, match func(map[string]any) bool) func() bool {
	return func() bool {
		for _, m := range c.control {
			if m["type"] == msgType && (match == nil || match(m)) {
				return true
			}
		}
		return false
	}
}

func (c *e2eClient) sendInput(state protocol.ControllerState) {
	c.t.Helper()
	select {
	case <-c.inputOpen:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("input channel never opened")
	}
	frame := protocol.EncodeInputFrame(state)
	if err := c.input.Send(frame[:]); err != nil {
		c.t.Fatalf("send input: %v", err)
	}
}

func (c *e2eClient) sendControl(payload string) {
	c.t.Helper()
	select {
	case <-c.ctlOpen:
	case <-time.After(10 * time.Second):
		c.t.Fatalf("control channel never opened")
	}
	if err := c.ctl.SendText(payload); err != nil {
		c.t.Fatalf("send control: %v", err)
	}
}

func TestSignalingEndToEnd(t *testing.T) {
	e := newE2EServer(t)

	// A browser starts a stream: answer, media and console statistics all arrive.
	first := e.newClient()
	first.dial()
	first.start(first.offer(), nil)
	first.waitFor("video from the mock console", func() bool { return first.videoRTP > 5 })
	first.waitFor("console statistics", first.sawControl("stats", nil))
	first.waitFor("a session ID", func() bool { return first.sessionID != "" })
	e.waitSessions("one streaming session", func(s []protocol.SessionInfo) bool {
		return len(s) == 1 && s[0].ConsoleID == e.consoleID && s[0].Attached && s[0].State == "streaming"
	})

	// A second browser is told the console is busy until it asks to take over.
	second := e.newClient()
	second.dial()
	second.start(placeholderSDP, nil)
	second.waitFor(`"busy"`, second.sawStatus("busy"))
	if first.sawStatus("superseded")() {
		t.Fatalf("a refused start superseded the first browser")
	}
	second.start(second.offer(), map[string]any{"takeover": true})
	second.waitFor("video after takeover", func() bool { return second.videoRTP > 5 })
	first.waitFor(`"superseded"`, first.sawStatus("superseded"))

	// The first browser cannot pull the session back.
	first.statuses = nil
	first.send(map[string]any{"type": "iceRestart", "sdpOffer": placeholderSDP})
	first.waitFor(`"superseded" for its recovery attempt`, first.sawStatus("superseded"))
	first.send(map[string]any{"type": "stop"})
	e.waitSessions("the session to survive the old browser's stop", func(s []protocol.SessionInfo) bool {
		return len(s) == 1 && s[0].Attached
	})

	// The owner's WebSocket drops; the session waits, detached.
	_ = second.ws.CloseNow()
	e.waitSessions("a detached session", func(s []protocol.SessionInfo) bool {
		return len(s) == 1 && !s[0].Attached && s[0].State == "reconnecting"
	})

	// It reconnects and resumes with its session ID: no new offer, same media.
	second.statuses = nil
	packetsBefore := second.videoPackets()
	second.dial()
	second.send(map[string]any{"type": "resume", "sessionId": "not-mine"})
	second.waitFor(`"superseded" for a wrong session ID`, second.sawStatus("superseded"))
	second.send(map[string]any{"type": "resume", "sessionId": second.sessionID})
	second.waitFor(`"streaming" after resume`, second.sawStatus("streaming"))
	second.waitFor("video to keep flowing after resume", func() bool { return second.videoRTP > packetsBefore+5 })
	e.waitSessions("an attached session again", func(s []protocol.SessionInfo) bool {
		return len(s) == 1 && s[0].Attached && s[0].State == "streaming"
	})

	// Stop ends it; resuming afterwards reports the session as gone.
	second.send(map[string]any{"type": "stop"})
	e.waitSessions("no sessions", func(s []protocol.SessionInfo) bool { return len(s) == 0 })
	third := e.newClient()
	third.dial()
	third.send(map[string]any{"type": "resume", "sessionId": second.sessionID})
	third.waitFor(`"ended" for a finished session`, third.sawStatus("ended"))
}

func TestLoginPINEndToEnd(t *testing.T) {
	t.Setenv("RPLAY_MOCK_LOGIN_PIN", "4321")
	e := newE2EServer(t)

	client := e.newClient()
	client.dial()
	client.start(client.offer(), nil)

	// The console holds the stream until it gets the right PIN.
	client.waitFor("a login PIN request", client.sawControl("loginPinRequest", func(m map[string]any) bool {
		return m["incorrect"] == false
	}))
	if client.videoPackets() != 0 {
		t.Fatalf("video arrived before the PIN was entered")
	}

	client.sendControl(`{"type":"loginPin","pin":"0000"}`)
	client.waitFor("a rejected PIN to be asked for again", client.sawControl("loginPinRequest", func(m map[string]any) bool {
		return m["incorrect"] == true
	}))

	client.sendControl(`{"type":"loginPin","pin":"4321"}`)
	client.waitFor("video after the correct PIN", func() bool { return client.videoRTP > 5 })
}

func TestMockKeyboardEndToEnd(t *testing.T) {
	e := newE2EServer(t)
	client := e.newClient()
	client.dial()

	offer := client.offer()
	client.send(map[string]any{
		"type":     "start",
		"settings": map[string]any{"resolution": "720p", "fps": 60, "codec": "h264", "keyboard": true},
		"sdpOffer": offer,
	})
	client.waitFor("video", func() bool { return client.videoRTP > 5 })

	// L3 + R3 opens the mock console's text field.
	client.sendInput(protocol.ControllerState{Seq: 1, Buttons: protocol.ButtonL3 | protocol.ButtonR3})

	client.waitFor("the text field to open", client.sawControl("keyboard", func(m map[string]any) bool {
		return m["event"] == "open"
	}))
	client.sendControl(`{"type":"keyboard","action":"text","text":"hello"}`)
	client.waitFor("the typed text to be echoed", client.sawControl("keyboard", func(m map[string]any) bool {
		return m["event"] == "text" && m["text"] == "hello"
	}))
	client.sendControl(`{"type":"keyboard","action":"accept"}`)
	client.waitFor("the text field to close", client.sawControl("keyboard", func(m map[string]any) bool {
		return m["event"] == "close"
	}))
}

// placeholderSDP stands in for an offer in requests the server refuses before reading it.
const placeholderSDP = "placeholder-offer"
