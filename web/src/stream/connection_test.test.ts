import { describe, expect, it } from 'vitest';
import type { ConsoleStreamStats, StreamStats } from '../api/types';
import { summarizeConnection, type ConnectionSample } from './connection_test';

const client = (rttMs: number, loss = 0): StreamStats => ({
  fps: 60,
  rttMs,
  jitterMs: 1,
  bitrateKbps: 15000,
  packetLossPct: loss,
  codec: 'h264',
  resolution: '1920x1080',
});

const consoleStats = (rttMs: number, loss = 0, framesLost = 0): ConsoleStreamStats => ({
  bitrateKbps: 15000,
  packetLossPct: loss,
  framesLost,
  framesRecovered: 0,
  rttMs,
});

function sample(
  clientStats: StreamStats,
  consoleLeg: ConsoleStreamStats | null,
): ConnectionSample {
  return { atMs: 0, client: clientStats, console: consoleLeg };
}

describe('summarizeConnection', () => {
  it('returns null without samples', () => {
    expect(summarizeConnection([], 6)).toBeNull();
  });

  it('reports a healthy balanced link as good', () => {
    const report = summarizeConnection(
      [sample(client(20), consoleStats(10)), sample(client(24), consoleStats(12))],
      6,
    );

    expect(report?.verdict).toBe('good');
    expect(report?.bottleneck).toBe('balanced');
    expect(report?.client.rttMs).toBe(22);
    expect(report?.console?.rttMs).toBe(11);
  });

  it('blames the console leg when it lags', () => {
    const report = summarizeConnection(
      [sample(client(20), consoleStats(80, 4)), sample(client(22), consoleStats(90, 5))],
      6,
    );

    expect(report?.consoleVerdict).toBe('poor');
    expect(report?.clientVerdict).toBe('good');
    expect(report?.verdict).toBe('poor');
    expect(report?.bottleneck).toBe('console');
  });

  it('blames the server to device leg when it lags', () => {
    const report = summarizeConnection(
      [sample(client(140, 5), consoleStats(10)), sample(client(150, 6), consoleStats(12))],
      6,
    );

    expect(report?.clientVerdict).toBe('poor');
    expect(report?.bottleneck).toBe('network');
  });

  it('handles a missing console leg', () => {
    const report = summarizeConnection([sample(client(30), null)], 6);

    expect(report?.console).toBeNull();
    expect(report?.consoleVerdict).toBeNull();
    expect(report?.bottleneck).toBe('unknown');
    expect(report?.verdict).toBe('good');
  });

  it('counts frames lost over the test window, not since session start', () => {
    const report = summarizeConnection(
      [sample(client(20), consoleStats(10, 0, 100)), sample(client(20), consoleStats(10, 0, 108))],
      6,
    );

    expect(report?.framesLost).toBe(8);
  });
});
