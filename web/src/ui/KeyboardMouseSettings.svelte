<script lang="ts">
  import {
    KBM_ACTION_GROUPS,
    KBM_PRESETS,
    KBM_RANGES,
    MAX_BINDINGS_PER_ACTION,
    WHEEL_DOWN,
    WHEEL_UP,
    actionLabel,
    applyPreset,
    assignBinding,
    bindsShortcutModifier,
    clearBinding,
    createDefaultKbmConfig,
    formatInput,
    isBindableInput,
    mouseButtonCode,
    requestPointerCapture,
    type KbmAction,
    type KbmConfig,
    type KbmMouseSettings,
    type KbmPresence,
    type KeyboardLayout,
    type MouseTarget,
  } from '../input/kbm';
  import type { InputManager } from '../input/manager';

  interface Props {
    config: KbmConfig;
    presence: KbmPresence;
    inputManager: InputManager;
    onChange: (next: KbmConfig) => void;
  }

  let { config, presence, inputManager, onChange }: Props = $props();

  const TARGETS: Array<{ value: MouseTarget; label: string }> = [
    { value: 'right', label: 'Right stick' },
    { value: 'left', label: 'Left stick' },
    { value: 'off', label: 'Off' },
  ];

  let layout = $state<KeyboardLayout | null>(null);
  let listening = $state<{ action: KbmAction; slot: number } | null>(null);
  let listenMessage = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let overlayEl = $state<HTMLDivElement | null>(null);
  let testEl = $state<HTMLDivElement | null>(null);
  let testLocked = $state(false);
  let testStick = $state({ x: 0, y: 0 });

  const shortcutWarning = $derived(bindsShortcutModifier(config));

  // Character keys read as printed on this keyboard (Chromium only).
  $effect(() => {
    const kb = (navigator as Navigator & {
      keyboard?: { getLayoutMap?: () => Promise<KeyboardLayout> };
    }).keyboard;
    kb?.getLayoutMap?.()
      .then((map) => (layout = map))
      .catch(() => {});
  });

  function segClass(active: boolean): string {
    return `rounded-md px-2 py-1 text-xs font-semibold transition ${
      active ? 'bg-cyan-500 text-slate-950' : 'text-slate-300 hover:bg-white/10'
    }`;
  }

  function update(next: KbmConfig): void {
    onChange(next);
  }

  function setMouse<K extends keyof KbmMouseSettings>(key: K, value: KbmMouseSettings[K]): void {
    update({ ...config, mouse: { ...config.mouse, [key]: value } });
  }

  function handlePreset(id: string): void {
    const preset = KBM_PRESETS.find((p) => p.id === id);
    if (!preset) return;
    update(applyPreset(config, preset));
    notice = `Loaded the “${preset.label}” bindings.`;
  }

  function handleResetAll(): void {
    update({ ...createDefaultKbmConfig(), enabled: config.enabled });
    notice = 'Keyboard & mouse settings reset to defaults.';
  }

  function startListening(action: KbmAction, slot: number): void {
    notice = null;
    listenMessage = null;
    listening = { action, slot };
  }

  function finishListening(code: string): void {
    const target = listening;
    if (!target) return;
    if (!isBindableInput(code)) {
      listenMessage = `${formatInput(code, layout) || 'That key'} can't be bound. Try another.`;
      return;
    }
    const result = assignBinding(config, target.action, target.slot, code);
    update(result.config);
    notice = result.movedFrom
      ? `${formatInput(code, layout)} moved from ${actionLabel(result.movedFrom)} to ${actionLabel(target.action)}.`
      : null;
    listening = null;
  }

  // While listening, the next key, mouse button or wheel notch is the binding.
  // Capture phase on window, so neither the stream mapping nor dialog
  // shortcuts see it.
  $effect(() => {
    if (!listening) return;
    const onKey = (e: KeyboardEvent): void => {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (e.repeat) return;
      if (e.code === 'Escape') {
        listening = null;
        return;
      }
      finishListening(e.code);
    };
    const swallowUp = (e: KeyboardEvent): void => {
      e.stopImmediatePropagation();
    };
    window.addEventListener('keydown', onKey, true);
    window.addEventListener('keyup', swallowUp, true);
    return () => {
      window.removeEventListener('keydown', onKey, true);
      window.removeEventListener('keyup', swallowUp, true);
    };
  });

  $effect(() => {
    const el = overlayEl;
    if (!el) return;
    const onDown = (e: MouseEvent): void => {
      if (e.target instanceof Element && e.target.closest('[data-cancel]')) return;
      e.preventDefault();
      finishListening(mouseButtonCode(e.button));
    };
    const onWheel = (e: WheelEvent): void => {
      e.preventDefault();
      if (e.deltaY !== 0) finishListening(e.deltaY < 0 ? WHEEL_UP : WHEEL_DOWN);
    };
    const onMenu = (e: Event): void => e.preventDefault();
    el.addEventListener('mousedown', onDown);
    el.addEventListener('wheel', onWheel, { passive: false });
    el.addEventListener('contextmenu', onMenu);
    return () => {
      el.removeEventListener('mousedown', onDown);
      el.removeEventListener('wheel', onWheel);
      el.removeEventListener('contextmenu', onMenu);
    };
  });

  // Test area: holding the pointer here drives the mapping (and the live
  // monitor) so sensitivity can be tuned without leaving the dialog.
  $effect(() => {
    const el = testEl;
    if (!el) return;
    const sync = (): void => {
      testLocked = document.pointerLockElement === el;
      inputManager.setKbmTestCapture(testLocked);
    };
    document.addEventListener('pointerlockchange', sync);
    return () => {
      document.removeEventListener('pointerlockchange', sync);
      if (document.pointerLockElement === el) document.exitPointerLock();
      inputManager.setKbmTestCapture(false);
    };
  });

  $effect(() => {
    if (!testLocked) {
      testStick = { x: 0, y: 0 };
      return;
    }
    let raf = 0;
    const tick = (): void => {
      const st = inputManager.getLatestState();
      const left = config.mouse.target === 'left';
      testStick = {
        x: Math.max(-1, Math.min(1, (left ? st.lx : st.rx) / 32767)),
        y: Math.max(-1, Math.min(1, (left ? st.ly : st.ry) / 32767)),
      };
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  });

  function handleTestClick(e: MouseEvent): void {
    if (!testEl || testLocked || e.button !== 0) return;
    void requestPointerCapture(testEl, config.mouse.rawInput);
  }
</script>

<div class="rounded-lg border border-white/10 bg-white/5 p-4" id="kbm-settings">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <h3 class="text-sm font-semibold text-white">Keyboard &amp; mouse</h3>
      <p class="text-[11px] text-slate-400">
        Plays as a DualSense. The mouse steers a stick by speed, like Steam Input's joystick
        camera. Saved on this device.
      </p>
      <div class="mt-1.5 flex flex-wrap gap-1.5">
        <span
          class="rounded px-1.5 py-0.5 text-[11px] font-medium {presence.keyboard
            ? 'bg-emerald-500/20 text-emerald-300'
            : 'bg-white/10 text-slate-400'}"
        >
          {presence.keyboard ? 'Keyboard detected' : 'No keyboard yet'}
        </span>
        <span
          class="rounded px-1.5 py-0.5 text-[11px] font-medium {presence.mouse
            ? 'bg-emerald-500/20 text-emerald-300'
            : 'bg-white/10 text-slate-400'}"
        >
          {presence.mouse ? 'Mouse detected' : 'No mouse yet'}
        </span>
      </div>
    </div>
    <label class="flex cursor-pointer items-center gap-2 text-xs font-semibold text-slate-200">
      <span>Enabled</span>
      <input
        type="checkbox"
        checked={config.enabled}
        onchange={(e) => update({ ...config, enabled: e.currentTarget.checked })}
        class="h-4 w-4 accent-cyan-400"
      />
    </label>
  </div>

  {#if !presence.pointerLock}
    <p class="mt-2 rounded-lg border border-amber-400/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-200">
      This browser can't lock the mouse pointer (iPhone and iPad Safari can't), so moving the
      mouse can't aim. Keys and mouse buttons still work.
    </p>
  {/if}

  <div class={config.enabled ? '' : 'pointer-events-none opacity-50'}>
    <!-- Presets -->
    <div class="mt-3 flex flex-wrap items-center gap-2">
      <span class="text-[11px] text-slate-300">Preset</span>
      {#each KBM_PRESETS as preset}
        <button
          type="button"
          onclick={() => handlePreset(preset.id)}
          title={preset.description}
          class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-[11px] font-semibold text-slate-200 hover:bg-white/10"
        >
          {preset.label}
        </button>
      {/each}
      <button
        type="button"
        onclick={handleResetAll}
        class="ml-auto rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-[11px] font-semibold text-slate-300 hover:bg-white/10"
      >
        Reset all
      </button>
    </div>

    {#if notice}
      <p class="mt-2 text-[11px] text-cyan-300" role="status">{notice}</p>
    {/if}

    <div class="mt-3 grid gap-4 md:grid-cols-2">
      <!-- Mouse aiming -->
      <div class="flex flex-col gap-3">
        <div class="flex items-center justify-between gap-2">
          <span class="text-xs font-semibold text-white">Mouse movement</span>
          <div class="flex gap-1 rounded-lg bg-black/25 p-0.5">
            {#each TARGETS as t}
              <button
                type="button"
                onclick={() => setMouse('target', t.value)}
                class={segClass(config.mouse.target === t.value)}
              >
                {t.label}
              </button>
            {/each}
          </div>
        </div>

        <div class="flex flex-col gap-2.5 {config.mouse.target === 'off' ? 'opacity-50' : ''}">
          <label class="flex flex-col gap-1 text-[11px]">
            <div class="flex justify-between text-slate-300">
              <span>Sensitivity</span>
              <span class="font-mono text-cyan-300">{config.mouse.sensitivity.toFixed(2)}×</span>
            </div>
            <input
              type="range"
              min={KBM_RANGES.sensitivity.min}
              max={KBM_RANGES.sensitivity.max}
              step={KBM_RANGES.sensitivity.step}
              value={config.mouse.sensitivity}
              oninput={(e) => setMouse('sensitivity', Number(e.currentTarget.value))}
              class="accent-cyan-400"
            />
          </label>

          <label class="flex flex-col gap-1 text-[11px]">
            <div class="flex justify-between text-slate-300">
              <span>Vertical / horizontal ratio</span>
              <span class="font-mono text-cyan-300">{config.mouse.yRatio.toFixed(2)}×</span>
            </div>
            <input
              type="range"
              min={KBM_RANGES.yRatio.min}
              max={KBM_RANGES.yRatio.max}
              step={KBM_RANGES.yRatio.step}
              value={config.mouse.yRatio}
              oninput={(e) => setMouse('yRatio', Number(e.currentTarget.value))}
              class="accent-cyan-400"
            />
          </label>

          <label class="flex flex-col gap-1 text-[11px]">
            <div class="flex justify-between text-slate-300">
              <span title="Lifts small movements past the game's own stick deadzone. Raise it if slow mouse moves don't turn the camera; lower it if aim feels jumpy.">
                Anti-deadzone
              </span>
              <span class="font-mono text-cyan-300">{Math.round(config.mouse.antiDeadzone * 100)}%</span>
            </div>
            <input
              type="range"
              min={KBM_RANGES.antiDeadzone.min}
              max={KBM_RANGES.antiDeadzone.max}
              step={KBM_RANGES.antiDeadzone.step}
              value={config.mouse.antiDeadzone}
              oninput={(e) => setMouse('antiDeadzone', Number(e.currentTarget.value))}
              class="accent-cyan-400"
            />
          </label>

          <label class="flex flex-col gap-1 text-[11px]">
            <div class="flex justify-between text-slate-300">
              <span title="Below 1 makes slow moves turn faster; above 1 keeps slow moves precise and saves full speed for flicks.">
                Response curve
              </span>
              <span class="font-mono text-cyan-300">{config.mouse.curve.toFixed(2)}</span>
            </div>
            <input
              type="range"
              min={KBM_RANGES.curve.min}
              max={KBM_RANGES.curve.max}
              step={KBM_RANGES.curve.step}
              value={config.mouse.curve}
              oninput={(e) => setMouse('curve', Number(e.currentTarget.value))}
              class="accent-cyan-400"
            />
          </label>

          <label class="flex flex-col gap-1 text-[11px]">
            <div class="flex justify-between text-slate-300">
              <span title="Mouse speed is averaged over this window. Longer is smoother but adds lag; too short makes the stick flicker between mouse updates.">
                Smoothing
              </span>
              <span class="font-mono text-cyan-300">{Math.round(config.mouse.smoothingMs)} ms</span>
            </div>
            <input
              type="range"
              min={KBM_RANGES.smoothingMs.min}
              max={KBM_RANGES.smoothingMs.max}
              step={KBM_RANGES.smoothingMs.step}
              value={config.mouse.smoothingMs}
              oninput={(e) => setMouse('smoothingMs', Number(e.currentTarget.value))}
              class="accent-cyan-400"
            />
          </label>

          <div class="flex flex-wrap gap-x-4 gap-y-1.5">
            <label class="flex cursor-pointer items-center gap-2 text-[11px] text-slate-300">
              <input
                type="checkbox"
                checked={config.mouse.invertY}
                onchange={(e) => setMouse('invertY', e.currentTarget.checked)}
                class="h-3.5 w-3.5 accent-cyan-400"
              />
              Invert vertical
            </label>
            <label
              class="flex cursor-pointer items-center gap-2 text-[11px] text-slate-300"
              title="Skips the operating system's pointer acceleration where the browser allows it (Chrome on Windows, macOS and ChromeOS; Safari 18.4+). Takes effect the next time the mouse is captured."
            >
              <input
                type="checkbox"
                checked={config.mouse.rawInput}
                onchange={(e) => setMouse('rawInput', e.currentTarget.checked)}
                class="h-3.5 w-3.5 accent-cyan-400"
              />
              Raw input (no acceleration)
            </label>
          </div>
        </div>

        {#if presence.pointerLock && config.mouse.target !== 'off'}
          <div
            bind:this={testEl}
            role="button"
            tabindex="-1"
            onmousedown={handleTestClick}
            class="flex select-none items-center gap-3 rounded-lg border border-dashed px-3 py-2.5 text-[11px] {testLocked
              ? 'cursor-none border-cyan-400 bg-cyan-500/10 text-cyan-100'
              : 'cursor-pointer border-white/20 bg-black/20 text-slate-300 hover:border-cyan-400/60'}"
          >
            <div class="relative h-12 w-12 shrink-0 rounded-full border border-white/20 bg-slate-900">
              <div class="absolute inset-y-0 left-1/2 w-px bg-white/10"></div>
              <div class="absolute inset-x-0 top-1/2 h-px bg-white/10"></div>
              <div
                class="absolute h-2.5 w-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-cyan-400"
                style="left: {50 + testStick.x * 42}%; top: {50 + testStick.y * 42}%;"
              ></div>
            </div>
            <span>
              {#if testLocked}
                Move the mouse and try your keys. Press <kbd class="rounded bg-white/15 px-1 font-mono">Esc</kbd> to stop.
              {:else}
                Click here to test the mouse and keys. They also reach the console if a stream is running.
              {/if}
            </span>
          </div>
        {/if}

        <label class="flex flex-col gap-1 border-t border-white/10 pt-3 text-[11px]">
          <div class="flex justify-between text-slate-300">
            <span>Walk speed (while Walk is held)</span>
            <span class="font-mono text-cyan-300">{Math.round(config.walkScale * 100)}%</span>
          </div>
          <input
            type="range"
            min={KBM_RANGES.walkScale.min}
            max={KBM_RANGES.walkScale.max}
            step={KBM_RANGES.walkScale.step}
            value={config.walkScale}
            oninput={(e) => update({ ...config, walkScale: Number(e.currentTarget.value) })}
            class="accent-cyan-400"
          />
        </label>

        <ul class="list-disc space-y-0.5 pl-4 text-[11px] text-slate-500">
          <li>Click the stream to capture the mouse. <span class="text-slate-400">Esc</span> always releases it, so it can't be bound.</li>
          <li>Holding opposite directions moves toward the key pressed last.</li>
          <li>Each wheel notch is a short tap of its button.</li>
          <li>In fullscreen on Chrome and Edge, bound keys such as Tab reach the game, not the browser.</li>
        </ul>
      </div>

      <!-- Bindings -->
      <div class="flex flex-col gap-3">
        <div class="flex items-center justify-between">
          <span class="text-xs font-semibold text-white">Bindings</span>
          <span class="text-[11px] text-slate-500">Click a slot, then press a key or mouse button</span>
        </div>

        {#if shortcutWarning}
          <p class="rounded-lg border border-amber-400/30 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-200">
            Ctrl or Alt is bound. Outside fullscreen the browser keeps some shortcuts, for example
            Ctrl+W closes the tab.
          </p>
        {/if}

        {#each KBM_ACTION_GROUPS as group}
          <div>
            <div class="mb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-500">
              {group.label}
            </div>
            <div class="flex flex-col gap-1">
              {#each group.actions as item}
                {@const codes = config.bindings[item.action]}
                <div class="flex items-center gap-2">
                  <span class="w-28 shrink-0 truncate text-[11px] text-slate-300">{item.label}</span>
                  <div class="grid flex-1 grid-cols-2 gap-1">
                    {#each Array.from({ length: MAX_BINDINGS_PER_ACTION }, (_, i) => i) as slot}
                      {@const code = codes[slot]}
                      {@const active = listening?.action === item.action && listening?.slot === slot}
                      <div class="relative">
                        <button
                          type="button"
                          onclick={() => startListening(item.action, slot)}
                          aria-label={`${item.label} binding ${slot + 1}: ${code ? formatInput(code, layout) : 'unbound'}`}
                          class="w-full truncate rounded-md border px-2 py-1 text-left font-mono text-[11px] transition {active
                            ? 'border-amber-400 bg-amber-500/20 text-amber-100'
                            : code
                              ? 'border-cyan-400/30 bg-cyan-500/10 text-cyan-100 hover:bg-cyan-500/20'
                              : 'border-white/10 bg-white/5 text-slate-500 hover:bg-white/10'}"
                        >
                          {code ? formatInput(code, layout) : '—'}
                        </button>
                        {#if code}
                          <button
                            type="button"
                            onclick={() => update(clearBinding(config, item.action, slot))}
                            aria-label={`Clear ${item.label} binding ${slot + 1}`}
                            class="absolute inset-y-0 right-0 px-1.5 text-[11px] text-slate-500 hover:text-rose-300"
                          >
                            ×
                          </button>
                        {/if}
                      </div>
                    {/each}
                  </div>
                </div>
              {/each}
            </div>
          </div>
        {/each}
      </div>
    </div>
  </div>
</div>

{#if listening}
  <div
    bind:this={overlayEl}
    class="fixed inset-0 z-[70] flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm"
    role="dialog"
    aria-modal="true"
    aria-label="Press an input to bind"
  >
    <div class="flex max-w-xs flex-col items-center gap-3 rounded-2xl border border-amber-400/40 bg-slate-950 p-5 text-center shadow-2xl">
      <div class="text-sm font-bold text-white">{actionLabel(listening.action)}</div>
      <p class="text-xs text-slate-300">
        Press a key, click a mouse button or scroll the wheel.
        <span class="text-slate-500">Esc cancels.</span>
      </p>
      {#if listenMessage}
        <p class="text-[11px] text-amber-300">{listenMessage}</p>
      {/if}
      <button
        type="button"
        data-cancel
        onclick={() => (listening = null)}
        class="rounded-lg border border-white/15 bg-white/5 px-3 py-1.5 text-xs font-semibold text-slate-200 hover:bg-white/10"
      >
        Cancel
      </button>
    </div>
  </div>
{/if}
