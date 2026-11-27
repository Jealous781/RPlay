# RPlay Project Review

**Date:** 2026-11-27 · **Scope:** whole repository at its current uncommitted state (chiaki-ng pinned at `43728af`)

## Summary

RPlay is well built and well documented, and everything that has tests passes. Three things need attention before it goes further:

1. The repository could not be committed correctly as it stood (section 1). **Fixed 2026-11-27.**
2. The API leaks console pairing keys and has no cross-origin protection (section 2).
3. Several session-lifecycle bugs exist, one of which probably breaks reconnect after iOS backgrounding (section 3).

Recommended features are in section 4, and test gaps in section 5.

## How this was checked

| Area | Method |
| :--- | :--- |
| Go / C backend (`cmd/`, `internal/`) | Read in full |
| Frontend (`web/`) | Reviewed by a subagent; the code behind every finding in sections 1–3 was then re-read |
| Go checks | `go vet` clean; `go test -race` passes for all six packages with tests (Go 1.27.4, in Docker) |
| Frontend checks | `vitest` 33/33 passing; `svelte-check` 0 errors, 0 warnings |
| Security findings | Confirmed with `curl` against a throwaway `--mock` container |
| Real PS4/PS5, iPhone, Backbone One | **Not tested** |

Each finding below says whether it was confirmed by running something or only by reading the code.

---

## 1. Fix before the first commit

The repository has no commits yet. At review time a plain `git add .` would have produced a broken repository.

> **Status: all four fixed on 2026-11-27.** The table below records the original findings.
>
> - `.gitignore` patterns are anchored (`/rplay`, `/rplay-mock`), so `cmd/rplay/` is no longer ignored.
> - `web/dist/.gitkeep` exists. Vite empties `dist/` on every build, so a second copy lives in `web/public/.gitkeep` and is restored by the build.
> - `third_party/chiaki-ng` is registered as a submodule (`.gitmodules` and the gitlink are staged), and the README now tells users to initialise it.
> - `third_party/go.mod` excludes the directory from the Go module; `go mod tidy` then dropped the two stray dependencies.
>
> Verified on a simulated fresh clone (only the files `git add .` would include, no submodule checkout): `go vet ./...`, `go test ./...`, `go build ./cmd/rplay` and `go mod tidy -diff` all pass. The full Docker image also builds and starts with the `chiaki-ng` engine.

| Problem | Evidence | Fix |
| :--- | :--- | :--- |
| **The entrypoint is gitignored.** The bare `rplay` pattern at [.gitignore:4](.gitignore#L4) matches the `cmd/rplay/` directory, so `main.go` would never be committed. | `git check-ignore -v cmd/rplay/main.go` reports `.gitignore:4:rplay` | Anchor the patterns: `/rplay` and `/rplay-mock` |
| **`web/dist/.gitkeep` does not exist**, although `.gitignore` makes an exception for it. On a fresh clone `//go:embed all:dist` in [web/embed.go](web/embed.go) fails to compile. | The CI backend job in [ci.yml](.github/workflows/ci.yml#L25) runs `go vet` / `go test` on `./web/...` without building the frontend | Create and commit `web/dist/.gitkeep` |
| **chiaki-ng is not a submodule.** `third_party/chiaki-ng` is a plain nested clone and there is no `.gitmodules`. | CI checks out with `submodules: recursive`; the Docker build copies the directory | `git submodule add https://github.com/streetpea/chiaki-ng third_party/chiaki-ng` at the pinned commit |
| **`go.mod` is polluted by third-party scripts.** `third_party/chiaki-ng/scripts/psn-account-id.go` is part of the `rplay` module, so `github.com/atotto/clipboard` and `github.com/pkg/browser` are direct requirements that no RPlay code imports. | `grep` finds no import in `cmd/`, `internal/` or `web/`; `go mod tidy -diff` is empty, so tidy considers them needed | Add a one-line `third_party/go.mod` to exclude the directory from the module. This also makes `./...` safe, removing the scoping rule in `AGENTS.md` |

---

## 2. Security

All three were confirmed against a `--mock` container.

### 2.1 Console pairing keys are sent to the browser

`GET /api/consoles` returns `registKey` and `rpKey` for every paired console, as does every other endpoint that returns a console record. They are JSON fields on `ConsoleRecord` ([types.go:34](internal/protocol/types.go#L34)), and the same struct is used for storage and for API responses. The frontend declares the fields in its types but never reads them.

**Fix:** use a separate response type without the keys, or tag the fields `json:"-"` and persist through a storage-only struct.

### 2.2 No Origin or Host validation

- The WebSocket endpoint sets `InsecureSkipVerify: true` ([ws.go:38](internal/server/ws.go#L38)). An upgrade request with `Origin: https://evil.example` returned `101 Switching Protocols`.
- `POST /api/consoles/register` with `Content-Type: text/plain` and a foreign `Origin` was accepted. `decodeJSON` does not check the content type, so these are CORS "simple" requests that browsers send without a preflight.
- A request with `Host: evil.example:8080` returned `200`.

Authentication is network identity (Tailscale), not a cookie or token, so any web page open in a browser on a tailnet device can make blind requests to RPlay. Examples: overwrite the linked PSN account via `/api/psn/lookup`, add consoles, trigger discovery. A browser running on the RPlay host itself is additionally exposed to DNS rebinding against `127.0.0.1:8080`, which would make the responses in 2.1 readable.

**Fix:** allowlist `Origin` on the WebSocket and on all mutating routes, require `Content-Type: application/json`, and validate `Host`.

### 2.3 Anonymous access is the default

With an empty `RPLAY_ALLOWED_USERS`, the middleware lets requests through even when they carry no Tailscale identity ([tailscale.go:259](internal/tailscale/tailscale.go#L259)). That covers a non-loopback `--listen` address and Tailscale Funnel traffic, which arrives over loopback without identity headers.

**Fix:** refuse requests with no identity unless an explicit opt-in flag is set, and log a warning at startup when listening on a non-loopback address with no allowlist.

---

## 3. Bugs

Confirmed by reading the code unless stated otherwise.

### 3.1 Session leak when the console ends the session

When libchiaki reports a terminal event, `handleRemotePlayEvent` calls `cs.stopAndClose(false)` ([peer.go:956](internal/webrtc/peer.go#L956)). The `false` skips `rp.Stop()`, and nothing else holds a reference that could call it later. As a result the chiaki session thread is never joined, the C session is never freed, three dispatcher goroutines stay blocked, and the entry stays in the global `sessions` registry.

This happens on every Sleep button press, console power-off, and connect error.

**Fix:** call `rp.Stop()` on terminal events. The event is delivered on a Go dispatcher goroutine, not a Takion thread, so stopping from there is safe.

### 3.2 Reconnect after a WebSocket drop is probably broken (not device-tested)

- On reconnect the client keeps its existing `RTCPeerConnection` and sends `iceRestart` on the new socket ([client.ts:440](web/src/stream/client.ts#L440)).
- Each WebSocket gets a fresh connection ID on the server, so `canRenegotiate` is false and the server builds a brand-new Pion PeerConnection ([peer.go:395](internal/webrtc/peer.go#L395)).
- The server only learns about data channels through `OnDataChannel`. The browser's already-open channels do not announce themselves again.

Expect one of two outcomes: video and audio return while input, rumble, keyframe requests, mic and HEVC video stay dead, or the reconnect fails outright. iOS backgrounding closes the WebSocket, so this is the path the 20-second grace window is meant to cover.

The case where only ICE drops and the WebSocket survives takes a different path and looks correct.

**Fix:** see feature 4.4 (resumable session token). The smaller fix is for the client to rebuild its PeerConnection and send `start` on a new socket; `reattachSession` already handles that.

**To confirm:** stream from the mock server, close only the WebSocket, then press buttons.

### 3.3 Two devices fight over one console

A second `start` for a console with a live session goes through `reattachSession` ([peer.go:355](internal/webrtc/peer.go#L355)) and silently takes it over. The first client then sees ICE drop and sends `iceRestart` ([client.ts:595](web/src/stream/client.ts#L595)), which the server treats as a new attach, taking the session back. The two clients keep stealing from each other.

A reattach also ignores the new settings. Switching codec inside the grace window attaches an H.264 client to an HEVC session or the reverse, which gives a black screen.

### 3.4 HEVC can freeze permanently

- **Decoder errors are unrecoverable.** The error callback only sets `waitingForKeyframe` ([hevc.ts:427](web/src/stream/hevc.ts#L427)). A new decoder is created on the next frame, but `configuredCodec` still holds the old value, so the `targetCodec !== this.configuredCodec` check at [hevc.ts:329](web/src/stream/hevc.ts#L329) is false and the new decoder is never configured. Every later frame is dropped.
- **Delta frames are dropped without recovery** in three places, none of which requests a keyframe or waits for one:
  - client backpressure guard, [hevc.ts:362](web/src/stream/hevc.ts#L362)
  - server DataChannel buffer guard, [peer.go:979](internal/webrtc/peer.go#L979)
  - full video channel in the CGo bridge, [engine.go:670](internal/chiaki/engine.go#L670) (affects H.264 too)

  PlayStation streams do not send periodic IDR frames, so a dropped reference frame corrupts the picture until something asks for one.

### 3.5 Saved controller profiles cause runaway recursion

`GamepadPoller.setProfile` clears the signature and calls `syncConnectedList()` ([gamepad.ts:234](web/src/input/gamepad.ts#L234)), which fires `onControllersChange`. That handler calls `applySavedProfiles` ([App.svelte:89](web/src/App.svelte#L89)), which calls `setProfile` again.

The subagent reproduced this in a throwaway vitest harness: once any saved profile matches a connected pad, each poll makes thousands of re-entrant calls until the stack overflows inside a `try/catch`, and it repeats on the next poll. A side effect is that unsaved tuning in the controller modal is immediately overwritten and never previews.

Separately, saving a profile deletes every other profile of the same kind ([App.svelte:255](web/src/App.svelte#L255)), and the `PUT` sends the list loaded at app start, so a save from one device drops another device's changes.

### 3.6 Keyboard capture is app-wide

The input manager starts at app mount with keyboard input enabled by default, and its `keydown` handler calls `preventDefault()` for Enter, Space, Escape, arrows, WASD and others ([manager.ts:165](web/src/input/manager.ts#L165)). On the dashboard, pressing Enter on a focused button does nothing. Modifiers are not checked, so shortcuts such as Ctrl+L are swallowed and sent as PlayStation buttons.

**Fix:** enable keyboard mapping only while a stream is active, and ignore events with Ctrl/Cmd/Alt held.

### 3.7 Terminal statuses are not terminal on the client

On `ended` or `error` the client only clears its reconnect timer ([client.ts:532](web/src/stream/client.ts#L532)); it does not stop the session. The server has closed its side, so ICE drops, the client enters the reconnect flow, and the UI shows "reconnecting" for about 20 seconds before reporting a generic expiry. The original reason is lost.

### 3.8 Console status goes stale

Discovery only updates consoles that answered ([server.go:247](internal/server/server.go#L247)). A console that has since powered off keeps its last status, including `ready`, until it answers again. Status is refreshed only by a manual scan, and pressing Play on a standby console does not wake it.

### 3.9 Smaller issues

Backend, from my own read:

- `SetControllerState` writes `prevMic` and `micMuted` while holding only a read lock ([engine.go:576](internal/chiaki/engine.go#L576)); the dead-man timer and the DataChannel callback can race on them.
- The dead-man timer allocates a new `time.AfterFunc` for every input frame, roughly 120 per second ([peer.go:855](internal/webrtc/peer.go#L855)). `Reset` on one timer would avoid the churn.
- libchiaki logs at debug level straight to stdout ([bridge.c:19](internal/chiaki/bridge.c#L19)) with no way to turn it down.
- `envInt` and `envBool` silently fall back to defaults on invalid values ([main.go:277](cmd/rplay/main.go#L277)).
- The systemd unit's `Documentation=` URL is a placeholder ([rplay.service:3](deploy/rplay.service#L3)).
- The Docker image runs as UID 1000 and has no `HEALTHCHECK`; a bind-mounted `./data` owned by another UID will not be writable.

Frontend, reported by the subagent and not independently re-read:

- The dashboard shows "Sent wake packet" even when the wake call failed.
- "Reconnect" in the stream view does not re-acquire the screen wake lock.
- A failure early in `MicCapturer` start leaves the microphone stream open.
- The service worker never changes its cache name and never prunes old hashed bundles; `health.version` is never compared, so a long-lived PWA keeps running old JavaScript after a server upgrade.
- Suspected, needing a device: DualSense/DS4 on iOS may be classified as MFi with chord mode on; Bluetooth DualSense over WebHID may stay in simple-report mode; iOS may leave `<video>` paused after backgrounding.

---

## 4. Recommended features

In priority order.

### 4.1 Wake-and-connect with live status

Poll console presence in the background instead of only on a manual scan, including unicast discovery for manually added hosts on other subnets (libchiaki's `send_host` option, currently `NULL`). Make Play wake a standby console, wait for it to come up, then connect.

### 4.2 Console login PIN prompt

A passcode-protected PlayStation profile is a hard error today ([bridge.c:575](internal/chiaki/bridge.c#L575)). libchiaki provides `chiaki_session_set_login_pin`; relay the request to the browser and prompt for it.

### 4.3 Text input passthrough

libchiaki's keyboard support is disabled (`enable_keyboard = false`, [bridge.c:635](internal/chiaki/bridge.c#L635)). Enabling it and wiring `CHIAKI_EVENT_KEYBOARD_OPEN` / `chiaki_session_keyboard_set_text` to the control channel would let users type from the phone or desktop keyboard instead of the on-screen PlayStation keyboard.

### 4.4 Explicit session ownership

The signaling answer already returns a `sessionId`. Have the client present it when it reconnects so the server can treat a new WebSocket as the same logical connection and do a true ICE restart on the existing PeerConnection. Add a sessions endpoint so the dashboard can show "resume" and "in use on another device", and make takeover an explicit choice. This fixes 3.2 and 3.3.

### 4.5 Console-side stream statistics

The HUD only shows browser `getStats`, which covers the server-to-browser leg. libchiaki reports frames lost and recovered (discarded at [bridge.c:511](internal/chiaki/bridge.c#L511)), measured bitrate and packet loss for the console-to-server leg. Surfacing them separates LAN problems from tailnet problems. Pair this with structured logging and a log-level flag.

### 4.6 Release pipeline

- Publish a multi-arch image to a registry on tags. CI currently builds with `push: false`, and the README quickstart refers to an image users must build themselves.
- Inject the version at build time; `main.version` is always `dev` ([Dockerfile:56](Dockerfile#L56)).
- Use a native arm64 runner instead of QEMU for the libchiaki and Go build.
- Add a source-code link in the UI. RPlay is AGPL and serves users over a network, so section 13 applies.

### 4.7 Smaller additions

- Phone gyro via `DeviceMotion` for motion controls.
- Fullscreen API on desktop.
- A PWA update prompt driven by `health.version`.
- Gamepad navigation of the dashboard and overlays.
- Evaluate HEVC over an RTP track where the browser supports it, instead of the ordered reliable DataChannel. That would bring NACK, PLI and a jitter buffer and remove head-of-line blocking. Browser and Pion support should be checked before committing to it.

---

## 5. Test gaps

Most of section 3 lives in code that has no tests.

| Untested | Why it matters |
| :--- | :--- |
| Session manager, [peer.go](internal/webrtc/peer.go) | Start, reattach, grace window, takeover, dead-man timer. The mock engine makes these cheap to test with a Pion client. Would have caught 3.1–3.3 |
| REST handlers other than PSN | Would have caught 2.1 |
| `stream/client.ts` | The whole reconnect state machine (3.2, 3.7) |
| `HevcVideoRenderer` | Decoder error and backpressure paths (3.4) |
| `input/manager.ts`, `GamepadPoller`, App wiring | 3.5 and 3.6 |
| WebHID drivers, `MicCapturer`, `sw.js` | No coverage at all |

---

## Suggested order of work

1. ~~Section 1, so the repository can be committed and CI can pass.~~ Done.
2. Section 2, before the server is exposed to anyone else on a tailnet.
3. 3.1 (leak) and 3.5 (recursion): small, self-contained fixes.
4. 4.4 (session ownership), which resolves 3.2 and 3.3, with session-manager tests alongside.
5. 3.4, 3.6, 3.7, then 4.1–4.3.
