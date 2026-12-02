import type {
  ConsoleRecord,
  ControllerProfile,
  HealthResponse,
  ManualConsoleRequest,
  PSNAccount,
  PSNLoginURLResponse,
  RegisterRequest,
  SessionInfo,
} from './types';

interface ApiErrorPayload {
  error?: unknown;
  detail?: unknown;
  message?: unknown;
}

function extractErrorMessage(rawText: string, fallback: string): string {
  const trimmed = rawText.trim();
  if (!trimmed) {
    return fallback;
  }

  try {
    const parsed = JSON.parse(trimmed) as ApiErrorPayload;
    if (typeof parsed.error === 'string' && parsed.error.trim()) {
      return parsed.error.trim();
    }
    if (typeof parsed.detail === 'string' && parsed.detail.trim()) {
      return parsed.detail.trim();
    }
    if (typeof parsed.message === 'string' && parsed.message.trim()) {
      return parsed.message.trim();
    }
  } catch {
    // Non-JSON error response; fall back to raw body text.
  }

  return trimmed;
}

export class ApiClient {
  constructor(private readonly baseUrl = '') {}

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const headers = new Headers(init?.headers);
    if (init?.body !== undefined && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }

    const res = await fetch(`${this.baseUrl}${path}`, {
      ...init,
      headers,
    });

    if (!res.ok) {
      if (res.status === 401 && !this.baseUrl) {
        window.location.replace('/login');
      }
      const text = await res.text().catch(() => '');
      const fallback = `${res.status} ${res.statusText}`.trim() || `HTTP ${res.status}`;
      throw new Error(extractErrorMessage(text, fallback));
    }

    if (res.status === 204) {
      return undefined as T;
    }

    const bodyText = await res.text();
    if (!bodyText.trim()) {
      return undefined as T;
    }

    return JSON.parse(bodyText) as T;
  }

  getHealth(): Promise<HealthResponse> {
    return this.request<HealthResponse>('/api/health');
  }

  getPSNAccount(): Promise<PSNAccount> {
    return this.request<PSNAccount>('/api/psn/account');
  }

  clearPSNAccount(): Promise<void> {
    return this.request<void>('/api/psn/account', {
      method: 'DELETE',
    });
  }

  getPSNLoginURL(): Promise<PSNLoginURLResponse> {
    return this.request<PSNLoginURLResponse>('/api/psn/login-url');
  }

  exchangePSNRedirect(redirectUrl: string): Promise<PSNAccount> {
    return this.request<PSNAccount>('/api/psn/exchange', {
      method: 'POST',
      body: JSON.stringify({ redirectUrl }),
    });
  }

  lookupPSNUsername(username: string): Promise<PSNAccount> {
    return this.request<PSNAccount>('/api/psn/lookup', {
      method: 'POST',
      body: JSON.stringify({ username }),
    });
  }

  listConsoles(): Promise<ConsoleRecord[]> {
    return this.request<ConsoleRecord[]>('/api/consoles');
  }

  /** Scans the LAN and returns the updated console list. */
  discoverConsoles(): Promise<ConsoleRecord[]> {
    return this.request<ConsoleRecord[]>('/api/consoles/discover', {
      method: 'POST',
    });
  }

  addManualConsole(req: ManualConsoleRequest): Promise<ConsoleRecord> {
    return this.request<ConsoleRecord>('/api/consoles/manual', {
      method: 'POST',
      body: JSON.stringify(req),
    });
  }

  registerConsole(req: RegisterRequest): Promise<ConsoleRecord> {
    return this.request<ConsoleRecord>('/api/consoles/register', {
      method: 'POST',
      body: JSON.stringify(req),
    });
  }

  deleteConsole(id: string): Promise<void> {
    return this.request<void>(`/api/consoles/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  }

  wakeConsole(id: string): Promise<void> {
    return this.request<void>(`/api/consoles/${encodeURIComponent(id)}/wake`, {
      method: 'POST',
    });
  }

  listSessions(): Promise<SessionInfo[]> {
    return this.request<SessionInfo[]>('/api/sessions');
  }

  /** Saves one profile without touching others; returns the full list. */
  saveProfile(profile: ControllerProfile): Promise<ControllerProfile[]> {
    return this.request<ControllerProfile[]>(`/api/profiles/${encodeURIComponent(profile.id)}`, {
      method: 'PUT',
      body: JSON.stringify(profile),
    });
  }

  listProfiles(): Promise<ControllerProfile[]> {
    return this.request<ControllerProfile[]>('/api/profiles');
  }

  saveProfiles(profiles: ControllerProfile[]): Promise<ControllerProfile[]> {
    return this.request<ControllerProfile[]>('/api/profiles', {
      method: 'PUT',
      body: JSON.stringify(profiles),
    });
  }
}

export const apiClient = new ApiClient();
