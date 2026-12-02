export type ConsoleType = 'PS4' | 'PS5';
export type ConsoleStatus = 'ready' | 'standby' | 'offline' | 'unknown';

export interface ConsoleRecord {
  id: string;
  name: string;
  host: string;
  type: ConsoleType;
  hostId?: string;
  systemVersion?: string;
  status: ConsoleStatus;
  registered: boolean;
  psnAccountId?: string;
  lastSeen?: string;
  createdAt?: string;
}

export interface DiscoveredConsole {
  name: string;
  host: string;
  type: ConsoleType;
  hostId: string;
  systemVersion?: string;
  status: ConsoleStatus;
}

export interface ManualConsoleRequest {
  name: string;
  host: string;
  type: ConsoleType;
}

export interface RegisterRequest {
  host: string;
  type: ConsoleType;
  psnAccountId: string;
  pin: string;
  name?: string;
}

export interface PSNAccount {
  psnAccountId: string;
  numericId?: string;
  onlineId?: string;
  source?: 'oauth' | 'lookup' | 'manual' | 'console' | string;
  updatedAt?: string;
}

export interface PSNLoginURLResponse {
  loginUrl: string;
  redirectPrefix: string;
}

export interface PSNExchangeRequest {
  redirectUrl: string;
}

export interface PSNLookupRequest {
  username: string;
}

export interface StreamSettings {
  resolution: 'auto' | '360p' | '540p' | '720p' | '1080p';
  fps: 30 | 60;
  bitrate: number; // kbps, 0 = auto
  codec: 'h264' | 'h265';
  hdr: boolean;
  // Hand the console's text fields to this device's keyboard instead of the
  // console's on-screen one. Fixed for the life of a session.
  keyboard: boolean;
}

export interface TailscaleStatus {
  detected: boolean;
  mode: 'serve' | 'tsnet' | 'local';
  ip?: string;
  hostname?: string;
  userLogin?: string;
  userName?: string;
  avatarUrl?: string;
}

export interface HealthResponse {
  directUdp?: boolean;
  stunServers?: string[];
  publicLogin?: boolean;
  ok: boolean;
  version: string;
  // Fingerprint of the web app the server currently serves. If it differs from
  // the one this page loaded with, the page is running stale code.
  build?: string;
  engine: string;
  license?: string;
  // Where to get the source code of the running server (AGPL section 13).
  sourceUrl?: string;
  tailscale: TailscaleStatus;
}

export type ControllerKind = 'backbone' | 'mfi' | 'xinput' | 'sony' | 'nintendo' | 'dinput';
export type ResponseCurve = 'linear' | 'precise' | 'aggressive';

export interface ControllerProfile {
  id: string;
  name: string;
  kind: ControllerKind;
  nintendoSwap: boolean;
  deadzoneLeft: number;
  deadzoneRight: number;
  responseCurve: ResponseCurve;
  backboneChordMode: boolean;
  buttonMap?: Record<string, number>;
  updatedAt?: string;
}

// WebSocket signaling messages (/ws/session/{consoleId})
//
// `sessionId` comes from the server's answer and proves ownership of a session
// when the client reconnects. `takeover` claims a console another device is using.
export type SignalingClientMessage =
  | {
      type: 'start';
      settings: StreamSettings;
      initialBandwidthKbps?: number;
      sdpOffer: string;
      sessionId?: string;
      takeover?: boolean;
    }
  | { type: 'resume'; sessionId: string }
  | { type: 'ice'; candidate: RTCIceCandidateInit }
  | { type: 'iceRestart'; sdpOffer: string; sessionId?: string }
  | { type: 'stop' };

// 'waking': the console is being woken from rest mode before the stream starts.
// 'busy': another device is streaming this console; the user may take over.
// 'superseded': another device took this session over.
export type SessionStreamState =
  | 'waking'
  | 'connecting'
  | 'streaming'
  | 'grace'
  | 'busy'
  | 'superseded'
  | 'ended'
  | 'error';

export type SignalingServerMessage =
  | { type: 'answer'; sdpAnswer: string; sessionId: string; resumed?: boolean }
  | { type: 'ice'; candidate: RTCIceCandidateInit }
  // The server's peer connection is gone: rebuild ours and send `start` again.
  | { type: 'reset' }
  | { type: 'status'; state: SessionStreamState; message?: string };

// GET /api/sessions
export interface SessionInfo {
  consoleId: string;
  state: 'connecting' | 'streaming' | 'reconnecting';
  // False while the session waits out its grace period with no browser attached.
  attached: boolean;
  owner?: string;
  startedAt: string;
  settings: StreamSettings;
}

// Reliable "control" DataChannel JSON messages
export type ControlClientMessage =
  | { type: 'keyframe' }
  | { type: 'sleep' }
  | { type: 'ping'; ts: number }
  | { type: 'mic'; enabled: boolean }
  // Answers a loginPinRequest with the console profile's passcode.
  | { type: 'loginPin'; pin: string }
  // Drives the console's open text field.
  | { type: 'keyboard'; action: 'text'; text: string }
  | { type: 'keyboard'; action: 'accept' | 'reject' };

// Console → server leg of the stream, which the browser's own WebRTC stats cannot see.
export interface ConsoleStreamStats {
  bitrateKbps: number;
  packetLossPct: number;
  framesLost: number;
  framesRecovered: number;
  rttMs: number;
}

export type ControlServerMessage =
  | { type: 'rumble'; left: number; right: number }
  | { type: 'adaptiveTrigger'; side: 'left' | 'right'; mode: number; params: number[] }
  | { type: 'led'; r: number; g: number; b: number }
  | { type: 'pong'; ts: number }
  // The console profile is passcode-protected; `incorrect` means the last PIN was rejected.
  | { type: 'loginPinRequest'; incorrect: boolean }
  // The console opened, changed or closed a text field (only with settings.keyboard).
  | { type: 'keyboard'; event: 'open' | 'text' | 'close'; text: string }
  | ({ type: 'stats' } & ConsoleStreamStats);

export interface StreamStats {
  fps: number;
  rttMs: number;
  jitterMs: number;
  bitrateKbps: number;
  packetLossPct: number;
  codec: string;
  resolution: string;
}

// Canonical 42-byte Little-Endian Binary Input Frame Constants & Layout:
//   [0]      version   (uint8 = 1)
//   [1]      flags     (uint8: bit 0 = FLAG_HAS_TOUCH, bit 1 = FLAG_HAS_IMU)
//   [2..3]   seq       (uint16 LE)
//   [4..7]   buttons   (uint32 LE bitmask)
//   [8..15]  lx, ly, rx, ry (4x int16 LE, range -32768..32767)
//   [16..17] l2, r2    (2x uint8, range 0..255)
//   [18..23] touch0:   id (uint8), active (uint8: 0|1), x (uint16 LE, 0..1920), y (uint16 LE, 0..943)
//   [24..29] touch1:   id (uint8), active (uint8: 0|1), x (uint16 LE, 0..1920), y (uint16 LE, 0..943)
//   [30..35] gyroX, gyroY, gyroZ    (3x int16 LE)
//   [36..41] accelX, accelY, accelZ (3x int16 LE)
export const INPUT_FRAME_VERSION = 1;
export const INPUT_FRAME_SIZE = 42;
export const FLAG_HAS_TOUCH = 1 << 0;
export const FLAG_HAS_IMU = 1 << 1;
export const TOUCHPAD_WIDTH = 1920;
export const TOUCHPAD_HEIGHT = 943;

export const PSButton = {
  Cross: 1 << 0,
  Circle: 1 << 1,
  Square: 1 << 2,
  Triangle: 1 << 3,
  DpadUp: 1 << 4,
  DpadDown: 1 << 5,
  DpadLeft: 1 << 6,
  DpadRight: 1 << 7,
  L1: 1 << 8,
  R1: 1 << 9,
  L2: 1 << 10,
  R2: 1 << 11,
  L3: 1 << 12,
  R3: 1 << 13,
  Options: 1 << 14,
  Share: 1 << 15,
  PS: 1 << 16,
  Touchpad: 1 << 17,
  MicMute: 1 << 18,
} as const;
