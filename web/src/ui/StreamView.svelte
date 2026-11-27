<script lang="ts">
  import type {
    ConsoleRecord,
    ControllerKind,
    ControlServerMessage,
    SessionStreamState,
    StreamSettings,
    StreamStats,
  } from '../api/types';
  import type { InputManager } from '../input/manager';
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

  let videoEl = $state<HTMLVideoElement | null>(null);
  let canvasEl = $state<HTMLCanvasElement | null>(null);
  let mediaUnlocked = $state(false);
  let streamState = $state<SessionStreamState>('connecting');
  let statusMessage = $state<string | null>(null);
  let graceSecondsRemaining = $state(20);
  let showHud = $state(true);
  let showVirtualPad = $state(false);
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
    if (!mediaUnlocked || showVirtualPad || streamState === 'error' || streamState === 'ended') {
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
    if (!mediaUnlocked || showVirtualPad || streamState === 'error' || streamState === 'ended') {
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
          }
        },
        onStats: (nextStats: StreamStats) => {
          stats = nextStats;
        },
        onControl: (msg: ControlServerMessage) => {
          inputManager.handleControlMessage(msg);
        },
      },
    });

    activeSession = session;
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
  }

  function handleToggleScreenTouchpad(): void {
    const next = !screenTouchpad;
    screenTouchpad = next;
    if (next) {
      showVirtualPad = false;
      touchpadHintKey += 1;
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

  function stateDotClass(state: SessionStreamState): string {
    if (state === 'streaming') return 'bg-emerald-400';
    if (state === 'grace' || state === 'connecting') return 'bg-amber-400 animate-pulse';
    return 'bg-rose-400';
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
            {settings.resolution} · {settings.fps} FPS · Tap below to enable unmuted audio &amp; keep screen awake.
          </p>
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

  <!-- Non-blocking Microphone Error Banner -->
  {#if micError}
    <div class="pointer-events-none fixed inset-x-0 top-14 z-30 flex justify-center px-4 safe-pt">
      <div class="rounded-full border border-rose-400/40 bg-rose-950/90 px-4 py-1.5 text-xs font-semibold text-rose-100 shadow-lg backdrop-blur-md">
        Mic: {micError}
      </div>
    </div>
  {/if}

  <!-- Ended / Error Overlay -->
  {#if streamState === 'error' || streamState === 'ended'}
    <div class="fixed inset-0 z-40 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm">
      <div class="flex max-w-sm flex-col items-center gap-3 rounded-2xl border border-rose-400/30 bg-slate-950 p-5 text-center shadow-2xl">
        <h3 class="text-base font-bold text-white">
          {streamState === 'error' ? 'Stream Connection Lost' : 'Session Ended'}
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
        <span class="font-mono text-cyan-300">{Math.round(stats.fps)} fps</span>
        <span class="font-mono">{Math.round(stats.rttMs)} ms RTT</span>
        <span class="font-mono hidden sm:inline">{stats.jitterMs.toFixed(1)} ms jitter</span>
        <span class="font-mono">{Math.round(stats.bitrateKbps)} kbps</span>
        <span class="font-mono {stats.packetLossPct > 1 ? 'text-amber-300' : 'text-slate-300'}">
          {stats.packetLossPct.toFixed(1)}% loss
        </span>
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
          class="rounded bg-white/10 px-1.5 py-0.5 text-[10px] font-semibold text-slate-200 hover:bg-white/20"
          title="Request Video Keyframe"
        >
          IDR
        </button>
      </div>
    </div>
  {/if}

  <!-- Full-Screen Mobile Virtual Touchpad (1920x943 multi-touch + tap click) -->
  {#if mediaUnlocked && screenTouchpad && !showVirtualPad && streamState !== 'error' && streamState !== 'ended'}
    <ScreenTouchpad {inputManager} hintTrigger={touchpadHintKey} />
  {/if}

  <!-- Toggleable Full Virtual DualSense -->
  {#if showVirtualPad}
    <VirtualDualSense {inputManager} />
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
      showVirtualPad = !showVirtualPad;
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
