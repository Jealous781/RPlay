package remoteplay

import (
	"context"
	"time"

	"rplay/internal/protocol"
)

// Keyboard event kinds reported through SessionCallbacks.OnKeyboard.
const (
	KeyboardOpen  = "open"  // the console opened a text field
	KeyboardText  = "text"  // the text in the field changed
	KeyboardClose = "close" // the console closed the text field
)

// KeyboardEvent reports the state of the console's on-screen keyboard. It is
// only delivered for sessions started with StreamSettings.Keyboard enabled.
type KeyboardEvent struct {
	Kind string
	Text string
}

// StreamStats describes the console → server leg of a session, which the
// browser cannot see in its own WebRTC statistics.
type StreamStats struct {
	// BitrateMbps is the video bitrate measured over the last frames received.
	BitrateMbps float64
	// PacketLossPct is the packet loss reported to the console, 0..100.
	PacketLossPct float64
	// FramesLost counts video frames that could not be recovered since the session started.
	FramesLost uint64
	// FramesRecovered counts video frames rebuilt by forward error correction.
	FramesRecovered uint64
	// RTTMs is the round-trip time to the console in milliseconds.
	RTTMs float64
}

// SessionCallbacks receives live media and controller feedback from a console session.
type SessionCallbacks struct {
	OnVideoSample    func(nal []byte, isKeyframe bool)
	OnAudioOpus      func(opus []byte, channels int, sampleRate int)
	OnRumble         func(left, right uint8)
	OnTriggerEffects func(leftMode uint8, leftParams [10]byte, rightMode uint8, rightParams [10]byte)
	OnLED            func(r, g, b uint8)
	OnEvent          func(state string, reason string)
	// OnLoginPINRequest fires when the console profile is protected by a login
	// passcode. The session waits until SetLoginPIN is called. incorrect is true
	// when the previously supplied PIN was rejected.
	OnLoginPINRequest func(incorrect bool)
	OnKeyboard        func(ev KeyboardEvent)
}

// SessionConfig configures a new Remote Play session with a console.
type SessionConfig struct {
	Console  protocol.ConsoleRecord
	Settings protocol.StreamSettings
	// InitialBandwidthKbps is an optional pre-stream throughput estimate (kbps)
	// used when Settings.Resolution is "auto".
	InitialBandwidthKbps int
}

// Session represents an active Remote Play connection to a PS4 or PS5.
type Session interface {
	SetControllerState(state protocol.ControllerState)
	SetMicMuted(muted bool) error
	SendMicPCM(monoPCM []byte) error
	RequestKeyframe()
	// SetClientCongestion relays downstream (server -> browser) packet loss
	// (0..1) so adaptive consoles (PS5) can scale bitrate/resolution on the fly.
	SetClientCongestion(loss float64)
	SendSleep() error
	// SetLoginPIN answers an OnLoginPINRequest with the profile's passcode digits.
	SetLoginPIN(pin string) error
	// KeyboardSetText replaces the text in the console's open text field.
	KeyboardSetText(text string) error
	// KeyboardAccept confirms the text field (the console's "Done").
	KeyboardAccept() error
	// KeyboardReject dismisses remote text entry so the console shows its own keyboard.
	KeyboardReject() error
	// Stats returns the latest console-side stream statistics.
	Stats() StreamStats
	Stop() error
}

// Engine abstracts the underlying PlayStation Remote Play implementation (libchiaki or mock).
type Engine interface {
	Name() string
	// Discover listens for consoles for the given time. Besides broadcasting on
	// every local network, it probes each of hosts directly, which finds consoles
	// on other subnets and on networks that drop broadcasts.
	Discover(ctx context.Context, timeout time.Duration, hosts ...string) ([]protocol.DiscoveredConsole, error)
	Wakeup(ctx context.Context, host string, registKey []byte, consoleType protocol.ConsoleType) error
	Register(ctx context.Context, req protocol.RegisterRequest) (*protocol.RegisteredCredentials, error)
	StartSession(ctx context.Context, cfg SessionConfig, cb SessionCallbacks) (Session, error)
}
