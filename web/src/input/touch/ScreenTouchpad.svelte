<script lang="ts">
  import { onDestroy } from 'svelte';
  import { PSButton } from '../../api/types';
  import type { InputManager } from '../manager';
  import {
    TouchpadSurfaceController,
    type ActiveTouchVisual,
  } from '../touchpad';
  import { tapFeedback } from './feedback';

  interface Props {
    inputManager: InputManager;
    hintTrigger?: number;
    // While the stream UI is hidden, the first tap only brings it back instead
    // of also registering a touchpad click on the console.
    uiVisible?: boolean;
  }

  let { inputManager, hintTrigger = 0, uiVisible = true }: Props = $props();

  interface ClickRipple {
    id: number;
    pctX: number;
    pctY: number;
    held: boolean;
  }

  let surfaceEl = $state<HTMLDivElement | null>(null);
  let activeTouches = $state<ActiveTouchVisual[]>([]);
  let ripples = $state<ClickRipple[]>([]);
  let showHintBanner = $state(false);

  let rippleSeq = 0;
  let lastShownTrigger = 0;
  let hintTimer: ReturnType<typeof setTimeout> | null = null;
  const rippleTimers = new Set<ReturnType<typeof setTimeout>>();

  const controller = new TouchpadSurfaceController({
    onTouch: (slot, point) => {
      inputManager.setTouchPoint(slot, point);
    },
    onClickChange: (pressed) => {
      inputManager.setVirtualButton(PSButton.Touchpad, pressed);
    },
    onVisualsChange: (visuals) => {
      activeTouches = visuals;
    },
    onClickFeedback: (ripple) => {
      tapFeedback();
      const id = ++rippleSeq;
      ripples = [...ripples, { id, pctX: ripple.pctX, pctY: ripple.pctY, held: ripple.held }];
      const timer = setTimeout(() => {
        rippleTimers.delete(timer);
        ripples = ripples.filter((r) => r.id !== id);
      }, 260);
      rippleTimers.add(timer);
    },
  });

  $effect(() => {
    const trigger = hintTrigger;
    if (trigger > lastShownTrigger) {
      lastShownTrigger = trigger;
      showHintBanner = true;
      if (hintTimer) clearTimeout(hintTimer);
      hintTimer = setTimeout(() => {
        showHintBanner = false;
        hintTimer = null;
      }, 2400);
    }
  });

  onDestroy(() => {
    if (hintTimer) {
      clearTimeout(hintTimer);
      hintTimer = null;
    }
    for (const timer of rippleTimers) {
      clearTimeout(timer);
    }
    rippleTimers.clear();
    controller.reset();
  });

  function currentRect() {
    return (
      surfaceEl?.getBoundingClientRect() ?? {
        left: 0,
        top: 0,
        width: 1,
        height: 1,
      }
    );
  }

  function handlePointerDown(e: PointerEvent): void {
    e.preventDefault();
    if (!uiVisible || !surfaceEl) return;
    if (controller.pointerDown(e.pointerId, e.clientX, e.clientY, currentRect())) {
      try {
        surfaceEl.setPointerCapture(e.pointerId);
      } catch {
        // Synthetic or non-capturable pointers
      }
    }
  }

  function handlePointerMove(e: PointerEvent): void {
    e.preventDefault();
    controller.pointerMove(e.pointerId, e.clientX, e.clientY, currentRect());
  }

  function handlePointerUp(e: PointerEvent): void {
    e.preventDefault();
    controller.pointerUp(e.pointerId, e.clientX, e.clientY, currentRect(), false);
  }

  function handlePointerCancel(e: PointerEvent): void {
    e.preventDefault();
    controller.pointerUp(e.pointerId, e.clientX, e.clientY, currentRect(), true);
  }
</script>

<div
  bind:this={surfaceEl}
  role="application"
  aria-label="Full-Screen PlayStation Virtual Touchpad"
  class="fixed inset-0 z-[15] bg-transparent touch-none select-none"
  style="-webkit-touch-callout: none; -webkit-user-select: none;"
  onpointerdown={handlePointerDown}
  onpointermove={handlePointerMove}
  onpointerup={handlePointerUp}
  onpointercancel={handlePointerCancel}
  oncontextmenu={(e) => e.preventDefault()}
>
  {#each activeTouches as touch (touch.pointerId)}
    <div
      class="pointer-events-none absolute h-12 w-12 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 transition-transform duration-75 {touch.clickHeld
        ? 'scale-110 border-emerald-300 bg-emerald-400/25 shadow-[0_0_22px_rgba(52,211,153,0.75)]'
        : 'border-cyan-300/80 bg-cyan-400/20 shadow-[0_0_16px_rgba(34,211,238,0.55)]'}"
      style="left: {touch.pctX}%; top: {touch.pctY}%;"
    ></div>
  {/each}

  {#each ripples as ripple (ripple.id)}
    <div
      class="pointer-events-none absolute h-14 w-14 -translate-x-1/2 -translate-y-1/2 animate-ping rounded-full border {ripple.held
        ? 'border-emerald-300/75 bg-emerald-400/15'
        : 'border-cyan-300/75 bg-cyan-400/15'}"
      style="left: {ripple.pctX}%; top: {ripple.pctY}%;"
    ></div>
  {/each}

  {#if showHintBanner}
    <div class="pointer-events-none fixed inset-x-0 bottom-4 z-20 flex justify-center px-20 safe-pb">
      <div class="rounded-full border border-cyan-400/35 bg-slate-950/85 px-3.5 py-1 text-[11px] font-medium text-cyan-100 shadow-lg backdrop-blur-md">
        Screen Touchpad ON · Swipe · Tap = Click · Double-tap &amp; hold
      </div>
    </div>
  {/if}
</div>
