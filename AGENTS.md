# AGENTS.md — RPlay Engineering Guide

Guidelines and operational conventions for contributors and coding agents working in `/home/dom/dev/RPlay`.

---

## 1. Repository Layout

```text
RPlay/
├── cmd/rplay/                 # CLI entrypoint, flags/env vars, HTTP/WS server wiring
├── internal/
│   ├── chiaki/                # libchiaki CGo bindings (//go:build chiaki) + !chiaki stub
│   ├── config/                # Atomic 0600 JSON persistence (consoles.json, profiles.json, psn.json)
│   ├── protocol/              # Canonical REST/WS DTOs & 42-byte binary input codec
│   ├── psn/                   # Sony Remote Play OAuth code exchange & PSN username lookup
│   ├── remoteplay/            # Engine & Session abstractions + deterministic mock engine
│   ├── server/                # Go 1.22+ HTTP API, coder/websocket signaling, SPA static handler
│   ├── tailscale/             # LocalAPI/interface IP detection, Serve & WhoIs auth, embedded tsnet node
│   └── webrtc/                # Pion v4 Media/SettingEngine, H264Processor, 20s grace peer manager
├── web/
│   ├── embed.go               # //go:embed all:dist
│   ├── public/                # manifest.webmanifest, sw.js, SVG/PNG PWA icons
│   └── src/
│       ├── api/               # Shared TS contract (types.ts) & typed REST client (client.ts)
│       ├── input/             # Canonical codec, SDL_GameControllerDB, profiles, touchpad, Gamepad, WebHID, touch UI
│       ├── stream/            # WebRTC PeerConnection, iOS unlockMedia, Wake Lock, getStats loop
│       └── ui/                # Svelte 5 Runes UI (Dashboard, PairingWizard, PSNLoginModal, StreamView, ControllerModal)
├── deploy/                    # rplay.service (systemd) & tailscale-serve.sh
├── docs/                      # Architecture & protocol deep-dive documentation
├── third_party/chiaki-ng/     # Pinned upstream chiaki-ng submodule (DO NOT edit directly)
├── Dockerfile                 # 3-stage Debian Bookworm build (Vite -> CMake libchiaki + Go CGo -> slim runtime)
├── docker-compose.yml         # Host-networked production compose setup
└── Makefile                   # Local chiaki/web/go/docker build targets
```

---

## 2. Build, Test & Verification Commands

> **Host Environment Note:** Node.js `v24+` and Docker are available on the host; if `go` or C dev libraries (`libssl-dev`, `libopus-dev`, etc.) are not installed directly on the host, run Go checks inside the `golang:1.27-bookworm` container using the shared `rplay-gomodcache` volume.

### Frontend (`web/`)
```bash
npm --prefix web test -- --run     # Vitest unit tests (canonical, sdl_db, profiles, touchpad)
npm --prefix web run check         # svelte-check + TypeScript strict check
npm --prefix web run build         # Production Vite build -> web/dist/
```

### Go Backend (Mock / Non-CGo Tests)
[third_party/go.mod](third_party/go.mod) keeps `third_party/` (including the standalone Go scripts in `third_party/chiaki-ng/scripts/`) out of the `rplay` module, so `./...` and `go mod tidy` only see RPlay packages. Do not delete that file. The commands below still list the package roots explicitly.

```bash
# If Go is installed locally:
go vet ./cmd/... ./internal/... ./web/...
go test -v ./cmd/... ./internal/... ./web/...

# Using Docker (when Go is not installed on host):
docker run --rm -v "$(pwd):/src" -v rplay-gomodcache:/go/pkg/mod -w /src golang:1.27-bookworm \
  sh -c "go vet ./cmd/... ./internal/... ./web/... && go test -v ./cmd/... ./internal/... ./web/..."
```

`go build` inside that container also needs `-e GOFLAGS=-buildvcs=false`: the container runs as root, the checkout belongs to you, and git refuses to report VCS status across that ownership boundary. `go vet` and `go test` are unaffected.

### Full Production Image (`libchiaki` CGo `-tags chiaki` + Embedded PWA)
```bash
docker build -t rplay:dev .

# Live container smoke tests:
docker run --rm -d --name rplay-smoke -p 127.0.0.1:18080:8080 rplay:dev --mock --allow-anonymous --listen 0.0.0.0:8080 --data-dir /tmp/rplay-smoke
curl -fsS http://127.0.0.1:18080/api/health
docker rm -f rplay-smoke
```

---

## 3. Non-Negotiable Engineering Invariants

1. **42-Byte Input Wire Contract Parity:**
   - [internal/protocol/types.go](internal/protocol/types.go), [internal/protocol/input_codec.go](internal/protocol/input_codec.go), and [web/src/input/canonical.ts](web/src/input/canonical.ts) share an exact 42-byte little-endian layout and 19-bit `PSButton` bitmask.
   - Any change to byte offsets, bit positions, clamping, or version MUST update both Go and TypeScript simultaneously and pass both golden-vector unit tests (`input_codec_test.go` and `canonical.test.ts`).
   - Touchpad coordinates are `0..1920` (`X`) and `0..943` (`Y`). Sequence numbers (`uint16`) wrap modulo `65536` (`& 0xffff`) — never clamp `seq`.

2. **`libchiaki` CGo Rules (`internal/chiaki/`):**
   - **Read headers before coding:** Verify exact struct fields, callback typedefs, and enum constants in `third_party/chiaki-ng/lib/include/chiaki/` (`session.h`, `controller.h`, `discovery.h`, `regist.h`, `audio.h`, etc.) before modifying [bridge.h](internal/chiaki/bridge.h), [bridge.c](internal/chiaki/bridge.c), or [engine.go](internal/chiaki/engine.go).
   - **Build-tag discipline:** Keep `//go:build chiaki` on BOTH `bridge.c` and `engine.go`, and `//go:build !chiaki` on `engine_stub.go`. Without `//go:build chiaki` on `bridge.c`, non-CGo builds (`go test`, `go mod tidy`) fail.
   - **Never store Go pointers in C structs:** Pass integer `uintptr_t` registry handles (`sessions[handle]`) across CGo boundaries.
   - **Never block Takion threads:** Copy audio/video payloads immediately inside callbacks and dispatch via bounded Go channels using non-blocking `select { case ch <- x: default: }`.
   - Never edit files inside `third_party/chiaki-ng/`.

3. **iOS Safari PWA & WebRTC Invariants:**
   - **H.264 Parameter Sets:** Every IDR keyframe forwarded to Pion MUST be preceded by SPS (NAL type 7) and PPS (NAL type 8) via `H264Processor`. Pion's `MediaEngine` must retain Constrained Baseline (`42e01f`) and High (`64002a`, `64001f`) profiles with `packetization-mode=1;level-asymmetry-allowed=1`.
   - **Synchronous Media Unlock:** `StreamSession.unlockMedia()` MUST run directly inside a user `onclick`/tap handler so iOS WebKit unlocks `AudioContext` and unmuted `<video playsinline>`.
   - **Service Worker Scope:** [web/public/sw.js](web/public/sw.js) MUST bypass `/api/` and `/ws/` requests; never cache API payloads or intercept WebSocket upgrades.

4. **Tailscale Serve & Embedded `tsnet` Security:**
   - In Serve mode (`WhoIs == nil`), `tailscale.AuthMiddleware` trusts `Tailscale-User-Login`, `Tailscale-User-Name`, and `Tailscale-User-Profile-Pic` ONLY when `RemoteAddr` is loopback (`127.0.0.1` / `::1`) and strips those headers on non-loopback requests. Never relax that check.
   - In embedded `--tsnet` mode (`WhoIs != nil`), `AuthMiddleware` MUST always strip incoming `Tailscale-User-*` headers (even from `127.0.0.1`) and resolve peer identity via `LocalClient.WhoIs`.
   - Note that `tsnet.Server.ListenPacket("udp4", addr)` requires an explicit IP (`<tailscaleIP>:<port>`, not `:<port>`); keep `TSNetNode.ListenUDP` binding `net.JoinHostPort(n.IPv4, ...)`.
   - Keep `RPLAY_LISTEN` bound to `127.0.0.1:8080` when exposing via `tailscale serve`.
   - **Identity is the only authentication.** Requests without a Tailscale identity are rejected unless `AllowAnonymous` is set (`--allow-anonymous`, or implied for a loopback listener with no Tailscale). Requests carrying `Tailscale-Funnel-Request` are always rejected. Never add an endpoint that bypasses `AuthMiddleware`.
   - **Pairing keys never leave the server.** `registKey` and `rpKey` are stored in `consoles.json` only; every API response goes through `ConsoleRecord.Public()`.
   - **Browser request guards ([internal/server/guard.go](internal/server/guard.go)):** state-changing requests pass `http.CrossOriginProtection`, JSON bodies require `Content-Type: application/json`, the WebSocket upgrade verifies `Origin`, and the `Host` header is checked against `hostPolicy` to stop DNS rebinding. Do not reintroduce `InsecureSkipVerify` on the WebSocket.

5. **Go Toolchain Version (`1.27.4+`):**
   - Embedded `tailscale.com/tsnet@v1.106.1` requires Go `>= 1.27.4` (`golang:1.27-bookworm` in `Dockerfile` and local CI). Keep `go.mod` and Docker builder images aligned at `1.27+`.

6. **Svelte 5 & Input Hot Loop Separation:**
   - Use Svelte 5 runes (`$state`, `$derived`, `$effect`, `$props`, `$bindable`) in UI components under `web/src/ui/` and `web/src/input/touch/`.
   - Keep the 120 Hz Gamepad API / WebHID polling, binary encoding, and WebRTC DataChannel transmission in pure TypeScript (`web/src/input/`, `web/src/stream/`) outside reactive Svelte state.
   - `navigator.hid` does not exist in iOS Safari — guard all WebHID access cleanly behind runtime feature detection (`WebHIDManager.isSupported()`).

7. **Engine Interface ([internal/remoteplay/engine.go](internal/remoteplay/engine.go)):**
   - Every `remoteplay.Engine` / `Session` method must be implemented by the libchiaki engine, the mock engine, and the test fakes in `internal/webrtc/manager_test.go` and `internal/server/presence_test.go`.
   - Engines may deliver a terminal `OnEvent` from inside their own shutdown path. Never call `Session.Stop()` synchronously from an engine callback; `handleRemotePlayEvent` stops it on a separate goroutine.
   - A change to `bridge.c` / `bridge.h` is only compiled by the `chiaki` build tag. Check it with `docker build --target chiaki-builder .` (plain `go build` and `go test` skip it).

8. **Licensing:**
   - RPlay links statically against `chiaki-ng` (`AGPL-3.0`). All contributions must be compatible with GNU AGPL v3.0 (with OpenSSL linking exception).
