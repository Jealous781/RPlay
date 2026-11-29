<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import { PSButton } from '../../api/types';
  import type { InputManager } from '../manager';
  import { applyStickResponse } from '../profiles';
  import { tapFeedback } from './feedback';
  import { dpadMask, stickVector, triggerValue } from './pad_geometry';
  import {
    PAD_LAYOUT_LIMIT,
    padEdit,
    saveTouchPadPrefs,
    stopPadEditing,
    touchPadPrefs,
    type PadGroup,
    type PadOrientation,
  } from './padPrefs.svelte';
  import { TouchpadSurfaceController, type ActiveTouchVisual } from '../touchpad';

  interface Props {
    inputManager: InputManager;
    hudVisible?: boolean;
    railsOpen?: boolean;
  }

  let { inputManager, hudVisible = false, railsOpen = true }: Props = $props();

  interface StickState {
    pointerId: number | null;
    originX: number;
    originY: number;
    // Where the thumb landed inside the zone, for drawing the base there.
    baseX: number;
    baseY: number;
    dx: number;
    dy: number;
    normX: number;
    normY: number;
    active: boolean;
  }

  const STICK_RADIUS = 48;

  let portrait = $state(false);

  const orientation = $derived<PadOrientation>(portrait ? 'portrait' : 'landscape');
  const padScale = $derived(portrait ? touchPadPrefs.portraitScale : touchPadPrefs.scale);
  const padOpacity = $derived(portrait ? touchPadPrefs.portraitOpacity : touchPadPrefs.opacity);
  const mirrored = $derived(touchPadPrefs.handedness === 'left');
  const editing = $derived(padEdit.active);

  // In portrait the video owns the top 16:9 band, so the deck (and the pad's
  // controls) start below it. With the rails open the clusters stay clear of
  // them; collapsed, they spread out to the screen edges.
  const padInsets = $derived(
    `padding-top: ${
      portrait
        ? 'calc(var(--rplay-video-top) + var(--rplay-video-height) + 0.75rem)'
        : 'calc(env(safe-area-inset-top, 0px) + 0.75rem)'
    }; padding-bottom: calc(env(safe-area-inset-bottom, 0px) + 0.75rem); ${
      railsOpen && !portrait
        ? 'padding-left: calc(env(safe-area-inset-left, 0px) + 6rem); padding-right: calc(env(safe-area-inset-right, 0px) + 6rem);'
        : 'padding-left: calc(env(safe-area-inset-left, 0px) + 0.75rem); padding-right: calc(env(safe-area-inset-right, 0px) + 0.75rem);'
    }`,
  );

  const idleStick = (): StickState => ({
    pointerId: null,
    originX: 0,
    originY: 0,
    baseX: 0,
    baseY: 0,
    dx: 0,
    dy: 0,
    normX: 0,
    normY: 0,
    active: false,
  });

  let pressedMap = $state<Record<number, number>>({});
  let leftStick = $state<StickState>(idleStick());
  let rightStick = $state<StickState>(idleStick());
  let dpadPressed = $state(0);
  let l2Value = $state(0);
  let r2Value = $state(0);

  let dpadPointerId: number | null = null;
  let l2PointerId: number | null = null;
  let r2PointerId: number | null = null;

  // The centre of the screen is the DualSense touchpad.
  let touchpadEl = $state<HTMLDivElement | null>(null);
  let touchpadTouches = $state<ActiveTouchVisual[]>([]);
  let touchpadChromeVisible = $state(true);

  const touchpad = new TouchpadSurfaceController({
    onTouch: (slot, point) => {
      inputManager.setTouchPoint(slot, point);
    },
    onClickChange: (pressed) => {
      inputManager.setVirtualButton(PSButton.Touchpad, pressed);
    },
    onVisualsChange: (visuals) => {
      touchpadTouches = visuals;
    },
    onClickFeedback: () => {
      tapFeedback();
    },
  });

  function touchpadRect() {
    return (
      touchpadEl?.getBoundingClientRect() ?? { left: 0, top: 0, width: 1, height: 1 }
    );
  }

  function handleTouchpadDown(e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    if (!touchpadEl) return;
    if (touchpad.pointerDown(e.pointerId, e.clientX, e.clientY, touchpadRect())) {
      try {
        touchpadEl.setPointerCapture(e.pointerId);
      } catch {
        // Synthetic or non-capturable pointers
      }
    }
  }

  function handleTouchpadMove(e: PointerEvent): void {
    if (!touchpadEl) return;
    e.preventDefault();
    touchpad.pointerMove(e.pointerId, e.clientX, e.clientY, touchpadRect());
  }

  function handleTouchpadUp(e: PointerEvent): void {
    if (!touchpadEl) return;
    e.preventDefault();
    touchpad.pointerUp(e.pointerId, e.clientX, e.clientY, touchpadRect(), false);
  }

  function handleTouchpadCancel(e: PointerEvent): void {
    if (!touchpadEl) return;
    e.preventDefault();
    touchpad.pointerUp(e.pointerId, e.clientX, e.clientY, touchpadRect(), true);
  }

  // The touchpad stays usable, but its outline and hint fade out once the pad
  // has settled so the middle of the screen stays clean.
  $effect(() => {
    const timer = setTimeout(() => {
      touchpadChromeVisible = false;
    }, 2000);
    return () => clearTimeout(timer);
  });

  $effect(() => {
    const media = window.matchMedia('(orientation: portrait)');
    const sync = (): void => {
      portrait = media.matches;
    };
    sync();
    media.addEventListener('change', sync);
    return () => media.removeEventListener('change', sync);
  });

  function syncSticks(): void {
    const [lx, ly] = applyStickResponse(
      leftStick.normX,
      leftStick.normY,
      touchPadPrefs.stickDeadzone,
      touchPadPrefs.stickCurve,
    );
    const [rx, ry] = applyStickResponse(
      rightStick.normX,
      rightStick.normY,
      touchPadPrefs.stickDeadzone,
      touchPadPrefs.stickCurve,
    );
    inputManager.setVirtualSticks(lx, ly, rx, ry);
  }

  function groupStyle(
    group: PadGroup,
    originX: 'left' | 'right' | 'center',
    originY: 'top' | 'bottom',
  ): string {
    const offset = touchPadPrefs.layout[orientation][group];
    return `transform: translate(${offset.x}vw, ${offset.y}vh) scale(${padScale}); transform-origin: ${originX} ${originY};`;
  }

  interface DragState {
    group: PadGroup;
    pointerId: number;
    startX: number;
    startY: number;
    baseX: number;
    baseY: number;
  }

  let drag: DragState | null = null;

  function startDrag(group: PadGroup, e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    const offset = touchPadPrefs.layout[orientation][group];
    drag = {
      group,
      pointerId: e.pointerId,
      startX: e.clientX,
      startY: e.clientY,
      baseX: offset.x,
      baseY: offset.y,
    };
  }

  function moveDrag(e: PointerEvent): void {
    if (!drag || drag.pointerId !== e.pointerId) return;
    e.preventDefault();
    const clamp = (value: number): number =>
      Math.max(-PAD_LAYOUT_LIMIT, Math.min(PAD_LAYOUT_LIMIT, value));
    const x = clamp(drag.baseX + ((e.clientX - drag.startX) / window.innerWidth) * 100);
    const y = clamp(drag.baseY + ((e.clientY - drag.startY) / window.innerHeight) * 100);
    touchPadPrefs.layout[orientation][drag.group] = { x, y };
  }

  function endDrag(e: PointerEvent): void {
    if (!drag || drag.pointerId !== e.pointerId) return;
    e.preventDefault();
    drag = null;
    saveTouchPadPrefs();
  }

  function isMaskActive(mask: number): boolean {
    return Object.values(pressedMap).includes(mask);
  }

  function pressButton(mask: number, e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    pressedMap = { ...pressedMap, [e.pointerId]: mask };
    inputManager.setVirtualButton(mask, true);
    tapFeedback();
  }

  function releaseButton(mask: number, e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    if (!(e.pointerId in pressedMap)) return;
    const next = { ...pressedMap };
    delete next[e.pointerId];
    pressedMap = next;
    if (!Object.values(next).includes(mask)) {
      inputManager.setVirtualButton(mask, false);
    }
  }

  function handleStickDown(side: 'left' | 'right', e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    const target = e.currentTarget as HTMLElement;
    target.setPointerCapture(e.pointerId);
    const rect = target.getBoundingClientRect();

    // Floating puts the neutral point under the thumb; fixed keeps it at the
    // pad's centre, like the physical stick.
    const fixed = touchPadPrefs.stickMode === 'fixed';
    const originX = fixed ? rect.left + rect.width / 2 : e.clientX;
    const originY = fixed ? rect.top + rect.height / 2 : e.clientY;

    const next: StickState = {
      pointerId: e.pointerId,
      originX,
      originY,
      baseX: originX - rect.left,
      baseY: originY - rect.top,
      dx: 0,
      dy: 0,
      normX: 0,
      normY: 0,
      active: true,
    };

    if (side === 'left') leftStick = next;
    else rightStick = next;
    syncSticks();
  }

  function handleStickMove(side: 'left' | 'right', e: PointerEvent): void {
    const current = side === 'left' ? leftStick : rightStick;
    if (!current.active || current.pointerId !== e.pointerId) return;
    e.preventDefault();

    const updated: StickState = {
      ...current,
      ...stickVector(current.originX, current.originY, e.clientX, e.clientY, STICK_RADIUS),
    };
    if (side === 'left') leftStick = updated;
    else rightStick = updated;
    syncSticks();
  }

  function handleStickUp(side: 'left' | 'right', e: PointerEvent): void {
    const current = side === 'left' ? leftStick : rightStick;
    if (!current.active || current.pointerId !== e.pointerId) return;
    e.preventDefault();
    e.stopPropagation();

    if (side === 'left') leftStick = idleStick();
    else rightStick = idleStick();
    syncSticks();
  }

  function applyDpad(mask: number): void {
    const changed = mask ^ dpadPressed;
    if (changed === 0) return;
    for (const bit of [PSButton.DpadUp, PSButton.DpadDown, PSButton.DpadLeft, PSButton.DpadRight]) {
      if (changed & bit) {
        inputManager.setVirtualButton(bit, (mask & bit) !== 0);
      }
    }
    dpadPressed = mask;
  }

  function updateDpad(e: PointerEvent): void {
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    const dx = e.clientX - (rect.left + rect.width / 2);
    const dy = e.clientY - (rect.top + rect.height / 2);
    applyDpad(dpadMask(dx, dy, Math.min(rect.width, rect.height) / 2));
  }

  function handleDpadDown(e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    dpadPointerId = e.pointerId;
    updateDpad(e);
  }

  function handleDpadMove(e: PointerEvent): void {
    if (dpadPointerId !== e.pointerId) return;
    e.preventDefault();
    updateDpad(e);
  }

  function handleDpadUp(e: PointerEvent): void {
    if (dpadPointerId !== e.pointerId) return;
    e.preventDefault();
    e.stopPropagation();
    dpadPointerId = null;
    applyDpad(0);
  }

  function setTrigger(side: 'left' | 'right', value: number): void {
    if (side === 'left') l2Value = value;
    else r2Value = value;
    inputManager.setVirtualTriggers(l2Value, r2Value);
    inputManager.setVirtualButton(side === 'left' ? PSButton.L2 : PSButton.R2, value > 0);
  }

  function updateTrigger(side: 'left' | 'right', e: PointerEvent): void {
    const rect = (e.currentTarget as HTMLElement).getBoundingClientRect();
    setTrigger(
      side,
      triggerValue(rect.top, rect.height, e.clientY, {
        invert: touchPadPrefs.triggerInvert,
        deadzone: touchPadPrefs.triggerStart,
      }),
    );
  }

  function handleTriggerDown(side: 'left' | 'right', e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    if (side === 'left') l2PointerId = e.pointerId;
    else r2PointerId = e.pointerId;
    updateTrigger(side, e);
    tapFeedback();
  }

  function handleTriggerMove(side: 'left' | 'right', e: PointerEvent): void {
    if ((side === 'left' ? l2PointerId : r2PointerId) !== e.pointerId) return;
    e.preventDefault();
    updateTrigger(side, e);
  }

  function handleTriggerUp(side: 'left' | 'right', e: PointerEvent): void {
    if ((side === 'left' ? l2PointerId : r2PointerId) !== e.pointerId) return;
    e.preventDefault();
    e.stopPropagation();
    if (side === 'left') l2PointerId = null;
    else r2PointerId = null;
    setTrigger(side, 0);
  }

  function releaseAll(): void {
    const activeMasks = new Set(Object.values(pressedMap));
    for (const mask of activeMasks) {
      inputManager.setVirtualButton(mask, false);
    }
    pressedMap = {};
    applyDpad(0);
    dpadPointerId = null;
    l2PointerId = null;
    r2PointerId = null;
    setTrigger('left', 0);
    setTrigger('right', 0);
    leftStick = idleStick();
    rightStick = idleStick();
    inputManager.setVirtualSticks(0, 0, 0, 0);
    touchpad.reset();
  }

  $effect(() => {
    // Entering layout editing must not leave a held button stuck on the console.
    if (editing) untrack(releaseAll);
  });

  onDestroy(releaseAll);
</script>

{#snippet moveHandle(group: PadGroup)}
  {#if editing}
    <div
      class="absolute inset-0 z-10 flex cursor-move touch-none items-center justify-center rounded-2xl border-2 border-dashed border-cyan-300/70 bg-cyan-400/10"
      onpointerdown={(e) => startDrag(group, e)}
      onpointermove={moveDrag}
      onpointerup={endDrag}
      onpointercancel={endDrag}
      role="presentation"
    >
      <span
        class="rounded bg-cyan-500/85 px-1.5 py-0.5 text-[8px] font-bold uppercase tracking-wider text-slate-950"
      >
        Move
      </span>
    </div>
  {/if}
{/snippet}

<div
  data-no-pointer-lock
  class="pointer-events-none fixed inset-0 z-[25] flex flex-col justify-between select-none touch-none"
  style="opacity: {padOpacity}; transition: padding 200ms ease; {padInsets}"
  aria-label="Virtual DualSense overlay"
>
  <!-- Top Row: Analog Triggers & Center System Buttons -->
  <div class="flex items-start justify-between gap-2 pt-1 {mirrored ? 'flex-row-reverse' : ''}">
    <!-- L2 (analog) / L1 -->
    <div
      class="pointer-events-auto relative flex items-center gap-2 {mirrored ? 'flex-row-reverse' : ''}"
      style={groupStyle('triggersLeft', mirrored ? 'right' : 'left', 'top')}
    >
      {@render moveHandle('triggersLeft')}
      <div
        role="slider"
        aria-label="L2 Analog Trigger"
        tabindex="-1"
        aria-valuemin={0}
        aria-valuemax={255}
        aria-valuenow={l2Value}
        class="relative h-24 w-14 touch-none select-none overflow-hidden rounded-xl border text-xs font-bold backdrop-blur-sm transition {l2Value >
        0
          ? 'border-cyan-400 bg-slate-900/70 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => handleTriggerDown('left', e)}
        onpointermove={(e) => handleTriggerMove('left', e)}
        onpointerup={(e) => handleTriggerUp('left', e)}
        onpointercancel={(e) => handleTriggerUp('left', e)}
      >
        <div
          class="pointer-events-none absolute inset-x-0 bottom-0 bg-cyan-500/40"
          style="height: {(l2Value / 255) * 100}%;"
        ></div>
        <span class="pointer-events-none absolute inset-x-0 top-1.5 text-center">L2</span>
        <span class="pointer-events-none absolute inset-x-0 bottom-1 text-center text-[9px] font-mono text-cyan-200">
          {l2Value > 0 ? `${Math.round((l2Value / 255) * 100)}%` : 'SLIDE'}
        </span>
      </div>
      <button
        type="button"
        class="h-9 w-12 rounded-xl border text-xs font-bold backdrop-blur-sm transition {isMaskActive(
          PSButton.L1
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => pressButton(PSButton.L1, e)}
        onpointerup={(e) => releaseButton(PSButton.L1, e)}
        onpointercancel={(e) => releaseButton(PSButton.L1, e)}
      >
        L1
      </button>
    </div>

    <!-- Share & Options: below the HUD, which owns the very top centre. -->
    <div
      class="pointer-events-auto relative flex items-center {portrait ? 'gap-2' : 'gap-3'}"
      style="{groupStyle('system', 'center', 'top')} margin-top: {hudVisible ? '48px' : '0'};"
    >
      {@render moveHandle('system')}
      <button
        type="button"
        class="h-8 rounded-full border {portrait
          ? 'px-2 text-[9px]'
          : 'px-3 text-[10px]'} font-semibold tracking-wider uppercase backdrop-blur-sm transition {isMaskActive(
          PSButton.Share
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-300'}"
        onpointerdown={(e) => pressButton(PSButton.Share, e)}
        onpointerup={(e) => releaseButton(PSButton.Share, e)}
        onpointercancel={(e) => releaseButton(PSButton.Share, e)}
      >
        Create
      </button>
      <button
        type="button"
        class="h-8 rounded-full border {portrait
          ? 'px-2 text-[9px]'
          : 'px-3 text-[10px]'} font-semibold tracking-wider uppercase backdrop-blur-sm transition {isMaskActive(
          PSButton.Options
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-300'}"
        onpointerdown={(e) => pressButton(PSButton.Options, e)}
        onpointerup={(e) => releaseButton(PSButton.Options, e)}
        onpointercancel={(e) => releaseButton(PSButton.Options, e)}
      >
        Options
      </button>
    </div>

    <!-- R1 / R2 (analog) -->
    <div
      class="pointer-events-auto relative flex items-center gap-2 {mirrored ? 'flex-row-reverse' : ''}"
      style={groupStyle('triggersRight', mirrored ? 'left' : 'right', 'top')}
    >
      {@render moveHandle('triggersRight')}
      <button
        type="button"
        class="h-9 w-12 rounded-xl border text-xs font-bold backdrop-blur-sm transition {isMaskActive(
          PSButton.R1
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => pressButton(PSButton.R1, e)}
        onpointerup={(e) => releaseButton(PSButton.R1, e)}
        onpointercancel={(e) => releaseButton(PSButton.R1, e)}
      >
        R1
      </button>
      <div
        role="slider"
        aria-label="R2 Analog Trigger"
        tabindex="-1"
        aria-valuemin={0}
        aria-valuemax={255}
        aria-valuenow={r2Value}
        class="relative h-24 w-14 touch-none select-none overflow-hidden rounded-xl border text-xs font-bold backdrop-blur-sm transition {r2Value >
        0
          ? 'border-cyan-400 bg-slate-900/70 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => handleTriggerDown('right', e)}
        onpointermove={(e) => handleTriggerMove('right', e)}
        onpointerup={(e) => handleTriggerUp('right', e)}
        onpointercancel={(e) => handleTriggerUp('right', e)}
      >
        <div
          class="pointer-events-none absolute inset-x-0 bottom-0 bg-cyan-500/40"
          style="height: {(r2Value / 255) * 100}%;"
        ></div>
        <span class="pointer-events-none absolute inset-x-0 top-1.5 text-center">R2</span>
        <span class="pointer-events-none absolute inset-x-0 bottom-1 text-center text-[9px] font-mono text-cyan-200">
          {r2Value > 0 ? `${Math.round((r2Value / 255) * 100)}%` : 'SLIDE'}
        </span>
      </div>
    </div>
  </div>

  <!-- Centre: the DualSense touchpad (1920x943, 2-finger + tap-to-click) -->
  <div class="pointer-events-none flex min-h-0 flex-1 items-center justify-center px-2 py-2">
    <div
      bind:this={touchpadEl}
      role="application"
      aria-label="PlayStation Touchpad"
      class="relative h-full w-full max-w-2xl touch-none select-none overflow-hidden max-h-96 {editing
        ? 'pointer-events-none opacity-40'
        : 'pointer-events-auto'}"
      onpointerdown={handleTouchpadDown}
      onpointermove={handleTouchpadMove}
      onpointerup={handleTouchpadUp}
      onpointercancel={handleTouchpadCancel}
    >
      <div
        class="pointer-events-none absolute inset-0 rounded-2xl border border-cyan-400/20 bg-slate-900/25 transition-opacity duration-700 {touchpadChromeVisible
          ? 'opacity-100'
          : 'opacity-0'}"
      >
        <span
          class="absolute inset-x-0 top-1.5 text-center text-[9px] font-bold uppercase tracking-[0.2em] text-cyan-300/40"
        >
          Touchpad · Tap = Click
        </span>
      </div>
      {#each touchpadTouches as touch (touch.pointerId)}
        <div
          class="pointer-events-none absolute h-10 w-10 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 {touch.clickHeld
            ? 'border-emerald-300 bg-emerald-400/25'
            : 'border-cyan-300/80 bg-cyan-400/20'}"
          style="left: {touch.pctX}%; top: {touch.pctY}%;"
        ></div>
      {/each}
    </div>
  </div>

  <!-- Bottom Row: Glide D-Pad + Floating Left Stick | Floating Right Stick + Face Buttons -->
  <div class="flex items-end justify-between gap-2 pb-1 {mirrored ? 'flex-row-reverse' : ''}">
    <!-- Left Cluster -->
    <div
      class="relative flex items-end gap-3 lg:gap-5 {portrait
        ? 'flex-col'
        : mirrored
          ? 'flex-row-reverse'
          : ''}"
      style={groupStyle('movement', mirrored ? 'right' : 'left', 'bottom')}
    >
      {@render moveHandle('movement')}
      <!-- D-Pad: one glide surface; diagonals come from holding two directions. -->
      <div
        role="application"
        aria-label="D-Pad"
        class="pointer-events-auto grid h-28 w-28 touch-none select-none grid-cols-3 grid-rows-3 gap-1 lg:h-32 lg:w-32"
        onpointerdown={handleDpadDown}
        onpointermove={handleDpadMove}
        onpointerup={handleDpadUp}
        onpointercancel={handleDpadUp}
      >
        <div></div>
        <div
          class="pointer-events-none flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {dpadPressed &
          PSButton.DpadUp
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        >
          ▲
        </div>
        <div></div>

        <div
          class="pointer-events-none flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {dpadPressed &
          PSButton.DpadLeft
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        >
          ◀
        </div>
        <button
          type="button"
          aria-label="L3 Stick Click"
          class="flex items-center justify-center rounded-full border text-[10px] font-bold backdrop-blur-sm {isMaskActive(
            PSButton.L3
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-400'}"
          onpointerdown={(e) => pressButton(PSButton.L3, e)}
          onpointerup={(e) => releaseButton(PSButton.L3, e)}
          onpointercancel={(e) => releaseButton(PSButton.L3, e)}
        >
          L3
        </button>
        <div
          class="pointer-events-none flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {dpadPressed &
          PSButton.DpadRight
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        >
          ▶
        </div>

        <div></div>
        <div
          class="pointer-events-none flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {dpadPressed &
          PSButton.DpadDown
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        >
          ▼
        </div>
        <div></div>
      </div>

      <!-- Left Analog Stick (floating: the base appears under the thumb) -->
      <div
        role="slider"
        aria-label="Left Analog Stick"
        tabindex="-1"
        aria-valuemin={-1}
        aria-valuemax={1}
        aria-valuenow={Math.round(leftStick.normX * 100) / 100}
        class="pointer-events-auto relative h-28 w-28 touch-none select-none rounded-full border border-white/20 bg-slate-950/45 backdrop-blur-sm lg:h-32 lg:w-32"
        onpointerdown={(e) => handleStickDown('left', e)}
        onpointermove={(e) => handleStickMove('left', e)}
        onpointerup={(e) => handleStickUp('left', e)}
        onpointercancel={(e) => handleStickUp('left', e)}
      >
        {#if leftStick.active}
          <div
            class="pointer-events-none absolute h-24 w-24 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-cyan-300/70 bg-cyan-500/10"
            style="left: {leftStick.baseX}px; top: {leftStick.baseY}px;"
          ></div>
          <div
            class="pointer-events-none absolute flex h-12 w-12 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border-2 border-cyan-300 bg-cyan-500/40 text-[10px] font-bold text-white shadow-[0_0_16px_rgba(34,211,238,0.65)]"
            style="left: {leftStick.baseX + leftStick.dx}px; top: {leftStick.baseY + leftStick.dy}px;"
          >
            L
          </div>
        {:else}
          <div
            class="absolute left-1/2 top-1/2 flex h-12 w-12 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border-2 border-white/30 bg-slate-800/75 text-[10px] font-bold text-slate-300"
          >
            L
          </div>
        {/if}
      </div>
    </div>

    <!-- Right Cluster -->
    <div
      class="relative flex items-end gap-3 lg:gap-5 {portrait
        ? 'flex-col-reverse'
        : mirrored
          ? 'flex-row-reverse'
          : ''}"
      style={groupStyle('action', mirrored ? 'left' : 'right', 'bottom')}
    >
      {@render moveHandle('action')}
      <!-- Right Analog Stick (floating) -->
      <div
        role="slider"
        aria-label="Right Analog Stick"
        tabindex="-1"
        aria-valuemin={-1}
        aria-valuemax={1}
        aria-valuenow={Math.round(rightStick.normX * 100) / 100}
        class="pointer-events-auto relative h-28 w-28 touch-none select-none rounded-full border border-white/20 bg-slate-950/45 backdrop-blur-sm lg:h-32 lg:w-32"
        onpointerdown={(e) => handleStickDown('right', e)}
        onpointermove={(e) => handleStickMove('right', e)}
        onpointerup={(e) => handleStickUp('right', e)}
        onpointercancel={(e) => handleStickUp('right', e)}
      >
        {#if rightStick.active}
          <div
            class="pointer-events-none absolute h-24 w-24 -translate-x-1/2 -translate-y-1/2 rounded-full border-2 border-cyan-300/70 bg-cyan-500/10"
            style="left: {rightStick.baseX}px; top: {rightStick.baseY}px;"
          ></div>
          <div
            class="pointer-events-none absolute flex h-12 w-12 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border-2 border-cyan-300 bg-cyan-500/40 text-[10px] font-bold text-white shadow-[0_0_16px_rgba(34,211,238,0.65)]"
            style="left: {rightStick.baseX + rightStick.dx}px; top: {rightStick.baseY + rightStick.dy}px;"
          >
            R
          </div>
        {:else}
          <div
            class="absolute left-1/2 top-1/2 flex h-12 w-12 -translate-x-1/2 -translate-y-1/2 items-center justify-center rounded-full border-2 border-white/30 bg-slate-800/75 text-[10px] font-bold text-slate-300"
          >
            R
          </div>
        {/if}
      </div>

      <!-- PlayStation Face Buttons -->
      <div class="pointer-events-auto grid h-28 w-28 grid-cols-3 grid-rows-3 gap-1 lg:h-32 lg:w-32">
        <div></div>
        <button
          type="button"
          aria-label="Triangle"
          class="flex items-center justify-center rounded-full border text-sm font-bold backdrop-blur-sm {isMaskActive(
            PSButton.Triangle
          )
            ? 'border-emerald-300 bg-emerald-500/45 text-white'
            : 'border-emerald-400/35 bg-slate-900/60 text-emerald-300'}"
          onpointerdown={(e) => pressButton(PSButton.Triangle, e)}
          onpointerup={(e) => releaseButton(PSButton.Triangle, e)}
          onpointercancel={(e) => releaseButton(PSButton.Triangle, e)}
        >
          △
        </button>
        <div></div>

        <button
          type="button"
          aria-label="Square"
          class="flex items-center justify-center rounded-full border text-sm font-bold backdrop-blur-sm {isMaskActive(
            PSButton.Square
          )
            ? 'border-fuchsia-300 bg-fuchsia-500/45 text-white'
            : 'border-fuchsia-400/35 bg-slate-900/60 text-fuchsia-300'}"
          onpointerdown={(e) => pressButton(PSButton.Square, e)}
          onpointerup={(e) => releaseButton(PSButton.Square, e)}
          onpointercancel={(e) => releaseButton(PSButton.Square, e)}
        >
          □
        </button>
        <button
          type="button"
          aria-label="R3 Stick Click"
          class="flex items-center justify-center rounded-full border text-[10px] font-bold backdrop-blur-sm {isMaskActive(
            PSButton.R3
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-400'}"
          onpointerdown={(e) => pressButton(PSButton.R3, e)}
          onpointerup={(e) => releaseButton(PSButton.R3, e)}
          onpointercancel={(e) => releaseButton(PSButton.R3, e)}
        >
          R3
        </button>
        <button
          type="button"
          aria-label="Circle"
          class="flex items-center justify-center rounded-full border text-sm font-bold backdrop-blur-sm {isMaskActive(
            PSButton.Circle
          )
            ? 'border-rose-300 bg-rose-500/45 text-white'
            : 'border-rose-400/35 bg-slate-900/60 text-rose-300'}"
          onpointerdown={(e) => pressButton(PSButton.Circle, e)}
          onpointerup={(e) => releaseButton(PSButton.Circle, e)}
          onpointercancel={(e) => releaseButton(PSButton.Circle, e)}
        >
          ○
        </button>

        <div></div>
        <button
          type="button"
          aria-label="Cross"
          class="flex items-center justify-center rounded-full border text-sm font-bold backdrop-blur-sm {isMaskActive(
            PSButton.Cross
          )
            ? 'border-sky-300 bg-sky-500/45 text-white'
            : 'border-sky-400/35 bg-slate-900/60 text-sky-300'}"
          onpointerdown={(e) => pressButton(PSButton.Cross, e)}
          onpointerup={(e) => releaseButton(PSButton.Cross, e)}
          onpointercancel={(e) => releaseButton(PSButton.Cross, e)}
        >
          ✕
        </button>
        <div></div>
      </div>
    </div>
  </div>

  {#if editing}
    <div class="pointer-events-none fixed inset-x-0 bottom-4 z-30 flex justify-center safe-pb">
      <div
        class="pointer-events-auto flex items-center gap-3 rounded-full border border-cyan-400/40 bg-slate-950/90 px-4 py-2 shadow-lg backdrop-blur-md"
      >
        <span class="text-[11px] font-semibold text-cyan-100">Drag the highlighted controls</span>
        <button
          type="button"
          onclick={stopPadEditing}
          class="rounded-lg bg-cyan-500 px-3 py-1 text-[11px] font-bold text-slate-950 hover:bg-cyan-400"
        >
          Done
        </button>
      </div>
    </div>
  {/if}
</div>
