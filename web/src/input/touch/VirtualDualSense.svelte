<script lang="ts">
  import { onDestroy } from 'svelte';
  import { PSButton } from '../../api/types';
  import type { InputManager } from '../manager';

  interface Props {
    inputManager: InputManager;
  }

  let { inputManager }: Props = $props();

  interface StickState {
    pointerId: number | null;
    originX: number;
    originY: number;
    dx: number;
    dy: number;
    normX: number;
    normY: number;
    active: boolean;
  }

  const MAX_STICK_RADIUS = 44;

  let pressedMap = $state<Record<number, number>>({});
  let leftStick = $state<StickState>({
    pointerId: null,
    originX: 0,
    originY: 0,
    dx: 0,
    dy: 0,
    normX: 0,
    normY: 0,
    active: false,
  });
  let rightStick = $state<StickState>({
    pointerId: null,
    originX: 0,
    originY: 0,
    dx: 0,
    dy: 0,
    normX: 0,
    normY: 0,
    active: false,
  });

  function floatToInt16(val: number): number {
    if (val === 0) return 0;
    if (val > 0) return Math.min(32767, Math.round(val * 32767));
    return Math.max(-32768, Math.round(val * 32768));
  }

  function syncSticks(): void {
    inputManager.setVirtualSticks(
      floatToInt16(leftStick.normX),
      floatToInt16(leftStick.normY),
      floatToInt16(rightStick.normX),
      floatToInt16(rightStick.normY)
    );
  }

  function syncTriggers(map: Record<number, number>): void {
    const masks = Object.values(map);
    const l2 = masks.includes(PSButton.L2) ? 255 : 0;
    const r2 = masks.includes(PSButton.R2) ? 255 : 0;
    inputManager.setVirtualTriggers(l2, r2);
  }

  function isMaskActive(mask: number): boolean {
    return Object.values(pressedMap).includes(mask);
  }

  function pressButton(mask: number, e: PointerEvent, hasTrigger = false): void {
    e.preventDefault();
    e.stopPropagation();
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
    const next = { ...pressedMap, [e.pointerId]: mask };
    pressedMap = next;
    inputManager.setVirtualButton(mask, true);
    if (hasTrigger) {
      syncTriggers(next);
    }
  }

  function releaseButton(mask: number, e: PointerEvent, hasTrigger = false): void {
    e.preventDefault();
    e.stopPropagation();
    if (!(e.pointerId in pressedMap)) return;
    const next = { ...pressedMap };
    delete next[e.pointerId];
    pressedMap = next;
    if (!Object.values(next).includes(mask)) {
      inputManager.setVirtualButton(mask, false);
      if (hasTrigger) {
        syncTriggers(next);
      }
    }
  }

  function handleStickDown(side: 'left' | 'right', e: PointerEvent): void {
    e.preventDefault();
    e.stopPropagation();
    const target = e.currentTarget as HTMLElement;
    target.setPointerCapture(e.pointerId);
    const rect = target.getBoundingClientRect();
    const centerX = rect.left + rect.width / 2;
    const centerY = rect.top + rect.height / 2;

    const nextState: StickState = {
      pointerId: e.pointerId,
      originX: centerX,
      originY: centerY,
      dx: 0,
      dy: 0,
      normX: 0,
      normY: 0,
      active: true,
    };

    if (side === 'left') leftStick = nextState;
    else rightStick = nextState;

    updateStickPosition(side, e.clientX, e.clientY);
  }

  function handleStickMove(side: 'left' | 'right', e: PointerEvent): void {
    const current = side === 'left' ? leftStick : rightStick;
    if (!current.active || current.pointerId !== e.pointerId) return;
    e.preventDefault();
    updateStickPosition(side, e.clientX, e.clientY);
  }

  function updateStickPosition(side: 'left' | 'right', clientX: number, clientY: number): void {
    const current = side === 'left' ? leftStick : rightStick;
    let dx = clientX - current.originX;
    let dy = clientY - current.originY;
    const dist = Math.hypot(dx, dy);
    if (dist > MAX_STICK_RADIUS) {
      const scale = MAX_STICK_RADIUS / dist;
      dx *= scale;
      dy *= scale;
    }

    const normX = Math.max(-1, Math.min(1, dx / MAX_STICK_RADIUS));
    const normY = Math.max(-1, Math.min(1, dy / MAX_STICK_RADIUS));

    const updated: StickState = { ...current, dx, dy, normX, normY };
    if (side === 'left') leftStick = updated;
    else rightStick = updated;
    syncSticks();
  }

  function handleStickUp(side: 'left' | 'right', e: PointerEvent): void {
    const current = side === 'left' ? leftStick : rightStick;
    if (!current.active || current.pointerId !== e.pointerId) return;
    e.preventDefault();
    e.stopPropagation();

    const reset: StickState = {
      pointerId: null,
      originX: 0,
      originY: 0,
      dx: 0,
      dy: 0,
      normX: 0,
      normY: 0,
      active: false,
    };
    if (side === 'left') leftStick = reset;
    else rightStick = reset;
    syncSticks();
  }

  onDestroy(() => {
    const activeMasks = new Set(Object.values(pressedMap));
    for (const mask of activeMasks) {
      inputManager.setVirtualButton(mask, false);
    }
    inputManager.setVirtualSticks(0, 0, 0, 0);
    inputManager.setVirtualTriggers(0, 0);
  });
</script>

<div
  class="pointer-events-none fixed inset-0 z-20 flex flex-col justify-between px-16 py-3 sm:px-24 sm:py-4 select-none touch-none"
  aria-label="Virtual DualSense overlay"
>
  <!-- Top Row: Triggers & Center System Buttons -->
  <div class="flex items-start justify-between gap-2 pt-1">
    <!-- L2 / L1 -->
    <div class="pointer-events-auto flex items-center gap-2">
      <button
        type="button"
        class="h-10 w-14 rounded-xl border text-xs font-bold backdrop-blur-sm transition {isMaskActive(
          PSButton.L2
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => pressButton(PSButton.L2, e, true)}
        onpointerup={(e) => releaseButton(PSButton.L2, e, true)}
        onpointercancel={(e) => releaseButton(PSButton.L2, e, true)}
      >
        L2
      </button>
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

    <!-- Share & Options -->
    <div class="pointer-events-auto flex items-center gap-3">
      <button
        type="button"
        class="h-8 rounded-full border px-3 text-[10px] font-semibold tracking-wider uppercase backdrop-blur-sm transition {isMaskActive(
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
        class="h-8 rounded-full border px-3 text-[10px] font-semibold tracking-wider uppercase backdrop-blur-sm transition {isMaskActive(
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

    <!-- R1 / R2 -->
    <div class="pointer-events-auto flex items-center gap-2">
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
      <button
        type="button"
        class="h-10 w-14 rounded-xl border text-xs font-bold backdrop-blur-sm transition {isMaskActive(
          PSButton.R2
        )
          ? 'border-cyan-400 bg-cyan-500/35 text-white'
          : 'border-white/15 bg-slate-900/55 text-slate-200'}"
        onpointerdown={(e) => pressButton(PSButton.R2, e, true)}
        onpointerup={(e) => releaseButton(PSButton.R2, e, true)}
        onpointercancel={(e) => releaseButton(PSButton.R2, e, true)}
      >
        R2
      </button>
    </div>
  </div>

  <!-- Bottom Row: D-Pad + Left Stick | Right Stick + Face Buttons -->
  <div class="flex items-end justify-between gap-2 pb-1">
    <!-- Left Cluster -->
    <div class="flex items-end gap-3 sm:gap-5">
      <!-- D-Pad -->
      <div class="pointer-events-auto grid grid-cols-3 grid-rows-3 gap-1 w-28 h-28 sm:w-32 sm:h-32">
        <div></div>
        <button
          type="button"
          aria-label="D-Pad Up"
          class="flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {isMaskActive(
            PSButton.DpadUp
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
          onpointerdown={(e) => pressButton(PSButton.DpadUp, e)}
          onpointerup={(e) => releaseButton(PSButton.DpadUp, e)}
          onpointercancel={(e) => releaseButton(PSButton.DpadUp, e)}
        >
          ▲
        </button>
        <div></div>

        <button
          type="button"
          aria-label="D-Pad Left"
          class="flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {isMaskActive(
            PSButton.DpadLeft
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
          onpointerdown={(e) => pressButton(PSButton.DpadLeft, e)}
          onpointerup={(e) => releaseButton(PSButton.DpadLeft, e)}
          onpointercancel={(e) => releaseButton(PSButton.DpadLeft, e)}
        >
          ◀
        </button>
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
        <button
          type="button"
          aria-label="D-Pad Right"
          class="flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {isMaskActive(
            PSButton.DpadRight
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
          onpointerdown={(e) => pressButton(PSButton.DpadRight, e)}
          onpointerup={(e) => releaseButton(PSButton.DpadRight, e)}
          onpointercancel={(e) => releaseButton(PSButton.DpadRight, e)}
        >
          ▶
        </button>

        <div></div>
        <button
          type="button"
          aria-label="D-Pad Down"
          class="flex items-center justify-center rounded-lg border text-xs font-bold backdrop-blur-sm {isMaskActive(
            PSButton.DpadDown
          )
            ? 'border-cyan-400 bg-cyan-500/35 text-white'
            : 'border-white/15 bg-slate-900/55 text-slate-200'}"
          onpointerdown={(e) => pressButton(PSButton.DpadDown, e)}
          onpointerup={(e) => releaseButton(PSButton.DpadDown, e)}
          onpointercancel={(e) => releaseButton(PSButton.DpadDown, e)}
        >
          ▼
        </button>
        <div></div>
      </div>

      <!-- Left Analog Stick -->
      <div
        role="slider"
        aria-label="Left Analog Stick"
        aria-valuemin={-1}
        aria-valuemax={1}
        aria-valuenow={Math.round(leftStick.normX * 100) / 100}
        tabindex="-1"
        class="pointer-events-auto relative flex h-28 w-28 items-center justify-center rounded-full border border-white/20 bg-slate-950/45 backdrop-blur-sm sm:h-32 sm:w-32"
        onpointerdown={(e) => handleStickDown('left', e)}
        onpointermove={(e) => handleStickMove('left', e)}
        onpointerup={(e) => handleStickUp('left', e)}
        onpointercancel={(e) => handleStickUp('left', e)}
      >
        <div
          class="flex h-12 w-12 items-center justify-center rounded-full border-2 text-[10px] font-bold transition-colors {leftStick.active
            ? 'border-cyan-300 bg-cyan-500/40 text-white shadow-[0_0_16px_rgba(34,211,238,0.65)]'
            : 'border-white/30 bg-slate-800/75 text-slate-300'}"
          style="transform: translate({leftStick.dx}px, {leftStick.dy}px);"
        >
          L
        </div>
      </div>
    </div>

    <!-- Right Cluster -->
    <div class="flex items-end gap-3 sm:gap-5">
      <!-- Right Analog Stick -->
      <div
        role="slider"
        aria-label="Right Analog Stick"
        aria-valuemin={-1}
        aria-valuemax={1}
        aria-valuenow={Math.round(rightStick.normX * 100) / 100}
        tabindex="-1"
        class="pointer-events-auto relative flex h-28 w-28 items-center justify-center rounded-full border border-white/20 bg-slate-950/45 backdrop-blur-sm sm:h-32 sm:w-32"
        onpointerdown={(e) => handleStickDown('right', e)}
        onpointermove={(e) => handleStickMove('right', e)}
        onpointerup={(e) => handleStickUp('right', e)}
        onpointercancel={(e) => handleStickUp('right', e)}
      >
        <div
          class="flex h-12 w-12 items-center justify-center rounded-full border-2 text-[10px] font-bold transition-colors {rightStick.active
            ? 'border-cyan-300 bg-cyan-500/40 text-white shadow-[0_0_16px_rgba(34,211,238,0.65)]'
            : 'border-white/30 bg-slate-800/75 text-slate-300'}"
          style="transform: translate({rightStick.dx}px, {rightStick.dy}px);"
        >
          R
        </div>
      </div>

      <!-- PlayStation Face Buttons -->
      <div class="pointer-events-auto grid grid-cols-3 grid-rows-3 gap-1 w-28 h-28 sm:w-32 sm:h-32">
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
</div>
