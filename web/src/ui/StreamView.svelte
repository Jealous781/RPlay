<script lang="ts">
  import { untrack } from 'svelte';
  import type {
    ConsoleRecord,
    ConsoleStreamStats,
    ControllerKind,
    ControlServerMessage,
    SessionStreamState,
    StreamSettings,
    StreamStats,
  } from '../api/types';
  import type { InputManager } from '../input/manager';
  import { deviceMotionSupported } from '../input/motion';
  import PillarboxControls from '../input/touch/PillarboxControls.svelte';
  import ScreenTouchpad from '../input/touch/ScreenTouchpad.svelte';
  import VirtualDualSense from '../input/touch/VirtualDualSense.svelte';
  import { StreamSession } from '../stream/client';

  interface ActiveControllerInfo {
    id: string;
    name: string;
    kind: ControllerKind;
    webhid: boolean;
  }

  interface Props {
    consoleRecord: ConsoleRecord;
    settings: StreamSettings;
    inputManager: InputManager;
    activeController: ActiveControllerInfo | null;
    onSetFrameSink: (sink: ((frame: Uint8Array) => void) | null) => void;
    onExit: () => void;
    onOpenControllerModal: () => void;
  }

  let {
    consoleRecord,
    settings,
    inputManager,
    activeController,
    onSetFrameSink,
    onExit,
    onOpenControllerModal,
  }: Props = $props();

  const TOUCHPAD_STORAGE_KEY = 'rplay_screen_touchpad_v1';
  const MOTION_STORAGE_KEY = 'rplay_device_motion_v1';
  const VIRTUAL_PAD_STORAGE_KEY = 'rplay_virtual_pad_v1';
  const ROTATE_HINT_STORAGE_KEY = 'rplay_rotate_hint_v1';

  const touchDevice = typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0;

  // Phone gyro only makes sense on a handheld with sensors.
  const motionAvailable =
    typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0 && deviceMotionSupported();
  const fullscreenAvailable = typeof document !== 'undefined' && document.fullscreenEnabled === true;

  function loadMotionPreference(): boolean {
    try {
      return motionAvailable && localStorage.getItem(MOTION_STORAGE_KEY) === '1';
    } catch {
      return false;
    }
  }

  function loadInitialScreenTouchpad(): boolean {
    if (typeof window === 'undefined') return false;
    try {
      const saved = localStorage.getItem(TOUCHPAD_STORAGE_KEY);
      if (saved === '1') return true;
      if (saved === '0') return false;
      return 'ontouchstart' in window || navigator.maxTouchPoints > 0;
    } catch {
      return 'ontouchstart' in window || navigator.maxTouchPoints > 0;
    }
  }

  function loadInitialVirtualPad(): boolean {
    try {
      return localStorage.getItem(VIRTUAL_PAD_STORAGE_KEY) === '1';
    } catch {
      return false;
    }
  }

  let videoEl = $state<HTMLVideoElement | null>(null);
  let canvasEl = $state<HTMLCanvasElement | null>(null);
  let mediaUnlocked = $state(false);
  let streamState = $state<SessionStreamState>('connecting');
  let statusMessage = $state<string | null>(null);
  let graceSecondsRemaining = $state(20);
  let showHud = $state(true);
  let showVirtualPad = $state(loadInitialVirtualPad());
  let uiVisible = $state(true);
  let screenTouchpad = $state(loadInitialScreenTouchpad());
  let touchpadHintKey = $state(0);
  let fitMode = $state<'fit' | 'fill'>('fit');
  let micMuted = $state(true);
  let micError = $state<string | null>(null);
  let sessionAttempt = $state(0);

  let stats = $state<StreamStats>({
    fps: 0,
    rttMs: 0,
    jitterMs: 0,
    bitrateKbps: 0,
    packetLossPct: 0,
    codec: 'h264',
    resolution: '1080p',
  });

  // Whether the user wants this device's motion sensors used as the controller gyro.
  let motionWanted = $state(loadMotionPreference());
  let motionActive = $state(false);
  let isFullscreen = $state(false);
  let portrait = $state(false);
  let rotateHintDismissed = $state(false);

  // Console → server statistics relayed over the control channel.
  let consoleStats = $state<ConsoleStreamStats | null>(null);

  // Set while the console is waiting for its profile's login passcode.
  let pinPrompt = $state<{ incorrect: boolean } | null>(null);
  let pinValue = $state('');
  let pinSubmitted = $state(false);

  // The console's text field, while it lets this device type into it.
  let keyboardOpen = $state(false);
  let keyboardText = $state('');
  let keyboardInput = $state<HTMLInputElement | null>(null);

  // The session is over for this client; only Reconnect or leaving remain.
  const sessionOver = $derived(
    streamState === 'error' || streamState === 'ended' || streamState === 'superseded'
  );
  // Nothing is playing, so stream controls must stay out of the way.
  const sessionBlocked = $derived(sessionOver || streamState === 'busy');

  let activeSession: StreamSession | null = null;
  let uiHideTimer: ReturnType<typeof setTimeout> | null = null;
  let micErrorTimer: ReturnType<typeof setTimeout> | null = null;

  function clearMicError(): void {
    if (micErrorTimer !== null) {
      clearTimeout(micErrorTimer);
      micErrorTimer = null;
    }
    micError = null;
  }

  function showMicError(msg: string): void {
    clearMicError();
    micError = msg;
    micErrorTimer = setTimeout(() => {
      micError = null;
      micErrorTimer = null;
    }, 3500);
  }

  function clearUiHideTimer(): void {
    if (uiHideTimer !== null) {
      clearTimeout(uiHideTimer);
      uiHideTimer = null;
    }
  }

  function scheduleUiAutoHide(): void {
    clearUiHideTimer();
    if (!mediaUnlocked || showVirtualPad || sessionBlocked) {
      return;
    }
    uiHideTimer = setTimeout(() => {
      uiVisible = false;
      uiHideTimer = null;
    }, 4000);
  }

  function revealUi(): void {
    uiVisible = true;
    scheduleUiAutoHide();
  }

  function hideUiFromController(): void {
    if (!mediaUnlocked || showVirtualPad || sessionBlocked) {
      return;
    }
    clearUiHideTimer();
    uiVisible = false;
  }

  $effect(() => {
    inputManager.setOnPhysicalActivity(() => {
      hideUiFromController();
    });
    return () => {
      inputManager.setOnPhysicalActivity(null);
      clearUiHideTimer();
      clearMicError();
    };
  });

  // Manage StreamSession lifecycle whenever videoEl (and canvasEl for HEVC) is bound or retry is triggered
  $effect(() => {
    const el = videoEl;
    const cEl = canvasEl;
    const attempt = sessionAttempt;
    if (!el || (settings.codec === 'h265' && !cEl) || attempt < 0) return;

    streamState = 'connecting';
    statusMessage = null;
    micMuted = true;
    consoleStats = null;
    pinPrompt = null;
    keyboardOpen = false;
    keyboardText = '';
    clearMicError();

    const session = new StreamSession({
      consoleId: consoleRecord.id,
      settings,
      videoEl: el,
      canvasEl: settings.codec === 'h265' ? cEl : null,
      callbacks: {
        onStatus: (nextState: SessionStreamState, msg?: string) => {
          streamState = nextState;
          statusMessage = msg ?? null;
          if (nextState === 'grace') {
            graceSecondsRemaining = 20;
          } else if (nextState === 'streaming') {
            // The console only streams once it accepted the login PIN.
            pinPrompt = null;
          }
        },
        onStats: (nextStats: StreamStats) => {
          stats = nextStats;
        },
        onControl: (msg: ControlServerMessage) => {
          switch (msg.type) {
            case 'loginPinRequest':
              pinPrompt = { incorrect: msg.incorrect };
              pinValue = '';
              pinSubmitted = false;
              break;
            case 'keyboard':
              handleConsoleKeyboard(msg.event, msg.text);
              break;
            case 'stats':
              consoleStats = msg;
              break;
            default:
              inputManager.handleControlMessage(msg);
          }
        },
      },
    });

    activeSession = session;
    if (untrack(() => mediaUnlocked)) {
      // Reconnect: the user already tapped to start, so this session gets the
      // same unmuted playback and screen wake lock without a second tap.
      session.unlockMedia();
    }
    onSetFrameSink((frame: Uint8Array) => {
      if (activeSession === session) {
        session.sendInput(frame);
      }
    });

    session.start().catch((err) => {
      streamState = 'error';
      statusMessage = err instanceof Error ? err.message : 'Failed to start stream session';
    });

    return () => {
      onSetFrameSink(null);
      micMuted = true;
      clearMicError();
      if (activeSession === session) {
        activeSession = null;
      }
      session.stop();
    };
  });

  // Countdown during WebRTC grace reconnection window
  $effect(() => {
    if (streamState !== 'grace') return;
    const interval = setInterval(() => {
      graceSecondsRemaining = Math.max(0, graceSecondsRemaining - 1);
    }, 1000);
    return () => clearInterval(interval);
  });

  // The keyboard drives the controller only while the stream itself has focus:
  // overlays with buttons or text fields need Enter, Space and typing back.
  $effect(() => {
    const capture = mediaUnlocked && !sessionBlocked && !pinPrompt && !keyboardOpen;
    inputManager.setKeyboardCaptureActive(capture);
  });
  $effect(() => () => inputManager.setKeyboardCaptureActive(false));

  // Persist screen touchpad preference cleanly
  $effect(() => {
    if (typeof window !== 'undefined') {
      try {
        localStorage.setItem(TOUCHPAD_STORAGE_KEY, screenTouchpad ? '1' : '0');
      } catch {
        // Ignore storage restrictions
      }
    }
  });

  function handleUnlockMedia(): void {
    if (!activeSession) return;
    activeSession.unlockMedia();
    mediaUnlocked = true;
    revealUi();
    if (motionWanted) {
      // iOS only grants sensor access from inside a user gesture, so this tap
      // is also the moment to resume a preference saved earlier.
      void applyMotion(true);
    }
  }

  async function applyMotion(enabled: boolean): Promise<void> {
    motionActive = await inputManager.setDeviceMotionEnabled(enabled);
  }

  async function handleToggleMotion(): Promise<void> {
    const next = !motionActive;
    await applyMotion(next);
    motionWanted = motionActive;
    try {
      localStorage.setItem(MOTION_STORAGE_KEY, motionWanted ? '1' : '0');
    } catch {
      // Ignore storage restrictions
    }
  }

  async function handleToggleFullscreen(): Promise<void> {
    try {
      if (document.fullscreenElement) {
        await document.exitFullscreen();
        return;
      }
      await document.documentElement.requestFullscreen({ navigationUI: 'hide' });
      // Phones allow an orientation lock only while fullscreen; desktops reject it.
      const orientation = screen.orientation as ScreenOrientation & {
        lock?: (orientation: string) => Promise<void>;
      };
      await orientation.lock?.('landscape').catch(() => {});
    } catch {
      // The browser refused (for example outside a user gesture); nothing to undo.
    }
  }

  $effect(() => {
    const sync = (): void => {
      isFullscreen = document.fullscreenElement !== null;
    };
    sync();
    document.addEventListener('fullscreenchange', sync);
    return () => {
      document.removeEventListener('fullscreenchange', sync);
      // Leaving the stream ends both: neither belongs on the dashboard.
      void inputManager.setDeviceMotionEnabled(false);
      if (document.fullscreenElement) {
        void document.exitFullscreen().catch(() => {});
      }
    };
  });

  // The stream layout is landscape-first; nudge portrait phones to rotate.
  $effect(() => {
    if (typeof window === 'undefined' || !touchDevice) return;
    const media = window.matchMedia('(orientation: portrait)');
    const sync = (): void => {
      portrait = media.matches;
    };
    sync();
    try {
      rotateHintDismissed = localStorage.getItem(ROTATE_HINT_STORAGE_KEY) === '1';
    } catch {
      // Ignore storage restrictions
    }
    media.addEventListener('change', sync);
    return () => media.removeEventListener('change', sync);
  });

  function dismissRotateHint(): void {
    rotateHintDismissed = true;
    try {
      localStorage.setItem(ROTATE_HINT_STORAGE_KEY, '1');
    } catch {
      // Ignore storage restrictions
    }
  }

  function handleToggleScreenTouchpad(): void {
    const next = !screenTouchpad;
    screenTouchpad = next;
    if (next) {
      showVirtualPad = false;
      touchpadHintKey += 1;
    }
  }

  function setVirtualPad(next: boolean): void {
    showVirtualPad = next;
    try {
      localStorage.setItem(VIRTUAL_PAD_STORAGE_KEY, next ? '1' : '0');
    } catch {
      // Ignore storage restrictions
    }
  }

  async function handleToggleMicMute(): Promise<void> {
    const session = activeSession;
    if (!session) return;
    const wantEnable = micMuted;
    clearMicError();
    try {
      await session.setMicEnabled(wantEnable);
      micMuted = !wantEnable;
    } catch (err) {
      micMuted = true;
      showMicError(err instanceof Error ? err.message : 'Microphone access failed');
    }
  }

  function handleDisconnect(): void {
    onSetFrameSink(null);
    activeSession?.stop();
    onExit();
  }

  function handleSleep(): void {
    const session = activeSession;
    onSetFrameSink(null);
    session?.sendSleep();
    setTimeout(() => {
      session?.stop();
      onExit();
    }, 150);
  }

  function handleRetry(): void {
    sessionAttempt += 1;
  }

  function handleTakeOver(): void {
    activeSession?.takeOver();
  }

  function submitPin(e: SubmitEvent): void {
    e.preventDefault();
    const pin = pinValue.trim();
    if (!/^\d{1,16}$/.test(pin) || !activeSession) return;
    activeSession.sendControl({ type: 'loginPin', pin });
    // The console answers by streaming, or by asking again if the PIN was wrong.
    pinSubmitted = true;
  }

  function handleConsoleKeyboard(event: 'open' | 'text' | 'close', text: string): void {
    if (event === 'close') {
      keyboardOpen = false;
      keyboardText = '';
      return;
    }
    if (event === 'open') {
      keyboardOpen = true;
      keyboardText = text;
      return;
    }
    // The console echoes every change. While the user is typing here, this field
    // is the source of truth; a late echo must not undo newer keystrokes.
    if (document.activeElement !== keyboardInput) {
      keyboardText = text;
    }
  }

  function sendKeyboardText(): void {
    activeSession?.sendControl({ type: 'keyboard', action: 'text', text: keyboardText });
  }

  function finishKeyboard(action: 'accept' | 'reject'): void {
    activeSession?.sendControl({ type: 'keyboard', action });
    keyboardOpen = false;
    keyboardText = '';
  }

  // Desktop browsers focus the field straight away. iOS only raises its keyboard
  // on a tap, so the field stays visible for the user to tap.
  $effect(() => {
    if (keyboardOpen) {
      keyboardInput?.focus();
    }
  });

  function stateDotClass(state: SessionStreamState): string {
    if (state === 'streaming') return 'bg-emerald-400';
    if (state === 'grace' || state === 'connecting' || state === 'waking') {
      return 'bg-amber-400 animate-pulse';
    }
    if (state === 'busy') return 'bg-amber-400';
    return 'bg-rose-400';
  }

  function overTitle(state: SessionStreamState): string {
    if (state === 'error') return 'Stream Connection Lost';
    if (state === 'superseded') return 'Playing on Another Device';
    return 'Session Ended';
  }
</script>

<svelte:window
  onpointerdown={() => revealUi()}
  onpointermove={(e) => {
    if (e.pointerType === 'mouse') {
      revealUi();
    }
  }}
/>

<div class="fixed inset-0 z-10 overflow-hidden bg-black text-slate-100 select-none touch-none">
  <!-- Fullscreen Video Element (carries audio track in HEVC mode) + WebCodecs HEVC Canvas -->
  {#if settings.codec === 'h265'}
    <canvas
      bind:this={canvasEl}
      class="h-full w-full bg-black {fitMode === 'fit' ? 'object-contain' : 'object-cover'}"
    ></canvas>
  {/if}
  <video
    bind:this={videoEl}
    autoplay
    playsinline
    muted={!mediaUnlocked}
    class={settings.codec === 'h265'
      ? 'pointer-events-none fixed h-px w-px opacity-0'
      : `h-full w-full bg-black ${fitMode === 'fit' ? 'object-contain' : 'object-cover'}`}
  ></video>

  <!-- Prominent Initial Gesture Unlock Overlay (iOS Safari AudioContext + Video + WakeLock) -->
  {#if !mediaUnlocked}
    <div class="fixed inset-0 z-40 flex flex-col items-center justify-center bg-black/75 p-6 backdrop-blur-sm">
      <div class="flex max-w-sm flex-col items-center gap-4 rounded-3xl border border-cyan-400/30 bg-slate-950/90 p-6 text-center shadow-2xl">
        <div class="flex h-14 w-14 items-center justify-center rounded-2xl bg-cyan-500/15 text-cyan-300 border border-cyan-400/30">
          <svg class="h-7 w-7" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
            <path d="M8 5v14l11-7z" />
          </svg>
        </div>
        <div>
          <h2 class="text-lg font-bold text-white">{consoleRecord.name}</h2>
          <p class="mt-1 text-xs text-slate-400">
            {settings.resolution} · {settings.fps} FPS{settings.codec === 'h265'
              ? settings.hdr
                ? ' · HEVC HDR10'
                : ' · HEVC'
              : ''} · Tap below to enable unmuted audio &amp; keep screen awake.
          </p>
          {#if streamState === 'waking'}
            <p class="mt-2 text-xs font-semibold text-amber-300" role="status">
              Waking the console from rest mode. This can take up to a minute.
            </p>
          {:else if streamState === 'connecting'}
            <p class="mt-2 text-xs text-slate-400" role="status">Connecting…</p>
          {/if}
        </div>

        <button
          type="button"
          onclick={handleUnlockMedia}
          class="w-full rounded-2xl bg-gradient-to-r from-cyan-500 to-blue-600 px-6 py-3.5 text-sm font-bold text-white shadow-lg shadow-cyan-500/30 transition hover:brightness-110 active:scale-[0.98]"
        >
          Tap to Start / Unlock Audio
        </button>

        <button
          type="button"
          onclick={handleDisconnect}
          class="text-xs font-medium text-slate-400 hover:text-slate-200"
        >
          Back to Dashboard
        </button>
      </div>
    </div>
  {/if}

  <!-- Non-blocking Reconnecting Grace Banner -->
  {#if streamState === 'grace'}
    <div class="pointer-events-none fixed inset-x-0 top-3 z-30 flex justify-center px-4 safe-pt">
      <div class="flex items-center gap-2.5 rounded-full border border-amber-400/40 bg-amber-950/85 px-4 py-1.5 text-xs font-semibold text-amber-100 shadow-lg backdrop-blur-md">
        <span class="h-2 w-2 rounded-full bg-amber-400 animate-ping"></span>
        <span>
          Reconnecting{statusMessage ? ` — ${statusMessage}` : ''} ({graceSecondsRemaining}s grace)
        </span>
      </div>
    </div>
  {/if}

  <!-- Waking banner for when the unlock overlay is already gone (Reconnect) -->
  {#if streamState === 'waking' && mediaUnlocked}
    <div class="pointer-events-none fixed inset-x-0 top-3 z-30 flex justify-center px-4 safe-pt">
      <div
        role="status"
        class="flex items-center gap-2.5 rounded-full border border-amber-400/40 bg-amber-950/85 px-4 py-1.5 text-xs font-semibold text-amber-100 shadow-lg backdrop-blur-md"
      >
        <span class="h-2 w-2 rounded-full bg-amber-400 animate-ping"></span>
        <span>Waking the console from rest mode…</span>
      </div>
    </div>
  {/if}

  <!-- Non-blocking Microphone Error Banner -->
  {#if micError}
    <div class="pointer-events-none fixed inset-x-0 top-14 z-30 flex justify-center px-4 safe-pt">
      <div class="rounded-full border border-rose-400/40 bg-rose-950/90 px-4 py-1.5 text-xs font-semibold text-rose-100 shadow-lg backdrop-blur-md">
        Mic: {micError}
      </div>
    </div>
  {/if}

  <!-- Landscape-first: nudge portrait phones to rotate -->
  {#if mediaUnlocked && portrait && !rotateHintDismissed}
    <div class="pointer-events-none fixed inset-x-0 top-14 z-30 flex justify-center px-4 safe-pt">
      <div class="pointer-events-auto flex items-center gap-3 rounded-full border border-cyan-400/40 bg-slate-950/85 px-3.5 py-1.5 text-xs font-semibold text-cyan-100 shadow-lg backdrop-blur-md">
        <span>Rotate your device for full-width controls</span>
        <button
          type="button"
          onclick={dismissRotateHint}
          aria-label="Dismiss rotate hint"
          class="rounded px-1 text-slate-300 hover:text-white"
        >
          ✕
        </button>
      </div>
    </div>
  {/if}

  <!-- Console Login PIN: the console profile is passcode-protected and waits for it -->
  {#if pinPrompt && !sessionBlocked}
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby="pin-title"
      aria-describedby="pin-desc"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/80 p-4 backdrop-blur-sm"
    >
      <form
        onsubmit={submitPin}
        class="flex w-full max-w-xs flex-col gap-3 rounded-2xl border border-cyan-400/30 bg-slate-950 p-5 text-center shadow-2xl"
      >
        <h3 id="pin-title" class="text-base font-bold text-white">Console Login PIN</h3>
        <p id="pin-desc" class="text-xs {pinPrompt.incorrect ? 'text-rose-300' : 'text-slate-300'}">
          {pinPrompt.incorrect
            ? 'That PIN was not accepted. Try again.'
            : 'This PlayStation profile is protected by a login passcode.'}
        </p>
        <input
          type="password"
          inputmode="numeric"
          pattern="[0-9]*"
          maxlength="16"
          autocomplete="off"
          aria-label="Login PIN"
          bind:value={pinValue}
          disabled={pinSubmitted}
          class="select-text rounded-xl border border-white/15 bg-slate-900 px-3 py-2.5 text-center font-mono text-lg tracking-[0.4em] text-white focus:border-cyan-400 focus:outline-none disabled:opacity-60"
        />
        <div class="flex items-center justify-center gap-2">
          <button
            type="submit"
            disabled={pinSubmitted || pinValue.trim() === ''}
            class="rounded-xl bg-cyan-500 px-4 py-2 text-xs font-bold text-slate-950 hover:bg-cyan-400 disabled:opacity-50"
          >
            {pinSubmitted ? 'Checking…' : 'Unlock'}
          </button>
          <button
            type="button"
            onclick={handleDisconnect}
            class="rounded-xl border border-white/15 bg-white/5 px-4 py-2 text-xs font-semibold text-slate-200 hover:bg-white/10"
          >
            Cancel
          </button>
        </div>
      </form>
    </div>
  {/if}

  <!-- Text entry for the console's open text field -->
  {#if keyboardOpen && !sessionBlocked && !pinPrompt}
    <div class="fixed inset-x-0 top-0 z-50 flex justify-center p-3 safe-pt">
      <form
        onsubmit={(e) => {
          e.preventDefault();
          finishKeyboard('accept');
        }}
        class="flex w-full max-w-xl items-center gap-2 rounded-2xl border border-cyan-400/40 bg-slate-950/95 p-2 shadow-2xl backdrop-blur-md"
      >
        <input
          bind:this={keyboardInput}
          bind:value={keyboardText}
          oninput={sendKeyboardText}
          type="text"
          enterkeyhint="done"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          aria-label="Text for the console"
          placeholder="Type for the console…"
          class="min-w-0 flex-1 select-text rounded-xl border border-white/15 bg-slate-900 px-3 py-2 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
        />
        <button
          type="submit"
          class="rounded-xl bg-cyan-500 px-3 py-2 text-xs font-bold text-slate-950 hover:bg-cyan-400"
        >
          Done
        </button>
        <button
          type="button"
          onclick={() => finishKeyboard('reject')}
          title="Dismiss and use the console's own on-screen keyboard"
          class="rounded-xl border border-white/15 bg-white/5 px-3 py-2 text-xs font-semibold text-slate-200 hover:bg-white/10"
        >
          Use Console Keyboard
        </button>
      </form>
    </div>
  {/if}

  <!-- Console In Use Overlay: another device is streaming; taking over is an explicit choice -->
  {#if streamState === 'busy'}
    <div class="fixed inset-0 z-40 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div
        role="alertdialog"
        aria-labelledby="busy-title"
        aria-describedby="busy-desc"
        class="flex max-w-sm flex-col items-center gap-3 rounded-2xl border border-amber-400/30 bg-slate-950 p-5 text-center shadow-2xl"
      >
        <h3 id="busy-title" class="text-base font-bold text-white">Console In Use</h3>
        <p id="busy-desc" class="text-xs text-slate-300">
          {statusMessage || 'This console is being streamed on another device.'} Taking over will
          disconnect that device.
        </p>
        <div class="mt-2 flex items-center gap-2">
          <button
            type="button"
            onclick={handleTakeOver}
            class="rounded-xl bg-amber-400 px-4 py-2 text-xs font-bold text-slate-950 hover:bg-amber-300"
          >
            Take Over
          </button>
          <button
            type="button"
            onclick={handleDisconnect}
            class="rounded-xl border border-white/15 bg-white/5 px-4 py-2 text-xs font-semibold text-slate-200 hover:bg-white/10"
          >
            Dashboard
          </button>
        </div>
      </div>
    </div>
  {/if}

  <!-- Ended / Error / Superseded Overlay -->
  {#if sessionOver}
    <div class="fixed inset-0 z-40 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div class="flex max-w-sm flex-col items-center gap-3 rounded-2xl border border-rose-400/30 bg-slate-950 p-5 text-center shadow-2xl">
        <h3 class="text-base font-bold text-white">
          {overTitle(streamState)}
        </h3>
        <p class="text-xs text-slate-300">
          {statusMessage || 'The Remote Play stream disconnected.'}
        </p>
        <div class="mt-2 flex items-center gap-2">
          <button
            type="button"
            onclick={handleRetry}
            class="rounded-xl bg-cyan-500 px-4 py-2 text-xs font-bold text-slate-950 hover:bg-cyan-400"
          >
            Reconnect
          </button>
          <button
            type="button"
            onclick={handleDisconnect}
            class="rounded-xl border border-white/15 bg-white/5 px-4 py-2 text-xs font-semibold text-slate-200 hover:bg-white/10"
          >
            Dashboard
          </button>
        </div>
      </div>
    </div>
  {/if}

  <!-- Collapsible Telemetry HUD -->
  {#if showHud}
    <div
      class="pointer-events-none fixed inset-x-0 top-2 z-20 flex justify-center px-20 safe-pt transition-opacity duration-300 {uiVisible ||
      showVirtualPad
        ? 'opacity-100'
        : 'opacity-0'}"
    >
      <div
        class="{uiVisible || showVirtualPad
          ? 'pointer-events-auto'
          : 'pointer-events-none'} flex flex-wrap items-center gap-2 rounded-full border border-white/15 bg-slate-950/75 px-3.5 py-1 text-[11px] text-slate-200 shadow-lg backdrop-blur-md"
      >
        <span class="inline-flex items-center gap-1.5 font-semibold text-white">
          <span class="h-2 w-2 rounded-full {stateDotClass(streamState)}"></span>
          {consoleRecord.name}
        </span>
        <span class="text-slate-500">|</span>
        <span class="font-mono">{stats.resolution || settings.resolution}</span>
        {#if settings.codec === 'h265'}
          <span
            class="rounded px-1.5 py-0.5 text-[10px] font-semibold {settings.hdr
              ? 'bg-amber-500/20 text-amber-200'
              : 'bg-cyan-500/20 text-cyan-200'}"
          >
            {settings.hdr ? 'HDR10' : 'HEVC'}
          </span>
        {/if}
        <span class="font-mono text-cyan-300">{Math.round(stats.fps)} fps</span>
        <span class="font-mono">{Math.round(stats.rttMs)} ms RTT</span>
        <span class="font-mono hidden sm:inline">{stats.jitterMs.toFixed(1)} ms jitter</span>
        <span class="font-mono">{Math.round(stats.bitrateKbps)} kbps</span>
        <span class="font-mono {stats.packetLossPct > 1 ? 'text-amber-300' : 'text-slate-300'}">
          {stats.packetLossPct.toFixed(1)}% loss
        </span>
        {#if consoleStats}
          <span class="text-slate-500">|</span>
          <span
            class="font-mono {consoleStats.packetLossPct > 1 ? 'text-amber-300' : 'text-slate-300'}"
            title="Console to server: packet loss, video frames lost, bitrate. The figures to its left are server to this device."
          >
            PS {consoleStats.packetLossPct.toFixed(1)}% · {consoleStats.framesLost} lost<span
              class="hidden sm:inline"
            >
              · {(consoleStats.bitrateKbps / 1000).toFixed(1)} Mbps</span
            >
          </span>
        {/if}
        {#if activeController}
          <span class="rounded bg-white/10 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-300">
            {activeController.kind.toUpperCase()}
          </span>
        {/if}
        {#if activeController?.webhid}
          <span class="rounded bg-cyan-500/20 px-1.5 py-0.5 text-[10px] font-semibold text-cyan-300">
            WebHID
          </span>
        {/if}
        <button
          type="button"
          onclick={() => activeSession?.requestKeyframe()}
          class="min-h-9 rounded bg-white/10 px-2.5 py-1 text-[11px] font-semibold text-slate-200 hover:bg-white/20"
          title="Request Video Keyframe"
        >
          IDR
        </button>
        {#if motionAvailable}
          <button
            type="button"
            aria-pressed={motionActive}
            onclick={handleToggleMotion}
            class="min-h-9 rounded px-2.5 py-1 text-[11px] font-semibold {motionActive
              ? 'bg-cyan-500/30 text-cyan-200'
              : 'bg-white/10 text-slate-200 hover:bg-white/20'}"
            title="Use this device's motion sensors as the controller gyro (experimental)"
          >
            GYRO
          </button>
        {/if}
        {#if fullscreenAvailable}
          <button
            type="button"
            aria-pressed={isFullscreen}
            onclick={handleToggleFullscreen}
            class="min-h-9 rounded bg-white/10 px-2.5 py-1 text-[11px] font-semibold text-slate-200 hover:bg-white/20"
            title={isFullscreen ? 'Leave fullscreen' : 'Enter fullscreen'}
          >
            {isFullscreen ? 'EXIT FULL' : 'FULL'}
          </button>
        {/if}
      </div>
    </div>
  {/if}

  <!-- Full-Screen Mobile Virtual Touchpad (1920x943 multi-touch + tap click) -->
  {#if mediaUnlocked && screenTouchpad && !showVirtualPad && !sessionBlocked}
    <ScreenTouchpad {inputManager} hintTrigger={touchpadHintKey} {uiVisible} />
  {/if}

  <!-- Toggleable Full Virtual DualSense -->
  {#if showVirtualPad}
    <VirtualDualSense {inputManager} hudVisible={showHud} />
  {/if}

  <!-- Backbone Landscape Pillarbox Side Rails -->
  <PillarboxControls
    {inputManager}
    visible={uiVisible || showVirtualPad || !mediaUnlocked}
    {showVirtualPad}
    {screenTouchpad}
    {showHud}
    {fitMode}
    {micMuted}
    onToggleVirtualPad={() => {
      setVirtualPad(!showVirtualPad);
      if (showVirtualPad) {
        clearUiHideTimer();
        uiVisible = true;
      } else {
        revealUi();
      }
    }}
    onToggleScreenTouchpad={handleToggleScreenTouchpad}
    onToggleHud={() => (showHud = !showHud)}
    onToggleFitMode={() => (fitMode = fitMode === 'fit' ? 'fill' : 'fit')}
    onToggleMicMute={handleToggleMicMute}
    {onOpenControllerModal}
    onDisconnect={handleDisconnect}
    onSleep={handleSleep}
  />
</div>
