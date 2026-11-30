export type NetworkVerdict = 'good' | 'fair' | 'poor';

export interface NetworkTestResult {
  rttMs: number;
  mbps: number;
  bytes: number;
  verdict: NetworkVerdict;
}

const SPEEDTEST_PATH = '/api/speedtest';
const DOWNLOAD_BUDGET_MS = 2_000;
const AUTO_PROBE_DOWNLOAD_BUDGET_MS = 750;
const DOWNLOAD_MAX_BYTES = 32 * 1024 * 1024;

export type AutoPickedResolution = '360p' | '540p' | '720p' | '1080p';

export interface AutoProbeResult {
  rttMs: number;
  mbps: number;
  initialBandwidthKbps: number;
  resolution: AutoPickedResolution;
}

export function median(values: number[]): number {
  if (!values.length) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/**
 * Grades the idle server ↔ device link against the selected stream bitrate,
 * so the verdict says whether this connection could carry the stream. A zero
 * target means "auto" and is compared against a 15 Mbps reference.
 */
export function networkVerdict(
  rttMs: number,
  mbps: number,
  targetKbps: number,
): NetworkVerdict {
  const targetMbps = targetKbps > 0 ? targetKbps / 1000 : 15;
  const enough = mbps >= targetMbps * 1.1;
  const workable = mbps >= targetMbps * 0.7;
  if (rttMs <= 60 && enough) return 'good';
  if (rttMs <= 120 && workable) return 'fair';
  return 'poor';
}

async function fetchNoStore(fetchImpl: typeof fetch, url: string): Promise<Response> {
  const res = await fetchImpl(url, { cache: 'no-store' });
  if (!res.ok) throw new Error(`Connection test failed: HTTP ${res.status}`);
  return res;
}

/** Median round trip of tiny requests, after the connection is warm. */
export async function measureLatency(
  fetchImpl: typeof fetch = fetch,
  count = 4,
): Promise<number> {
  const samples: number[] = [];
  for (let i = 0; i < count; i += 1) {
    const start = performance.now();
    const res = await fetchNoStore(fetchImpl, `${SPEEDTEST_PATH}?bytes=0&t=${Date.now()}-${i}`);
    await res.arrayBuffer();
    samples.push(performance.now() - start);
  }
  return Math.round(median(samples));
}

/** Downloads for at most budgetMs and reports the achieved throughput. */
export async function measureDownload(
  fetchImpl: typeof fetch = fetch,
  budgetMs = DOWNLOAD_BUDGET_MS,
): Promise<{ mbps: number; bytes: number }> {
  const res = await fetchNoStore(
    fetchImpl,
    `${SPEEDTEST_PATH}?bytes=${DOWNLOAD_MAX_BYTES}&t=${Date.now()}`,
  );
  const reader = res.body?.getReader();
  const started = performance.now();

  if (!reader) {
    const buffer = await res.arrayBuffer();
    const ms = Math.max(1, performance.now() - started);
    return { mbps: (buffer.byteLength * 8) / (ms / 1000) / 1e6, bytes: buffer.byteLength };
  }

  const deadline = started + budgetMs;
  let bytes = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    bytes += value.byteLength;
    if (performance.now() >= deadline) {
      await reader.cancel().catch(() => {});
      break;
    }
  }

  const ms = Math.max(1, performance.now() - started);
  return { mbps: (bytes * 8) / (ms / 1000) / 1e6, bytes };
}

export function pickResolutionForNetwork(rttMs: number, mbps: number): AutoPickedResolution {
  if (mbps >= 16 && rttMs <= 80) return '1080p';
  if (mbps >= 9 && rttMs <= 120) return '720p';
  if (mbps >= 4.5) return '540p';
  return '360p';
}

export async function runNetworkTest(
  targetKbps: number,
  fetchImpl: typeof fetch = fetch,
): Promise<NetworkTestResult> {
  // Establish the connection first so the latency samples do not measure a
  // cold TLS handshake.
  await fetchNoStore(fetchImpl, `${SPEEDTEST_PATH}?bytes=0&t=warm`);
  const rttMs = await measureLatency(fetchImpl);
  const { mbps, bytes } = await measureDownload(fetchImpl);
  const rounded = Math.round(mbps * 10) / 10;
  return { rttMs, mbps: rounded, bytes, verdict: networkVerdict(rttMs, rounded, targetKbps) };
}

/** Runs a fast pre-stream probe used when resolution is set to "auto". */
export async function measureAutoStartProbe(
  fetchImpl: typeof fetch = fetch,
): Promise<AutoProbeResult> {
  await fetchNoStore(fetchImpl, `${SPEEDTEST_PATH}?bytes=0&t=warm`);
  const rttMs = await measureLatency(fetchImpl, 3);
  const { mbps } = await measureDownload(fetchImpl, AUTO_PROBE_DOWNLOAD_BUDGET_MS);
  const rounded = Math.round(mbps * 10) / 10;
  return {
    rttMs,
    mbps: rounded,
    initialBandwidthKbps: Math.max(0, Math.round(mbps * 1000)),
    resolution: pickResolutionForNetwork(rttMs, rounded),
  };
}
