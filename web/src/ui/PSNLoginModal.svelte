<script lang="ts">
  import { untrack } from 'svelte';
  import { apiClient } from '../api/client';
  import type { PSNAccount } from '../api/types';

  interface Props {
    open: boolean;
    initialTab?: 'signin' | 'lookup';
    onClose: () => void;
    onResolved: (account: PSNAccount) => void;
  }

  let { open, initialTab = 'signin', onClose, onResolved }: Props = $props();

  let activeTab = $state<'signin' | 'lookup'>('signin');
  let loginUrl = $state('');
  let redirectPrefix = $state('https://remoteplay.dl.playstation.net/remoteplay/redirect');
  let loadingLoginUrl = $state(false);
  let waitingForReturn = $state(false);
  let copiedLoginUrl = $state(false);

  let redirectUrl = $state('');
  let exchanging = $state(false);
  let exchangeError = $state<string | null>(null);

  let username = $state('');
  let lookingUp = $state(false);
  let lookupError = $state<string | null>(null);

  let redirectInputEl = $state<HTMLInputElement | null>(null);
  let usernameInputEl = $state<HTMLInputElement | null>(null);

  $effect(() => {
    if (!open) return;

    untrack(() => {
      activeTab = initialTab;
      redirectUrl = '';
      username = '';
      exchangeError = null;
      lookupError = null;
      waitingForReturn = false;
      copiedLoginUrl = false;
      void fetchLoginUrl();

      if (initialTab === 'lookup') {
        queueMicrotask(() => usernameInputEl?.focus());
      }
    });
  });

  // Highlight and focus the redirect box as soon as the user returns from Sony's login tab.
  $effect(() => {
    if (!open || !waitingForReturn || activeTab !== 'signin' || typeof window === 'undefined') {
      return;
    }

    const handleReturn = () => {
      if (typeof document !== 'undefined' && document.hidden) return;
      queueMicrotask(() => redirectInputEl?.focus());
    };

    window.addEventListener('focus', handleReturn);
    document.addEventListener('visibilitychange', handleReturn);
    return () => {
      window.removeEventListener('focus', handleReturn);
      document.removeEventListener('visibilitychange', handleReturn);
    };
  });

  async function fetchLoginUrl(): Promise<void> {
    if (loginUrl) return;
    loadingLoginUrl = true;
    try {
      const resp = await apiClient.getPSNLoginURL();
      loginUrl = resp.loginUrl;
      if (resp.redirectPrefix) {
        redirectPrefix = resp.redirectPrefix;
      }
    } catch (err) {
      exchangeError = err instanceof Error ? err.message : 'Failed to load PlayStation login URL';
    } finally {
      loadingLoginUrl = false;
    }
  }

  function handleOpenSonyLogin(): void {
    exchangeError = null;
    if (!loginUrl) {
      void fetchLoginUrl();
      return;
    }
    waitingForReturn = true;
    window.open(loginUrl, '_blank', 'noopener,noreferrer');
  }

  async function handleCopyLoginUrl(): Promise<void> {
    if (!loginUrl || typeof navigator === 'undefined' || !navigator.clipboard) return;
    try {
      await navigator.clipboard.writeText(loginUrl);
      copiedLoginUrl = true;
      setTimeout(() => {
        copiedLoginUrl = false;
      }, 2000);
    } catch {
      exchangeError = 'Clipboard copy blocked by browser — tap Open PlayStation Sign-In directly.';
    }
  }

  function looksLikeCompleteRedirect(value: string): boolean {
    const trimmed = value.trim();
    if (!trimmed) return false;
    const hasAuthCode = /(?:^|[?&])code=[^&\s]{4,}/i.test(trimmed);
    if (!hasAuthCode) return false;
    return (
      trimmed.startsWith(redirectPrefix) ||
      trimmed.includes('remoteplay.dl.playstation.net') ||
      trimmed.includes('redirect?')
    );
  }

  async function submitExchange(rawValue = redirectUrl): Promise<void> {
    const value = rawValue.trim();
    if (!value) {
      exchangeError = 'Paste the PlayStation redirect URL after signing in.';
      return;
    }
    if (exchanging) return;

    exchangeError = null;
    exchanging = true;
    try {
      const account = await apiClient.exchangePSNRedirect(value);
      waitingForReturn = false;
      onResolved(account);
    } catch (err) {
      exchangeError = err instanceof Error ? err.message : 'Failed to exchange PlayStation redirect';
    } finally {
      exchanging = false;
    }
  }

  function handleRedirectInput(e: Event): void {
    const value = (e.currentTarget as HTMLInputElement).value;
    redirectUrl = value;
    exchangeError = null;
    if (looksLikeCompleteRedirect(value)) {
      void submitExchange(value);
    }
  }

  async function handlePasteAndLink(): Promise<void> {
    exchangeError = null;
    if (typeof navigator === 'undefined' || !navigator.clipboard?.readText) {
      redirectInputEl?.focus();
      exchangeError = 'Tap the URL field below and choose Paste — it will link automatically.';
      return;
    }

    try {
      const clip = (await navigator.clipboard.readText()).trim();
      if (!clip) {
        redirectInputEl?.focus();
        exchangeError = 'Clipboard is empty — copy the address bar URL from PlayStation first.';
        return;
      }
      redirectUrl = clip;
      await submitExchange(clip);
    } catch {
      redirectInputEl?.focus();
      exchangeError = 'Clipboard permission denied — tap inside the field below and tap Paste.';
    }
  }

  async function handleLookupSubmit(e: SubmitEvent): Promise<void> {
    e.preventDefault();
    lookupError = null;
    const clean = username.trim();
    if (!clean) {
      lookupError = 'Enter your PSN Online ID (gamer tag).';
      return;
    }

    lookingUp = true;
    try {
      const account = await apiClient.lookupPSNUsername(clean);
      onResolved(account);
    } catch (err) {
      lookupError = err instanceof Error ? err.message : 'PSN username lookup failed';
    } finally {
      lookingUp = false;
    }
  }
</script>

{#if open}
  <div
    class="fixed inset-0 z-[60] flex items-center justify-center bg-black/80 p-4 backdrop-blur-md"
    role="dialog"
    aria-modal="true"
    aria-labelledby="psn-login-title"
  >
    <div class="scrollable-panel max-h-[90dvh] w-full max-w-md overflow-y-auto rounded-2xl border border-blue-400/25 bg-slate-900 p-5 shadow-2xl">
      <!-- Header -->
      <div class="flex items-start justify-between gap-3 border-b border-white/10 pb-3">
        <div class="flex items-center gap-2.5">
          <div class="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-gradient-to-br from-blue-500 to-cyan-500 text-white shadow-md shadow-blue-500/30">
            <svg class="h-5 w-5" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
              <path d="M10.5 3.5v13.2l2.8 1V8.6c1.5.5 2.2 1.4 2.2 3 0 1.9-.9 2.7-2.2 2.4v2.6c2.6.8 5-.5 5-4.3 0-3.3-1.9-5.3-5.2-6.4L10.5 3.5zm-1.6 9.6-4.7 1.7c-1.3.5-2 1.2-2 2.1 0 1.2 1.2 2 3.1 1.4l3.6-1.2v-1.8l-2.3.8c-.7.2-1.2 0-1.2-.4s.4-.7 1.1-1l2.4-.9v-.7zm12.8 1.5c-1.3-.4-2.8-.4-4.2.1l-1.9.7v1.8l2.2-.8c.8-.3 1.5-.2 1.8.1.3.4 0 .9-.9 1.2l-3.1 1.1v1.8l4.3-1.5c1.8-.6 2.8-1.5 2.8-2.6 0-.9-.4-1.5-1-1.9z" />
            </svg>
          </div>
          <div>
            <h2 id="psn-login-title" class="text-base font-bold text-white">Link PlayStation Account</h2>
            <p class="text-[11px] text-slate-400">Automatically retrieves your 8-byte PSN Account ID</p>
          </div>
        </div>
        <button
          type="button"
          onclick={onClose}
          aria-label="Close PlayStation sign-in dialog"
          class="rounded-lg border border-white/10 bg-white/5 px-2.5 py-1 text-xs font-semibold text-slate-300 hover:bg-white/10"
        >
          Close
        </button>
      </div>

      <!-- Mode Switcher -->
      <div class="mt-3.5 grid grid-cols-2 gap-1.5 rounded-xl border border-white/10 bg-slate-950/70 p-1">
        <button
          type="button"
          onclick={() => (activeTab = 'signin')}
          class="rounded-lg py-2 text-xs font-semibold transition {activeTab === 'signin'
            ? 'bg-gradient-to-r from-blue-600 to-cyan-500 text-white shadow-sm'
            : 'text-slate-400 hover:text-slate-200'}"
        >
          PlayStation Sign-In
        </button>
        <button
          type="button"
          onclick={() => {
            activeTab = 'lookup';
            queueMicrotask(() => usernameInputEl?.focus());
          }}
          class="rounded-lg py-2 text-xs font-semibold transition {activeTab === 'lookup'
            ? 'bg-gradient-to-r from-blue-600 to-cyan-500 text-white shadow-sm'
            : 'text-slate-400 hover:text-slate-200'}"
        >
          PSN Username Lookup
        </button>
      </div>

      {#if activeTab === 'signin'}
        <div class="mt-4 flex flex-col gap-3.5">
          <!-- Step 1: Open Sony Login -->
          <div class="rounded-xl border border-white/10 bg-slate-950/70 p-3.5">
            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
                1. Sign in with Sony
              </span>
              <span class="text-[10px] text-slate-500">Official OAuth · Supports 2FA</span>
            </div>
            <p class="mt-1 text-xs leading-relaxed text-slate-300">
              Sony opens in a new tab. Sign in and finish 2FA until you land on a blank page that says
              <code class="rounded bg-white/10 px-1 py-0.5 text-cyan-200">redirect</code>, then copy that page's URL.
            </p>

            <div class="mt-3 flex flex-wrap gap-2">
              <button
                type="button"
                disabled={loadingLoginUrl || !loginUrl}
                onclick={handleOpenSonyLogin}
                class="flex-1 rounded-xl bg-gradient-to-r from-blue-600 to-cyan-500 px-4 py-2.5 text-xs font-bold text-white shadow-lg shadow-blue-500/25 transition hover:brightness-110 disabled:opacity-50"
              >
                {loadingLoginUrl ? 'Preparing Sign-In...' : 'Open PlayStation Sign-In ↗'}
              </button>
              <button
                type="button"
                disabled={!loginUrl}
                onclick={handleCopyLoginUrl}
                class="rounded-xl border border-white/15 bg-white/5 px-3 py-2.5 text-xs font-medium text-slate-300 hover:bg-white/10 disabled:opacity-50"
                title="Copy login URL for another browser or device"
              >
                {copiedLoginUrl ? 'Copied' : 'Copy URL'}
              </button>
            </div>
          </div>

          <!-- Step 2: Paste & Auto-Exchange -->
          <form
            onsubmit={(e) => {
              e.preventDefault();
              void submitExchange();
            }}
            class="rounded-xl border p-3.5 transition {waitingForReturn
              ? 'border-cyan-400/60 bg-cyan-950/25 shadow-[0_0_20px_rgba(34,211,238,0.12)]'
              : 'border-white/10 bg-slate-950/70'}"
          >
            <div class="flex items-center justify-between gap-2">
              <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
                2. Paste Redirect URL
              </span>
              {#if exchanging}
                <span class="text-[11px] font-semibold text-cyan-300 animate-pulse">Linking...</span>
              {/if}
            </div>

            <button
              type="button"
              disabled={exchanging}
              onclick={handlePasteAndLink}
              class="mt-2.5 w-full rounded-xl border border-cyan-400/45 bg-cyan-500/15 px-4 py-2 text-xs font-bold text-cyan-200 transition hover:bg-cyan-500/25 disabled:opacity-50"
            >
              {exchanging ? 'Retrieving PSN Account ID...' : 'Paste & Link Automatically'}
            </button>

            <div class="mt-2.5 flex gap-2">
              <input
                bind:this={redirectInputEl}
                type="text"
                value={redirectUrl}
                oninput={handleRedirectInput}
                placeholder="Or paste redirect URL here (auto-links)"
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                class="min-w-0 flex-1 rounded-xl border border-white/15 bg-slate-900 px-3 py-2 font-mono text-xs text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
              />
              <button
                type="submit"
                disabled={exchanging || !redirectUrl.trim()}
                class="rounded-xl bg-white/10 px-3.5 py-2 text-xs font-semibold text-white hover:bg-white/20 disabled:opacity-40"
              >
                Link
              </button>
            </div>
          </form>

          {#if exchangeError}
            <div class="rounded-xl border border-rose-500/40 bg-rose-500/15 px-3 py-2 text-xs text-rose-200">
              {exchangeError}
            </div>
          {/if}

          <p class="text-[11px] leading-relaxed text-slate-500">
            RPlay exchanges the short-lived code once with Sony to read your numeric Account ID and immediately discards the token—your PSN password and OAuth tokens are never stored.
          </p>
        </div>
      {:else}
        <form onsubmit={handleLookupSubmit} class="mt-4 flex flex-col gap-3.5">
          <div class="rounded-xl border border-white/10 bg-slate-950/70 p-3.5">
            <span class="text-[11px] font-bold uppercase tracking-wider text-cyan-300">
              No-Login Public Lookup
            </span>
            <p class="mt-1 text-xs leading-relaxed text-slate-300">
              Enter your PSN Online ID (gamer tag). Works instantly without signing in if your PlayStation privacy settings allow search discovery.
            </p>

            <label class="mt-3 flex flex-col gap-1 text-xs">
              <span class="font-medium text-slate-300">PSN Online ID (Username)</span>
              <input
                bind:this={usernameInputEl}
                type="text"
                bind:value={username}
                placeholder="e.g. GamerTag123"
                autocomplete="username"
                autocapitalize="off"
                spellcheck={false}
                required
                class="rounded-xl border border-white/15 bg-slate-900 px-3 py-2.5 text-sm text-white placeholder-slate-500 focus:border-cyan-400 focus:outline-none"
              />
            </label>

            <button
              type="submit"
              disabled={lookingUp || !username.trim()}
              class="mt-3 w-full rounded-xl bg-gradient-to-r from-cyan-500 to-blue-600 px-4 py-2.5 text-xs font-bold text-white shadow-lg shadow-cyan-500/20 transition hover:brightness-110 disabled:opacity-50"
            >
              {lookingUp ? 'Looking up PSN Account ID...' : 'Find My PSN Account'}
            </button>
          </div>

          {#if lookupError}
            <div class="flex flex-col gap-2 rounded-xl border border-rose-500/40 bg-rose-500/15 px-3 py-2.5 text-xs text-rose-200">
              <p>{lookupError}</p>
              <button
                type="button"
                onclick={() => {
                  lookupError = null;
                  activeTab = 'signin';
                }}
                class="self-start rounded-lg border border-cyan-400/40 bg-cyan-500/15 px-2.5 py-1 text-[11px] font-semibold text-cyan-200 hover:bg-cyan-500/25"
              >
                Use PlayStation Sign-In instead →
              </button>
            </div>
          {/if}
        </form>
      {/if}
    </div>
  </div>
{/if}
