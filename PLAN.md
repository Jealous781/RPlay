# RPlay Project Plan & Roadmap

This document records the technical architecture decisions, phased implementation status, and remaining verification / enhancement work for **RPlay**.

---

## 1. Goals & Constraints

1. **Zero-transcode LAN-to-Browser streaming:** Stream PS4 and PS5 gameplay (`H.264` + `Opus 48 kHz`) over WebRTC without server-side video decode/re-encode so RPlay runs smoothly on low-power Linux hosts (mini-PCs, NAS boxes, Raspberry Pi, Docker).
2. **Tailscale Serve–native:** Treat `tailscale serve` (`https://<host>.<tailnet>.ts.net` → `127.0.0.1:8080`) as the primary remote access and TLS layer, enabling one-tap PWA installation on iOS/Android/Desktop and loopback identity header verification without managing reverse proxies or public STUN/TURN infrastructure.
3. **Day-1 iOS Safari PWA + Backbone One ergonomics:** Address Apple WebKit's real-world constraints (mandatory SPS/PPS ahead of IDR frames, user-gesture audio/video unlock, Screen Wake Lock, safe-area landscape rails, and missing Touchpad/PS hardware buttons on MFi pads).
4. **Universal controller coverage:** Support MFi, XInput, DInput, Nintendo, and Sony controllers out of the box via a two-tier input engine (universal Gamepad API + `SDL_GameControllerDB` + optional Desktop Chromium WebHID).

---

## 2. Key Architectural Decisions (ADRs)

| Decision | Choice | Rationale |
| :--- | :--- | :--- |
| **Remote Play Protocol Core** | **`libchiaki` (`streetpea/chiaki-ng`) via CGo (`AGPL-3.0`)** | Battle-tested PS4/PS5 discovery, Wake-on-LAN, PIN pairing, Takion crypto, FEC/congestion control, and DualSense support. Isolated behind Go's `remoteplay.Engine` interface alongside a deterministic `mock` engine for hardware-free dev/CI. |
| **Backend & WebRTC Stack** | **Go 1.27 + Pion WebRTC v4** | Pure-Go WebRTC with fine-grained `MediaEngine`, `ICEUDPMux`/`ICETCPMux`, `NAT1To1IPs`, `TrackLocalStaticSample`, RTCP PLI/FIR handling, and single-binary SPA embedding via `embed.FS`. |
| **Frontend Stack** | **Svelte 5 + TypeScript + Tailwind CSS v4** | Minimal compiled bundle (~54.5 KB JS + ~8.9 KB CSS gzipped) for fast iOS PWA cold starts, clean imperative DOM/WebRTC `$effect` lifecycles without React `StrictMode` double-mount traps, while keeping the 120 Hz input/WebRTC core in pure TS. |
| **Audio Pipeline** | **Raw Opus passthrough (`ChiakiAudioSink`)** | Intercepts raw 48 kHz stereo Opus packets before `ChiakiOpusDecoder` decodes them to PCM, avoiding decode→encode CPU burn and latency. |
| **Input Transport** | **42-byte LE binary frames on unordered DataChannel** | `"input"` channel (`ordered: false, maxRetransmits: 0`) avoids TCP/SCTP head-of-line blocking; uint16 sequence numbers drop stale out-of-order frames, and a 500 ms server dead-man timer zeroes stuck inputs. |
| **Tailscale Integration** | **Dual Mode: Host `tailscale serve` + Embedded `tsnet`** | Supports host `tailscale serve` + `/var/run/tailscale/tailscaled.sock` LocalAPI detection by default AND built-in `--tsnet` mode (`tailscale.com/tsnet@v1.106.1` on Go 1.27.4) with TLS `:443`, `WhoIs` auth, and `ListenPacket`/`Listen` ICE muxing. |

---

## 3. Phased Roadmap & Current Status

### Phase 1 — Core Vertical Slice
- [x] Repository scaffold, `AGPL-3.0` + OpenSSL exception (`LICENSE`), `streetpea/chiaki-ng` submodule (`third_party/chiaki-ng`).
- [x] Shared Go/TypeScript contracts: 42-byte canonical input frame (`internal/protocol`, `web/src/input/canonical.ts`), REST DTOs, and WebSocket signaling types.
- [x] Headless `libchiaki` static CMake build (`-DCHIAKI_ENABLE_GUI=OFF`, no Qt/FFmpeg) + CGo bridge (`internal/chiaki/bridge.c`, `engine.go`).
- [x] Deterministic `mock` Remote Play engine (`internal/remoteplay/mock`) streaming 30 fps Annex-B H.264 + silent 20 ms Opus + rumble feedback.
- [x] Pion WebRTC v4 bridge (`internal/webrtc`) with `H264Processor` (SPS/PPS caching & IDR injection), Opus passthrough, RTCP PLI/FIR keyframe forwarding, and atomic `0600` config persistence (`internal/config`).
- [x] **Hardware Validation:** End-to-end live pairing, video/audio streaming, and controller input verified on a physical PS5.

### Phase 2 — Tailscale Serve Native, Embedded `tsnet` & iOS PWA + Backbone One
- [x] Tailscale IP auto-detection (Unix socket LocalAPI `/localapi/v0/status`, `100.64.0.0/10` interface scan, `--tailscale-ip`), `NAT1To1IPs`, `ICEUDPMux` (`:41642`), and `ICETCPMux` (`:41643`).
- [x] Loopback-only `Tailscale-User-*` Serve header auth middleware + `AllowedUsers` allowlist.
- [x] Built-in embedded `tsnet` mode (`--tsnet`) on Go 1.27.4 (`tailscale.com/tsnet@v1.106.1`) with automatic TLS `:443`, HTTP `:80` → HTTPS redirect, `LocalClient.WhoIs` auth, and WebRTC `ICEUDPMux`/`ICETCPMux` over `tsnet.ListenPacket` / `tsnet.Listen`.
- [x] Automated PSN Account ID linking (`internal/psn/`, `PSNLoginModal.svelte`) supporting Sony OAuth redirect exchange, public PSN username lookup, and `0600` persistence (`psn.json`).
- [x] 20-second disconnect grace window + WebSocket/ICE-restart reconnection flow.
- [x] Standalone landscape PWA (`manifest.webmanifest`, `sw.js` bypassing `/api/` and `/ws/`, generated PNG/SVG icons, iOS `apple-mobile-web-app-capable`, `touch-action: none`, synchronous iOS media unlock, Wake Lock).
- [x] Backbone One chord state machine (`Medium Home` → PS, `Long Home` → Hold PS, `Medium Capture` → Touchpad Click, `Long Capture` → Share/Create, `Options+Capture` fallback, `<200ms` taps ignored), Full-Screen Mobile Virtual Touchpad (`ScreenTouchpad.svelte`), and auto-hiding `PillarboxControls` rails + Telemetry HUD (fade out during controller use; reappear on tap/mouse move).
- [x] **Hardware Validation (iOS `--tsnet` + Backbone One):** Installed & streamed live from a PS5 over `*.ts.net` on iPhone with Backbone One.

### Phase 3 — Universal Controller Stack
- [x] `SDL_GameControllerDB` mapping parser + Chromium/Firefox VID/PID parsing + built-in mappings (DualSense, DS4, Switch Pro, Backbone, Xbox, 8BitDo, Logitech F310/F710).
- [x] Nintendo VID `0x057e` auto-detection and positional vs. labeled face-button swap toggle.
- [x] Radial deadzone + response curves (`linear`, `precise`, `aggressive`), `vibrationActuator` rumble relay, and interactive remapper + live stick/trigger/button visualizer (`ControllerModal.svelte`).
- [x] Full multi-touch on-screen `VirtualDualSense` overlay and keyboard fallback.
- [ ] **Hardware Validation:** Physical test pass across XInput, Switch Pro, and DInput controllers on iOS, Android, macOS, and Windows/Linux browsers.

### Phase 4 — WebHID Pro Drivers (Desktop Chromium)
- [x] Opt-in WebHID drivers for DualSense / DualSense Edge (`dualsense.ts`), DualShock 4 (`ds4.ts`), and Switch Pro (`switch_pro.ts`) with automatic Gamepad API VID/PID deduplication.
- [x] End-to-end PS5 adaptive trigger & DualSense lightbar LED relay from `libchiaki` (`CHIAKI_EVENT_TRIGGER_EFFECTS`, `CHIAKI_EVENT_LED_COLOR`) over the `"control"` DataChannel (`adaptiveTrigger`, `led`) into `InputManager.handleControlMessage` / `WebHIDManager`.
- [ ] **Hardware Validation:** Physical test pass verifying wired/Bluetooth DualSense WebHID touchpad, gyro, lightbar, and PS5 adaptive trigger resistance in Desktop Chrome.

### Phase 5 — Deployment, Telemetry & Advanced Media
- [x] Multi-stage production `Dockerfile` (`node:22-bookworm-slim` → `golang:1.27-bookworm` + `chiaki-ng` → `debian:bookworm-slim` non-root runtime), `docker-compose.yml`, `Makefile`, `deploy/rplay.service`, and `deploy/tailscale-serve.sh`.
- [x] Live WebRTC telemetry HUD (`fps`, `rttMs`, `jitterMs`, `bitrateKbps`, `packetLossPct`, codec, resolution) and multi-console management dashboard.
- [x] **Multi-Arch CI:** GitHub Actions CI ([.github/workflows/ci.yml](.github/workflows/ci.yml)) running `vitest`, `svelte-check`, `vite build`, Go `vet`/`test`, and multi-arch `linux/amd64` + `linux/arm64` Docker builds.
- [x] **PS5 HEVC / HDR Pipeline:** Optional PS5 `H.265` / `HDR10` mode via `H265Processor` + chunked binary `"video"` DataChannel → browser WebCodecs `VideoDecoder` (`HevcVideoRenderer`), selectable in Dashboard (`Codec: H.264 | HEVC (PS5)` + `SDR | HDR10`).
- [x] **Browser Mic Passthrough:** Capture `getUserMedia` mono audio in the browser (`AudioWorkletNode` with `ScriptProcessorNode` fallback), resample to 48 kHz `int16` LE PCM over the `"mic"` DataChannel (`ordered: false, maxRetransmits: 0`), and encode 40-byte CBR Opus frames via `ChiakiOpusEncoder` (`ChiakiAudioSender`) for PS4/PS5 voice chat (`MIC ON/OFF` toggle).

### Phase 6 — Hardening & Session Features (see [REVIEW.md](REVIEW.md))
- [x] **Security:** pairing keys kept server-side, Origin/Host/content-type request guards, Tailscale identity required by default, Funnel rejected.
- [x] **Session ownership:** resumable sessions (`resume`, ICE restart on the same PeerConnection), explicit takeover, `GET /api/sessions`, engine session released when the console ends it.
- [x] **Console features:** live power state with unicast discovery, wake-and-connect, login PIN prompt, optional text input from the client device, console → server stream statistics in the HUD.
- [x] **Client additions:** phone gyro (experimental), fullscreen, update prompt, source-code link.
- [x] **Release pipeline:** version and source URL injected at build time, tag-triggered multi-arch image publish.
- [ ] **Hardware Validation:** none of Phase 6 has been exercised against a physical console or on an iPhone. Wake-and-connect, the login PIN, text input, console statistics and phone gyro in particular depend on console and sensor behaviour that the mock engine only approximates.

---

## 4. Verification Matrix

| Check | Status | Coverage |
| :--- | :--- | :--- |
| Frontend unit tests (`vitest --run`) | Verified (57/57 passing) | 42-byte binary codec parity, `SDL_GameControllerDB` parser/IDs, Backbone chords, Nintendo swap, deadzone curves, rumble/DualSense HID, touchpad gestures, mic resampler/batcher, HEVC DataChannel reassembler & SPS parser, stream client reconnect/resume/takeover/wake state machine, phone motion axis mapping |
| TypeScript & Svelte runes (`svelte-check`) | Verified | All `.ts` and `.svelte` modules under `web/src/` (0 errors) |
| Production SPA bundle (`vite build`) | Verified | `web/dist/` embedded into Go binary |
| Go static checks & unit tests (`go vet`, `go test -race`) | Verified | `internal/config`, `internal/protocol`, `internal/psn`, `internal/server` (request guards, key redaction, presence, wake), `internal/tailscale` (identity policy), `internal/webrtc` (session ownership, resume, takeover, grace, PIN/keyboard/stats relays, using a fake engine and a Pion client) |
| Production Docker image (`docker build`) | Verified | Headless static `libchiaki` CMake + Go CGo `-tags chiaki` + embedded Svelte 5 PWA |
| Live container HTTP/API/PWA smoke tests | Verified | `--mock` (`/api/health`, `/api/psn/*`, `/api/consoles/*`, `/api/profiles`, `/`, `/manifest.webmanifest`, `/icons/apple-touch-icon.png`) and `--tsnet` |
| Live PS5 + iPhone `--tsnet` + Backbone session | Verified | Real console pairing, 1080p video, 10 ms Opus audio, and Backbone One controls over Tailscale |
