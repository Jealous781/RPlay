# Contributing to RPlay

Thank you for contributing to RPlay! This project is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)** with OpenSSL linking exception ([LICENSE](LICENSE)). All contributions are accepted under the same license.

---

## Development Setup

### Prerequisites
- **Node.js 22+** and **npm** (for `web/` Svelte 5 + Vite + Vitest)
- **Docker** (easiest way to build/test Go and headless `libchiaki`, or install Go 1.27.4+ and `libchiaki` C dependencies natively on Linux)

### Fast Frontend + Mock Server Workflow

1. Install frontend dependencies:
   ```bash
   cd web && npm install
   ```
2. Build and launch the mock server (no physical PS4/PS5 required):
   ```bash
   docker build -t rplay:dev .
   docker run --rm -p 127.0.0.1:8080:8080 rplay:dev --mock --allow-anonymous --listen 0.0.0.0:8080 --data-dir /tmp/rplay
   ```
3. Start the Vite dev server with hot reload (proxies `/api` and `/ws` to `127.0.0.1:8080`):
   ```bash
   cd web && npm run dev
   ```

The mock console can also exercise two flows that otherwise need hardware:

- **Login PIN:** start the server with `-e RPLAY_MOCK_LOGIN_PIN=1234`; the stream only begins once that PIN is entered.
- **Text input:** select **Typing: This device** on the dashboard, then press `L3` + `R3` together during a stream to open the mock console's text field.

---

## Checks Required Before Opening a PR

Run all frontend and Go checks before submitting changes:

```bash
# Frontend tests, strict TypeScript + Svelte check, and production build
npm --prefix web test -- --run
npm --prefix web run check
npm --prefix web run build

# Go vet and unit tests (run natively or via golang:1.27-bookworm Docker container)
go vet ./cmd/... ./internal/... ./web/...
go test -v ./cmd/... ./internal/... ./web/...

# Full production container build (compiles headless libchiaki + Go CGo + embedded SPA)
docker build -t rplay:dev .
```

If modifying the 42-byte binary input protocol or button bitmask, verify byte-for-byte parity between `internal/protocol/input_codec_test.go` and `web/src/input/canonical.test.ts`.

---

## Hardware Verification Checklist (Manual)

For changes touching `internal/chiaki/`, `internal/webrtc/`, `web/src/stream/`, or `web/src/input/`, please note which hardware combinations you tested:

- [ ] **Console:** PS5 and/or PS4 LAN discovery, Rest Mode wake, PIN pairing, and live 60 fps streaming
- [ ] **Tailscale Serve + iOS PWA:** Installed on iPhone Home Screen over `https://*.ts.net`, synchronous tap-to-unlock audio/video, Wi-Fi ↔ 5G switch within 20s grace window
- [ ] **Backbone One / MFi:** `Options + Capture` → PS Home, short/long `Capture`, Pillarbox Touchpad swipe & click
- [ ] **Other Controllers:** XInput, Nintendo Switch Pro (positional swap), DInput (`SDL_GameControllerDB` / remapper), Desktop Chromium WebHID (DualSense / DS4)
