<script lang="ts">
  import { untrack } from 'svelte';
  import { apiClient } from './api/client';
  import type {
    ConsoleRecord,
    ControllerKind,
    ControllerProfile,
    DiscoveredConsole,
    HealthResponse,
    ManualConsoleRequest,
    StreamSettings,
  } from './api/types';
  import type { ConnectedGamepadInfo } from './input/gamepad';
  import { InputManager } from './input/manager';
  import ControllerModal from './ui/ControllerModal.svelte';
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

  function loadInitialSettings(): StreamSettings {
    if (typeof window !== 'undefined') {
      try {
        const raw = localStorage.getItem(SETTINGS_STORAGE_KEY);
        if (raw) {
          const parsed = JSON.parse(raw) as Partial<StreamSettings>;
          if (
            (parsed.resolution === '540p' ||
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
    };
  }

  let frameSink: ((frame: Uint8Array) => void) | null = null;

  let health = $state<HealthResponse | null>(null);
  let consoles = $state<ConsoleRecord[]>([]);
  let profiles = $state<ControllerProfile[]>([]);
  let loading = $state(true);
  let discovering = $state(false);
  let errorMessage = $state<string | null>(null);

  let streamSettings = $state<StreamSettings>(loadInitialSettings());
  let activeConsole = $state<ConsoleRecord | null>(null);

  let pairingOpen = $state(false);
  let pairingPrefill = $state<ConsoleRecord | null>(null);
  let controllerModalOpen = $state(false);

  let connectedGamepads = $state<ConnectedGamepadInfo[]>([]);
  let activeController = $state<ActiveControllerInfo | null>(null);

  const inputManager = new InputManager({
    onFrame: (frame) => {
      frameSink?.(frame);
    },
    onControllersChange: ({ gamepads, webhid }) => {
      connectedGamepads = gamepads;
      applySavedProfiles(gamepads, profiles);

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
      if (match) {
        inputManager.setProfile(gp.id, match);
      }
    }
  }

  async function loadAllData(): Promise<void> {
    loading = true;
    errorMessage = null;
    try {
      const [h, c, p] = await Promise.all([
        apiClient.getHealth(),
        apiClient.listConsoles(),
        apiClient.listProfiles(),
      ]);
      health = h;
      consoles = c;
      profiles = p;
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

  function mergeDiscovered(
    existing: ConsoleRecord[],
    discovered: Array<DiscoveredConsole | ConsoleRecord>
  ): ConsoleRecord[] {
    const byKey = new Map<string, ConsoleRecord>();
    for (const item of existing) {
      byKey.set(item.hostId || item.host || item.id, item);
    }
    for (const d of discovered) {
      const key = d.hostId || d.host;
      const prev = byKey.get(key);
      if (prev) {
        byKey.set(key, {
          ...prev,
          name: d.name || prev.name,
          host: d.host || prev.host,
          status: d.status,
          systemVersion: d.systemVersion ?? prev.systemVersion,
        });
      } else {
        const record: ConsoleRecord = {
          id: ('id' in d && d.id) || d.hostId || d.host,
          name: d.name,
          host: d.host,
          type: d.type,
          hostId: d.hostId,
          systemVersion: d.systemVersion,
          status: d.status,
          registered: 'registered' in d ? Boolean(d.registered) : false,
        };
        byKey.set(key, record);
      }
    }
    return Array.from(byKey.values());
  }

  async function handleDiscover(): Promise<void> {
    discovering = true;
    errorMessage = null;
    try {
      const discovered = await apiClient.discoverConsoles();
      const updatedList = await apiClient.listConsoles();
      consoles = mergeDiscovered(updatedList, discovered);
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

  async function handleWake(record: ConsoleRecord): Promise<void> {
    errorMessage = null;
    try {
      await apiClient.wakeConsole(record.id);
    } catch (err) {
      errorMessage = err instanceof Error ? err.message : `Failed to wake ${record.name}`;
    }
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
    const merged = [
      ...profiles.filter((p) => p.id !== profile.id && p.kind !== profile.kind),
      profile,
    ];
    const savedList = await apiClient.saveProfiles(merged);
    profiles = savedList;
    inputManager.setProfile(profile.id, profile);
    applySavedProfiles(connectedGamepads, savedList);
  }
</script>

{#if activeConsole}
  <StreamView
    consoleRecord={activeConsole}
    settings={streamSettings}
    {inputManager}
    {activeController}
    onSetFrameSink={(sink) => (frameSink = sink)}
    onExit={() => (activeConsole = null)}
    onOpenControllerModal={() => (controllerModalOpen = true)}
  />
{:else}
  <Dashboard
    {health}
    {consoles}
    {profiles}
    {activeController}
    {loading}
    {discovering}
    {errorMessage}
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

<ControllerModal
  open={controllerModalOpen}
  {profiles}
  {activeController}
  {connectedGamepads}
  {inputManager}
  onClose={() => (controllerModalOpen = false)}
  onSaveProfile={handleSaveProfile}
/>
