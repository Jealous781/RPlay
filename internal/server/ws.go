package server

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	pionwebrtc "github.com/pion/webrtc/v4"

	"rplay/internal/protocol"
	"rplay/internal/webrtc"
)

const (
	wsReadLimit    = 1 << 20
	wsWriteTimeout = 5 * time.Second
)

type wsClientMessage struct {
	Type      string                       `json:"type"`
	Settings  protocol.StreamSettings      `json:"settings,omitempty"`
	SDPOffer  string                       `json:"sdpOffer,omitempty"`
	Candidate *pionwebrtc.ICECandidateInit `json:"candidate,omitempty"`
}

func (s *server) handleSessionWS(w http.ResponseWriter, r *http.Request) {
	consoleID := r.PathValue("id")
	if consoleID == "" {
		writeError(w, http.StatusBadRequest, "console id is required")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer conn.CloseNow()

	conn.SetReadLimit(wsReadLimit)

	if _, ok := s.opts.Store.GetConsole(consoleID); !ok {
		errPayload, _ := json.Marshal(webrtc.SignalingEvent{
			Type:    "status",
			State:   "error",
			Message: "console not found",
		})
		writeCtx, cancel := context.WithTimeout(r.Context(), wsWriteTimeout)
		_ = conn.Write(writeCtx, websocket.MessageText, errPayload)
		cancel()
		_ = conn.Close(websocket.StatusPolicyViolation, "console not found")
		return
	}

	ctx := r.Context()
	connID := uuid.NewString()
	sendCh := make(chan webrtc.SignalingEvent, 128)
	writerDone := make(chan struct{})

	var sendMu sync.Mutex
	var closed bool
	sendFn := func(ev webrtc.SignalingEvent) {
		sendMu.Lock()
		defer sendMu.Unlock()
		if closed {
			return
		}
		select {
		case sendCh <- ev:
		default:
		}
	}

	go func() {
		defer close(writerDone)
		for ev := range sendCh {
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			writeCtx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
			err = conn.Write(writeCtx, websocket.MessageText, payload)
			cancel()
			if err != nil {
				return
			}
		}
	}()

	defer func() {
		sendMu.Lock()
		if !closed {
			closed = true
			close(sendCh)
		}
		sendMu.Unlock()
		<-writerDone
	}()

	explicitStop := false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			break
		}

		var msg wsClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			sendFn(webrtc.SignalingEvent{
				Type:    "status",
				State:   "error",
				Message: "invalid signaling message",
			})
			continue
		}

		switch msg.Type {
		case "start":
			rec, ok := s.opts.Store.GetConsole(consoleID)
			if !ok {
				sendFn(webrtc.SignalingEvent{
					Type:    "status",
					State:   "error",
					Message: "console not found",
				})
				continue
			}
			if err := s.opts.WebRTC.HandleStart(ctx, rec, msg.Settings, msg.SDPOffer, connID, sendFn); err != nil {
				sendFn(webrtc.SignalingEvent{
					Type:    "status",
					State:   "error",
					Message: err.Error(),
				})
			}

		case "ice":
			if msg.Candidate != nil {
				if err := s.opts.WebRTC.HandleICECandidate(consoleID, connID, *msg.Candidate); err != nil {
					sendFn(webrtc.SignalingEvent{
						Type:    "status",
						State:   "error",
						Message: err.Error(),
					})
				}
			}

		case "iceRestart":
			if err := s.opts.WebRTC.HandleICERestart(consoleID, connID, msg.SDPOffer, sendFn); err != nil {
				sendFn(webrtc.SignalingEvent{
					Type:    "status",
					State:   "error",
					Message: err.Error(),
				})
			}

		case "stop":
			explicitStop = true
			s.opts.WebRTC.HandleStop(consoleID, connID)

		default:
			sendFn(webrtc.SignalingEvent{
				Type:    "status",
				State:   "error",
				Message: "unknown signaling message type",
			})
		}
	}

	if !explicitStop {
		s.opts.WebRTC.HandleDisconnect(consoleID, connID)
	}
}
