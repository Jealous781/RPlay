<script lang="ts">
  import { untrack } from 'svelte';
  import { PSButton, type ControllerKind, type ControllerProfile, type ResponseCurve } from '../api/types';
  import type { ControllerState } from '../input/canonical';
  import type { ConnectedGamepadInfo } from '../input/gamepad';
  import type { KbmConfig, KbmPresence } from '../input/kbm';
  import type { InputManager } from '../input/manager';
  import KeyboardMouseSettings from './KeyboardMouseSettings.svelte';
  import { createDefaultProfile } from '../input/profiles';
  import {
    TOUCH_PAD_DEADZONE,
    TOUCH_PAD_OPACITY,
    TOUCH_PAD_SCALE,
    TOUCH_PAD_TRIGGER_START,
    TOUCH_PAD_VIDEO_OFFSET,
    resetPadLayout,
    setTouchPadPrefs,
    startPadEditing,
    touchPadPrefs,
    type PadOrientation,
  } from '../input/touch/padPrefs.svelte';

  interface ActiveControllerInfo {
    id: string;
    name: string;
    kind: ControllerKind;
    webhid: boolean;
  }

  interface Props {
    open: boolean;
    profiles: ControllerProfile[];
    activeController: ActiveControllerInfo | null;
    connectedGamepads: ConnectedGamepadInfo[];
    inputManager: InputManager;
    kbmPresence: KbmPresence;
    kbmConfig: KbmConfig;
    onKbmConfigChange: (next: KbmConfig) => void;
    onClose: () => void;
    onSaveProfile: (profile: ControllerProfile) => Promise<void>;
  }

  let {
    open,
    profiles,
    activeController,
    connectedGamepads,
    inputManager,
    kbmPresence,
    kbmConfig,
    onKbmConfigChange,
    onClose,
    onSaveProfile,
  }: Props = $props();

  const kbmDetected = $derived(kbmPresence.keyboard || kbmPresence.mouse);
  // With only a keyboard and mouse, their settings matter most, so they lead.
  const kbmFirst = $derived(kbmDetected && !activeController && connectedGamepads.length === 0);

  function scrollToKbm(): void {
    document.getElementById('kbm-settings')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  const CANONICAL_BUTTONS: Array<{
    key: keyof typeof PSButton;
    sourceName: string;
    label: string;
    mask: number;
  }> = [
    { key: 'Cross', sourceName: 'cross', label: 'Cross (✕)', mask: PSButton.Cross },
    { key: 'Circle', sourceName: 'circle', label: 'Circle (○)', mask: PSButton.Circle },
    { key: 'Square', sourceName: 'square', label: 'Square (□)', mask: PSButton.Square },
    { key: 'Triangle', sourceName: 'triangle', label: 'Triangle (△)', mask: PSButton.Triangle },
    { key: 'L1', sourceName: 'l1', label: 'L1', mask: PSButton.L1 },
    { key: 'R1', sourceName: 'r1', label: 'R1', mask: PSButton.R1 },
    { key: 'L2', sourceName: 'l2', label: 'L2', mask: PSButton.L2 },
    { key: 'R2', sourceName: 'r2', label: 'R2', mask: PSButton.R2 },
    { key: 'L3', sourceName: 'l3', label: 'L3', mask: PSButton.L3 },
    { key: 'R3', sourceName: 'r3', label: 'R3', mask: PSButton.R3 },
    { key: 'Options', sourceName: 'options', label: 'Options', mask: PSButton.Options },
    { key: 'Share', sourceName: 'share', label: 'Share / Create', mask: PSButton.Share },
    { key: 'PS', sourceName: 'ps', label: 'PS Home', mask: PSButton.PS },
    { key: 'Touchpad', sourceName: 'touchpad', label: 'Touchpad Click', mask: PSButton.Touchpad },
    { key: 'DpadUp', sourceName: 'dpadup', label: 'D-Pad Up', mask: PSButton.DpadUp },
    { key: 'DpadDown', sourceName: 'dpaddown', label: 'D-Pad Down', mask: PSButton.DpadDown },
    { key: 'DpadLeft', sourceName: 'dpadleft', label: 'D-Pad Left', mask: PSButton.DpadLeft },
    { key: 'DpadRight', sourceName: 'dpadright', label: 'D-Pad Right', mask: PSButton.DpadRight },
  ];

  // Matches W3C Standard Gamepad button index ordering used by GamepadPoller
  const STANDARD_SOURCE_NAMES: readonly string[] = [
    'cross',
    'circle',
    'square',
    'triangle',
    'l1',
    'r1',
    'l2',
    'r2',
    'share',
    'options',
    'l3',
    'r3',
    'dpadup',
    'dpaddown',
    'dpadleft',
    'dpadright',
    'ps',
    'touchpad',
  ];

  const KINDS: Array<{ value: ControllerKind; label: string }> = [
    { value: 'backbone', label: 'Backbone One' },
    { value: 'mfi', label: 'MFi' },
    { value: 'sony', label: 'Sony DualSense/DS4' },
    { value: 'xinput', label: 'XInput' },
    { value: 'nintendo', label: 'Nintendo' },
    { value: 'dinput', label: 'DInput' },
  ];

  const CURVES: Array<{ value: ResponseCurve; label: string }> = [
    { value: 'linear', label: 'Linear' },
    { value: 'precise', label: 'Precise' },
    { value: 'aggressive', label: 'Aggressive' },
  ];

  interface VisualState {
    buttons: number;
    lx: number;
    ly: number;
    rx: number;
    ry: number;
    l2: number;
    r2: number;
  }

  let draft = $state<ControllerProfile>(createDefaultProfile('default-backbone', 'Backbone One'));
  let visual = $state<VisualState>({
    buttons: 0,
    lx: 0,
    ly: 0,
    rx: 0,
    ry: 0,
    l2: 0,
    r2: 0,
  });

  let listeningMask = $state<number | null>(null);
  let saving = $state(false);
  let saveError = $state<string | null>(null);
  let webhidMessage = $state<string | null>(null);
  let webhidConnecting = $state(false);
  let vibrationEnabled = $state(true);
  let vibrationIntensity = $state(1);
  let deviceVibrateFallback = $state(true);
  let vibrationStatus = $state<string | null>(null);

  const PAD_PROFILES: Array<{ value: PadOrientation; label: string }> = [
    { value: 'landscape', label: 'Landscape' },
    { value: 'portrait', label: 'Portrait' },
  ];
  const HANDEDNESS_OPTIONS: Array<{ value: 'right' | 'left'; label: string }> = [
    { value: 'right', label: 'Right-handed' },
    { value: 'left', label: 'Left-handed' },
  ];
  const STICK_MODES: Array<{ value: 'floating' | 'fixed'; label: string }> = [
    { value: 'floating', label: 'Floating' },
    { value: 'fixed', label: 'Fixed' },
  ];

  let touchProfile = $state<PadOrientation>(
    typeof window !== 'undefined' && window.matchMedia('(orientation: portrait)').matches
      ? 'portrait'
      : 'landscape',
  );
  const touchScale = $derived(
    touchProfile === 'portrait' ? touchPadPrefs.portraitScale : touchPadPrefs.scale,
  );
  const touchOpacity = $derived(
    touchProfile === 'portrait' ? touchPadPrefs.portraitOpacity : touchPadPrefs.opacity,
  );

  function segClass(active: boolean): string {
    return `rounded-md px-2 py-1 text-xs font-semibold transition ${
      active ? 'bg-cyan-500 text-slate-950' : 'text-slate-300 hover:bg-white/10'
    }`;
  }

  function setTouchScale(value: number): void {
    setTouchPadPrefs(touchProfile === 'portrait' ? { portraitScale: value } : { scale: value });
  }

  function setTouchOpacity(value: number): void {
    setTouchPadPrefs(touchProfile === 'portrait' ? { portraitOpacity: value } : { opacity: value });
  }

  function handleEditPadLayout(): void {
    startPadEditing();
    onClose();
  }

  let webhidSupported = $derived(
    typeof navigator !== 'undefined' &&
      'hid' in navigator &&
      typeof (navigator as Navigator & { hid?: unknown }).hid === 'object'
  );

  function normalizeState(st: ControllerState): VisualState {
    return {
      buttons: st.buttons >>> 0,
      lx: Math.max(-1, Math.min(1, st.lx / 32767)),
      ly: Math.max(-1, Math.min(1, st.ly / 32767)),
      rx: Math.max(-1, Math.min(1, st.rx / 32767)),
      ry: Math.max(-1, Math.min(1, st.ry / 32767)),
      l2: Math.max(0, Math.min(1, st.l2 / 255)),
      r2: Math.max(0, Math.min(1, st.r2 / 255)),
    };
  }

  function defaultProfileForKind(kind: ControllerKind): ControllerProfile {
    const label = KINDS.find((k) => k.value === kind)?.label ?? kind;
    const base = createDefaultProfile(activeController?.id || `default-${kind}`, activeController?.name || label);
    return {
      ...base,
      kind,
      nintendoSwap: kind === 'nintendo',
      backboneChordMode: kind === 'backbone' || kind === 'mfi',
      buttonMap: {},
    };
  }

  function loadDraftForKind(kind: ControllerKind): void {
    const existing =
      (activeController && profiles.find((p) => p.id === activeController.id)) ??
      profiles.find((p) => p.kind === kind);
    if (existing) {
      draft = {
        ...existing,
        buttonMap: existing.buttonMap ? { ...existing.buttonMap } : {},
      };
    } else {
      draft = defaultProfileForKind(kind);
    }
  }

  $effect(() => {
    if (!open) {
      listeningMask = null;
      return;
    }

    untrack(() => {
      saveError = null;
      webhidMessage = null;
      vibrationStatus = null;
      const vib = inputManager.getVibrationSettings();
      vibrationEnabled = vib.enabled;
      vibrationIntensity = vib.intensity;
      deviceVibrateFallback = vib.deviceFallback;
      const gp = connectedGamepads[0];
      if (gp) {
        const saved = profiles.find((p) => p.id === gp.id) ?? gp.profile;
        draft = {
          ...saved,
          buttonMap: saved.buttonMap ? { ...saved.buttonMap } : {},
        };
      } else {
        loadDraftForKind(activeController?.kind ?? 'backbone');
      }
    });
  });

  // Live 60fps controller state visualizer & interactive button remap listener
  $effect(() => {
    if (!open) return;

    let rafId = 0;
    let baselinePressed = new Set<string>();

    if (listeningMask !== null && typeof navigator !== 'undefined' && navigator.getGamepads) {
      const pads = navigator.getGamepads();
      for (const pad of pads) {
        if (!pad) continue;
        pad.buttons.forEach((btn, idx) => {
          if (btn.pressed) baselinePressed.add(`${pad.index}:${idx}`);
        });
      }
    }

    const tick = (): void => {
      visual = normalizeState(inputManager.getLatestState());

      if (listeningMask !== null && typeof navigator !== 'undefined' && navigator.getGamepads) {
        const pads = navigator.getGamepads();
        for (const pad of pads) {
          if (!pad) continue;
          for (let i = 0; i < pad.buttons.length; i++) {
            const key = `${pad.index}:${i}`;
            const isPressed = pad.buttons[i]?.pressed ?? false;
            if (!isPressed) {
              baselinePressed.delete(key);
            } else if (!baselinePressed.has(key)) {
              const sourceName = STANDARD_SOURCE_NAMES[i];
              if (sourceName) {
                assignButtonMapping(sourceName, listeningMask);
              }
              listeningMask = null;
              break;
            }
          }
          if (listeningMask === null) break;
        }
      }

      rafId = requestAnimationFrame(tick);
    };

    rafId = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(rafId);
  });

  function assignButtonMapping(sourceName: string, targetMask: number): void {
    const updatedMap: Record<string, number> = { ...(draft.buttonMap ?? {}) };
    for (const [k, v] of Object.entries(updatedMap)) {
      if (v === targetMask) delete updatedMap[k];
    }
    updatedMap[sourceName] = targetMask;
    draft = { ...draft, buttonMap: updatedMap };
    applyDraftLive();
  }

  function mappedSourceForMask(mask: number): string | null {
    const map = draft.buttonMap ?? {};
    for (const [key, val] of Object.entries(map)) {
      if (val === mask) return key;
    }
    return null;
  }

  function resetButtonMap(): void {
    draft = { ...draft, buttonMap: {} };
    listeningMask = null;
    applyDraftLive();
  }

  function applyDraftLive(): void {
    inputManager.setProfile(draft.id, draft);
    for (const gp of connectedGamepads) {
      if (gp.id === draft.id || gp.profile.kind === draft.kind) {
        inputManager.setProfile(gp.id, draft);
      }
    }
  }

  function applyVibrationLive(): void {
    inputManager.setVibrationSettings({
      enabled: vibrationEnabled,
      intensity: vibrationIntensity,
      deviceFallback: deviceVibrateFallback,
    });
  }

  async function handleTestVibration(): Promise<void> {
    vibrationStatus = null;
    const res = await inputManager.testVibration();
    if (res.sent) {
      vibrationStatus = `Pulsed: ${res.targets.join(', ')}`;
    } else {
      const caps = inputManager.getVibrationCapabilities();
      if (!caps.gamepadActuator && caps.webhidCount === 0 && !caps.navigatorVibrate) {
        vibrationStatus =
          'No haptic actuator exposed by this browser (iOS Safari restricts web gamepad & phone vibration APIs).';
      } else {
        vibrationStatus = 'No active controller or vibrator responded.';
      }
    }
  }

  async function handleConnectWebHID(): Promise<void> {
    webhidMessage = null;
    webhidConnecting = true;
    try {
      const connected = await inputManager.getWebHIDManager().requestAndConnect();
      if (connected.length > 0) {
        webhidMessage = `Connected ${connected.map((d) => d.productName).join(', ')} via WebHID.`;
      } else {
        webhidMessage = 'No WebHID controller selected.';
      }
    } catch (err) {
      webhidMessage = err instanceof Error ? err.message : 'WebHID connection cancelled or failed.';
    } finally {
      webhidConnecting = false;
    }
  }

  async function handleSave(): Promise<void> {
    saveError = null;
    saving = true;
    try {
      applyDraftLive();
      await onSaveProfile(draft);
      onClose();
    } catch (err) {
      saveError = err instanceof Error ? err.message : 'Failed to save controller profile';
    } finally {
      saving = false;
    }
  }

  function handleWindowKeydown(e: KeyboardEvent): void {
    if (open && listeningMask !== null && e.key === 'Escape') {
      e.preventDefault();
      listeningMask = null;
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

{#if open}
  <div
    class="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-3 sm:p-5"
    role="dialog"
    aria-modal="true"
    aria-labelledby="controller-modal-title"
  >
    <div class="scrollable-panel flex max-h-[92dvh] w-full max-w-4xl flex-col overflow-y-auto rounded-xl border border-white/15 bg-slate-900 p-4 sm:p-6 shadow-2xl">
      <!-- Header -->
      <div class="flex flex-wrap items-center justify-between gap-3 border-b border-white/10 pb-3">
        <div>
          <h2 id="controller-modal-title" class="text-lg font-bold text-white">
            Controller, Keyboard &amp; Touch Settings
          </h2>
          <p class="text-xs text-slate-400">
            Physical controllers, keyboard &amp; mouse, the on-screen touch pad, mapping, layout and haptics.
          </p>
        </div>
        <button
          type="button"
          onclick={onClose}
          class="rounded-lg border border-white/10 bg-white/5 px-3 py-1.5 text-xs font-semibold text-slate-300 hover:bg-white/10"
        >
          Close
        </button>
      </div>

      <!-- Connected Controllers Banner + Profile Kind Selector -->
      <div class="mt-4 grid gap-3 sm:grid-cols-2">
        <div class="rounded-lg border border-white/10 bg-white/5 p-3">
          <div class="text-sm font-semibold text-white">
            Detected Controllers
          </div>
          {#if activeController || connectedGamepads.length > 0 || kbmDetected}
            <div class="mt-2 flex flex-col gap-1.5">
              {#if activeController?.webhid}
                <div class="flex items-center justify-between gap-2 rounded-lg border border-cyan-400/25 bg-cyan-500/10 px-2.5 py-1.5 text-xs">
                  <span class="truncate font-semibold text-cyan-100">{activeController.name}</span>
                  <span class="shrink-0 rounded bg-cyan-500/20 px-1.5 py-0.5 text-[11px] font-medium text-cyan-300">
                    WebHID
                  </span>
                </div>
              {/if}
              {#each connectedGamepads as gp}
                <div class="flex items-center justify-between gap-2 rounded-lg border border-emerald-400/25 bg-emerald-500/10 px-2.5 py-1.5 text-xs">
                  <span class="truncate font-semibold text-emerald-100">{gp.id}</span>
                  <span class="shrink-0 rounded bg-emerald-500/20 px-1.5 py-0.5 text-[11px] font-medium text-emerald-300">
                    {KINDS.find((k) => k.value === gp.profile.kind)?.label ?? gp.profile.kind}
                  </span>
                </div>
              {/each}
              {#if kbmDetected}
                <div class="flex items-center justify-between gap-2 rounded-lg border border-fuchsia-400/25 bg-fuchsia-500/10 px-2.5 py-1.5 text-xs">
                  <span class="truncate font-semibold text-fuchsia-300">
                    {kbmPresence.keyboard && kbmPresence.mouse
                      ? 'Keyboard & mouse'
                      : kbmPresence.keyboard
                        ? 'Keyboard'
                        : 'Mouse'}
                  </span>
                  <button
                    type="button"
                    onclick={scrollToKbm}
                    class="shrink-0 rounded bg-fuchsia-500/20 px-1.5 py-0.5 text-[11px] font-medium text-fuchsia-300 hover:bg-fuchsia-500/30"
                  >
                    {kbmConfig.enabled ? 'Configure' : 'Off · Configure'}
                  </button>
                </div>
              {/if}
            </div>
          {:else}
            <p class="mt-2 text-xs text-slate-400">
              No physical gamepad currently active. Press any button on your Backbone / DualSense / MFi pad to wake it.
            </p>
          {/if}
        </div>

        <div class="rounded-lg border border-white/10 bg-white/5 p-3">
          <label class="flex flex-col gap-1.5 text-xs">
            <span class="text-xs font-medium text-slate-400">
              Active Profile Kind
            </span>
            <select
              value={draft.kind}
              onchange={(e) => loadDraftForKind((e.currentTarget as HTMLSelectElement).value as ControllerKind)}
              class="rounded-lg border border-white/15 bg-slate-900 px-3 py-2 text-xs font-semibold text-white focus:border-cyan-400 focus:outline-none"
            >
              {#each KINDS as kind}
                <option value={kind.value}>{kind.label}</option>
              {/each}
            </select>
          </label>
        </div>
      </div>

      <!-- Live Stick / Trigger / Button Visualizer -->
      <div class="mt-4 rounded-lg border border-white/10 bg-white/5 p-4">
        <div class="mb-3 flex items-center justify-between">
          <span class="text-sm font-semibold text-white">
            Live input monitor
          </span>
          <span class="font-mono text-[11px] text-slate-400">
            L({visual.lx.toFixed(2)}, {visual.ly.toFixed(2)}) · R({visual.rx.toFixed(2)}, {visual.ry.toFixed(2)})
          </span>
        </div>

        <div class="grid gap-4 md:grid-cols-[auto_1fr]">
          <!-- Dual Sticks + Triggers -->
          <div class="flex items-center justify-center gap-4">
            <div class="flex flex-col items-center gap-1">
              <div class="relative h-20 w-3 overflow-hidden rounded-full bg-slate-800">
                <div
                  class="absolute bottom-0 inset-x-0 bg-cyan-400 transition-all duration-75"
                  style="height: {Math.round(visual.l2 * 100)}%;"
                ></div>
              </div>
              <span class="text-[11px] font-medium text-slate-400">L2</span>
            </div>

            <div class="flex flex-col items-center gap-1">
              <div class="relative h-20 w-20 rounded-full border border-white/20 bg-slate-900">
                <div class="absolute inset-y-0 left-1/2 w-px bg-white/10"></div>
                <div class="absolute inset-x-0 top-1/2 h-px bg-white/10"></div>
                <div
                  class="absolute h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-cyan-400"
                  style="left: {50 + visual.lx * 42}%; top: {50 + visual.ly * 42}%;"
                ></div>
              </div>
              <span class="text-[11px] font-medium text-slate-400">Left Stick</span>
            </div>

            <div class="flex flex-col items-center gap-1">
              <div class="relative h-20 w-20 rounded-full border border-white/20 bg-slate-900">
                <div class="absolute inset-y-0 left-1/2 w-px bg-white/10"></div>
                <div class="absolute inset-x-0 top-1/2 h-px bg-white/10"></div>
                <div
                  class="absolute h-3.5 w-3.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-cyan-400"
                  style="left: {50 + visual.rx * 42}%; top: {50 + visual.ry * 42}%;"
                ></div>
              </div>
              <span class="text-[11px] font-medium text-slate-400">Right Stick</span>
            </div>

            <div class="flex flex-col items-center gap-1">
              <div class="relative h-20 w-3 overflow-hidden rounded-full bg-slate-800">
                <div
                  class="absolute bottom-0 inset-x-0 bg-cyan-400 transition-all duration-75"
                  style="height: {Math.round(visual.r2 * 100)}%;"
                ></div>
              </div>
              <span class="text-[11px] font-medium text-slate-400">R2</span>
            </div>
          </div>

          <!-- Button Pills -->
          <div class="flex flex-wrap content-center gap-1.5">
            {#each CANONICAL_BUTTONS as btn}
              {@const pressed = (visual.buttons & btn.mask) !== 0}
              <span
                class="rounded-lg border px-2 py-1 text-[11px] font-semibold transition {pressed
                  ? 'border-cyan-300 bg-cyan-500/35 text-white'
                  : 'border-white/10 bg-white/5 text-slate-400'}"
              >
                {btn.key}
              </span>
            {/each}
          </div>
        </div>
      </div>

      {#if kbmFirst}
        <div class="mt-4">
          <KeyboardMouseSettings
            config={kbmConfig}
            presence={kbmPresence}
            {inputManager}
            onChange={onKbmConfigChange}
          />
        </div>
      {/if}

      <!-- Deadzone, Response Curve, Backbone Chords, Nintendo Swap -->
      <div class="mt-4 grid gap-4 md:grid-cols-2">
        <div class="flex flex-col gap-3 rounded-lg border border-white/10 bg-white/5 p-4">
          <h3 class="text-sm font-semibold text-white">
            Analog tuning
          </h3>

          <label class="flex flex-col gap-1 text-xs">
            <div class="flex justify-between">
              <span class="text-slate-300">Left Stick Deadzone</span>
              <span class="font-mono text-cyan-300">{Math.round(draft.deadzoneLeft * 100)}%</span>
            </div>
            <input
              type="range"
              min="0"
              max="0.4"
              step="0.01"
              bind:value={draft.deadzoneLeft}
              oninput={applyDraftLive}
              class="accent-cyan-400"
            />
          </label>

          <label class="flex flex-col gap-1 text-xs">
            <div class="flex justify-between">
              <span class="text-slate-300">Right Stick Deadzone</span>
              <span class="font-mono text-cyan-300">{Math.round(draft.deadzoneRight * 100)}%</span>
            </div>
            <input
              type="range"
              min="0"
              max="0.4"
              step="0.01"
              bind:value={draft.deadzoneRight}
              oninput={applyDraftLive}
              class="accent-cyan-400"
            />
          </label>

          <div class="flex flex-col gap-1.5 text-xs">
            <span class="text-slate-300">Response Curve</span>
            <div class="grid grid-cols-3 gap-1.5">
              {#each CURVES as curve}
                <button
                  type="button"
                  onclick={() => {
                    draft = { ...draft, responseCurve: curve.value };
                    applyDraftLive();
                  }}
                  class="rounded-lg border py-1.5 text-xs font-semibold transition {draft.responseCurve ===
                  curve.value
                    ? 'border-cyan-400 bg-cyan-500/20 text-cyan-200'
                    : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
                >
                  {curve.label}
                </button>
              {/each}
            </div>
          </div>
        </div>

        <div class="flex flex-col gap-3 rounded-lg border border-white/10 bg-white/5 p-4">
          <h3 class="text-sm font-semibold text-white">
            Controller mode &amp; WebHID
          </h3>

          <label class="flex items-start justify-between gap-3 cursor-pointer">
            <div>
              <div class="text-xs font-semibold text-white">Backbone Chord Mode</div>
              <div class="mt-1 space-y-0.5 text-[11px] text-slate-400">
                <div><code class="text-cyan-300">Medium Home (0.2–0.85s)</code> → PS Button</div>
                <div><code class="text-cyan-300">Long Home (≥0.85s)</code> → Hold PS Button</div>
                <div><code class="text-cyan-300">Medium Capture (0.2–0.85s)</code> → Touchpad Click</div>
                <div><code class="text-cyan-300">Long Capture (≥0.85s)</code> → Share / Create</div>
                <div><code class="text-cyan-300">Options + Capture</code> → PS Home fallback · Short taps ignored</div>
              </div>
            </div>
            <input
              type="checkbox"
              bind:checked={draft.backboneChordMode}
              onchange={applyDraftLive}
              class="mt-1 h-4 w-4 accent-cyan-400"
            />
          </label>

          <label class="flex items-center justify-between gap-3 border-t border-white/10 pt-3 cursor-pointer">
            <div>
              <div class="text-xs font-semibold text-white">Nintendo A/B &amp; X/Y Swap</div>
              <div class="text-[11px] text-slate-400">Maps Switch face layout to PlayStation positions.</div>
            </div>
            <input
              type="checkbox"
              bind:checked={draft.nintendoSwap}
              onchange={applyDraftLive}
              class="h-4 w-4 accent-cyan-400"
            />
          </label>

          <!-- WebHID DualSense / DS4 -->
          <div class="border-t border-white/10 pt-3">
            {#if webhidSupported}
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div class="text-xs font-semibold text-white">Desktop Chrome WebHID</div>
                  <div class="text-[11px] text-slate-400">Direct DualSense / DS4 IMU, touchpad &amp; rumble.</div>
                </div>
                <button
                  type="button"
                  disabled={webhidConnecting}
                  onclick={handleConnectWebHID}
                  class="rounded-lg border border-cyan-400/40 bg-cyan-500/20 px-3 py-1.5 text-xs font-semibold text-cyan-200 hover:bg-cyan-500/30 disabled:opacity-50"
                >
                  {webhidConnecting ? 'Connecting...' : 'Connect DualSense / DS4 via WebHID'}
                </button>
              </div>
            {:else}
              <div class="text-xs font-semibold text-slate-300">WebHID Not Supported on This Browser</div>
              <p class="mt-0.5 text-[11px] text-slate-400">
                iOS Safari and non-Chromium browsers use native Gamepad API (Backbone One, MFi, DualSense Bluetooth).
              </p>
            {/if}
            {#if webhidMessage}
              <p class="mt-1.5 text-[11px] text-cyan-300">{webhidMessage}</p>
            {/if}
          </div>

          <!-- Vibration & Haptics -->
          <div class="space-y-2.5 border-t border-white/10 pt-3">
            <div class="flex items-center justify-between gap-2">
              <div>
                <div class="text-xs font-semibold text-white">Vibration &amp; PS5 Haptics</div>
                <div class="text-[11px] text-slate-400">
                  Converts PS5 audio haptics &amp; PS4 rumble for controllers and phones.
                </div>
              </div>
              <input
                type="checkbox"
                bind:checked={vibrationEnabled}
                onchange={applyVibrationLive}
                aria-label="Enable vibration"
                class="h-4 w-4 accent-cyan-400"
              />
            </div>

            <label class="flex flex-col gap-1 text-[11px]">
              <div class="flex justify-between text-slate-300">
                <span>Vibration Strength</span>
                <span class="font-mono text-cyan-300">{Math.round(vibrationIntensity * 100)}%</span>
              </div>
              <input
                type="range"
                min="0"
                max="1"
                step="0.05"
                disabled={!vibrationEnabled}
                bind:value={vibrationIntensity}
                oninput={applyVibrationLive}
                class="accent-cyan-400 disabled:opacity-40"
              />
            </label>

            <div class="flex flex-wrap items-center justify-between gap-2 pt-0.5">
              <label class="flex items-center gap-2 text-[11px] text-slate-300 cursor-pointer">
                <input
                  type="checkbox"
                  disabled={!vibrationEnabled}
                  bind:checked={deviceVibrateFallback}
                  onchange={applyVibrationLive}
                  class="h-3.5 w-3.5 accent-cyan-400 disabled:opacity-40"
                />
                <span>Phone vibrate fallback</span>
              </label>

              <button
                type="button"
                onclick={handleTestVibration}
                class="rounded-lg border border-cyan-400/40 bg-cyan-500/15 px-2.5 py-1 text-[11px] font-semibold text-cyan-200 hover:bg-cyan-500/25"
              >
                Test Vibration
              </button>
            </div>

            {#if vibrationStatus}
              <p class="text-[11px] text-cyan-300">{vibrationStatus}</p>
            {/if}
          </div>

          <!-- Touch Controls: on-screen pad, layout and feel -->
          <div class="space-y-3 border-t border-white/10 pt-3">
            <div>
              <div class="text-xs font-semibold text-white">Touch Controls</div>
              <div class="text-[11px] text-slate-400">
                The on-screen pad used when no physical controller is connected.
              </div>
            </div>

            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] text-slate-300">Profile</span>
              <div class="flex gap-1 rounded-lg bg-black/25 p-0.5">
                {#each PAD_PROFILES as profile}
                  <button
                    type="button"
                    onclick={() => (touchProfile = profile.value)}
                    class={segClass(touchProfile === profile.value)}
                  >
                    {profile.label}
                  </button>
                {/each}
              </div>
            </div>

            <label class="flex flex-col gap-1 text-[11px]">
              <div class="flex justify-between text-slate-300">
                <span>Control Size</span>
                <span class="font-mono text-cyan-300">{Math.round(touchScale * 100)}%</span>
              </div>
              <input
                type="range"
                min={TOUCH_PAD_SCALE.min}
                max={TOUCH_PAD_SCALE.max}
                step={TOUCH_PAD_SCALE.step}
                value={touchScale}
                oninput={(e) => setTouchScale(Number(e.currentTarget.value))}
                class="accent-cyan-400"
              />
            </label>

            <label class="flex flex-col gap-1 text-[11px]">
              <div class="flex justify-between text-slate-300">
                <span>Opacity</span>
                <span class="font-mono text-cyan-300">{Math.round(touchOpacity * 100)}%</span>
              </div>
              <input
                type="range"
                min={TOUCH_PAD_OPACITY.min}
                max={TOUCH_PAD_OPACITY.max}
                step={TOUCH_PAD_OPACITY.step}
                value={touchOpacity}
                oninput={(e) => setTouchOpacity(Number(e.currentTarget.value))}
                class="accent-cyan-400"
              />
            </label>

            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] text-slate-300">Handedness</span>
              <div class="flex gap-1 rounded-lg bg-black/25 p-0.5">
                {#each HANDEDNESS_OPTIONS as option}
                  <button
                    type="button"
                    onclick={() => setTouchPadPrefs({ handedness: option.value })}
                    class={segClass(touchPadPrefs.handedness === option.value)}
                  >
                    {option.label}
                  </button>
                {/each}
              </div>
            </div>

            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] text-slate-300">Stick base</span>
              <div class="flex gap-1 rounded-lg bg-black/25 p-0.5">
                {#each STICK_MODES as option}
                  <button
                    type="button"
                    onclick={() => setTouchPadPrefs({ stickMode: option.value })}
                    class={segClass(touchPadPrefs.stickMode === option.value)}
                  >
                    {option.label}
                  </button>
                {/each}
              </div>
            </div>

            <label class="flex flex-col gap-1 text-[11px]">
              <div class="flex justify-between text-slate-300">
                <span>Stick deadzone</span>
                <span class="font-mono text-cyan-300">{Math.round(touchPadPrefs.stickDeadzone * 100)}%</span>
              </div>
              <input
                type="range"
                min={TOUCH_PAD_DEADZONE.min}
                max={TOUCH_PAD_DEADZONE.max}
                step={TOUCH_PAD_DEADZONE.step}
                value={touchPadPrefs.stickDeadzone}
                oninput={(e) => setTouchPadPrefs({ stickDeadzone: Number(e.currentTarget.value) })}
                class="accent-cyan-400"
              />
            </label>

            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] text-slate-300">Stick response</span>
              <div class="flex gap-1 rounded-lg bg-black/25 p-0.5">
                {#each CURVES as curve}
                  <button
                    type="button"
                    onclick={() => setTouchPadPrefs({ stickCurve: curve.value })}
                    class={segClass(touchPadPrefs.stickCurve === curve.value)}
                  >
                    {curve.label}
                  </button>
                {/each}
              </div>
            </div>

            <label class="flex items-center justify-between gap-2 text-[11px] text-slate-300">
              <span>Slide up = more trigger pressure</span>
              <input
                type="checkbox"
                checked={touchPadPrefs.triggerInvert}
                onchange={(e) => setTouchPadPrefs({ triggerInvert: e.currentTarget.checked })}
                class="h-4 w-4 accent-cyan-400"
              />
            </label>

            <label class="flex flex-col gap-1 text-[11px]">
              <div class="flex justify-between text-slate-300">
                <span>Trigger start point</span>
                <span class="font-mono text-cyan-300">{Math.round(touchPadPrefs.triggerStart * 100)}%</span>
              </div>
              <input
                type="range"
                min={TOUCH_PAD_TRIGGER_START.min}
                max={TOUCH_PAD_TRIGGER_START.max}
                step={TOUCH_PAD_TRIGGER_START.step}
                value={touchPadPrefs.triggerStart}
                oninput={(e) => setTouchPadPrefs({ triggerStart: Number(e.currentTarget.value) })}
                class="accent-cyan-400"
              />
            </label>

            <div class="border-t border-white/10 pt-3">
              <div class="text-[11px] font-semibold text-slate-200">Portrait video position</div>
              <div class="text-[11px] text-slate-500">
                Moves the video band and the control deck below it, so it can clear the status bar.
              </div>
              <label class="mt-1.5 flex flex-col gap-1 text-[11px]">
                <div class="flex justify-between text-slate-300">
                  <span>Offset</span>
                  <span class="font-mono text-cyan-300">
                    {touchPadPrefs.videoOffset > 0 ? '+' : ''}{touchPadPrefs.videoOffset} px
                  </span>
                </div>
                <input
                  type="range"
                  min={TOUCH_PAD_VIDEO_OFFSET.min}
                  max={TOUCH_PAD_VIDEO_OFFSET.max}
                  step={TOUCH_PAD_VIDEO_OFFSET.step}
                  value={touchPadPrefs.videoOffset}
                  oninput={(e) => setTouchPadPrefs({ videoOffset: Number(e.currentTarget.value) })}
                  class="accent-cyan-400"
                />
              </label>
            </div>

            <div class="flex items-center justify-between gap-2 border-t border-white/10 pt-3">
              <div>
                <div class="text-[11px] font-semibold text-slate-200">Control layout</div>
                <div class="text-[11px] text-slate-500">
                  Opens the pad so the controls can be dragged into place
                </div>
              </div>
              <div class="flex gap-1">
                <button
                  type="button"
                  onclick={resetPadLayout}
                  class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-[11px] font-semibold text-slate-300 hover:bg-white/10"
                >
                  Reset
                </button>
                <button
                  type="button"
                  onclick={handleEditPadLayout}
                  class="rounded-lg border border-cyan-400/40 bg-cyan-500/20 px-2.5 py-1 text-[11px] font-semibold text-cyan-200 hover:bg-cyan-500/30"
                >
                  Edit layout
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>

      <!-- Interactive Per-Button Remapping -->
      <div class="mt-4 rounded-lg border border-white/10 bg-white/5 p-4">
        <div class="mb-2.5 flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 class="text-sm font-semibold text-white">
              Button remapping
            </h3>
            <p class="text-[11px] text-slate-400">
              Click any PlayStation target button below, then press the controller button you want mapped to it.
            </p>
          </div>
          <button
            type="button"
            onclick={resetButtonMap}
            class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-[11px] font-semibold text-slate-300 hover:bg-white/10"
          >
            Reset Defaults
          </button>
        </div>

        <div class="grid grid-cols-2 gap-1.5 sm:grid-cols-3 md:grid-cols-6">
          {#each CANONICAL_BUTTONS as btn}
            {@const isListening = listeningMask === btn.mask}
            {@const mappedSource = mappedSourceForMask(btn.mask)}
            <button
              type="button"
              onclick={() => (listeningMask = isListening ? null : btn.mask)}
              class="flex flex-col items-start justify-between rounded-lg border px-2.5 py-2 text-left transition {isListening
                ? 'border-amber-400 bg-amber-500/20 text-amber-100 animate-pulse'
                : mappedSource !== null
                  ? 'border-cyan-400/40 bg-cyan-500/15 text-cyan-100'
                  : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
            >
              <span class="text-[11px] font-semibold">{btn.label}</span>
              <span class="mt-0.5 font-mono text-[11px] text-slate-400">
                {isListening ? 'Press button...' : mappedSource ? `From: ${mappedSource}` : 'Default'}
              </span>
            </button>
          {/each}
        </div>
      </div>

      {#if !kbmFirst}
        <div class="mt-4">
          <KeyboardMouseSettings
            config={kbmConfig}
            presence={kbmPresence}
            {inputManager}
            onChange={onKbmConfigChange}
          />
        </div>
      {/if}

      {#if saveError}
        <div class="mt-3 rounded-xl border border-rose-500/40 bg-rose-500/15 px-3 py-2 text-xs text-rose-200">
          {saveError}
        </div>
      {/if}

      <!-- Footer -->
      <div class="mt-4 flex items-center justify-end gap-2 border-t border-white/10 pt-3">
        <button
          type="button"
          onclick={onClose}
          class="rounded-lg border border-white/15 bg-white/5 px-4 py-2 text-xs font-semibold text-slate-300 hover:bg-white/10"
        >
          Cancel
        </button>
        <button
          type="button"
          disabled={saving}
          onclick={handleSave}
          class="rounded-lg bg-cyan-500 px-5 py-2 text-xs font-bold text-slate-950 hover:bg-cyan-400 disabled:opacity-50"
        >
          {saving ? 'Saving...' : 'Save Profile'}
        </button>
      </div>
    </div>
  </div>
{/if}
