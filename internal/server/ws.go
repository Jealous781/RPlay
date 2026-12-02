package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	pionwebrtc "github.com/pion/webrtc/v4"

	"rplay/internal/protocol"
	"rplay/internal/tailscale"
	"rplay/internal/webrtc"
)

const (
	wsReadLimit    = 1 << 20
	wsWriteTimeout = 5 * time.Second
)

type wsClientMessage struct {
	Type                 string                       `json:"type"`
	Settings             protocol.StreamSettings      `json:"settings,omitempty"`
	InitialBandwidthKbps int                          `json:"initialBandwidthKbps,omitempty"`
	SDPOffer             string                       `json:"sdpOffer,omitempty"`
	SessionID            string                       `json:"sessionId,omitempty"`
	Takeover             bool                         `json:"takeover,omitempty"`
	Candidate            *pionwebrtc.ICECandidateInit `json:"candidate,omitempty"`
}

// signalingError maps a session manager error to the status event sent to the
// browser. "busy" asks the user whether to take over, "superseded" and "ended"
// tell the client its session is gone, and "error" covers everything else.
func signalingError(err error) webrtc.SignalingEvent {
	ev := webrtc.SignalingEvent{Type: "status", State: "error", Message: err.Error()}
	var busy *webrtc.BusyError
	switch {
	case errors.As(err, &busy):
		ev.State = "busy"
	case errors.Is(err, webrtc.ErrSessionNotFound):
		ev.State = "ended"
		ev.Message = "The Remote Play session is no longer active"
	case errors.Is(err, webrtc.ErrNotSessionOwner):
		ev.State = "superseded"
		ev.Message = "This session is active on another device"
	}
	return ev
}

func (s *server) handleSessionWS(w http.ResponseWriter, r *http.Request) {
	consoleID := r.PathValue("id")
	if consoleID == "" {
		writeError(w, http.StatusBadRequest, "console id is required")
		return
	}

	// Accept verifies that a browser's Origin matches the Host header (or one of
	// the configured origins), which blocks cross-site WebSocket hijacking.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: s.opts.AllowedOrigins,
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
	var owner webrtc.Owner
	if login, name, _, ok := tailscale.UserFromContext(ctx); ok {
		owner = webrtc.Owner{Login: login, Name: name}
	}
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
			// Not fatal for the stream: media does not depend on this message.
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
			err := s.opts.WebRTC.HandleStart(ctx, webrtc.StartRequest{
				Console:              rec,
				Settings:             msg.Settings,
				InitialBandwidthKbps: msg.InitialBandwidthKbps,
				SDPOffer:             msg.SDPOffer,
				ConnID:               connID,
				SessionID:            msg.SessionID,
				Takeover:             msg.Takeover,
				Owner:                owner,
				Send:                 sendFn,
			})
			if err != nil {
				sendFn(signalingError(err))
			}

		case "resume":
			if err := s.opts.WebRTC.HandleResume(consoleID, connID, msg.SessionID, sendFn); err != nil {
				sendFn(signalingError(err))
			}

		case "ice":
			if msg.Candidate != nil {
				// A candidate the stack rejects is not fatal; others may still connect.
				_ = s.opts.WebRTC.HandleICECandidate(consoleID, connID, *msg.Candidate)
			}

		case "iceRestart":
			if err := s.opts.WebRTC.HandleICERestart(consoleID, connID, msg.SessionID, msg.SDPOffer, sendFn); err != nil {
				sendFn(signalingError(err))
			}

		case "stop":
			explicitStop = true
			s.opts.WebRTC.HandleStop(consoleID, connID)
		}
	}

	loginSession, _ := ctx.Value(publicSessionKey{}).(context.Context)
	if loginSession != nil && loginSession.Err() != nil {
		s.opts.WebRTC.HandleStop(consoleID, connID)
	} else if !explicitStop {
		s.opts.WebRTC.HandleDisconnect(consoleID, connID)
	}
}
