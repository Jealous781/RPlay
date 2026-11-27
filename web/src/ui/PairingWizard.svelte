<script lang="ts">
  import { untrack } from 'svelte';
  import { apiClient } from '../api/client';
  import type { ConsoleRecord, ConsoleType, PSNAccount } from '../api/types';
  import PSNLoginModal from './PSNLoginModal.svelte';

  interface Props {
    open: boolean;
    prefill: ConsoleRecord | null;
    consoles?: ConsoleRecord[];
    discovering?: boolean;
    onDiscover?: () => Promise<void>;
    onClose: () => void;
    onSuccess: (record: ConsoleRecord) => void;
  }

  let {
    open,
    prefill,
    consoles = [],
    discovering = false,
    onDiscover,
    onClose,
    onSuccess,
  }: Props = $props();

  let host = $state('');
  let consoleType = $state<ConsoleType>('PS5');
  let name = $state('');
  let psnAccountId = $state('');
  let linkedAccount = $state<PSNAccount | null>(null);
  let loadingAccount = $state(false);
  let pin = $state('');
  let numericAccountIdHelper = $state('');
  let helperError = $state<string | null>(null);
  let submitting = $state(false);
  let errorMessage = $state<string | null>(null);

  let psnModalOpen = $state(false);
  let psnModalTab = $state<'signin' | 'lookup'>('signin');
  let autoDiscoverTriggered = $state(false);
  let pinInputEl = $state<HTMLInputElement | null>(null);

  function selectConsole(c: ConsoleRecord): void {
    host = c.host;
    consoleType = c.type;
    name = c.name;
    if (c.psnAccountId && !psnAccountId) {
      psnAccountId = c.psnAccountId;
    }
  }

  async function loadSavedPSNAccount(): Promise<void> {
    loadingAccount = true;
    try {
      const saved = await apiClient.getPSNAccount();
      if (saved.psnAccountId) {
        linkedAccount = saved;
        if (!psnAccountId.trim()) {
          psnAccountId = saved.psnAccountId;
        }
      } else {
        linkedAccount = null;
      }
    } catch {
      // Non-fatal; user can still link via PlayStation Sign-In or lookup
    } finally {
      loadingAccount = false;
    }
  }

  $effect(() => {
    if (!open) {
      untrack(() => {
        autoDiscoverTriggered = false;
        psnModalOpen = false;
      });
      return;
    }

    untrack(() => {
      pin = '';
      errorMessage = null;
      helperError = null;
      numericAccountIdHelper = '';

      if (prefill) {
        host = prefill.host ?? '';
        consoleType = prefill.type ?? 'PS5';
        name = prefill.name ?? '';
        psnAccountId = prefill.psnAccountId ?? '';
      } else if (consoles.length > 0) {
        const preferred = consoles.find((c) => !c.registered) ?? consoles[0];
        host = preferred.host ?? '';
        consoleType = preferred.type ?? 'PS5';
        name = preferred.name ?? '';
        psnAccountId = preferred.psnAccountId ?? '';
      } else {
        host = '';
        consoleType = 'PS5';
        name = '';
        psnAccountId = '';
        if (onDiscover && !autoDiscoverTriggered) {
          autoDiscoverTriggered = true;
          void onDiscover();
        }
      }

      void loadSavedPSNAccount();
    });
  });

  // When auto-discovery finds consoles inside the open wizard, select the first unpaired console.
  $effect(() => {
    if (!open || prefill || host.trim() || consoles.length === 0) return;
    const preferred = consoles.find((c) => !c.registered) ?? consoles[0];
    untrack(() => selectConsole(preferred));
  });

  function isValidBase64EightBytes(value: string): boolean {
    const trimmed = value.trim();
    if (!trimmed) return false;
    try {
      const decoded = atob(trimmed);
      return decoded.length === 8;
    } catch {
      return false;
    }
  }

  function convertNumericAccountId(): void {
    helperError = null;
    const raw = numericAccountIdHelper.trim();
    if (!raw) {
      helperError = 'Enter a 64-bit decimal or 0x hex PSN Account ID.';
      return;
    }

    try {
      let idVal = BigInt(raw);
      if (idVal < 0n || idVal > 0xffffffffffffffffn) {
        helperError = 'Account ID must fit in an unsigned 64-bit integer.';
        return;
      }
      const bytes = new Uint8Array(8);
      for (let i = 0; i < 8; i++) {
        bytes[i] = Number(idVal & 0xffn);
        idVal >>= 8n;
      }
      let bin = '';
      for (const b of bytes) {
        bin += String.fromCharCode(b);
      }
      psnAccountId = btoa(bin);
      linkedAccount = {
        psnAccountId,
        numericId: BigInt(raw).toString(10),
        source: 'manual',
      };
    } catch {
      helperError = 'Invalid integer format. Use decimal digits or 0x... hex.';
    }
  }

  function openPSNModal(tab: 'signin' | 'lookup'): void {
    psnModalTab = tab;
    psnModalOpen = true;
  }

  function handlePSNResolved(acc: PSNAccount): void {
    linkedAccount = acc;
    psnAccountId = acc.psnAccountId;
    psnModalOpen = false;
    errorMessage = null;
    queueMicrotask(() => pinInputEl?.focus());
  }

  async function handleClearLinkedAccount(): Promise<void> {
    linkedAccount = null;
    psnAccountId = '';
    try {
      await apiClient.clearPSNAccount();
    } catch {
      // Clear local UI state even if request fails
    }
  }

  function handlePinInput(e: Event): void {
    const raw = (e.currentTarget as HTMLInputElement).value;
    pin = raw.replace(/\D/g, '').slice(0, 8);
  }

  function sourceLabel(source?: string): string {
    switch (source) {
      case 'oauth':
        return 'PlayStation Sign-In';
      case 'lookup':
        return 'PSN Username Lookup';
      case 'console':
        return 'Saved Console';
      default:
        return 'Saved Account';
    }
  }

  async function handleSubmit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    errorMessage = null;

    const cleanHost = host.trim();
    const cleanPsn = psnAccountId.trim();
    const cleanPin = pin.replace(/\D/g, '').trim();

    if (!cleanHost) {
      errorMessage = 'Select a discovered console or enter its IP address.';
      return;
    }
    if (!isValidBase64EightBytes(cleanPsn)) {
      errorMessage = 'Link your PlayStation account first using Sign in with PlayStation or Username Lookup.';
      return;
    }
    if (!/^\d{8}$/.test(cleanPin)) {
      errorMessage = 'Pairing PIN must be 8 digits from Remote Play Link Device settings.';
      return;
    }

    submitting = true;
    try {
      const record = await apiClient.registerConsole({
        host: cleanHost,
        type: consoleType,
        psnAccountId: cleanPsn,
        pin: cleanPin,
        name: name.trim() || undefined,
      });
      onSuccess(record);
    } catch (err) {
      errorMessage = err instanceof Error ? err.message : 'Console pairing failed';
    } finally {
      submitting = false;
    }
  }
</script>

{#if open}
  <div
    class="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4 backdrop-blur-sm"
    role="dialog"
    aria-modal="true"
    aria-labelledby="pairing-title"
  >
    <div class="scrollable-panel max-h-[90dvh] w-full max-w-lg overflow-y-auto rounded-2xl border border-white/15 bg-slate-900 p-5 shadow-2xl">
      <div class="flex items-start justify-between gap-3 border-b border-white/10 pb-3">
        <div>
          <h2 id="pairing-title" class="text-lg font-bold text-white">Pair PlayStation Console</h2>
          <p class="text-xs text-slate-400">
            Select your console, link your PlayStation account once, and enter the 8-digit PIN.
          </p>
        </div>
        <button
          type="button"
          onclick={onClose}
          aria-label="Close pairing dialog"
          class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-xs font-semibold text-slate-300 hover:bg-white/10"
        >
          Close
        </button>
      </div>

      <form onsubmit={handleSubmit} class="mt-4 flex flex-col gap-4">
        <!-- Step 1: Console Selection -->
        <div class="rounded-xl border border-white/10 bg-slate-950/60 p-3.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
              1. Console Target
            </span>
            {#if onDiscover}
              <button
                type="button"
                disabled={discovering}
                onclick={() => onDiscover?.()}
                class="inline-flex items-center gap-1.5 rounded-lg border border-cyan-400/30 bg-cyan-500/10 px-2.5 py-1 text-[11px] font-semibold text-cyan-200 hover:bg-cyan-500/20 disabled:opacity-50"
              >
                <svg
                  class="h-3 w-3 {discovering ? 'animate-spin' : ''}"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="2"
                  aria-hidden="true"
                >
                  <path d="M21 12a9 9 0 1 1-6.219-8.56" stroke-linecap="round" />
                </svg>
                {discovering ? 'Scanning...' : 'Scan LAN'}
              </button>
            {/if}
          </div>

          {#if consoles.length > 0}
            <div class="mt-2.5 flex flex-wrap gap-1.5">
              {#each consoles as c (c.id)}
                <button
                  type="button"
                  onclick={() => selectConsole(c)}
                  class="flex items-center gap-2 rounded-xl border px-2.5 py-1.5 text-left text-xs transition {host ===
                  c.host
                    ? 'border-cyan-400 bg-cyan-500/20 text-white'
                    : 'border-white/10 bg-white/5 text-slate-300 hover:bg-white/10'}"
                >
                  <span class="rounded bg-blue-500/20 px-1.5 py-0.5 text-[10px] font-bold text-blue-300">
                    {c.type}
                  </span>
                  <span class="font-medium">{c.name || c.host}</span>
                  <span class="font-mono text-[10px] text-slate-400">{c.host}</span>
                </button>
              {/each}
            </div>
          {/if}

          <div class="mt-3 grid gap-2.5 sm:grid-cols-[1fr_auto]">
            <label class="flex flex-col gap-1 text-xs">
              <span class="font-medium text-slate-300">Console IP / Host</span>
              <input
                type="text"
                bind:value={host}
                placeholder="192.168.1.50"
                required
                class="rounded-xl border border-white/15 bg-slate-900 px-3 py-2 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
              />
            </label>

            <div class="flex flex-col gap-1 text-xs">
              <span class="font-medium text-slate-300">Generation</span>
              <div class="grid grid-cols-2 gap-1.5 sm:w-32">
                <button
                  type="button"
                  onclick={() => (consoleType = 'PS5')}
                  class="rounded-xl border py-2 text-xs font-bold transition {consoleType === 'PS5'
                    ? 'border-cyan-400 bg-cyan-500/20 text-cyan-200'
                    : 'border-white/15 bg-slate-900 text-slate-400'}"
                >
                  PS5
                </button>
                <button
                  type="button"
                  onclick={() => (consoleType = 'PS4')}
                  class="rounded-xl border py-2 text-xs font-bold transition {consoleType === 'PS4'
                    ? 'border-cyan-400 bg-cyan-500/20 text-cyan-200'
                    : 'border-white/15 bg-slate-900 text-slate-400'}"
                >
                  PS4
                </button>
              </div>
            </div>
          </div>

          <label class="mt-2.5 flex flex-col gap-1 text-xs">
            <span class="font-medium text-slate-300">Nickname (optional)</span>
            <input
              type="text"
              bind:value={name}
              placeholder="Living Room {consoleType}"
              class="rounded-xl border border-white/15 bg-slate-900 px-3 py-2 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
            />
          </label>
        </div>

        <!-- Step 2: Automated PlayStation Account Linking -->
        <div class="rounded-xl border border-white/10 bg-slate-950/60 p-3.5">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
              2. PlayStation Account
            </span>
            {#if loadingAccount}
              <span class="text-[11px] text-slate-400">Checking saved ID...</span>
            {/if}
          </div>

          {#if isValidBase64EightBytes(psnAccountId)}
            <div class="mt-2.5 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-emerald-400/35 bg-emerald-500/10 px-3 py-2.5">
              <div>
                <div class="flex items-center gap-2 text-xs font-semibold text-emerald-200">
                  <span class="inline-flex h-4 w-4 items-center justify-center rounded-full bg-emerald-400/20 text-[10px]">
                    ✓
                  </span>
                  <span>
                    {linkedAccount?.onlineId
                      ? `Linked: ${linkedAccount.onlineId}`
                      : 'PlayStation Account Linked'}
                  </span>
                </div>
                <div class="mt-0.5 flex flex-wrap items-center gap-2 text-[11px] text-slate-400">
                  <span class="font-mono text-slate-300">{psnAccountId.trim()}</span>
                  <span>·</span>
                  <span>{sourceLabel(linkedAccount?.source)}</span>
                </div>
              </div>

              <div class="flex items-center gap-1.5">
                <button
                  type="button"
                  onclick={() => openPSNModal('signin')}
                  class="rounded-lg border border-white/15 bg-white/5 px-2.5 py-1 text-[11px] font-semibold text-slate-200 hover:bg-white/10"
                >
                  Switch
                </button>
                <button
                  type="button"
                  onclick={handleClearLinkedAccount}
                  class="rounded-lg border border-white/10 bg-white/5 px-2 py-1 text-[11px] text-slate-400 hover:text-rose-200"
                  title="Forget saved PSN Account ID"
                >
                  Clear
                </button>
              </div>
            </div>
          {:else}
            <p class="mt-1 text-xs text-slate-400">
              Sign in with PlayStation (supports 2FA &amp; private profiles) or look up a public PSN username:
            </p>
            <div class="mt-2.5 grid gap-2 sm:grid-cols-2">
              <button
                type="button"
                onclick={() => openPSNModal('signin')}
                class="rounded-xl bg-gradient-to-r from-blue-600 to-cyan-500 px-3.5 py-2.5 text-xs font-bold text-white shadow-lg shadow-blue-500/20 transition hover:brightness-110"
              >
                Sign in with PlayStation
              </button>
              <button
                type="button"
                onclick={() => openPSNModal('lookup')}
                class="rounded-xl border border-cyan-400/35 bg-cyan-500/15 px-3.5 py-2.5 text-xs font-semibold text-cyan-200 transition hover:bg-cyan-500/25"
              >
                Lookup by PSN Username
              </button>
            </div>
          {/if}

          <details class="mt-2.5 rounded-xl border border-white/10 bg-slate-900/70 px-3 py-2 text-xs text-slate-300">
            <summary class="cursor-pointer text-[11px] font-medium text-slate-400 hover:text-slate-200">
              Or enter Base64 / numeric PSN Account ID manually
            </summary>
            <div class="mt-2.5 space-y-2">
              <label class="flex flex-col gap-1 text-xs">
                <span class="text-[11px] font-medium text-slate-300">Base64 PSN Account ID (8 bytes)</span>
                <input
                  type="text"
                  bind:value={psnAccountId}
                  placeholder="e.g. AAAAAAAAAAA="
                  class="rounded-lg border border-white/15 bg-slate-950 px-2.5 py-1.5 font-mono text-xs text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
                />
              </label>
              <div class="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  bind:value={numericAccountIdHelper}
                  placeholder="Decimal or 0x hex ID"
                  class="min-w-0 flex-1 rounded-lg border border-white/15 bg-slate-950 px-2.5 py-1.5 font-mono text-xs text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
                />
                <button
                  type="button"
                  onclick={convertNumericAccountId}
                  class="rounded-lg border border-cyan-400/40 bg-cyan-500/15 px-2.5 py-1.5 text-[11px] font-semibold text-cyan-200 hover:bg-cyan-500/25"
                >
                  Encode Base64
                </button>
              </div>
              {#if helperError}
                <p class="text-[11px] text-rose-300">{helperError}</p>
              {/if}
            </div>
          </details>
        </div>

        <!-- Step 3: 8-Digit Console PIN -->
        <div class="rounded-xl border border-white/10 bg-slate-950/60 p-3.5">
          <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
            3. Enter 8-Digit Console PIN
          </span>
          <p class="mt-1 text-[11px] text-slate-400">
            {#if consoleType === 'PS5'}
              On your PS5: <strong class="text-slate-200">Settings → System → Remote Play → Link Device</strong>
            {:else}
              On your PS4: <strong class="text-slate-200">Settings → Remote Play Connection Settings → Add Device</strong>
            {/if}
          </p>

          <input
            bind:this={pinInputEl}
            type="text"
            inputmode="numeric"
            maxlength={12}
            value={pin}
            oninput={handlePinInput}
            placeholder="00000000"
            aria-label="8-Digit Pairing PIN"
            required
            class="mt-2.5 w-full rounded-xl border border-white/15 bg-slate-900 px-3 py-2.5 text-center font-mono text-xl tracking-[0.35em] text-white placeholder-slate-600 focus:border-cyan-400 focus:outline-none"
          />
        </div>

        {#if errorMessage}
          <div class="rounded-xl border border-rose-500/40 bg-rose-500/15 px-3 py-2 text-xs text-rose-200">
            {errorMessage}
          </div>
        {/if}

        <div class="mt-1 flex items-center justify-end gap-2">
          <button
            type="button"
            onclick={onClose}
            class="rounded-xl border border-white/15 bg-white/5 px-4 py-2 text-xs font-semibold text-slate-300 hover:bg-white/10"
          >
            Cancel
          </button>
          <button
            type="submit"
            disabled={submitting}
            class="rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-5 py-2 text-xs font-bold text-white shadow-lg shadow-cyan-500/20 hover:brightness-110 disabled:opacity-50"
          >
            {submitting ? 'Pairing...' : 'Pair Console'}
          </button>
        </div>
      </form>
    </div>
  </div>
{/if}

<PSNLoginModal
  open={psnModalOpen}
  initialTab={psnModalTab}
  onClose={() => (psnModalOpen = false)}
  onResolved={handlePSNResolved}
/>
