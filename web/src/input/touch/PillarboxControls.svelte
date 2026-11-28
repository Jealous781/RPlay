<script lang="ts">
  import { onDestroy } from 'svelte';
  import { PSButton } from '../../api/types';
  import type { InputManager } from '../manager';

  interface Props {
    inputManager: InputManager;
    visible?: boolean;
    showVirtualPad: boolean;
    screenTouchpad: boolean;
    showHud: boolean;
    fitMode: 'fit' | 'fill';
    micMuted: boolean;
    fullscreenAvailable: boolean;
    isFullscreen: boolean;
    motionAvailable: boolean;
    motionActive: boolean;
    onToggleVirtualPad: () => void;
    onToggleScreenTouchpad: () => void;
    onToggleHud: () => void;
    onToggleFitMode: () => void;
    onToggleMicMute: () => void | Promise<void>;
    onToggleFullscreen: () => void | Promise<void>;
    onToggleMotion: () => void | Promise<void>;
    onToggleRails: () => void;
    onRunConnectionTest: () => void;
    onOpenControllerModal: () => void;
    onDisconnect: () => void;
    onSleep: () => void;
  }

  let {
    inputManager,
    visible = true,
    showVirtualPad,
    screenTouchpad,
    showHud,
    fitMode,
    micMuted,
    fullscreenAvailable,
    isFullscreen,
    motionAvailable,
    motionActive,
    onToggleVirtualPad,
    onToggleScreenTouchpad,
    onToggleHud,
    onToggleFitMode,
    onToggleMicMute,
    onToggleFullscreen,
    onToggleMotion,
    onToggleRails,
    onRunConnectionTest,
    onOpenControllerModal,
    onDisconnect,
    onSleep,
  }: Props = $props();

  let isBright = $state(true);
  let sleepConfirm = $state(false);
  let pressedButtons = $state<number>(0);

  let dimTimer: ReturnType<typeof setTimeout> | null = null;
  let sleepConfirmTimer: ReturnType<typeof setTimeout> | null = null;

  function bumpActivity(): void {
    isBright = true;
    if (dimTimer) clearTimeout(dimTimer);
    dimTimer = setTimeout(() => {
      isBright = false;
    }, 3000);
  }

  $effect(() => {
    bumpActivity();
    return () => {
      if (dimTimer) clearTimeout(dimTimer);
      if (sleepConfirmTimer) clearTimeout(sleepConfirmTimer);
    };
  });

  onDestroy(() => {
    if (pressedButtons & PSButton.PS) inputManager.setVirtualButton(PSButton.PS, false);
    if (pressedButtons & PSButton.Share) inputManager.setVirtualButton(PSButton.Share, false);
  });

  function handleHoldButtonDown(mask: number, e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    bumpActivity();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    pressedButtons |= mask;
    inputManager.setVirtualButton(mask, true);
  }

  function handleHoldButtonUp(mask: number, e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    bumpActivity();
    if (pressedButtons & mask) {
      pressedButtons &= ~mask;
      inputManager.setVirtualButton(mask, false);
    }
  }

  function handleSleepPress(): void {
    bumpActivity();
    if (!sleepConfirm) {
      sleepConfirm = true;
      if (sleepConfirmTimer) clearTimeout(sleepConfirmTimer);
      sleepConfirmTimer = setTimeout(() => {
        sleepConfirm = false;
      }, 3500);
      return;
    }
    sleepConfirm = false;
    if (sleepConfirmTimer) clearTimeout(sleepConfirmTimer);
    onSleep();
  }

  function handleMicPress(): void {
    bumpActivity();
    void onToggleMicMute();
  }
</script>

<!-- Left Rail: two compact corner cards, so the middle of the edge stays free. -->
<aside
  class="pointer-events-none fixed inset-y-0 left-0 z-20 flex flex-col items-start justify-between"
  style="padding-top: calc(env(safe-area-inset-top, 0px) + 0.5rem); padding-bottom: calc(env(safe-area-inset-bottom, 0px) + 0.5rem); padding-left: env(safe-area-inset-left, 0px);"
  aria-label="Left PlayStation quick rail"
  aria-hidden={!visible}
>
  <div
    role="toolbar"
    aria-label="PlayStation system buttons"
    tabindex="-1"
    class="{visible
      ? 'pointer-events-auto'
      : 'pointer-events-none'} ml-1.5 flex w-14 flex-col items-center gap-2 rounded-2xl border border-white/10 bg-slate-950/70 p-1.5 shadow-xl backdrop-blur-md transition-opacity duration-300 sm:w-16 {!visible
      ? 'opacity-0'
      : isBright
        ? 'opacity-100'
        : 'opacity-80'}"
    onpointerdown={bumpActivity}
  >
    <button
      type="button"
      class="flex h-11 w-full flex-col items-center justify-center rounded-xl border text-[10px] font-bold tracking-wider transition active:scale-95 {pressedButtons &
      PSButton.PS
        ? 'border-cyan-400 bg-cyan-500/30 text-cyan-200 shadow-[0_0_16px_rgba(34,211,238,0.45)]'
        : 'border-white/10 bg-white/5 text-slate-200 hover:border-cyan-400/50 hover:bg-cyan-500/15'}"
      onpointerdown={(e) => handleHoldButtonDown(PSButton.PS, e)}
      onpointerup={(e) => handleHoldButtonUp(PSButton.PS, e)}
      onpointercancel={(e) => handleHoldButtonUp(PSButton.PS, e)}
      title="PlayStation Home Button"
    >
      <svg class="h-4 w-4 mb-0.5" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
        <path d="M10.5 3.5v13.2l2.8 1V8.6c1.5.5 2.2 1.4 2.2 3 0 1.9-.9 2.7-2.2 2.4v2.6c2.6.8 5-.5 5-4.3 0-3.3-1.9-5.3-5.2-6.4L10.5 3.5zm-1.6 9.6-4.7 1.7c-1.3.5-2 1.2-2 2.1 0 1.2 1.2 2 3.1 1.4l3.6-1.2v-1.8l-2.3.8c-.7.2-1.2 0-1.2-.4s.4-.7 1.1-1l2.4-.9v-.7zm12.8 1.5c-1.3-.4-2.8-.4-4.2.1l-1.9.7v1.8l2.2-.8c.8-.3 1.5-.2 1.8.1.3.4 0 .9-.9 1.2l-3.1 1.1v1.8l4.3-1.5c1.8-.6 2.8-1.5 2.8-2.6 0-.9-.4-1.5-1-1.9z" />
      </svg>
      <span>PS</span>
    </button>

    <button
      type="button"
      class="flex h-11 w-full flex-col items-center justify-center rounded-xl border text-[9px] font-semibold tracking-wide transition active:scale-95 {pressedButtons &
      PSButton.Share
        ? 'border-cyan-400 bg-cyan-500/30 text-cyan-200'
        : 'border-white/10 bg-white/5 text-slate-300 hover:border-white/25 hover:bg-white/10'}"
      onpointerdown={(e) => handleHoldButtonDown(PSButton.Share, e)}
      onpointerup={(e) => handleHoldButtonUp(PSButton.Share, e)}
      onpointercancel={(e) => handleHoldButtonUp(PSButton.Share, e)}
      title="Share / Create Button"
    >
      <span class="text-xs leading-none mb-0.5">•••</span>
      <span>CREATE</span>
    </button>
  </div>

  <div
    role="toolbar"
    aria-label="Touch input and controller settings"
    tabindex="-1"
    class="{visible
      ? 'pointer-events-auto'
      : 'pointer-events-none'} ml-1.5 flex w-14 flex-col items-center gap-1.5 rounded-2xl border border-white/10 bg-slate-950/70 p-1.5 shadow-xl backdrop-blur-md transition-opacity duration-300 sm:w-16 {!visible
      ? 'opacity-0'
      : isBright
        ? 'opacity-100'
        : 'opacity-80'}"
    onpointerdown={bumpActivity}
  >
    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onToggleScreenTouchpad();
      }}
      class="flex h-11 w-full flex-col items-center justify-center rounded-xl border text-[9px] font-semibold transition active:scale-95 {screenTouchpad &&
      !showVirtualPad
        ? 'border-cyan-400/70 bg-cyan-500/25 text-cyan-200 shadow-[0_0_12px_rgba(34,211,238,0.25)]'
        : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
      title="Toggle Full-Screen Virtual Touchpad"
    >
      <svg class="h-3.5 w-3.5 mb-0.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
        <rect x="3" y="5" width="18" height="14" rx="3" />
        <path d="M12 10.5v.01M8 14h8" stroke-linecap="round" />
      </svg>
      <span>TOUCH</span>
    </button>

    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onToggleVirtualPad();
      }}
      class="flex h-11 w-full flex-col items-center justify-center rounded-xl border text-[9px] font-semibold transition active:scale-95 {showVirtualPad
        ? 'border-cyan-400/70 bg-cyan-500/25 text-cyan-200 shadow-[0_0_12px_rgba(34,211,238,0.25)]'
        : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
      title="Toggle On-Screen DualSense Controls"
    >
      <svg class="h-3.5 w-3.5 mb-0.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
        <rect x="2" y="7" width="20" height="10" rx="4" />
        <path d="M7 12h4M9 10v4M15.5 11.5h.01M17.5 13.5h.01" stroke-linecap="round" />
      </svg>
      <span>PAD</span>
    </button>

    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onOpenControllerModal();
      }}
      class="flex h-11 w-full flex-col items-center justify-center rounded-xl border border-white/10 bg-white/5 text-[9px] font-semibold text-slate-300 transition hover:border-white/25 hover:bg-white/10 active:scale-95"
      title="Controller & Touch Settings"
    >
      <svg class="h-3.5 w-3.5 mb-0.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true">
        <circle cx="12" cy="12" r="3" />
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.09a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.09a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
      </svg>
      <span>CTRL</span>
    </button>
  </div>
</aside>

<!-- Right Rail: display toggles top, session controls bottom; middle stays clear. -->
<aside
  class="pointer-events-none fixed inset-y-0 right-0 z-20 flex flex-col items-end justify-between"
  style="padding-top: calc(env(safe-area-inset-top, 0px) + 0.5rem); padding-bottom: calc(env(safe-area-inset-bottom, 0px) + 0.5rem); padding-right: env(safe-area-inset-right, 0px);"
  aria-label="Right session rail"
  aria-hidden={!visible}
>
  <div
    role="toolbar"
    aria-label="Display and stream controls"
    tabindex="-1"
    class="{visible
      ? 'pointer-events-auto'
      : 'pointer-events-none'} mr-1.5 flex w-20 flex-col gap-1 rounded-2xl border border-white/10 bg-slate-950/70 p-1.5 shadow-xl backdrop-blur-md transition-opacity duration-300 {visible ? 'opacity-100' : 'opacity-0'}"
    onpointerdown={bumpActivity}
  >
    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onToggleHud();
      }}
      class="flex h-10 w-full items-center justify-center rounded-lg border text-[10px] font-semibold transition active:scale-95 {showHud
        ? 'border-cyan-400/70 bg-cyan-500/20 text-cyan-200'
        : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
      title="Toggle Telemetry HUD"
    >
      HUD
    </button>

    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onToggleFitMode();
      }}
      class="flex h-10 w-full items-center justify-center rounded-lg border border-white/10 bg-white/5 text-[10px] font-semibold text-slate-300 transition hover:bg-white/10 active:scale-95"
      title="Toggle Aspect Ratio Fit 16:9 / Fill"
    >
      {fitMode === 'fit' ? '16:9' : 'FILL'}
    </button>

    {#if fullscreenAvailable}
      <button
        type="button"
        aria-pressed={isFullscreen}
        onclick={() => {
          bumpActivity();
          void onToggleFullscreen();
        }}
        class="flex h-10 w-full items-center justify-center rounded-lg border text-[10px] font-semibold transition active:scale-95 {isFullscreen
          ? 'border-cyan-400/70 bg-cyan-500/20 text-cyan-200'
          : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
        title={isFullscreen ? 'Leave fullscreen' : 'Enter fullscreen'}
      >
        {isFullscreen ? 'EXIT' : 'FULL'}
      </button>
    {/if}

    {#if motionAvailable}
      <button
        type="button"
        aria-pressed={motionActive}
        onclick={() => {
          bumpActivity();
          void onToggleMotion();
        }}
        class="flex h-10 w-full items-center justify-center rounded-lg border text-[10px] font-semibold transition active:scale-95 {motionActive
          ? 'border-cyan-400/70 bg-cyan-500/20 text-cyan-200'
          : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
        title="Use this device's motion sensors as the controller gyro (experimental)"
      >
        GYRO
      </button>
    {/if}
  </div>

  <div
    role="toolbar"
    aria-label="Session controls"
    tabindex="-1"
    class="{visible
      ? 'pointer-events-auto'
      : 'pointer-events-none'} mr-1.5 flex w-20 flex-col gap-1 rounded-2xl border border-white/10 bg-slate-950/70 p-1.5 shadow-xl backdrop-blur-md transition-opacity duration-300 {visible ? 'opacity-100' : 'opacity-0'}"
    onpointerdown={bumpActivity}
  >
    <button
      type="button"
      onclick={handleMicPress}
      class="flex h-10 w-full items-center justify-center gap-1 rounded-lg border text-[10px] font-semibold transition active:scale-95 {micMuted
        ? 'border-amber-400/60 bg-amber-500/20 text-amber-200'
        : 'border-emerald-400/70 bg-emerald-500/20 text-emerald-200 hover:bg-emerald-500/30'}"
      title="Toggle Microphone Passthrough"
    >
      <span>{micMuted ? 'MIC OFF' : 'MIC ON'}</span>
    </button>

    <button
      type="button"
      onclick={() => {
        bumpActivity();
        onRunConnectionTest();
      }}
      class="flex h-10 w-full items-center justify-center rounded-lg border border-white/10 bg-white/5 text-[10px] font-semibold text-slate-300 transition hover:border-cyan-400/40 hover:bg-cyan-500/15 hover:text-cyan-200 active:scale-95"
      title="Test latency and throughput between the console and this device"
    >
      TEST
    </button>

    <div class="grid w-full grid-cols-2 gap-1">
      <button
        type="button"
        onclick={() => {
          bumpActivity();
          onDisconnect();
        }}
        class="flex h-10 items-center justify-center rounded-lg border border-white/10 bg-white/5 text-[9px] font-semibold text-slate-200 transition hover:border-rose-400/40 hover:bg-rose-500/20 hover:text-rose-200 active:scale-95"
        title="Disconnect Session"
      >
        EXIT
      </button>

      <button
        type="button"
        onclick={handleSleepPress}
        class="flex h-10 items-center justify-center rounded-lg border text-[9px] font-semibold transition active:scale-95 {sleepConfirm
          ? 'border-rose-400 bg-rose-500/30 text-rose-100 animate-pulse'
          : 'border-white/10 bg-white/5 text-slate-300 hover:border-amber-400/40 hover:bg-amber-500/20 hover:text-amber-200'}"
        title="Put Console to Sleep"
      >
        {sleepConfirm ? 'CONFIRM' : 'SLEEP'}
      </button>
    </div>
  </div>
</aside>

<!-- Minimal edge tab: collapse both rails out of the way, always reachable. -->
<button
  type="button"
  class="pointer-events-auto fixed right-0 top-1/2 z-30 -translate-y-1/2 rounded-l-xl border border-r-0 border-white/15 bg-slate-950/80 px-2 py-3 text-slate-300 shadow-lg backdrop-blur-md transition hover:text-white active:scale-95"
  style="margin-right: env(safe-area-inset-right, 0px);"
  aria-pressed={visible}
  aria-label={visible ? 'Hide controls' : 'Show controls'}
  onclick={onToggleRails}
>
  <svg
    class="h-5 w-5 transition-transform {visible ? 'rotate-180' : ''}"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="2"
    aria-hidden="true"
  >
    <path d="M15 18l-6-6 6-6" stroke-linecap="round" stroke-linejoin="round" />
  </svg>
</button>
