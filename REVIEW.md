# RPlay Project Review

**Reviewed:** 2026-11-27, against the repository as it stood before its first commit (chiaki-ng pinned at `43728af`).
**Status updated:** 2026-11-27, after the fixes and features below were implemented. Everything marked fixed or implemented is in the working tree on top of the initial commit `0c1d78f`.

## Summary

The review found three groups of problems and recommended a set of features:

1. The repository could not be committed correctly (section 1). **Fixed.**
2. The API leaked console pairing keys and had no cross-origin protection (section 2). **Fixed.**
3. Several session-lifecycle bugs, one of which probably broke reconnect after iOS backgrounding (section 3). **The session bugs are fixed; four unrelated bugs are still open.**
4. Recommended features (section 4). **Implemented, except two smaller items.**

Nothing below has been run against a physical console or on an iPhone, and the new screens have not been opened in a browser. What "verified" means for each item is stated next to it.

## Status at a glance

| # | Item | Status | Verified by |
| :--- | :--- | :--- | :--- |
| 1 | Repository could not be committed correctly | Fixed | Fresh clone builds, vets and tests; image builds |
| 2.1 | Pairing keys sent to the browser | Fixed | Go tests; probe of the real binary |
| 2.2 | No Origin or Host validation | Fixed | Go tests; probe of the real binary |
| 2.3 | Anonymous access by default | Fixed | Go tests; probe of the real binary |
| 3.1 | Session leak when the console ends the session | Fixed | Go test with a fake engine |
| 3.2 | Reconnect after a WebSocket drop | Fixed | Go and client tests; end-to-end test with a WebRTC client. Not on a device |
| 3.3 | Two devices fight over one console | Fixed | Same as 3.2 |
| 3.4 | HEVC can freeze permanently | **Open** | — |
| 3.5 | Saved profiles cause runaway recursion | **Open** | — |
| 3.6 | Keyboard capture is app-wide | **Open** | — |
| 3.7 | Terminal statuses not terminal on the client | Fixed | Client tests |
| 3.8 | Console status goes stale | Fixed | Go tests |
| 3.9 | Smaller issues | Partly addressed | See section 3.9 |
| 4.1 | Wake-and-connect with live status | Implemented | Go tests; client tests. Needs a real console |
| 4.2 | Console login PIN prompt | Implemented | End-to-end test against the mock console. Needs a real console |
| 4.3 | Text input passthrough (opt-in) | Implemented | End-to-end test against the mock console. Needs a real console |
| 4.4 | Explicit session ownership | Implemented | Same as 3.2 |
| 4.5 | Console-side stream statistics | Implemented | Go test of the relay. Real values need a console |
| 4.6 | Release pipeline and source link | Implemented | Version and source link checked in a built image; workflows linted, never run |
| 4.7 | Smaller additions | 3 of 5 implemented | See section 4.7 |
| 5 | Test gaps | Partly closed | 54 Go tests (was 25), 57 frontend tests (was 33) |

## How this was checked

**The original review**

| Area | Method |
| :--- | :--- |
| Go / C backend (`cmd/`, `internal/`) | Read in full |
| Frontend (`web/`) | Reviewed by a subagent; the code behind every finding in sections 1–3 was then re-read |
| Security findings | Confirmed with `curl` against a throwaway `--mock` container |

**The fixes and features**

| Check | Result |
| :--- | :--- |
| `go vet ./...`, `gofmt`, `go mod tidy -diff` | Clean |
| `go test -race ./...` | 54 tests pass, repeated runs |
| `vitest` | 57 tests pass |
| `svelte-check` | 0 errors, 0 warnings |
| C bridge against libchiaki (`-tags chiaki`) | Compiles and links with no warnings |
| Production Docker image | Builds; starts in mock mode; API and web app smoke-tested |
| End-to-end over the real HTTP and WebSocket handlers | A WebRTC client receives video from the mock console and exercises takeover, resume, login PIN and text input |
| GitHub Actions workflows | Pass `actionlint`; **never run** |
| Real PS4/PS5, iPhone, Backbone One | **Not tested** |
| New UI in a browser | **Not tested** (no browser could reach the development host) |

---

## 1. Repository could not be committed — fixed

The repository had no commits. A plain `git add .` would have produced a broken repository.

| Problem | Fix |
| :--- | :--- |
| **The entrypoint was gitignored.** A bare `rplay` pattern in `.gitignore` matched the `cmd/rplay/` directory. | Patterns anchored to `/rplay` and `/rplay-mock` |
| **`web/dist/.gitkeep` did not exist**, so `//go:embed all:dist` failed on a fresh clone. | Created. Vite empties `dist/` on every build, so a copy in `web/public/.gitkeep` restores it |
| **chiaki-ng was not a submodule**, although CI checks out with `submodules: recursive`. | Registered in `.gitmodules`; the README tells users to initialise it |
| **`go.mod` was polluted** by standalone Go scripts inside chiaki-ng. | `third_party/go.mod` excludes the directory; `go mod tidy` removed the two stray dependencies and `./...` is now safe |

---

## 2. Security — fixed

### 2.1 Console pairing keys were sent to the browser

`GET /api/consoles` and every other console response returned `registKey` and `rpKey`. The frontend never read them.

**Fix:** every response goes through `ConsoleRecord.Public()` ([types.go](internal/protocol/types.go)), which drops them. They stay in `consoles.json`.

### 2.2 No Origin or Host validation

The WebSocket accepted any `Origin`, state-changing POSTs accepted `text/plain` bodies from other sites, and any `Host` header was served. Because authentication is network identity, any web page open on a tailnet device could make blind requests, and a browser on the RPlay host was exposed to DNS rebinding.

**Fix** ([guard.go](internal/server/guard.go)):

- State-changing requests go through Go's `http.CrossOriginProtection`.
- The WebSocket upgrade checks `Origin` against `Host`.
- JSON bodies must be `Content-Type: application/json`.
- The `Host` header must be an IP, a single-label name, a private suffix (`*.ts.net`, `*.local`, …), the detected tailnet name, or listed in `--allowed-hosts`.
- Responses carry `nosniff`, `X-Frame-Options: DENY`, `frame-ancestors 'none'`, `Referrer-Policy: no-referrer` and `Cross-Origin-Resource-Policy: same-origin`.

A full Content-Security-Policy was not added, because it could not be tested in a browser.

### 2.3 Anonymous access was the default

With no allowlist, requests without a Tailscale identity were served, including Tailscale Funnel traffic.

**Fix** ([tailscale.go](internal/tailscale/tailscale.go)): requests without an identity are rejected unless `--allow-anonymous` is set. It is implied only when no Tailscale is detected and `--listen` is loopback. Funnel requests are always rejected. Startup logs the active policy and warns when anonymous access is reachable from the network.

---

## 3. Bugs

### 3.1 Session leak when the console ends the session — fixed

A terminal engine event stopped the WebRTC side but never stopped the engine session, leaking its thread, C memory and three goroutines on every Sleep, power-off or connect error.

**Fix:** the engine session is stopped on a separate goroutine. It cannot be stopped on the event's own goroutine, because the mock engine delivers that event from inside its shutdown path and would deadlock. A session that ends during startup is released too.

### 3.2 Reconnect after a WebSocket drop — fixed

The client kept its PeerConnection and sent `iceRestart` on a new WebSocket. The server treated the new socket as a stranger and built a fresh PeerConnection, which never learned about the client's already-open data channels. Video could return while input stayed dead. iOS backgrounding takes this path.

**Fix:** see 4.4. The server now keeps its PeerConnection across signaling reconnects and performs a true ICE restart.

### 3.3 Two devices fight over one console — fixed

A second `start` silently took the session, and the first client's recovery took it back. A reattach also ignored new stream settings, so switching codec inside the grace window gave a black screen.

**Fix:** see 4.4. A request for different settings now restarts the Remote Play session.

### 3.4 HEVC can freeze permanently — open

- **Decoder errors are unrecoverable.** The error callback only sets `waitingForKeyframe` ([hevc.ts](web/src/stream/hevc.ts)). A new decoder is created, but `configuredCodec` still holds the old value, so it is never configured and every later frame is dropped.
- **Delta frames are dropped without recovery** in three places, none of which requests a keyframe: the client backpressure guard in `hevc.ts`, the server DataChannel buffer guard in `sendVideoDataChannel` ([peer.go](internal/webrtc/peer.go)), and a full video channel in `goOnVideoSample` ([engine.go](internal/chiaki/engine.go), which affects H.264 too). PlayStation streams do not send periodic IDR frames.

### 3.5 Saved controller profiles cause runaway recursion — open

`GamepadPoller.setProfile` fires `onControllersChange`, whose handler calls `setProfile` again ([gamepad.ts](web/src/input/gamepad.ts), `applySavedProfiles` in [App.svelte](web/src/App.svelte)). Once a saved profile matches a connected pad, each poll makes thousands of re-entrant calls. Saving a profile also deletes every other profile of the same kind, and saves from two devices overwrite each other.

### 3.6 Keyboard capture is app-wide — open

The input manager starts at app mount and calls `preventDefault()` for Enter, Space, arrows, WASD and others ([manager.ts](web/src/input/manager.ts)), so Enter on a focused dashboard button does nothing. Modifiers are not checked.

The new PIN and text fields are unaffected, because the handler already skips editable elements.

### 3.7 Terminal statuses were not terminal on the client — fixed

On `ended` or `error` the client only cleared a timer, then drifted into the reconnect flow and lost the reason.

**Fix:** `ended`, `error` and `superseded` tear the session down and keep the server's message. The client also clears its own "reconnecting" banner when media recovers without the server having noticed.

### 3.8 Console status went stale — fixed

Status only changed on a manual scan, and a console that stopped answering kept its last status.

**Fix:** see 4.1.

### 3.9 Smaller issues

| Issue | Status |
| :--- | :--- |
| Dashboard showed "Sent wake packet" even when the wake call failed | Fixed |
| A long-lived PWA kept running old JavaScript after a server upgrade | Fixed (4.7, update prompt) |
| iOS may leave `<video>` paused after backgrounding | Addressed: the client calls `play()` when the page becomes visible. Not tested on iOS |
| `SetControllerState` writes `prevMic` and `micMuted` under a read lock ([engine.go](internal/chiaki/engine.go)) | Open |
| The dead-man timer allocates a new timer for every input frame ([peer.go](internal/webrtc/peer.go)) | Open |
| libchiaki logs at debug level to stdout with no way to turn it down ([bridge.c](internal/chiaki/bridge.c)) | Open |
| `envInt` and `envBool` silently fall back on invalid values ([main.go](cmd/rplay/main.go)) | Open |
| The systemd unit's `Documentation=` URL is a placeholder ([rplay.service](deploy/rplay.service)) | Open |
| The Docker image has no `HEALTHCHECK`; a bind-mounted `./data` owned by another UID is not writable | Open |
| "Reconnect" does not re-acquire the screen wake lock; an early `MicCapturer` failure leaves the microphone open; the service worker never prunes old bundles | Open (reported by the frontend review, not re-read) |
| DualSense/DS4 on iOS may be classified as MFi; Bluetooth DualSense over WebHID may stay in simple-report mode | Open (suspected, needs a device) |

---

## 4. Recommended features

### 4.1 Wake-and-connect with live status — implemented

- The dashboard shows each console's live power state and refreshes it every five seconds. The server only probes while a dashboard is asking ([presence.go](internal/server/presence.go)).
- Each stored console address is probed directly as well as by broadcast, which finds consoles on other subnets and on container networks.
- A console that changes IP keeps its pairing; a console that misses two probes shows as offline.
- Pressing Play on a console in rest mode wakes it, waits until it reports ready, then connects. The button reads **Wake & Play**.

**Not verified:** the wake timings (resend every 5s, 2s settle, 75s limit) are estimates that need a real console.

### 4.2 Console login PIN prompt — implemented

A passcode-protected profile now prompts for its PIN in the browser. A wrong PIN asks again. The request is remembered per session, so a browser that connects after the console asked still sees it.

Set `RPLAY_MOCK_LOGIN_PIN=1234` to try it against the mock console.

### 4.3 Text input passthrough — implemented, off by default

With **Typing: This device** selected on the dashboard, text fields on the console are filled from the device's keyboard. **Use Console Keyboard** hands the field back.

It is opt-in because it changes how the console behaves and has not been tried on hardware. In `--mock` mode, press `L3` + `R3` to open the mock text field.

### 4.4 Explicit session ownership — implemented

- The session ID in the server's answer is the owner's resume credential. A new WebSocket presents it with `resume`, and the server keeps the same PeerConnection.
- A second device is told who is streaming and has to choose **Take Over**. The first device is told the session moved and does not reconnect.
- `GET /api/sessions` lists live sessions; the dashboard shows **In use** and **Session paused** badges.

The protocol table is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

### 4.5 Console-side stream statistics — implemented

The HUD shows packet loss, lost frames and bitrate for the console → server leg, next to the browser's own figures for the server → browser leg. Values come from libchiaki's counters once per second.

**Not done:** structured logging and a log-level flag.

### 4.6 Release pipeline and source link — implemented

- `VERSION` and `SOURCE_URL` are injected at build time (Dockerfile, Makefile). `rplay --version` prints the version.
- [release.yml](.github/workflows/release.yml) publishes a multi-arch image to GitHub Container Registry on a `v*` tag.
- CI builds each architecture on a native runner, checks `gofmt`, and runs `go test -race ./...`.
- The dashboard footer shows the version, the license and a source-code link (AGPL section 13). `--source-url` overrides it for modified builds.

**Not verified:** the workflows have only been linted. They assume an `ubuntu-24.04-arm` runner is available; set the repository variable `ARM64_RUNNER` to `ubuntu-24.04` to fall back to emulation.

### 4.7 Smaller additions

| Item | Status |
| :--- | :--- |
| Phone gyro via `DeviceMotion` | Implemented as **GYRO** in the HUD, marked experimental. The axis mapping is unit-tested against the DualSense convention, but the signs have not been confirmed on a phone |
| Fullscreen API | Implemented as **FULL** in the HUD where the browser supports it (not iPhone Safari) |
| PWA update prompt | Implemented: the server fingerprints the web app it serves and the dashboard offers a reload when it changes |
| Gamepad navigation of the dashboard and overlays | Not done |
| Evaluate HEVC over an RTP track | Not done |

---

## 5. Test gaps

| Area | Before | Now |
| :--- | :--- | :--- |
| Session manager ([peer.go](internal/webrtc/peer.go)) | None | 12 tests: start, resume, ICE restart, takeover, orphan adoption, settings change, grace expiry, engine release, PIN, keyboard, stats |
| HTTP handlers | PSN only | Key redaction, cross-origin, content type, Host allowlist, headers, WebSocket origin, health, presence, wake |
| Signaling end to end | None | 3 tests with a WebRTC client against the mock console |
| `stream/client.ts` | None | 16 tests of the reconnect, resume, takeover and wake state machine |
| Phone motion mapping | — | 8 tests |
| `HevcVideoRenderer` | None | None (3.4 lives here) |
| `input/manager.ts`, `GamepadPoller`, App wiring | None | None (3.5 and 3.6 live here) |
| WebHID drivers, `MicCapturer`, `sw.js`, Svelte components | None | None |

---

## Behaviour changes to be aware of

- **`--allow-anonymous` is now needed** wherever requests carry no Tailscale identity: a non-loopback `--listen` without Tailscale (including the documented `docker run -p …` mock commands, which are updated), LAN-only use, and tagged devices under Tailscale Serve.
- **API clients must send `Content-Type: application/json`** with JSON bodies.
- **A custom domain in front of RPlay** needs `--allowed-hosts`, and `--allowed-origins` if the proxy rewrites `Host`.
- **Play on a console that is already streaming** shows a prompt instead of taking the session.
- **The server probes known consoles** about once every five seconds while a dashboard is open.

## Suggested next steps

1. Try the changes on a real console and an iPhone: reconnect after backgrounding, wake from rest mode, the login PIN, text input, and the gyro axes.
2. Fix 3.5 (profile recursion) and 3.6 (keyboard capture): small, self-contained, and they affect every session.
3. Fix 3.4 (HEVC recovery) and add tests for `HevcVideoRenderer`.
4. Push to GitHub and let the CI and release workflows run once.
5. Work through the open rows in 3.9.
