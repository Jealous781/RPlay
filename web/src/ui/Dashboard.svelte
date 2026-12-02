<script lang="ts">
  import type {
    ConsoleRecord,
    ControllerKind,
    ControllerProfile,
    HealthResponse,
    ManualConsoleRequest,
    SessionInfo,
    StreamSettings,
  } from '../api/types';
  import { runNetworkTest, type NetworkTestResult } from '../stream/network_test';
  import { setThemeMode, theme } from '../theme.svelte';
  import { createPadNavigator } from './pad_nav';

  interface ActiveControllerInfo {
    id: string;
    name: string;
    kind: ControllerKind;
    webhid: boolean;
  }

  interface Props {
    health: HealthResponse | null;
    consoles: ConsoleRecord[];
    sessions: SessionInfo[];
    profiles: ControllerProfile[];
    activeController: ActiveControllerInfo | null;
    loading: boolean;
    discovering: boolean;
    errorMessage: string | null;
    updateAvailable: boolean;
    streamSettings: StreamSettings;
    onRefresh: () => void;
    onDiscover: () => void;
    onAddManual: (req: ManualConsoleRequest) => Promise<void>;
    onOpenPairing: (prefill?: ConsoleRecord | null) => void;
    onWake: (consoleRecord: ConsoleRecord) => Promise<void>;
    onDelete: (consoleRecord: ConsoleRecord) => Promise<void>;
    onPlay: (consoleRecord: ConsoleRecord) => void;
    onOpenControllerModal: () => void;
  }

  let {
    health,
    consoles,
    sessions,
    profiles,
    activeController,
    loading,
    discovering,
    errorMessage,
    updateAvailable,
    streamSettings = $bindable(),
    onRefresh,
    onDiscover,
    onAddManual,
    onOpenPairing,
    onWake,
    onDelete,
    onPlay,
    onOpenControllerModal,
  }: Props = $props();

  const IOS_BANNER_KEY = 'rplay_ios_install_banner_dismissed';

  // Orientation locking needs the Screen Orientation API and, on most
  // browsers, fullscreen. SDL-style keyboard input is unaffected.
  const orientationLock =
    typeof screen !== 'undefined' && 'orientation' in screen
      ? (screen.orientation as ScreenOrientation & {
          lock?: (orientation: string) => Promise<void>;
        })
      : null;
  const canRotate = typeof orientationLock?.lock === 'function';
  const touchDevice = typeof navigator !== 'undefined' && navigator.maxTouchPoints > 0;

  async function handleRotateLandscape(): Promise<void> {
    if (!orientationLock?.lock) return;

    try {
      await orientationLock.lock('landscape');
      actionNotice = null;
      return;
    } catch {
      // Most browsers only allow an orientation lock while fullscreen.
    }

    try {
      if (!document.fullscreenElement && document.documentElement.requestFullscreen) {
        await document.documentElement.requestFullscreen({ navigationUI: 'hide' });
      }
      await orientationLock.lock('landscape');
      actionNotice = null;
    } catch {
      if (document.fullscreenElement) {
        await document.exitFullscreen().catch(() => {});
      }
      actionNotice =
        'This browser cannot lock the screen orientation. Turn off rotation lock and rotate the device.';
    }
  }

  let showManualForm = $state(false);
  let manualName = $state('');
  let manualHost = $state('');
  let manualType = $state<'PS5' | 'PS4'>('PS5');
  let manualSubmitting = $state(false);
  let manualError = $state<string | null>(null);

  let wakingId = $state<string | null>(null);
  let deletingId = $state<string | null>(null);
  let confirmDeleteId = $state<string | null>(null);
  let actionNotice = $state<string | null>(null);
  let bannerDismissed = $state(false);
  let showIosInstallBanner = $state(false);
  let dashboardEl = $state<HTMLDivElement | null>(null);

  $effect(() => {
    if (!dashboardEl) return;
    return createPadNavigator(dashboardEl);
  });

  let networkTest = $state<{
    running: boolean;
    result: NetworkTestResult | null;
    error: string | null;
  } | null>(null);

  async function handleNetworkTest(): Promise<void> {
    if (networkTest?.running) return;
    networkTest = { running: true, result: null, error: null };
    try {
      const result = await runNetworkTest(streamSettings.bitrate);
      networkTest = { running: false, result, error: null };
    } catch (err) {
      networkTest = {
        running: false,
        result: null,
        error: err instanceof Error ? err.message : 'Connection test failed',
      };
    }
  }

  function networkVerdictLabel(verdict: NetworkTestResult['verdict']): string {
    if (verdict === 'good') return 'Good';
    if (verdict === 'fair') return 'Fair';
    return 'Poor';
  }

  function networkVerdictClass(verdict: NetworkTestResult['verdict']): string {
    if (verdict === 'good') return 'text-emerald-300';
    if (verdict === 'fair') return 'text-amber-300';
    return 'text-rose-300';
  }

  $effect(() => {
    if (typeof window === 'undefined') return;
    const dismissed = localStorage.getItem(IOS_BANNER_KEY) === '1';
    bannerDismissed = dismissed;

    const ua = navigator.userAgent;
    const isIos =
      /iPad|iPhone|iPod/.test(ua) ||
      (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
    const navWithStandalone = navigator as Navigator & { standalone?: boolean };
    const isStandalone =
      navWithStandalone.standalone === true ||
      window.matchMedia('(display-mode: standalone)').matches;

    showIosInstallBanner = isIos && !isStandalone && !dismissed;
  });

  function dismissIosBanner(): void {
    bannerDismissed = true;
    showIosInstallBanner = false;
    if (typeof window !== 'undefined') {
      localStorage.setItem(IOS_BANNER_KEY, '1');
    }
  }

  async function submitManualConsole(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    manualError = null;
    const host = manualHost.trim();
    const name = manualName.trim() || `${manualType} (${host})`;
    if (!host) {
      manualError = 'Enter a valid IP address or hostname.';
      return;
    }

    manualSubmitting = true;
    try {
      await onAddManual({ name, host, type: manualType });
      manualName = '';
      manualHost = '';
      showManualForm = false;
    } catch (err) {
      manualError = err instanceof Error ? err.message : 'Failed to add console';
    } finally {
      manualSubmitting = false;
    }
  }

  async function triggerWake(c: ConsoleRecord): Promise<void> {
    wakingId = c.id;
    actionNotice = null;
    try {
      await onWake(c);
      actionNotice = `Sent wake packet to ${c.name}. Its status updates here once it answers.`;
    } catch (err) {
      const reason = err instanceof Error ? err.message : 'unknown error';
      actionNotice = `Could not wake ${c.name}: ${reason}`;
    } finally {
      wakingId = null;
    }
  }

  function sessionFor(id: string): SessionInfo | undefined {
    return sessions.find((s) => s.consoleId === id);
  }

  // Describes who is using a console right now, for the badge on its card.
  function sessionLabel(s: SessionInfo): string {
    if (!s.attached) return 'Session paused';
    return s.owner ? `In use · ${s.owner}` : 'In use';
  }

  // Play wakes a resting console first, and re-attaches to a paused session.
  function playLabel(c: ConsoleRecord, s: SessionInfo | undefined): string {
    if (s && !s.attached) return 'Resume';
    if (s) return 'Play (in use)';
    if (c.status === 'standby') return 'Wake & Play';
    return 'Play';
  }

  async function triggerDelete(c: ConsoleRecord): Promise<void> {
    if (confirmDeleteId !== c.id) {
      confirmDeleteId = c.id;
      return;
    }
    deletingId = c.id;
    confirmDeleteId = null;
    try {
      await onDelete(c);
    } finally {
      deletingId = null;
    }
  }

  function statusDot(status: ConsoleRecord['status']): string {
    if (status === 'ready') return 'bg-emerald-400';
    if (status === 'standby') return 'bg-amber-400';
    return 'bg-slate-500';
  }

  function controllerKindLabel(kind?: ControllerKind): string {
    switch (kind) {
      case 'backbone':
        return 'Backbone One';
      case 'mfi':
        return 'MFi';
      case 'xinput':
        return 'XInput';
      case 'sony':
        return 'Sony DualSense/DS4';
      case 'nintendo':
        return 'Nintendo';
      case 'dinput':
        return 'DInput';
      default:
        return 'Controller';
    }
  }

  const resolutions: Array<StreamSettings['resolution']> = ['auto', '540p', '720p', '1080p'];
  const fpsOptions: Array<StreamSettings['fps']> = [30, 60];
  const bitrateOptions = [
    { label: 'Auto', value: 0 },
    { label: '6000 kbps', value: 6000 },
    { label: '10000 kbps', value: 10000 },
    { label: '15000 kbps', value: 15000 },
  ];
  const webCodecsSupported =
    typeof window !== 'undefined' && typeof VideoDecoder === 'function';
</script>

<div bind:this={dashboardEl} class="scrollable-panel min-h-[100dvh] w-full overflow-y-auto bg-slate-950 text-slate-100 safe-inset">
  <div class="mx-auto flex w-full max-w-6xl flex-col gap-5 px-4 py-5 sm:px-6 lg:px-8">
    <!-- Top Header -->
    <header class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-white/10 bg-slate-900/60 px-4 py-3.5">
      <div class="flex items-center gap-3">
        <img src="/icons/icon.svg" alt="RPlay" class="h-10 w-10 rounded-xl shadow-lg" />
        <div>
          <div class="flex flex-wrap items-center gap-2.5">
            <h1 class="text-xl font-bold tracking-tight text-white">RPlay</h1>
            {#if health}
              <span
                class="inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11px] font-semibold {health.engine ===
                'mock'
                  ? 'border-amber-400/35 bg-amber-500/15 text-amber-300'
                  : 'border-cyan-400/35 bg-cyan-500/15 text-cyan-300'}"
              >
                <span
                  class="h-1.5 w-1.5 rounded-full {health.engine === 'mock'
                    ? 'bg-amber-400'
                    : 'bg-cyan-400'}"
                ></span>
                {health.engine}
              </span>
            {/if}

            <div
              class="flex items-center gap-0.5 rounded-lg border border-white/10 bg-white/5 p-0.5"
              role="group"
              aria-label="Colour mode"
            >
              <button
                type="button"
                aria-pressed={theme.mode === 'light'}
                aria-label="Light theme"
                title="Light"
                onclick={() => setThemeMode('light')}
                class="flex h-8 w-8 items-center justify-center rounded-md transition active:scale-95 {theme.mode ===
                'light'
                  ? 'bg-cyan-500 text-slate-950'
                  : 'text-slate-400 hover:bg-white/10 hover:text-white'}"
              >
                <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <circle cx="12" cy="12" r="4" />
                  <path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" stroke-linecap="round" />
                </svg>
              </button>
              <button
                type="button"
                aria-pressed={theme.mode === 'dark'}
                aria-label="Dark theme"
                title="Dark"
                onclick={() => setThemeMode('dark')}
                class="flex h-8 w-8 items-center justify-center rounded-md transition active:scale-95 {theme.mode ===
                'dark'
                  ? 'bg-cyan-500 text-slate-950'
                  : 'text-slate-400 hover:bg-white/10 hover:text-white'}"
              >
                <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" stroke-linecap="round" stroke-linejoin="round" />
                </svg>
              </button>
              <button
                type="button"
                aria-pressed={theme.mode === 'system'}
                aria-label="Follow system colour mode"
                title="System"
                onclick={() => setThemeMode('system')}
                class="flex h-8 w-8 items-center justify-center rounded-md transition active:scale-95 {theme.mode ===
                'system'
                  ? 'bg-cyan-500 text-slate-950'
                  : 'text-slate-400 hover:bg-white/10 hover:text-white'}"
              >
                <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
                  <rect x="2" y="3" width="20" height="14" rx="2" />
                  <path d="M8 21h8M12 17v4" stroke-linecap="round" />
                </svg>
              </button>
            </div>
          </div>
        </div>
      </div>

      {#if health?.publicLogin}
        <form action="/logout" method="post">
          <button type="submit" class="rounded-lg border border-white/15 px-3 py-1.5 text-xs text-slate-300">
            退出登录
          </button>
        </form>
      {/if}
      <!-- Tailscale Identity & Status Badge -->
      <div class="flex flex-wrap items-center gap-2">
        {#if health?.tailscale}
          <div
            class="flex items-center gap-2.5 rounded-xl border px-3 py-1.5 text-xs {health.tailscale
              .detected
              ? 'border-sky-400/30 bg-sky-500/10 text-sky-100'
              : 'border-white/10 bg-white/5 text-slate-300'}"
          >
            <span
              class="h-2 w-2 rounded-full {health.tailscale.detected
                ? 'bg-emerald-400'
                : 'bg-slate-400'}"
            ></span>
            <div class="flex flex-col leading-tight">
              <span class="font-semibold">
                {health.tailscale.detected
                  ? health.tailscale.hostname || `Tailscale (${health.tailscale.mode})`
                  : `Local (${health.tailscale.mode})`}
              </span>
              <span class="text-[11px] text-slate-400">
                {#if health.tailscale.ip}{health.tailscale.ip}{/if}
                {#if health.tailscale.userLogin || health.tailscale.userName}
                  {health.tailscale.ip ? ' · ' : ''}{health.tailscale.userName ||
                    health.tailscale.userLogin}
                {/if}
              </span>
            </div>
          </div>
        {/if}

        {#if canRotate && touchDevice}
          <button
            type="button"
            onclick={handleRotateLandscape}
            aria-label="Lock to landscape"
            title="Lock to landscape (may enter fullscreen)"
            class="rounded-lg border border-white/10 bg-white/5 p-2 text-slate-200 transition hover:bg-white/10"
          >
            <svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
              <path d="M21 12a9 9 0 1 1-2.64-6.36" stroke-linecap="round" />
              <path d="M21 3v6h-6" stroke-linecap="round" stroke-linejoin="round" />
            </svg>
          </button>
        {/if}

        <button
          type="button"
          onclick={onRefresh}
          class="rounded-lg border border-white/10 bg-white/5 px-3 py-2 text-xs font-medium text-slate-200 transition hover:bg-white/10"
        >
          Refresh
        </button>
      </div>
    </header>

    <!-- The server was upgraded while this page stayed open -->
    {#if updateAvailable}
      <div
        role="status"
        class="flex items-center justify-between gap-3 rounded-xl border border-emerald-400/30 bg-emerald-950/50 px-4 py-3 text-sm text-emerald-100"
      >
        <p>
          <span class="font-semibold text-white">RPlay was updated.</span>
          Reload to use the new version; this page is still running the old one.
        </p>
        <button
          type="button"
          onclick={() => window.location.reload()}
          class="shrink-0 rounded-lg bg-emerald-400 px-3 py-1.5 text-xs font-bold text-slate-950 hover:bg-emerald-300"
        >
          Reload
        </button>
      </div>
    {/if}

    <!-- iOS Safari PWA Install Banner -->
    {#if showIosInstallBanner && !bannerDismissed}
      <div class="flex items-center justify-between gap-3 rounded-xl border border-cyan-500/25 bg-cyan-500/10 px-4 py-3 text-sm text-cyan-100">
        <div class="flex items-center gap-3">
          <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-cyan-500/20 text-cyan-300">
            <svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true">
              <path d="M12 3v12m0-12 4 4m-4-4-4 4" stroke-linecap="round" stroke-linejoin="round" />
              <path d="M5 12v7a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-7" stroke-linecap="round" />
            </svg>
          </div>
          <div>
            <p class="font-semibold text-white">Install RPlay for Fullscreen Landscape + Backbone Play</p>
            <p class="text-xs text-cyan-200/80">
              Tap <strong class="text-white">Share</strong> → <strong class="text-white">Add to Home Screen</strong> in Safari to unlock edge-to-edge fullscreen without browser chrome.
            </p>
          </div>
        </div>
        <button
          type="button"
          onclick={dismissIosBanner}
          aria-label="Dismiss install banner"
          class="shrink-0 rounded-lg border border-white/15 bg-white/5 px-2.5 py-1 text-xs font-medium text-slate-200 hover:bg-white/15"
        >
          Dismiss
        </button>
      </div>
    {/if}

    <!-- Controller Status Chip + Stream Quality Settings Bar -->
    <section class="grid gap-3 lg:grid-cols-[1fr_auto_auto]">
      <div class="flex flex-wrap items-center gap-3 rounded-xl border border-white/10 bg-slate-900/50 px-4 py-3">
        <div class="flex items-center gap-1.5">
          <span class="text-xs text-slate-400 mr-1">Res</span>
          {#each resolutions as res}
            <button
              type="button"
              onclick={() => (streamSettings = { ...streamSettings, resolution: res })}
              title={res === 'auto'
                ? 'PS4: picks resolution via speed test · PS5: adjusts live to connection speed'
                : undefined}
              class="rounded-lg px-2.5 py-1 text-xs font-semibold transition {streamSettings.resolution ===
              res
                ? 'bg-cyan-500 text-slate-950 shadow-sm'
                : 'bg-white/5 text-slate-300 hover:bg-white/10'}"
            >
              {res === 'auto' ? 'Auto' : res}
            </button>
          {/each}
        </div>

        <div class="h-4 w-px bg-white/10 hidden sm:block"></div>

        <div class="flex items-center gap-1.5">
          <span class="text-xs text-slate-400 mr-1">FPS</span>
          {#each fpsOptions as fps}
            <button
              type="button"
              onclick={() => (streamSettings = { ...streamSettings, fps })}
              class="rounded-lg px-2.5 py-1 text-xs font-semibold transition {streamSettings.fps ===
              fps
                ? 'bg-cyan-500 text-slate-950 shadow-sm'
                : 'bg-white/5 text-slate-300 hover:bg-white/10'}"
            >
              {fps}
            </button>
          {/each}
        </div>

        <div class="h-4 w-px bg-white/10 hidden sm:block"></div>

        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-slate-400 mr-1">Bitrate</span>
          {#each bitrateOptions as opt}
            <button
              type="button"
              onclick={() => (streamSettings = { ...streamSettings, bitrate: opt.value })}
              class="rounded-lg px-2.5 py-1 text-xs font-semibold transition {streamSettings.bitrate ===
              opt.value
                ? 'bg-cyan-500 text-slate-950 shadow-sm'
                : 'bg-white/5 text-slate-300 hover:bg-white/10'}"
            >
              {opt.label}
            </button>
          {/each}
        </div>

        <div class="h-4 w-px bg-white/10 hidden sm:block"></div>

        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-slate-400 mr-1">Codec</span>
          <button
            type="button"
            onclick={() => (streamSettings = { ...streamSettings, codec: 'h264', hdr: false })}
            class="rounded-lg px-2.5 py-1 text-xs font-semibold transition {streamSettings.codec === 'h264'
              ? 'bg-cyan-500 text-slate-950 shadow-sm'
              : 'bg-white/5 text-slate-300 hover:bg-white/10'}"
          >
            H.264
          </button>
          <button
            type="button"
            disabled={!webCodecsSupported}
            onclick={() => (streamSettings = { ...streamSettings, codec: 'h265' })}
            class="rounded-lg px-2.5 py-1 text-xs font-semibold transition disabled:opacity-40 {streamSettings.codec === 'h265'
              ? 'bg-cyan-500 text-slate-950 shadow-sm'
              : 'bg-white/5 text-slate-300 hover:bg-white/10'}"
            title={webCodecsSupported
              ? 'PS5 HEVC (H.265) via WebCodecs hardware decoder'
              : 'Requires WebCodecs VideoDecoder support'}
          >
            HEVC (PS5)
          </button>
          {#if streamSettings.codec === 'h265'}
            <button
              type="button"
              onclick={() => (streamSettings = { ...streamSettings, hdr: !streamSettings.hdr })}
              class="rounded-lg border px-2.5 py-1 text-xs font-semibold transition {streamSettings.hdr
                ? 'border-amber-400/70 bg-amber-500/25 text-amber-200'
                : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
              title="Enable 10-bit HDR10 HEVC on PS5"
            >
              {streamSettings.hdr ? 'HDR10 ON' : 'SDR'}
            </button>
          {/if}
        </div>

        <div class="h-4 w-px bg-white/10 hidden sm:block"></div>

        <div class="flex items-center gap-1.5">
          <span class="text-xs text-slate-400 mr-1">Typing</span>
          <button
            type="button"
            aria-pressed={streamSettings.keyboard}
            onclick={() => (streamSettings = { ...streamSettings, keyboard: !streamSettings.keyboard })}
            class="rounded-lg border px-2.5 py-1 text-xs font-semibold transition {streamSettings.keyboard
              ? 'border-cyan-400/70 bg-cyan-500/25 text-cyan-100'
              : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
            title="When a text field opens on the console, type with this device's keyboard instead of the on-screen one"
          >
            {streamSettings.keyboard ? 'This device' : 'On console'}
          </button>
        </div>
      </div>

      <!-- Live Controller Chip -->
      <button
        type="button"
        onclick={onOpenControllerModal}
        class="flex items-center justify-between gap-3 rounded-xl border border-white/10 bg-slate-900/50 px-4 py-3 text-left transition hover:border-cyan-400/40 hover:bg-slate-900/80"
      >
        <div class="flex items-center gap-3">
          <span
            class="h-2.5 w-2.5 rounded-full {activeController
              ? 'bg-emerald-400'
              : 'bg-slate-500'}"
          ></span>
          <div>
            <div class="text-xs font-semibold text-white">
              {activeController
                ? activeController.name || controllerKindLabel(activeController.kind)
                : 'No Physical Controller'}
            </div>
            <div class="text-[11px] text-slate-400">
              {activeController
                ? `${controllerKindLabel(activeController.kind)}${activeController.webhid ? ' · WebHID' : ''} · ${profiles.length} profile${profiles.length === 1 ? '' : 's'} · D-pad navigates`
                : 'Tap to edit touch controls, remap or connect WebHID'}
            </div>
          </div>
        </div>
        <span class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-[11px] font-medium text-cyan-300">
          {activeController ? 'Configure' : 'Touch settings'}
        </span>
      </button>

      {#if !health?.directUdp}
      <!-- Idle Connection Test (server ⇄ this device) -->
      <div
        class="flex items-center justify-between gap-3 rounded-xl border border-white/10 bg-slate-900/50 px-4 py-3"
        title="Tests latency and download speed to this device. The console → server leg is measured in-stream with TEST."
      >
        <div class="min-w-0">
          <div class="text-xs font-medium text-slate-400">Connection</div>
          {#if networkTest?.running}
            <div class="text-xs font-semibold text-white">Testing…</div>
            <div class="text-[11px] text-slate-400">Latency and download</div>
          {:else if networkTest?.result}
            <div class="text-xs font-semibold {networkVerdictClass(networkTest.result.verdict)}">
              {networkVerdictLabel(networkTest.result.verdict)}
            </div>
            <div class="text-[11px] text-slate-400">
              {networkTest.result.rttMs} ms · {networkTest.result.mbps} Mbps
            </div>
          {:else if networkTest?.error}
            <div class="text-xs font-semibold text-rose-300">Test failed</div>
            <div class="truncate text-[11px] text-slate-400" title={networkTest.error}>
              {networkTest.error}
            </div>
          {:else}
            <div class="text-xs font-semibold text-white">Server ⇄ this device</div>
            <div class="text-[11px] text-slate-400">Latency &amp; download when idle</div>
          {/if}
        </div>
        <button
          type="button"
          disabled={networkTest?.running}
          onclick={handleNetworkTest}
          class="shrink-0 rounded-lg border border-cyan-400/40 bg-cyan-500/15 px-3 py-1.5 text-[11px] font-semibold text-cyan-200 transition hover:bg-cyan-500/25 disabled:opacity-50"
        >
          {networkTest?.running ? '…' : networkTest?.result ? 'Retest' : 'Test'}
        </button>
      </div>
      {/if}
    </section>

    {#if errorMessage}
      <div class="rounded-xl border border-rose-500/40 bg-rose-500/15 px-4 py-2.5 text-xs text-rose-200">
        {errorMessage}
      </div>
    {/if}

    {#if actionNotice}
      <div class="rounded-xl border border-cyan-500/35 bg-cyan-500/10 px-4 py-2.5 text-xs text-cyan-200">
        {actionNotice}
      </div>
    {/if}

    <!-- Consoles Section Header & Actions -->
    <section class="flex flex-col gap-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-semibold text-white">Consoles</h2>
          <p class="text-xs text-slate-400">Discover PS4/PS5 consoles on your LAN or connect by IP.</p>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <button
            type="button"
            disabled={discovering}
            onclick={onDiscover}
            class="inline-flex items-center gap-2 rounded-lg border border-cyan-400/35 bg-cyan-500/15 px-3.5 py-2 text-xs font-semibold text-cyan-200 transition hover:bg-cyan-500/25 disabled:opacity-50"
          >
            <svg
              class="h-3.5 w-3.5 {discovering ? 'animate-spin' : ''}"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              stroke-width="2"
              aria-hidden="true"
            >
              <path d="M21 12a9 9 0 1 1-6.219-8.56" stroke-linecap="round" />
            </svg>
            {discovering ? 'Scanning LAN...' : 'Scan LAN'}
          </button>

          <button
            type="button"
            onclick={() => (showManualForm = !showManualForm)}
            class="rounded-lg border border-white/15 bg-white/5 px-3.5 py-2 text-xs font-semibold text-slate-200 transition hover:bg-white/10"
          >
            {showManualForm ? 'Close Manual IP' : 'Add Manual IP'}
          </button>

          <button
            type="button"
            onclick={() => onOpenPairing(null)}
            class="rounded-lg bg-cyan-500 px-3.5 py-2 text-xs font-semibold text-slate-950 transition hover:bg-cyan-400"
          >
            Pair Console
          </button>
        </div>
      </div>

      <!-- Inline Add Manual IP Form -->
      {#if showManualForm}
        <form
          onsubmit={submitManualConsole}
          class="grid gap-3 rounded-xl border border-white/15 bg-slate-900/75 p-4 sm:grid-cols-[1fr_1fr_auto_auto] sm:items-end"
        >
          <label class="flex flex-col gap-1 text-xs">
            <span class="font-medium text-slate-300">IP Address / Host</span>
            <input
              type="text"
              bind:value={manualHost}
              placeholder="192.168.1.50"
              required
              class="rounded-lg border border-white/15 bg-slate-950 px-3 py-2 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
            />
          </label>

          <label class="flex flex-col gap-1 text-xs">
            <span class="font-medium text-slate-300">Nickname (optional)</span>
            <input
              type="text"
              bind:value={manualName}
              placeholder="Living Room PS5"
              class="rounded-lg border border-white/15 bg-slate-950 px-3 py-2 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
            />
          </label>

          <label class="flex flex-col gap-1 text-xs">
            <span class="font-medium text-slate-300">Console</span>
            <select
              bind:value={manualType}
              class="rounded-lg border border-white/15 bg-slate-950 px-3 py-2 text-sm text-white focus:border-cyan-400 focus:outline-none"
            >
              <option value="PS5">PS5</option>
              <option value="PS4">PS4</option>
            </select>
          </label>

          <button
            type="submit"
            disabled={manualSubmitting}
            class="rounded-lg bg-cyan-500 px-4 py-2 text-sm font-semibold text-slate-950 transition hover:bg-cyan-400 disabled:opacity-50"
          >
            {manualSubmitting ? 'Adding...' : 'Add Console'}
          </button>

          {#if manualError}
            <p class="sm:col-span-4 text-xs text-rose-300">{manualError}</p>
          {/if}
        </form>
      {/if}

      <!-- Consoles Grid -->
      {#if loading}
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {#each [1, 2] as _}
            <div class="h-44 animate-pulse rounded-xl border border-white/10 bg-slate-900/50"></div>
          {/each}
        </div>
      {:else if consoles.length === 0}
        <div class="flex flex-col items-center justify-center gap-3 rounded-xl border border-dashed border-white/15 bg-slate-900/35 px-6 py-12 text-center">
          <p class="text-sm font-semibold text-slate-200">No consoles discovered or paired yet</p>
          <p class="max-w-md text-xs text-slate-400">
            Click <strong class="text-cyan-300">Scan LAN</strong> to search your local network, or add your console manually by IP and pair using an 8-digit PIN from PlayStation Remote Play settings.
          </p>
        </div>
      {:else}
        <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {#each consoles as consoleItem (consoleItem.id)}
            {@const liveSession = sessionFor(consoleItem.id)}
            <article class="flex flex-col justify-between gap-4 rounded-xl border border-white/10 bg-slate-900/65 p-4 shadow-lg transition hover:border-white/20">
              <div class="flex items-start justify-between gap-2">
                <div>
                  <h3 class="flex items-center gap-2 text-base font-semibold text-white">
                    <span class="h-2 w-2 rounded-full {statusDot(consoleItem.status)}"></span>
                    {consoleItem.name}
                  </h3>
                  <p class="mt-0.5 text-xs text-slate-400">
                    {consoleItem.type} · {consoleItem.host}{#if consoleItem.systemVersion} · fw {consoleItem.systemVersion}{/if}
                  </p>
                </div>

                {#if liveSession}
                  <span
                    class="shrink-0 text-[11px] font-medium {liveSession.attached
                      ? 'text-slate-300'
                      : 'text-amber-200'}"
                  >
                    {sessionLabel(liveSession)}
                  </span>
                {/if}
              </div>

              <div class="flex flex-col gap-2">
                {#if consoleItem.registered}
                  <button
                    type="button"
                    onclick={() => onPlay(consoleItem)}
                    class="w-full rounded-lg bg-cyan-500 py-2.5 text-sm font-bold text-slate-950 transition hover:bg-cyan-400"
                    title="Start Remote Play Stream"
                  >
                    {playLabel(consoleItem, liveSession)}
                  </button>
                {:else}
                  <button
                    type="button"
                    onclick={() => onOpenPairing(consoleItem)}
                    class="w-full rounded-lg border border-amber-400/40 bg-amber-500/15 py-2.5 text-sm font-bold text-amber-200 transition hover:bg-amber-500/25"
                    title="Link PlayStation account and pair with 8-digit PIN"
                  >
                    Pair Console
                  </button>
                {/if}

                <div class="grid grid-cols-3 gap-2">
                  <button
                    type="button"
                    onclick={() => onOpenPairing(consoleItem)}
                    class="rounded-lg border border-white/10 bg-white/5 py-1.5 text-xs font-medium text-slate-200 transition hover:bg-white/10"
                  >
                    {consoleItem.registered ? 'Re-pair' : 'Pair PIN'}
                  </button>

                  <button
                    type="button"
                    disabled={wakingId === consoleItem.id}
                    onclick={() => triggerWake(consoleItem)}
                    class="rounded-lg border border-white/10 bg-white/5 py-1.5 text-xs font-medium text-slate-200 transition hover:bg-white/10 disabled:opacity-50"
                  >
                    {wakingId === consoleItem.id ? 'Waking...' : 'Wake'}
                  </button>

                  <button
                    type="button"
                    disabled={deletingId === consoleItem.id}
                    onclick={() => triggerDelete(consoleItem)}
                    class="rounded-lg border py-1.5 text-xs font-medium transition disabled:opacity-50 {confirmDeleteId ===
                    consoleItem.id
                      ? 'border-rose-400 bg-rose-500/25 text-rose-100'
                      : 'border-white/10 bg-white/5 text-slate-300 hover:border-rose-400/40 hover:text-rose-200'}"
                  >
                    {deletingId === consoleItem.id
                      ? '...'
                      : confirmDeleteId === consoleItem.id
                        ? 'Confirm'
                        : 'Delete'}
                  </button>
                </div>
              </div>
            </article>
          {/each}
        </div>
      {/if}
    </section>

    <!-- Version, license and where to get the source of the running server -->
    {#if health}
      <footer class="flex flex-wrap items-center justify-center gap-x-2 gap-y-1 pb-2 text-[11px] text-slate-500">
        <span>RPlay {health.version}</span>
        <span aria-hidden="true">·</span>
        <span>Free software under the GNU AGPL v3</span>
        {#if health.sourceUrl}
          <span aria-hidden="true">·</span>
          <a
            href={health.sourceUrl}
            target="_blank"
            rel="noopener noreferrer"
            class="text-cyan-400 underline-offset-2 hover:underline"
          >
            Source code
          </a>
        {/if}
      </footer>
    {/if}
  </div>
</div>
