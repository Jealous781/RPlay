# RPlay Architecture & Protocol Specification

This document details RPlay's internal data flows, WebRTC configuration, binary input framing, REST/WebSocket APIs, and network port layout.

---

## 1. End-to-End Streaming & Control Flow

```text
Browser / PWA                                RPlay Go Server                              PS4 / PS5
     │                                              │                                         │
     ├─ POST /api/consoles/discover ───────────────►├─ chiaki_discovery_service (UDP 987/9302)┼──► LAN Broadcast
     ├─ POST /api/consoles/register ───────────────►├─ chiaki_regist_start (TCP/UDP 9295) ────┼──► PIN Handshake
     │                                              │  └─ saves hex keys (0600 JSON)          │
     │                                              │                                         │
     ├─ GET /ws/session/{id} (WebSocket upgrade) ──►│                                         │
     ├─ {type:"start", settings, sdpOffer} ────────►├─ Engine.StartSession() ────────────────►│ Takion Session
     │  (pre-created "input" & "control" DCs)       │  ├─ OnVideoSample -> H264Processor ─────┤◄─ H.264 NALUs
     │                                              │  │   (caches SPS/PPS, prepends to IDR)  │
     │                                              │  ├─ OnAudioOpus -> raw Opus 48kHz ──────┤◄─ Raw Opus
     │◄─ {type:"answer", sdpAnswer, sessionId} ─────┤                                         │
     │◄─ {type:"ice"} / {type:"status","streaming"}─┤                                         │
     │                                              │                                         │
     │◄══════════ WebRTC SRTP Video/Audio ══════════╡  TrackLocalStaticSample (Zero Transcode)│
     │  RTCP PLI/FIR ──────────────────────────────►├─ RequestKeyframe() ────────────────────►│ Force IDR
     │                                              │                                         │
     ├── DataChannel "input" (42B LE, unordered) ──►├─ seq check -> SetControllerState() ────►│ Controller Packet
     │                                              │  └─ 500ms deadman -> neutral state      │
     │◄─ DataChannel "control" (JSON, ordered) ─────┼─ OnRumble / pong ◄──────────────────────┤ Rumble Event
     │                                              │                                         │
     │  [iOS app background / network drop]         │                                         │
     ├── WS close / ICE disconnected ──────────────►├─ zeroController() + 20s Grace Timer     │ (Session stays alive)
     ├── reconnect / {type:"iceRestart", sdpOffer} ►├─ cancelGrace + reattach PeerConnection  │
     │                                              ├─ RequestKeyframe() ────────────────────►│ Fresh IDR
```

---

## 2. Media Pipeline (`internal/webrtc/`)

### Video (`H264Processor`)
- **File:** [internal/webrtc/h264.go](internal/webrtc/h264.go)
- Scans incoming Annex-B NAL units delimited by both 4-byte (`00 00 00 01`) and 3-byte (`00 00 01`) start codes, normalizing output NAL units to 4-byte start codes (`TrackLocalStaticSample` expectation).
- Caches the latest **SPS** (`nal_unit_type == 7`) and **PPS** (`nal_unit_type == 8`).
- Whenever an **IDR slice** (`nal_unit_type == 5`) arrives without preceding inline SPS/PPS in the same access unit, injects the cached `[SPS][PPS]` immediately before the first IDR slice. This prevents black screens on iOS Safari's strict hardware H.264 decoder.
- **Pass-through fast path:** when a frame already uses 4-byte start codes and needs no SPS/PPS injection, it is returned byte-for-byte unchanged (a probe pass still refreshes the SPS/PPS cache, but no per-frame re-copy is performed), keeping the hot 60 fps video path free of redundant memcpy.
- **Registered H.264 SDP profiles (`engine.go`):**
  - Payload Type `96`: `level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f` (Constrained Baseline)
  - Payload Type `98`: `level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64002a` (High 4.2)
  - Payload Type `100`: `level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=64001f` (High 3.1)
  - RTCP feedback enabled: `goog-remb`, `ccm fir`, `nack`, `nack pli`.
- RTCP feedback loop reads `*rtcp.PictureLossIndication` and `*rtcp.FullIntraRequest` from Pion's `RTPSender` and invokes `session.RequestKeyframe()`.

### Audio & PS5 Haptics (Zero-Transcode Opus + Rumble Bridge)
- **Files:** [internal/chiaki/bridge.c](internal/chiaki/bridge.c), [internal/chiaki/engine.go](internal/chiaki/engine.go), [internal/webrtc/peer.go](internal/webrtc/peer.go)
- Registers a custom `ChiakiAudioSink` (`header_cb` + `frame_cb`) directly onto `ChiakiSession` rather than decoding via `ChiakiOpusDecoder`.
- Raw 48 kHz stereo Opus frames (`minptime=10;useinbandfec=0`, Payload Type `111`) are pushed straight into Pion's audio `TrackLocalStaticSample`. Inband FEC is disabled to keep audio latency minimal (it is a LAN/Tailscale link with rare loss). Sample `Duration` is parsed dynamically from each packet's RFC 6716 TOC byte via `opusPacketDuration()` (so PS4/PS5 10 ms / 480-sample frames and 20 ms frames both advance RTP timestamps accurately without gaps).
- Registers `chiaki_session_set_haptics_sink()` so PS5 DualSense audio-haptic PCM frames are converted to throttled left/right rumble intensities (`0..255`) alongside legacy `CHIAKI_EVENT_RUMBLE` events, relayed over the `"control"` DataChannel to WebHID controllers, `Gamepad.vibrationActuator` / `hapticActuators`, and optional mobile `navigator.vibrate`.
- **Microphone Passthrough:** When the user taps `MIC ON`, `MicCapturer` (`web/src/stream/mic.ts`) captures browser microphone audio (`getUserMedia` + `AudioContext` via `AudioWorkletNode` with `ScriptProcessorNode` fallback), resamples to 48 kHz `int16` LE mono PCM, batches 480-sample (`960`-byte) 10 ms frames over the unreliable `"mic"` DataChannel, and [internal/chiaki/bridge.c](internal/chiaki/bridge.c) encodes them via `ChiakiOpusEncoder` (`ChiakiAudioSender`) after `chiaki_session_connect_microphone` / `chiaki_session_toggle_microphone`.
- **Optional PS5 HEVC / HDR10 (`VideoDecoder` Mode):** When `Codec = HEVC (PS5)` is selected in the Dashboard, `H265Processor` ([internal/webrtc/h265.go](internal/webrtc/h265.go)) normalizes Annex-B start codes and prepends cached `VPS` (`32`), `SPS` (`33`), and `PPS` (`34`) before IRAP keyframes (`16..21`), then [video_dc.go](internal/webrtc/video_dc.go) fragments frames into <=16 KiB packets with a 12-byte little-endian header (`0x52` magic, keyframe/HDR flags, `frameID`, chunk index/count, ms timestamp) over an ordered `"video"` DataChannel while Opus audio stays on the WebRTC audio track. `HevcVideoRenderer` ([web/src/stream/hevc.ts](web/src/stream/hevc.ts)) reassembles frames, parses `profile_tier_level` from SPS into an `hev1.*` codec string, and decodes via WebCodecs `VideoDecoder` onto `<canvas>`.

### Low-Latency WebRTC Client Tuning
- [web/src/stream/client.ts](web/src/stream/client.ts) adds `recvonly` `video` and `audio` transceivers alongside the `"input"` and `"control"` DataChannels before `createOffer()`, and sets `playoutDelayHint = 0` and `jitterBufferTarget = 0` on incoming `RTCRtpReceiver`s.
- [internal/webrtc/peer.go](internal/webrtc/peer.go) passes wall-clock frame intervals (clamped cleanly) to `videoTrack.WriteSample` so video RTP timestamps remain aligned with audio across 30 fps and 60 fps output.

---

## 3. Canonical 42-Byte Binary Input Frame

Used identically by Go ([internal/protocol/types.go](internal/protocol/types.go), [input_codec.go](internal/protocol/input_codec.go)) and TypeScript ([web/src/api/types.ts](web/src/api/types.ts), [canonical.ts](web/src/input/canonical.ts)) over the `"input"` DataChannel (`ordered: false`, `maxRetransmits: 0`).

### Byte Layout (Little-Endian)

| Offset | Size | Type | Field | Range / Notes |
| :--- | :--- | :--- | :--- | :--- |
| `0` | 1 | `uint8` | `version` | Must be `1` |
| `1` | 1 | `uint8` | `flags` | Bit `0` = `FlagHasTouch` (`0x01`), Bit `1` = `FlagHasIMU` (`0x02`) |
| `2..3` | 2 | `uint16` | `seq` | Wrapping sequence counter (`0..65535`); stale packets (`int16(seq-lastSeq) <= 0`) dropped server-side |
| `4..7` | 4 | `uint32` | `buttons` | 19-bit canonical PlayStation button bitmask (see below) |
| `8..9` | 2 | `int16` | `lx` | Left stick X (`-32768..32767`) |
| `10..11` | 2 | `int16` | `ly` | Left stick Y (`-32768..32767`) |
| `12..13` | 2 | `int16` | `rx` | Right stick X (`-32768..32767`) |
| `14..15` | 2 | `int16` | `ry` | Right stick Y (`-32768..32767`) |
| `16` | 1 | `uint8` | `l2` | Analog L2 trigger (`0..255`) |
| `17` | 1 | `uint8` | `r2` | Analog R2 trigger (`0..255`) |
| `18..23` | 6 | struct | `touch[0]` | `id (u8)`, `active (u8: 0\|1)`, `x (u16 LE: 0..1920)`, `y (u16 LE: 0..943)` |
| `24..29` | 6 | struct | `touch[1]` | `id (u8)`, `active (u8: 0\|1)`, `x (u16 LE: 0..1920)`, `y (u16 LE: 0..943)` |
| `30..35` | 6 | `3×int16` | `gyroX, gyroY, gyroZ` | Raw/scaled angular velocity |
| `36..41` | 6 | `3×int16` | `accelX, accelY, accelZ` | Raw/scaled linear acceleration |

### Button Bitmask (`buttons`, `uint32`)

| Bit | Mask | Constant |
| :--- | :--- | :--- |
| `0` | `0x00000001` | `Cross` |
| `1` | `0x00000002` | `Circle` |
| `2` | `0x00000004` | `Square` |
| `3` | `0x00000008` | `Triangle` |
| `4` | `0x00000010` | `DpadUp` |
| `5` | `0x00000020` | `DpadDown` |
| `6` | `0x00000040` | `DpadLeft` |
| `7` | `0x00000080` | `DpadRight` |
| `8` | `0x00000100` | `L1` |
| `9` | `0x00000200` | `R1` |
| `10` | `0x00000400` | `L2` (digital) |
| `11` | `0x00000800` | `R2` (digital) |
| `12` | `0x00001000` | `L3` |
| `13` | `0x00002000` | `R3` |
| `14` | `0x00004000` | `Options` |
| `15` | `0x00008000` | `Share` (Create) |
| `16` | `0x00010000` | `PS` (Home) |
| `17` | `0x00020000` | `Touchpad` (click) |
| `18` | `0x00040000` | `MicMute` |

---

## 4. HTTP REST, WebSocket & Control DataChannel APIs

### REST Endpoints ([internal/server/server.go](internal/server/server.go))

| Method & Path | Purpose |
| :--- | :--- |
| `GET /api/health` | Returns server status, version, active engine (`chiaki-ng` or `mock`), and Tailscale detection/user identity. |
| `GET /api/psn/account` | Returns the saved 8-byte Base64 PSN Account ID from `psn.json` (or falls back to any paired console record). |
| `DELETE /api/psn/account` | Clears the saved PSN Account ID (`psn.json`). |
| `GET /api/psn/login-url` | Returns Sony's official Remote Play OAuth authorize URL for PlayStation Sign-In. |
| `POST /api/psn/exchange` | Exchanges Sony's redirect URL (`code=`) server-side for the 8-byte Base64 PSN Account ID, saves it (`0600`), and discards OAuth tokens immediately. |
| `POST /api/psn/lookup` | Looks up a public PSN Online ID (`psn.flipscreen.games`), validates/encodes the 8-byte Base64 ID, and saves it (`0600`). |
| `GET /api/consoles` | Lists persisted console records from `consoles.json`. |
| `POST /api/consoles/discover` | Runs a 3s LAN discovery scan, merges results into persistent storage (preserving registration keys), and returns the updated list. |
| `POST /api/consoles/manual` | Adds or updates a console manually by `{ name, host, type }`. |
| `POST /api/consoles/register` | Pairs a console with `{ host, type, psnAccountId, pin, name? }` and stores hex-encoded `registKey` & `rpKey`. |
| `DELETE /api/consoles/{id}` | Stops any active session for `{id}` and removes the console record. |
| `POST /api/consoles/{id}/wake` | Sends a Wake-on-LAN / Remote Play wake packet using the stored registration key. |
| `GET /api/profiles` | Lists saved controller profiles from `profiles.json`. |
| `PUT /api/profiles` | Atomically replaces saved controller profiles (`ControllerProfile[]`). |

### WebSocket Signaling (`GET /ws/session/{id}`)
- **Client → Server:**
  - `{"type":"start","settings":{...},"sdpOffer":"..."}`
  - `{"type":"ice","candidate":{...}}`
  - `{"type":"iceRestart","sdpOffer":"..."}`
  - `{"type":"stop"}`
- **Server → Client:**
  - `{"type":"answer","sdpAnswer":"...","sessionId":"..."}`
  - `{"type":"ice","candidate":{...}}`
  - `{"type":"status","state":"connecting"|"streaming"|"grace"|"ended"|"error","message":"..."}`

### Ordered `"control"` DataChannel (JSON)
- **Client → Server:** `{"type":"keyframe"}`, `{"type":"sleep"}`, `{"type":"mic","enabled":true|false}`, `{"type":"ping","ts":123456}`
- **Server → Client:** `{"type":"rumble","left":180,"right":120}`, `{"type":"adaptiveTrigger","side":"left"|"right","mode":...,"params":[...]}`, `{"type":"led","r":...,"g":...,"b":...}`, `{"type":"pong","ts":123456}`

### Ordered `"video"` DataChannel (Binary, Optional PS5 HEVC / HDR10)
- **Server → Client:** Annex-B H.265/HDR10 frames split into <=16 KiB binary packets prefixed with a 12-byte little-endian header (`magic=0x52`, flags `[keyframe | hdr]`, `frameId`, `chunkIndex`, `chunkCount`, `timestampMs`) and decoded in browser hardware via WebCodecs `VideoDecoder`.

### Unreliable `"mic"` DataChannel (Binary)
- **Client → Server:** 48 kHz mono `int16` little-endian PCM frames (`960` bytes / `480` samples per 10 ms frame) sent with `ordered: false, maxRetransmits: 0`, duplicated to stereo and encoded to 40-byte CBR Opus frames via `ChiakiOpusEncoder`.

---

## 5. Tailscale Serve, Embedded `tsnet` & ICE Networking

- **Mode 1 — Host `tailscale serve` (Default):** `tailscale serve --bg http://127.0.0.1:8080` terminates HTTPS on `*.ts.net` using valid Let's Encrypt certificates and proxies requests over loopback to RPlay, injecting `Tailscale-User-*` identity headers. Pion binds host `0.0.0.0:41642/udp` + `41643/tcp` and advertises the auto-detected `100.x.x.x` Tailscale IP via `SetNAT1To1IPs([tailscaleIP], ICECandidateTypeHost)`.
- **Mode 2 — Embedded `tsnet` (`--tsnet`):** RPlay embeds `tailscale.com/tsnet` ([internal/tailscale/tsnet.go](internal/tailscale/tsnet.go)), opens TLS `:443` (`ListenTLS`) and HTTP `:80` → HTTPS redirect, authenticates users cryptographically via `LocalClient.WhoIs` (stripping any client-supplied `Tailscale-User-*` headers), and injects `tsnetNode.ListenUDP(41642)` + `tsnetNode.ListenTCP(41643)` directly into Pion's `ICEUDPMux` and `ICETCPMux`.
- **Direct Tailnet Routing:** Client devices on the same tailnet send WebRTC UDP/TCP media directly across Tailscale's encrypted WireGuard tunnel (or Tailscale DERP fallback) with no external STUN/TURN server required.

### Network Port Summary

| Port / Protocol | Direction | Component | Purpose |
| :--- | :--- | :--- | :--- |
| `8080/tcp` (localhost) | Tailscale Serve → RPlay | HTTP/WS server | UI assets, REST API, WebSocket signaling (Serve mode) |
| `443/tcp` + `80/tcp` (tailnet IP) | Tailnet Client → `tsnet` | Embedded `tsnet.Server` | Automatic HTTPS TLS + HTTP redirect (`--tsnet` mode) |
| `41642/udp` | Tailnet Client ↔ RPlay | Pion `ICEUDPMux` | WebRTC SRTP media & SCTP DataChannels (host socket or `tsnet.ListenPacket`) |
| `41643/tcp` | Tailnet Client ↔ RPlay | Pion `ICETCPMux` | WebRTC ICE-TCP fallback (host socket or `tsnet.Listen`) |
| `987/udp` (PS4) / `9302/udp` (PS5) | RPlay ↔ LAN Console | `libchiaki` | LAN discovery & standby wake-up |
| `9295/tcp+udp`, `9296-9297/udp` | RPlay ↔ LAN Console | `libchiaki` (Takion) | Pairing handshake, control, video & audio |
