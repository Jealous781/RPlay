package remoteplay

import (
	"context"
	"time"

	"rplay/internal/protocol"
)

// SessionCallbacks receives live media and controller feedback from a console session.
type SessionCallbacks struct {
	OnVideoSample    func(nal []byte, isKeyframe bool)
	OnAudioOpus      func(opus []byte, channels int, sampleRate int)
	OnRumble         func(left, right uint8)
	OnTriggerEffects func(leftMode uint8, leftParams [10]byte, rightMode uint8, rightParams [10]byte)
	OnLED            func(r, g, b uint8)
	OnEvent          func(state string, reason string)
}

// SessionConfig configures a new Remote Play session with a console.
type SessionConfig struct {
	Console  protocol.ConsoleRecord
	Settings protocol.StreamSettings
}

// Session represents an active Remote Play connection to a PS4 or PS5.
type Session interface {
	SetControllerState(state protocol.ControllerState)
	SetMicMuted(muted bool) error
	SendMicPCM(monoPCM []byte) error
	RequestKeyframe()
	SendSleep() error
	Stop() error
}

// Engine abstracts the underlying PlayStation Remote Play implementation (libchiaki or mock).
type Engine interface {
	Name() string
	Discover(ctx context.Context, timeout time.Duration) ([]protocol.DiscoveredConsole, error)
	Wakeup(ctx context.Context, host string, registKey []byte, consoleType protocol.ConsoleType) error
	Register(ctx context.Context, req protocol.RegisterRequest) (*protocol.RegisteredCredentials, error)
	StartSession(ctx context.Context, cfg SessionConfig, cb SessionCallbacks) (Session, error)
}
