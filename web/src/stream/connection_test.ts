import type { ConsoleStreamStats, StreamStats } from '../api/types';

export type ConnectionVerdict = 'good' | 'fair' | 'poor' | 'unknown';
export type ConnectionBottleneck = 'console' | 'network' | 'balanced' | 'unknown';

/** One snapshot of both legs, taken while a connection test runs. */
export interface ConnectionSample {
  atMs: number;
  client: StreamStats;
  console: ConsoleStreamStats | null;
}

export interface ConnectionLegStats {
  rttMs: number;
  bitrateKbps: number;
  packetLossPct: number;
}

export interface ConnectionClientStats extends ConnectionLegStats {
  jitterMs: number;
}

export interface ConnectionTestReport {
  verdict: ConnectionVerdict;
  clientVerdict: ConnectionVerdict;
  consoleVerdict: ConnectionVerdict | null;
  bottleneck: ConnectionBottleneck;
  /** Console → server leg. Null when the engine has no console statistics. */
  console: ConnectionLegStats | null;
  /** Server → this device leg. */
  client: ConnectionClientStats;
  /** Video frames lost during the test window (cumulative counters). */
  framesLost: number;
  framesRecovered: number;
  samples: number;
  durationSec: number;
}

function average(values: number[]): number {
  if (!values.length) return 0;
  return values.reduce((sum, value) => sum + value, 0) / values.length;
}

function round1(value: number): number {
  return Math.round(value * 10) / 10;
}

/**
 * Grades one leg. Latency and loss are graded separately and the worse of the
 * two wins, so a fast but lossy link never reads as "good".
 */
function legVerdict(
  rttMs: number,
  lossPct: number,
  goodRttMs: number,
  fairRttMs: number,
): ConnectionVerdict {
  if (rttMs > fairRttMs || lossPct > 3) return 'poor';
  if (rttMs > goodRttMs || lossPct > 1) return 'fair';
  return 'good';
}

function worstVerdict(verdicts: Array<ConnectionVerdict | null>): ConnectionVerdict {
  const present = verdicts.filter((verdict): verdict is ConnectionVerdict => verdict !== null);
  if (present.includes('poor')) return 'poor';
  if (present.includes('fair')) return 'fair';
  if (present.includes('good')) return 'good';
  return 'unknown';
}

function pickBottleneck(
  client: ConnectionClientStats,
  console: ConnectionLegStats | null,
): ConnectionBottleneck {
  if (!console) return 'unknown';

  const consoleLagging =
    (console.rttMs >= 30 && console.rttMs >= client.rttMs * 1.5) ||
    console.packetLossPct > Math.max(1, client.packetLossPct * 2);
  const clientLagging =
    (client.rttMs >= 30 && client.rttMs >= console.rttMs * 1.5) ||
    client.packetLossPct > Math.max(1, console.packetLossPct * 2);

  if (consoleLagging && !clientLagging) return 'console';
  if (clientLagging && !consoleLagging) return 'network';
  return 'balanced';
}

export function summarizeConnection(
  samples: ConnectionSample[],
  durationSec: number,
): ConnectionTestReport | null {
  if (!samples.length) return null;

  const client: ConnectionClientStats = {
    rttMs: round1(average(samples.map((sample) => sample.client.rttMs))),
    jitterMs: round1(average(samples.map((sample) => sample.client.jitterMs))),
    bitrateKbps: Math.round(average(samples.map((sample) => sample.client.bitrateKbps))),
    packetLossPct: round1(average(samples.map((sample) => sample.client.packetLossPct))),
  };

  const withConsole = samples.filter(
    (sample): sample is ConnectionSample & { console: ConsoleStreamStats } =>
      sample.console !== null,
  );
  const console: ConnectionLegStats | null = withConsole.length
    ? {
        rttMs: round1(average(withConsole.map((sample) => sample.console.rttMs))),
        bitrateKbps: Math.round(average(withConsole.map((sample) => sample.console.bitrateKbps))),
        packetLossPct: round1(
          average(withConsole.map((sample) => sample.console.packetLossPct)),
        ),
      }
    : null;

  const framesLost = withConsole.length > 1
    ? Math.max(
        0,
        withConsole[withConsole.length - 1].console.framesLost - withConsole[0].console.framesLost,
      )
    : 0;
  const framesRecovered = withConsole.length > 1
    ? Math.max(
        0,
        withConsole[withConsole.length - 1].console.framesRecovered -
          withConsole[0].console.framesRecovered,
      )
    : 0;

  const clientVerdict = legVerdict(client.rttMs, client.packetLossPct, 50, 100);
  const consoleVerdict = console ? legVerdict(console.rttMs, console.packetLossPct, 30, 60) : null;

  return {
    verdict: worstVerdict([clientVerdict, consoleVerdict]),
    clientVerdict,
    consoleVerdict,
    bottleneck: pickBottleneck(client, console),
    console,
    client,
    framesLost,
    framesRecovered,
    samples: samples.length,
    durationSec: Math.max(1, Math.round(durationSec)),
  };
}
