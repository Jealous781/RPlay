<script lang="ts">
  import { untrack } from 'svelte';
  import { apiClient } from './api/client';
  import type {
    ConsoleRecord,
    ControllerKind,
    ControllerProfile,
    HealthResponse,
    ManualConsoleRequest,
    SessionInfo,
    StreamSettings,
  } from './api/types';
  import type { ConnectedGamepadInfo } from './input/gamepad';
  import type { KbmConfig, KbmPresence } from './input/kbm';
  import { InputManager } from './input/manager';
  import ControllerModal from './ui/ControllerModal.svelte';
  import VirtualDualSense from './input/touch/VirtualDualSense.svelte';
  import { padEdit, touchPadPrefs } from './input/touch/padPrefs.svelte';
  import Dashboard from './ui/Dashboard.svelte';
  import PairingWizard from './ui/PairingWizard.svelte';
  import StreamView from './ui/StreamView.svelte';

  interface ActiveControllerInfo {
    id: string;
    name: string;
    kind: ControllerKind;
    webhid: boolean;
  }

  const SETTINGS_STORAGE_KEY = 'rplay_stream_settings_v1';
  // How often the dashboard refreshes console power state and active sessions.
  const LIVE_REFRESH_MS = 5_000;
  // How often it checks whether the server now serves a newer web app.
  const UPDATE_CHECK_MS = 60_000;

  function loadInitialSettings(): StreamSettings {
    if (typeof window !== 'undefined') {
      try {
        const raw = localStorage.getItem(SETTINGS_STORAGE_KEY);
        if (raw) {
          const parsed = JSON.parse(raw) as Partial<StreamSettings>;
          if (
            (parsed.resolution === 'auto' ||
              parsed.resolution === '360p' ||
              parsed.resolution === '540p' ||
              parsed.resolution === '720p' ||
              parsed.resolution === '1080p') &&
            (parsed.fps === 30 || parsed.fps === 60) &&
            typeof parsed.bitrate === 'number'
          ) {
            return {
              resolution: parsed.resolution,
              fps: parsed.fps,
              bitrate: parsed.bitrate,
              codec: parsed.codec === 'h265' ? 'h265' : 'h264',
              hdr: parsed.codec === 'h265' && Boolean(parsed.hdr),
              keyboard: Boolean(parsed.keyboard),
            };
          }
        }
      } catch {
        // Fallback to default settings
      }
    }
    return {
      resolution: '720p',
      fps: 60,
      bitrate: 0,
      codec: 'h264',
      hdr: false,
      keyboard: false,
    };
  }

  let frameSink: ((frame: Uint8Array) => void) | null = null;

  let health = $state<HealthResponse | null>(null);
  let consoles = $state<ConsoleRecord[]>([]);
  let sessions = $state<SessionInfo[]>([]);
  let profiles = $state<ControllerProfile[]>([]);
  let loading = $state(true);
  let discovering = $state(false);
  let errorMessage = $state<string | null>(null);

  // The web app build this page loaded with, and whether the server has moved on.
  let loadedBuild: string | null = null;
  let updateAvailable = $state(false);

  let streamSettings = $state<StreamSettings>(loadInitialSettings());
  let activeConsole = $state<ConsoleRecord | null>(null);

  let pairingOpen = $state(false);
  let pairingPrefill = $state<ConsoleRecord | null>(null);
  let controllerModalOpen = $state(false);

  let connectedGamepads = $state<ConnectedGamepadInfo[]>([]);
  // Pads that already received their saved profile. Re-applying on every
  // controller-list change would overwrite unsaved tuning in the modal.
  const profiledPads = new Set<string>();
  const padKey = (gp: ConnectedGamepadInfo): string => `${gp.index}:${gp.id}`;
  let activeController = $state<ActiveControllerInfo | null>(null);

  let kbmPresence = $state<KbmPresence>({ keyboard: false, mouse: false, pointerLock: false });

  const inputManager = new InputManager({
    onFrame: (frame) => {
      frameSink?.(frame);
    },
    onControllersChange: ({ gamepads, webhid, kbm }) => {
      kbmPresence = kbm;
      connectedGamepads = gamepads;
      const current = new Set(gamepads.map(padKey));
      for (const key of profiledPads) {
        if (!current.has(key)) profiledPads.delete(key);
      }
      applySavedProfiles(
        gamepads.filter((gp) => !profiledPads.has(padKey(gp))),
        profiles
      );

      if (webhid.length > 0) {
        const hid = webhid[0];
        activeController = {
          id: hid.key,
          name: hid.productName || 'DualSense / DualShock 4 (WebHID)',
          kind: hid.kind === 'switch_pro' ? 'nintendo' : 'sony',
          webhid: true,
        };
      } else if (gamepads.length > 0) {
        const gp = gamepads[0];
        activeController = {
          id: gp.id,
          name: gp.id,
          kind: gp.profile.kind,
          webhid: false,
        };
      } else {
        activeController = null;
      }
    },
  });

  kbmPresence = inputManager.getKbmPresence();
  // Keyboard & mouse bindings live on this device (localStorage), unlike
  // gamepad profiles: they depend on this keyboard's layout and this mouse.
  let kbmConfig = $state<KbmConfig>(inputManager.getKbmConfig());

  function handleKbmConfigChange(next: KbmConfig): void {
    inputManager.setKbmConfig($state.snapshot(next) as KbmConfig);
    kbmConfig = inputManager.getKbmConfig();
  }

  // Persist stream settings cleanly
  $effect(() => {
    if (typeof window !== 'undefined') {
      localStorage.setItem(SETTINGS_STORAGE_KEY, JSON.stringify(streamSettings));
    }
  });

  function applySavedProfiles(
    gamepads: ConnectedGamepadInfo[],
    savedProfiles: ControllerProfile[]
  ): void {
    for (const gp of gamepads) {
      const match =
        savedProfiles.find((p) => p.id === gp.id) ??
        savedProfiles.find((p) => p.kind === gp.profile.kind);
      profiledPads.add(padKey(gp));
      if (match) {
        inputManager.setProfile(gp.id, match);
      }
    }
  }

  async function loadAllData(): Promise<void> {
    loading = true;
    errorMessage = null;
    try {
      const [h, c, p, s] = await Promise.all([
        apiClient.getHealth(),
        apiClient.listConsoles(),
        apiClient.listProfiles(),
        apiClient.listSessions().catch(() => [] as SessionInfo[]),
      ]);
      health = h;
      consoles = c;
      profiles = p;
      sessions = s;
      noteServerBuild(h);
      applySavedProfiles(connectedGamepads, p);
    } catch (err) {
      errorMessage = err instanceof Error ? err.message : 'Failed to connect to RPlay server';
    } finally {
      loading = false;
    }
  }

  $effect(() => {
    untrack(() => {
      void inputManager.start();
      void loadAllData();
    });

    return () => {
      void inputManager.stop();
    };
  });

  // Keep console power state and active sessions current while the dashboard is
  // showing. The server only probes consoles while someone is asking.
  $effect(() => {
    if (activeConsole) return;

    const refresh = async (): Promise<void> => {
      if (document.visibilityState !== 'visible' || loading || discovering) return;
      try {
        const [c, s] = await Promise.all([apiClient.listConsoles(), apiClient.listSessions()]);
        consoles = c;
        sessions = s;
      } catch {
        // The next tick retries; a server that stays down shows on Refresh.
      }
    };

    void refresh(); // straight away when returning from a stream
    const timer = setInterval(() => void refresh(), LIVE_REFRESH_MS);
    return () => clearInterval(timer);
  });

  // An installed PWA can stay open for days. After a server upgrade its code is
  // older than the API it talks to, so offer a reload when the build changes.
  function noteServerBuild(h: HealthResponse): void {
    if (!h.build) return;
    if (loadedBuild === null) {
      loadedBuild = h.build;
    } else if (h.build !== loadedBuild) {
      updateAvailable = true;
    }
  }

  $effect(() => {
    const check = (): void => {
      if (document.visibilityState !== 'visible') return;
      apiClient
        .getHealth()
        .then(noteServerBuild)
        .catch(() => {});
    };
    const timer = setInterval(check, UPDATE_CHECK_MS);
    document.addEventListener('visibilitychange', check);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', check);
    };
  });

  async function handleDiscover(): Promise<void> {
    discovering = true;
    errorMessage = null;
    try {
      consoles = await apiClient.discoverConsoles();
    } catch (err) {
      errorMessage = err instanceof Error ? err.message : 'LAN discovery failed';
    } finally {
      discovering = false;
    }
  }

  async function handleAddManual(req: ManualConsoleRequest): Promise<void> {
    const created = await apiClient.addManualConsole(req);
    consoles = [...consoles.filter((c) => c.id !== created.id), created];
  }

  // Errors propagate so the dashboard reports the real outcome next to the button.
  async function handleWake(record: ConsoleRecord): Promise<void> {
    errorMessage = null;
    await apiClient.wakeConsole(record.id);
  }

  async function handleDelete(record: ConsoleRecord): Promise<void> {
    errorMessage = null;
    try {
      await apiClient.deleteConsole(record.id);
      consoles = consoles.filter((c) => c.id !== record.id);
    } catch (err) {
      errorMessage = err instanceof Error ? err.message : `Failed to delete ${record.name}`;
    }
  }

  function handleOpenPairing(prefill: ConsoleRecord | null = null): void {
    pairingPrefill = prefill;
    pairingOpen = true;
  }

  function handlePairingSuccess(record: ConsoleRecord): void {
    pairingOpen = false;
    pairingPrefill = null;
    const filtered = consoles.filter(
      (c) => c.id !== record.id && c.host !== record.host
    );
    consoles = [record, ...filtered];
  }

  async function handleSaveProfile(profile: ControllerProfile): Promise<void> {
    // Saves only this profile, so other controllers' profiles (from this or
    // another device) are kept.
    const savedList = await apiClient.saveProfile($state.snapshot(profile));
    profiles = savedList;
    inputManager.setProfile(profile.id, profile);
    applySavedProfiles(connectedGamepads, savedList);
  }
</script>

{#if activeConsole}
  <StreamView
    consoleRecord={activeConsole}
    settings={streamSettings}
    directUDP={health?.directUdp}
    stunServers={health?.stunServers}
    {inputManager}
    {activeController}
    {kbmPresence}
    {kbmConfig}
    overlayOpen={controllerModalOpen || pairingOpen}
    onSetFrameSink={(sink) => (frameSink = sink)}
    onExit={() => (activeConsole = null)}
    onOpenControllerModal={() => (controllerModalOpen = true)}
  />
{:else}
  <Dashboard
    {health}
    {consoles}
    {sessions}
    {profiles}
    {activeController}
    {loading}
    {discovering}
    {errorMessage}
    {updateAvailable}
    bind:streamSettings
    onRefresh={loadAllData}
    onDiscover={handleDiscover}
    onAddManual={handleAddManual}
    onOpenPairing={handleOpenPairing}
    onWake={handleWake}
    onDelete={handleDelete}
    onPlay={(c) => (activeConsole = c)}
    onOpenControllerModal={() => (controllerModalOpen = true)}
  />
{/if}

<PairingWizard
  open={pairingOpen}
  prefill={pairingPrefill}
  {consoles}
  {discovering}
  onDiscover={handleDiscover}
  onClose={() => {
    pairingOpen = false;
    pairingPrefill = null;
  }}
  onSuccess={handlePairingSuccess}
/>

<!-- Layout editing without a stream: a dark stage holding the real pad. -->
{#if padEdit.active && !activeConsole}
  <div
    class="fixed inset-0 z-40 bg-slate-950"
    style="--rplay-video-top: calc(var(--rplay-video-base) + {touchPadPrefs.videoOffset}px);"
  >
    <!-- Mirrors the stream's portrait video band so the preview matches. -->
    <div
      class="pointer-events-none absolute inset-x-0 hidden border-b border-white/10 bg-black portrait:block"
      style="top: var(--rplay-video-top); height: var(--rplay-video-height);"
    >
      <span
        class="absolute inset-x-0 bottom-2 text-center text-[10px] font-semibold uppercase tracking-[0.25em] text-slate-600"
      >
        Video
      </span>
    </div>
    <VirtualDualSense {inputManager} railsOpen={false} />
  </div>
{/if}

<ControllerModal
  open={controllerModalOpen}
  {profiles}
  {activeController}
  {connectedGamepads}
  {inputManager}
  {kbmPresence}
  {kbmConfig}
  onKbmConfigChange={handleKbmConfigChange}
  onClose={() => (controllerModalOpen = false)}
  onSaveProfile={handleSaveProfile}
/>
