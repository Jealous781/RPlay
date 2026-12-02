package protocol

import "time"

// ConsoleType identifies the PlayStation hardware generation.
type ConsoleType string

const (
	ConsolePS4 ConsoleType = "PS4"
	ConsolePS5 ConsoleType = "PS5"
)

// ConsoleStatus describes the discovered or cached power state of a console.
type ConsoleStatus string

const (
	StatusReady   ConsoleStatus = "ready"
	StatusStandby ConsoleStatus = "standby"
	StatusOffline ConsoleStatus = "offline"
	StatusUnknown ConsoleStatus = "unknown"
)

// ConsoleRecord represents a discovered and/or registered PlayStation console.
type ConsoleRecord struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Host         string        `json:"host"`
	Type         ConsoleType   `json:"type"`
	HostID       string        `json:"hostId,omitempty"`
	SystemVer    string        `json:"systemVersion,omitempty"`
	Status       ConsoleStatus `json:"status"`
	Registered   bool          `json:"registered"`
	PSNAccountID string        `json:"psnAccountId,omitempty"` // Base64 8-byte PSN account ID
	RegistKey    string        `json:"registKey,omitempty"`    // Hex-encoded rp_regist_key
	RPKey        string        `json:"rpKey,omitempty"`        // Hex-encoded 16-byte rp_key
	LastSeen     time.Time     `json:"lastSeen,omitempty"`
	CreatedAt    time.Time     `json:"createdAt,omitempty"`
}

// Public returns a copy that is safe to send to API clients. The pairing keys
// let anyone holding them start a Remote Play session, and the browser never
// needs them, so they stay on the server.
func (c ConsoleRecord) Public() ConsoleRecord {
	c.RegistKey = ""
	c.RPKey = ""
	return c
}

// DiscoveredConsole is a live LAN discovery response.
type DiscoveredConsole struct {
	Name      string        `json:"name"`
	Host      string        `json:"host"`
	Type      ConsoleType   `json:"type"`
	HostID    string        `json:"hostId"`
	SystemVer string        `json:"systemVersion,omitempty"`
	Status    ConsoleStatus `json:"status"`
}

// ManualConsoleRequest adds a console manually by host/IP.
type ManualConsoleRequest struct {
	Name string      `json:"name"`
	Host string      `json:"host"`
	Type ConsoleType `json:"type"`
}

// RegisterRequest contains the inputs for 8-digit PIN registration.
type RegisterRequest struct {
	Host         string      `json:"host"`
	Type         ConsoleType `json:"type"`
	PSNAccountID string      `json:"psnAccountId"`
	PIN          string      `json:"pin"`
	Name         string      `json:"name,omitempty"`
}

// RegisteredCredentials holds the keys obtained from console registration.
type RegisteredCredentials struct {
	ConsoleName string      `json:"consoleName"`
	HostID      string      `json:"hostId"`
	Type        ConsoleType `json:"type"`
	RegistKey   []byte      `json:"registKey"`
	RPKey       []byte      `json:"rpKey"`
}

// PSNAccount stores the linked PlayStation Network Account ID used for console pairing.
type PSNAccount struct {
	PSNAccountID string    `json:"psnAccountId"`        // Base64 8-byte little-endian PSN Account ID
	NumericID    string    `json:"numericId,omitempty"` // Decimal 64-bit unsigned PSN Account ID
	OnlineID     string    `json:"onlineId,omitempty"`  // PSN Username / Online ID (when known)
	Source       string    `json:"source,omitempty"`    // "oauth" | "lookup" | "manual" | "console"
	UpdatedAt    time.Time `json:"updatedAt,omitempty"`
}

// PSNLoginURLResponse returns Sony's official Remote Play OAuth sign-in URL.
type PSNLoginURLResponse struct {
	LoginURL       string `json:"loginUrl"`
	RedirectPrefix string `json:"redirectPrefix"`
}

// PSNExchangeRequest carries the final Sony OAuth redirect URL (or raw authorization code).
type PSNExchangeRequest struct {
	RedirectURL string `json:"redirectUrl"`
}

// PSNLookupRequest requests a public PSN Online ID -> Account ID lookup.
type PSNLookupRequest struct {
	Username string `json:"username"`
}

// StreamSettings configures resolution, frame rate, and bitrate for a session.
type StreamSettings struct {
	Resolution string `json:"resolution"` // "auto" | "360p" | "540p" | "720p" | "1080p"
	FPS        int    `json:"fps"`        // 30 | 60
	Bitrate    int    `json:"bitrate"`    // kbps, 0 = auto
	Codec      string `json:"codec"`      // "h264" (default) | "h265"
	HDR        bool   `json:"hdr"`
	// Keyboard asks the console to hand text entry to the client instead of
	// showing its own on-screen keyboard.
	Keyboard bool `json:"keyboard,omitempty"`
}

// SessionInfo describes a live streaming session for display. It deliberately
// omits the session ID, which the owning client uses to resume.
type SessionInfo struct {
	ConsoleID string `json:"consoleId"`
	// State is "connecting", "streaming" or "reconnecting" (inside the grace period).
	State string `json:"state"`
	// Attached reports whether a browser currently owns the session. A detached
	// session is waiting out its grace period and can be picked up by anyone.
	Attached  bool           `json:"attached"`
	Owner     string         `json:"owner,omitempty"`
	StartedAt time.Time      `json:"startedAt"`
	Settings  StreamSettings `json:"settings"`
}

// TailscaleStatus reports Tailscale Serve / tailnet detection and user identity.
type TailscaleStatus struct {
	Detected  bool   `json:"detected"`
	Mode      string `json:"mode"` // "serve" | "tsnet" | "local"
	IP        string `json:"ip,omitempty"`
	Hostname  string `json:"hostname,omitempty"`
	UserLogin string `json:"userLogin,omitempty"`
	UserName  string `json:"userName,omitempty"`
	AvatarURL string `json:"avatarUrl,omitempty"`
}

// HealthResponse is returned by GET /api/health.
type HealthResponse struct {
	DirectUDP   bool     `json:"directUdp,omitempty"`
	STUNServers []string `json:"stunServers,omitempty"`
	PublicLogin bool     `json:"publicLogin,omitempty"`
	OK          bool     `json:"ok"`
	Version     string   `json:"version"`
	// Build identifies the web app bundle this server serves. A browser that
	// loaded a different one is running stale code and should reload.
	Build  string `json:"build,omitempty"`
	Engine string `json:"engine"`
	// License and SourceURL tell network users which license covers the server
	// and where to get the source of the running build (AGPL section 13).
	License   string          `json:"license"`
	SourceURL string          `json:"sourceUrl,omitempty"`
	Tailscale TailscaleStatus `json:"tailscale"`
}

// ControllerProfile stores per-controller remapping, chords, and tuning.
type ControllerProfile struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Kind              string            `json:"kind"` // "backbone" | "mfi" | "xinput" | "sony" | "nintendo" | "dinput"
	NintendoSwap      bool              `json:"nintendoSwap"`
	DeadzoneLeft      float64           `json:"deadzoneLeft"`
	DeadzoneRight     float64           `json:"deadzoneRight"`
	ResponseCurve     string            `json:"responseCurve"` // "linear" | "precise" | "aggressive"
	BackboneChordMode bool              `json:"backboneChordMode"`
	ButtonMap         map[string]uint32 `json:"buttonMap,omitempty"`
	UpdatedAt         time.Time         `json:"updatedAt,omitempty"`
}

// Canonical 42-byte Little-Endian Binary Input Frame Constants & Layout:
//
// Byte offsets (identical in Go internal/protocol and TypeScript web/src/input/canonical.ts):
//
//	[0]     version   (uint8 = 1)
//	[1]     flags     (uint8: bit 0 = FlagHasTouch, bit 1 = FlagHasIMU)
//	[2..3]  seq       (uint16 LE)
//	[4..7]  buttons   (uint32 LE bitmask)
//	[8..15] lx, ly, rx, ry (4x int16 LE, range -32768..32767; Y down is positive or normalized consistently)
//	[16..17] l2, r2   (2x uint8, range 0..255)
//	[18..23] touch0:  id (uint8), active (uint8: 0|1), x (uint16 LE, 0..1920), y (uint16 LE, 0..943)
//	[24..29] touch1:  id (uint8), active (uint8: 0|1), x (uint16 LE, 0..1920), y (uint16 LE, 0..943)
//	[30..35] gyroX, gyroY, gyroZ    (3x int16 LE)
//	[36..41] accelX, accelY, accelZ (3x int16 LE)
const (
	InputFrameVersion uint8 = 1
	InputFrameSize          = 42

	FlagHasTouch uint8 = 1 << 0
	FlagHasIMU   uint8 = 1 << 1

	TouchpadWidth  uint16 = 1920
	TouchpadHeight uint16 = 943
)

// PlayStation canonical button bitmask bits (uint32).
const (
	ButtonCross     uint32 = 1 << 0
	ButtonCircle    uint32 = 1 << 1
	ButtonSquare    uint32 = 1 << 2
	ButtonTriangle  uint32 = 1 << 3
	ButtonDpadUp    uint32 = 1 << 4
	ButtonDpadDown  uint32 = 1 << 5
	ButtonDpadLeft  uint32 = 1 << 6
	ButtonDpadRight uint32 = 1 << 7
	ButtonL1        uint32 = 1 << 8
	ButtonR1        uint32 = 1 << 9
	ButtonL2        uint32 = 1 << 10
	ButtonR2        uint32 = 1 << 11
	ButtonL3        uint32 = 1 << 12
	ButtonR3        uint32 = 1 << 13
	ButtonOptions   uint32 = 1 << 14
	ButtonShare     uint32 = 1 << 15
	ButtonPS        uint32 = 1 << 16
	ButtonTouchpad  uint32 = 1 << 17
	ButtonMicMute   uint32 = 1 << 18
)

// TouchPoint represents a single DualShock4 / DualSense touchpad finger contact.
type TouchPoint struct {
	ID     uint8  `json:"id"`
	Active bool   `json:"active"`
	X      uint16 `json:"x"`
	Y      uint16 `json:"y"`
}

// ControllerState is the canonical PlayStation controller state carried over WebRTC.
type ControllerState struct {
	Seq     uint16        `json:"seq"`
	Buttons uint32        `json:"buttons"`
	LX      int16         `json:"lx"`
	LY      int16         `json:"ly"`
	RX      int16         `json:"rx"`
	RY      int16         `json:"ry"`
	L2      uint8         `json:"l2"`
	R2      uint8         `json:"r2"`
	Touches [2]TouchPoint `json:"touches"`
	HasIMU  bool          `json:"hasImu"`
	GyroX   int16         `json:"gyroX"`
	GyroY   int16         `json:"gyroY"`
	GyroZ   int16         `json:"gyroZ"`
	AccelX  int16         `json:"accelX"`
	AccelY  int16         `json:"accelY"`
	AccelZ  int16         `json:"accelZ"`
}
