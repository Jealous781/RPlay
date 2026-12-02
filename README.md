# RPlay

**Self-hosted, Tailscale-native PlayStation 4 & PlayStation 5 Remote Play server and Progressive Web App (PWA).**

RPlay bridges your local PS4/PS5 directly to any modern browser over a **zero-transcode WebRTC pipeline** (`libchiaki` → Pion WebRTC v4), exposing a clean HTTPS PWA over **Tailscale Serve** (`https://<host>.<tailnet>.ts.net`) with first-class support for **iOS Safari PWA + Backbone One**, **MFi**, **XInput**, **DInput** (`SDL_GameControllerDB`), **Nintendo**, and **Sony DualShock 4 / DualSense** (including Desktop Chromium **WebHID**).

> **License:** GNU Affero General Public License v3.0 with OpenSSL linking exception ([LICENSE](LICENSE)).

---

## Features

- **Zero-Transcode Media Pipeline:** Streams native PS4/PS5 H.264 NAL units and raw 48 kHz stereo Opus packets (`ChiakiAudioSink`) directly into WebRTC RTP with minimal CPU overhead and sub-frame bridge latency, plus optional PS5 **HEVC (`H.265`) / 10-bit HDR10** via chunked binary `"video"` DataChannel → WebCodecs `VideoDecoder`, **Browser Mic Passthrough** (`"mic"` DataChannel → `ChiakiOpusEncoder`), and **Vibration / PS5 Audio-Haptics** (`haptics_sink` → WebHID / Gamepad rumble).
- **iOS Safari & Hardware Decoder Hardened:** Automatically caches H.264 SPS/PPS parameter sets and prepends them before IDR keyframes (`H264Processor`), implements synchronous gesture-bound `AudioContext` / `<video playsinline>` unlock, and activates Screen Wake Lock.
- **Embedded `tsnet` & Tailscale Serve Native:**
  - **Embedded `--tsnet` mode (recommended):** Boots a dedicated Tailscale node directly inside RPlay (`https://rplay.<tailnet>.ts.net`), terminates automatic Let's Encrypt HTTPS on `:443`, binds WebRTC ICE directly over `tsnet.ListenPacket` / `tsnet.Listen`, and resolves peer identities cryptographically via `LocalClient.WhoIs` — zero host `tailscaled` daemon required.
  - **Host `tailscale serve`:** Auto-detects the host's `100.x.x.x` Tailscale IP via `/var/run/tailscale/tailscaled.sock` (`GET /localapi/v0/status`) or `100.64.0.0/10` network interfaces, and trusts `Tailscale-User-*` Serve headers strictly from loopback (`127.0.0.1` / `::1`).
  - Advertises the Tailscale IP in Pion `NAT1To1IPs` over single multiplexed ports (`41642/udp`, `41643/tcp`) so WebRTC media flows directly across WireGuard without public STUN/TURN servers, with optional `RPLAY_ALLOWED_USERS` allowlist enforcement.
- **20-Second Disconnect Grace Window:** Survives iOS PWA backgrounding and Wi-Fi ↔ 5G transitions by zeroing controller inputs immediately while keeping the PlayStation session alive. The browser resumes its own session on a new WebSocket and restarts ICE on the same PeerConnection, so controller, rumble and video channels come back with it.
- **Wake & Play with Live Status:** The dashboard shows each console's current power state and who is streaming it. Pressing Play on a console in rest mode wakes it, waits until it is ready, then connects. Consoles are probed by address as well as by broadcast, so they are found across subnets and keep their pairing when their IP changes.
- **Console Login PIN:** A passcode-protected PlayStation profile prompts for its PIN in the browser instead of failing.
- **Type from Your Device (optional):** With **Typing: This device** selected, text fields on the console are filled from your phone or desktop keyboard.
- **Both Legs in the HUD:** Alongside the browser's own WebRTC figures, the HUD shows packet loss, lost frames and bitrate for the console → server leg, which tells a LAN problem from a tailnet one.
- **Connection Test:** A one-tap test in the session rail samples both legs for a few seconds and reports latency, packet loss, jitter and throughput for console → server and server → device, then grades the link and names the bottleneck leg. The dashboard also has an idle **server ↔ device** test that measures latency and download throughput against the selected bitrate before starting a stream.
- **Phone Gyro, Fullscreen & Update Prompt:** The side rails have **GYRO** (use the phone's motion sensors as the controller gyro; experimental) and **FULL** (browser fullscreen, where supported). An installed PWA that outlives a server upgrade offers to reload instead of running stale code.
- **Light, Dark or System:** A three-way colour-mode switch in the dashboard header, remembered per device; **System** follows the OS and updates live.
- **Landscape Lock Button:** On touch devices the dashboard header has a rotate button that locks the page to landscape (entering fullscreen where the browser requires it), so you don't have to toggle the device's rotation lock.
- **Controller-Navigable Dashboard:** With a gamepad connected, the D-pad or left stick moves focus, **✕** activates the focused control, and **L1/R1** step through them. The focus ring clears on touch/mouse input, and dialogs pause navigation so the button remapper keeps the pad to itself.
- **One Owner per Console:** A second device that presses Play is told who is streaming and has to choose **Take Over**; the first device is told the session moved instead of fighting for it.
- **Universal Controller Engine:**
  - **Backbone One & MFi:** Built-in chord preset (`Medium Home` `0.2–0.85s` → PS Button, `Long Home` `>= 0.85s` → Hold PS Button, `Medium Capture` `0.2–0.85s` → Touchpad Click, `Long Capture` `>= 0.85s` → Share/Create, `Options + Capture` → PS Home fallback, short taps `< 0.2s` ignored), a toggleable **Full-Screen Virtual Touchpad** (`TOUCH`, default ON on touchscreens), and auto-dimming 16:9 side-margin touch rails (`PillarboxControls`).
  - **Nintendo (Switch Pro / Joy-Con):** Automatic VID `0x057e` detection and positional vs. labeled face-button swap toggle.
  - **DInput & Generic Pads:** Built-in `SDL_GameControllerDB` parser, VID/PID matching (Chromium & Firefox ID formats), radial deadzones, response curves (`linear`, `precise`, `aggressive`), and an interactive browser remapper.
  - **Sony DualSense / DS4 & Switch Pro WebHID:** Opt-in Desktop Chromium WebHID drivers for native 2-point touchpad, 6-axis IMU, PS/MicMute capture, rumble, DualSense lightbar, and adaptive trigger reports.
  - **Keyboard & Mouse:** Detected on first use (or up front on desktops) and played as a DualSense. Every key, mouse button and wheel direction can be rebound (two per action, labelled for the user's keyboard layout), with **Mouse aim** and **Keyboard only** presets. Click the stream to capture the mouse (Pointer Lock; `Esc` releases it). Mouse speed then steers the right stick, as with Steam Input's joystick camera, with sensitivity, a vertical ratio, an anti-deadzone, a response curve, smoothing and raw (unaccelerated) input. Also: a Walk key for half-speed movement, last-key-wins on opposite directions, and Keyboard Lock in Chromium fullscreen so bound keys like `Tab` reach the game. iPhone/iPad Safari lack Pointer Lock, so there the mouse can only press buttons.
  - **Controller-Free Touch Fallback:** Toggleable full on-screen `VirtualDualSense` overlay with floating sticks, a glide D-pad, analog triggers and a central touchpad, laid out side-by-side in landscape and stacked below the video in portrait, with a user-adjustable video position. Its size and opacity can be set per orientation, with left-handed mirroring, floating or fixed stick bases, stick deadzone and response curves, trigger direction and start point, and a drag-to-arrange layout — all in **Controller & Touch Settings** on the dashboard, where the layout editor opens on a preview screen even without a stream.
- **Mock Console Mode (`--mock`):** Built-in deterministic mock PS5 emitting a 30 fps H.264 bitstream, silent 20 ms Opus frames, and `L2+R2` rumble feedback for testing without a physical console.

---

## Architecture

```text
┌──────────────────┐   LAN (UDP 9295-9297, 987/9302)   ┌─────────────────────────────────────┐
│  Local PS4 / PS5 │ ◄───────────────────────────────► │         RPlay Server (Host)         │
│  H.264 + Opus    │   Takion encrypted Remote Play    │                                     │
└──────────────────┘                                   │  ┌───────────────────────────────┐  │
                                                       │  │ libchiaki (chiaki-ng static)  │  │
                                                       │  └──────────────┬────────────────┘  │
                                                       │                 │ Raw NALs / Opus   │
                                                       │                 ▼ (Zero Transcode)  │
                                                       │  ┌───────────────────────────────┐  │
                                                       │  │ Go + Pion WebRTC v4 + HTTP/WS │  │
                                                       │  │ H264Processor · 20s Grace     │  │
                                                       │  │ Embedded Svelte 5 PWA (`dist`)│  │
                                                       │  └──────┬────────────────┬───────┘  │
                                                       └─────────┼────────────────┼──────────┘
                                       Tailscale Serve HTTPS     │                │ Direct Tailnet ICE
                                       (*.ts.net -> 127.0.0.1)   │                │ UDP 41642 / TCP 41643
                                                                 ▼                ▼
                                                       ┌─────────────────────────────────────┐
                                                       │     Browser / Installed PWA         │
                                                       │  iOS Safari · Android · Desktop     │
                                                       │                                     │
                                                       │  • H.264 RTP or HEVC/HDR WebCodecs  │
                                                       │  • "input" DC (42B unreliable)      │
                                                       │  • "control" DC (JSON reliable)     │
                                                       │  • "mic" / "video" DataChannels     │
                                                       │  • Gamepad + SDL DB + WebHID + Touch│
                                                       └─────────────────────────────────────┘
```

For full protocol details, byte layouts, and WebRTC signaling flows, see [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

---

## Quickstart

The published image is self-contained. To build from source instead, `libchiaki` comes from the `third_party/chiaki-ng` git submodule — clone with `--recurse-submodules`, or run this once in an existing clone before building:

```bash
git submodule update --init --recursive
```

### Option 1: Embedded `tsnet` (Recommended)

Run RPlay as its own standalone Tailscale node: automatic HTTPS TLS on `:443`, WebRTC over `tsnet`, and `WhoIs` identity checks — no host Tailscale CLI or `tailscale serve` required.

```bash
# Pull the published multi-arch image (linux/amd64, linux/arm64)
docker pull ghcr.io/domgrimm/rplay:latest

# Headless container enrollment with a Tailscale auth key.
# Omit TS_AUTHKEY to print an interactive auth URL in the logs instead.
docker run -d --name rplay --restart unless-stopped \
  --network host \
  -v "$(pwd)/data:/data" \
  -e RPLAY_TSNET=true \
  -e RPLAY_TSNET_HOSTNAME=rplay \
  -e TS_AUTHKEY="tskey-auth-..." \
  ghcr.io/domgrimm/rplay:latest
```

Open `https://rplay.<tailnet>.ts.net`. Add `-e RPLAY_ALLOWED_USERS="you@example.com"` to limit access to specific tailnet identities.

> Prefer to build from source? Run `docker build -t rplay:dev .` and use `rplay:dev` in place of `ghcr.io/domgrimm/rplay:latest`.

### Option 2: Docker Compose + Host `tailscale serve`

Host networking (`network_mode: host`) is used so RPlay can run PlayStation LAN broadcast discovery (`UDP 987 / 9302`) and bind WebRTC ICE mux ports directly alongside Tailscale.

```bash
# 1. Build and start RPlay (binds 127.0.0.1:8080 by default, stores state in ./data)
docker compose up -d --build

# 2. Expose over HTTPS inside your tailnet via Tailscale Serve
./deploy/tailscale-serve.sh http://127.0.0.1:8080
```

> **Access control:** By default any identified user on your tailnet can use RPlay, and requests without a Tailscale identity (including Tailscale Funnel traffic) are rejected. Edit [docker-compose.yml](docker-compose.yml) to set `RPLAY_ALLOWED_USERS: "you@example.com"` so only your own identity is accepted.

### Option 3: Native Linux + `systemd`

Requires Go 1.27.4+, Node 22+, CMake, Ninja, GCC/build-essential, `pkg-config`, `protobuf-compiler`, `python3-protobuf`, `libssl-dev`, `libopus-dev`, `libjson-c-dev`, `libminiupnpc-dev`, `libevent-dev`, and `zlib1g-dev`.

```bash
# Build headless libchiaki.a, Svelte 5 PWA, and bin/rplay (-tags chiaki)
make build

# Install binary & systemd service
sudo install -m 0755 bin/rplay /usr/local/bin/rplay
sudo useradd --system --home-dir /var/lib/rplay --shell /usr/sbin/nologin rplay
sudo install -m 0644 deploy/rplay.service /etc/systemd/system/rplay.service
sudo systemctl daemon-reload
sudo systemctl enable --now rplay

# Expose via Tailscale Serve
./deploy/tailscale-serve.sh http://127.0.0.1:8080
```

### Option 4: Local Development & `--mock` Mode

Test the full WebRTC pipeline, PWA UI, and controller mapping without a physical PS4/PS5:

```bash
# Build production image (or use `make build-mock` if Go is installed locally)
docker build -t rplay:dev .
docker run --rm -p 127.0.0.1:8080:8080 rplay:dev --mock --allow-anonymous --listen 0.0.0.0:8080 --data-dir /tmp/rplay

# In another terminal, run Vite HMR dev server (proxies /api and /ws -> 127.0.0.1:8080)
cd web && npm run dev
```

---

## Pairing a PlayStation 4 / PlayStation 5

1. On your PS4 or PS5, enable Remote Play:
   - **PS5:** *Settings → System → Remote Play → Enable Remote Play*
   - **PS4:** *Settings → Remote Play Connection Settings → Enable Remote Play*
2. Click **Scan LAN** in RPlay (or **Pair Console** — it automatically scans your LAN, or lets you enter a console IP manually).
3. Under **PlayStation Account**, click **Sign in with PlayStation** (works with 2FA and private profiles; paste the final `redirect` URL to auto-link) or **Lookup by PSN Username** for public PSN profiles. RPlay automatically exchanges and converts your 64-bit numeric PSN user ID to the required 8-byte Base64 Account ID, saves it in `<data-dir>/psn.json` (`0600`) for future pairings, and discards all OAuth tokens immediately.
4. On your console, open **Link Device** (PS5) / **Add Device** (PS4), type the **8-digit PIN** into RPlay, and click **Pair Console**.

Once paired, registration keys are saved atomically (`0600`) in `<data-dir>/consoles.json` so you can wake the console from Rest Mode and stream anytime without re-pairing.

---

## iOS Safari PWA + Backbone One Setup

1. Open your Tailscale Serve URL (`https://<host>.<tailnet>.ts.net`) in **iOS Safari**.
2. Tap **Share → Add to Home Screen** (installing as a standalone PWA unlocks edge-to-edge landscape fullscreen and prevents Safari address bar clutter).
3. Snap your iPhone into your **Backbone One**, launch **RPlay** from the Home Screen, and tap **Play**.
4. Tap the **Tap to Start / Unlock Audio** overlay once — this satisfies iOS WebKit's user-gesture requirement to unlock `AudioContext`, unmuted `<video playsinline>`, and Screen Wake Lock.

### Default Backbone One Controls & Mobile Virtual Touchpad

Because short presses of Backbone's Capture or orange Home button open the Backbone app on iOS and MFi controllers lack a physical touchpad:

| Input / Gesture | PlayStation Action | Notes |
| :--- | :--- | :--- |
| **`Home` (medium press `0.2–0.85s`)** | **PS Button** | Pulses `PSButton.PS` (`100ms`) on release; `< 0.2s` taps ignored |
| **`Home` (long hold `>= 0.85s`)** | **Hold PS Button** | Asserts `PSButton.PS` while held (PS5 Home / Quick Menu) |
| **`Capture` (medium press `0.2–0.85s`)** | **Touchpad Click** | Pulses `PSButton.Touchpad` (`100ms`) on release; `< 0.2s` taps ignored |
| **`Capture` (long hold `>= 0.85s`)** | **Share / Create** | Held until release |
| **`Options` + `Capture`** | **PS Home (Fallback)** | Suppresses Options/Share while chord is held |
| **Full-Screen Virtual Touchpad (`TOUCH`)** | **2-Finger `1920×943` Touchpad + Click** | Default ON on mobile touchscreens: 1/2-finger swipe, tap = positional click, double-tap & hold = held click |
| **Left/Right Pillarbox Rails** | **PS**, **Create**, **TOUCH**, **PAD**, **Mic Mute**, **HUD**, **Fit 16:9 / Fill**, **Fullscreen**, **Gyro**, **Sleep** | Compact corner cards that leave the screen middle free; collapse to a small edge tab (or automatically during controller play); the state is remembered. In portrait the open rails take the pad's place, and closing them brings the pad back |

Chord mode can be toggled or customized per controller inside the **Controller Configuration** modal.

---

## Configuration (CLI Flags & Environment Variables)

| CLI Flag | Environment Variable | Default | Description |
| :--- | :--- | :--- | :--- |
| `--listen` | `RPLAY_LISTEN` | `127.0.0.1:8080` | HTTP/WebSocket listen address (when `--tsnet` is false) |
| `--data-dir` | `RPLAY_DATA_DIR` | `/data` (if writable) else `./data` | Directory for `consoles.json`, `profiles.json`, and `tsnet/` state |
| `--udp-port` | `RPLAY_UDP_PORT` | `41642` | WebRTC `ICEUDPMux` port |
| `--tcp-port` | `RPLAY_TCP_PORT` | `41643` | WebRTC `ICETCPMux` fallback port |
| `--tailscale-ip` | `RPLAY_TAILSCALE_IP` | Auto-detected | Explicit `100.x.x.x` IP advertised via `NAT1To1IPs` |
| `--allowed-users` | `RPLAY_ALLOWED_USERS` | Empty (any identified tailnet user) | Comma-separated Tailscale logins enforced via Serve headers or `WhoIs` |
| `--allow-anonymous` | `RPLAY_ALLOW_ANONYMOUS` | `false` | Serve requests that carry no Tailscale identity. Needed for LAN-only use, tagged devices under Serve, and non-loopback `--listen` without Tailscale. Implied when no Tailscale is detected and `--listen` is loopback |
| `--allowed-hosts` | `RPLAY_ALLOWED_HOSTS` | Empty | Extra hostnames RPlay may be reached under (`rplay.example.com`, `*.example.com`). IP addresses, single-label names, `*.ts.net`, `*.local` and the detected tailnet name are always accepted |
| `--allowed-origins` | `RPLAY_ALLOWED_ORIGINS` | Empty | Extra browser origins (`https://rplay.example.com`) trusted for API writes and WebSockets, for reverse proxies that rewrite the `Host` header |
| `--source-url` | `RPLAY_SOURCE_URL` | Set at build time | Where users of your server can get its source code; shown in the dashboard footer (AGPL §13). Set it if you run a modified build |
| `--version` | — | — | Print the version and exit |
| `--log-level` | `RPLAY_LOG_LEVEL` | `info` | libchiaki log detail: `error`, `warning`, `info`, `debug`, `verbose` |
| `--mock` | `RPLAY_MOCK` | `false` | Force mock Remote Play engine even in `chiaki` builds |
| `--web-dir` | `RPLAY_WEB_DIR` | Embedded `web/dist` | Optional filesystem path overriding embedded SPA assets |
| `--tsnet` | `RPLAY_TSNET` | `false` | Run embedded Tailscale `tsnet` node with HTTPS TLS (`:443`) & `WhoIs` auth |
| `--tsnet-hostname` | `RPLAY_TSNET_HOSTNAME` | `rplay` | Tailnet machine hostname when `--tsnet` is enabled |
| `--tsnet-state-dir` | `RPLAY_TSNET_STATE_DIR` | `<data-dir>/tsnet` | Persistent directory for embedded `tsnet` node identity & TLS certs |
| `--tsnet-authkey` | `RPLAY_TSNET_AUTHKEY` / `TS_AUTHKEY` | Empty (interactive URL) | Tailscale auth key for headless `--tsnet` enrollment |
| `--tsnet-ephemeral` | `RPLAY_TSNET_EPHEMERAL` | `false` | Register `--tsnet` node as ephemeral |
| `--tsnet-control-url` | `RPLAY_TSNET_CONTROL_URL` | Empty (Tailscale SaaS) | Optional custom Tailscale/Headscale control server URL |

---

### Browser-only access over direct UDP

On the RPlay host, set `RPLAY_DIRECT_UDP=true` together with
`RPLAY_STUN_SERVERS=stun:stun.example.com:3478`. You can specify a comma-separated
list of UDP STUN URLs. The server passes the same list to the browser.

The direct mode runs IPv4 UDP ICE, filters TCP and relay candidates, and stops
if the browser cannot verify a selected direct pair. STUN does not guarantee a
connection across all NATs. Pion may use a separate ephemeral UDP socket for a
STUN-derived candidate. The host UDP mux port does not pin the STUN mapping.
Browser HTTP speed tests and the automatic pre-stream download probe are
disabled in this mode. Keep the PS5 Remote Play connection local to the RPlay host.

For a public browser endpoint, also set `RPLAY_PUBLIC_ORIGIN=https://play.example.com`
and `RPLAY_PASSWORD_FILE=/run/secrets/rplay-password`. Put a randomly generated
single-line password of 16–256 bytes in that file and mount it read-only for RPlay.
The HTTPS proxy must preserve the public Host and forward WebSocket upgrades.
Keep the HTTP listener private or secure the proxy-to-origin path with a
restricted and encrypted tunnel. Public login is available only in direct UDP
mode with anonymous access disabled. This mode is independent of Tailscale Serve
and embedded tsnet.

## Controller Support Matrix

| Controller Family | Transport Tier | Supported Capabilities |
| :--- | :--- | :--- |
| **Backbone One / MFi** | Tier 1 (Gamepad API) | Sticks, triggers, face/shoulder/D-pad, Backbone chords, Pillarbox PS/Create/Mute |
| **Xbox / XInput** | Tier 1 (Gamepad API) | Full standard layout + `vibrationActuator` dual-rumble (Chromium/supported browsers) |
| **Nintendo Switch Pro / Joy-Con** | Tier 1 (Gamepad API) + Tier 2 (WebHID) | Auto VID `0x057e` detection, positional vs. labeled face-button swap; Switch Pro gyro via WebHID |
| **DInput / Generic (8BitDo, Logitech, etc.)** | Tier 1 (Gamepad API + `SDL_GameControllerDB`) | VID/PID & hat axis (`h0.*`) mapping + interactive per-button remapper UI |
| **Sony DualSense / Edge / DualShock 4** | Tier 1 (Gamepad API) + Tier 2 (WebHID) | Standard play everywhere (incl. iOS BT); Desktop Chromium WebHID adds 2-point touchpad, 6-axis IMU, PS/Mute, LED, adaptive triggers & rumble |
| **Keyboard & Mouse** | Keyboard events + Pointer Lock | Rebindable keys/mouse buttons/wheel, mouse-to-stick aiming, Walk modifier; mouse aiming needs Pointer Lock (not iOS/iPadOS Safari) |

---

## Releases

Pushing a version tag publishes a multi-arch (`linux/amd64`, `linux/arm64`) image to GitHub Container Registry through [.github/workflows/release.yml](.github/workflows/release.yml):

```bash
git tag v1.0.0 && git push origin v1.0.0
```

Images are public and tagged `1.0.0`, `1.0` and `latest`:

```bash
docker pull ghcr.io/domgrimm/rplay:latest
```

See [Option 1](#option-1-embedded-tsnet-recommended) for a ready-to-run command. The image reports its version and source link in the dashboard footer. For local builds, `make build` and `make docker` take `VERSION=` and `SOURCE_URL=`.

RPlay is licensed under the AGPL, which asks you to offer the source of what you run to the people who use it over the network. If you deploy a modified build, point `--source-url` (or `SOURCE_URL` at build time) at your changes.

---

## Further Documentation

- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — Media pipeline, 42-byte binary frame spec, REST/WS/DataChannel protocols, and port reference
- [AGENTS.md](AGENTS.md) — Developer & AI agent guide, build commands, and strict invariants
- [CONTRIBUTING.md](CONTRIBUTING.md) — Development workflow and hardware test checklist
- [LICENSE](LICENSE) — GNU AGPL v3.0 + OpenSSL linking exception
