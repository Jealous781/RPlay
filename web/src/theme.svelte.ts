export type ThemeMode = 'light' | 'dark' | 'system';

const STORAGE_KEY = 'rplay_theme';
const DARK_QUERY = '(prefers-color-scheme: dark)';
const THEME_COLORS = { light: '#f8fafc', dark: '#05070d' } as const;

function loadMode(): ThemeMode {
  try {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved === 'light' || saved === 'dark' || saved === 'system') return saved;
  } catch {
    // Storage unavailable; follow the system.
  }
  return 'system';
}

export const theme = $state<{ mode: ThemeMode }>({ mode: loadMode() });

function resolvedMode(): 'light' | 'dark' {
  if (theme.mode !== 'system') return theme.mode;
  return typeof window !== 'undefined' && window.matchMedia(DARK_QUERY).matches
    ? 'dark'
    : 'light';
}

function apply(): void {
  if (typeof document === 'undefined') return;

  const resolved = resolvedMode();
  const root = document.documentElement;
  root.classList.toggle('light', resolved === 'light');
  root.classList.toggle('dark', resolved === 'dark');
  root.style.colorScheme = resolved;
  document
    .querySelector('meta[name="theme-color"]')
    ?.setAttribute('content', THEME_COLORS[resolved]);
}

export function setThemeMode(mode: ThemeMode): void {
  theme.mode = mode;
  try {
    localStorage.setItem(STORAGE_KEY, mode);
  } catch {
    // Storage unavailable; the choice still applies for this session.
  }
  apply();
}

/** Applies the stored mode and follows the OS while "system" is selected. */
export function initTheme(): void {
  apply();
  if (typeof window === 'undefined') return;

  window.matchMedia(DARK_QUERY).addEventListener('change', () => {
    if (theme.mode === 'system') apply();
  });
}
