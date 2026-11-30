import { describe, expect, it } from 'vitest';
import { median, networkVerdict, pickResolutionForNetwork } from './network_test';

describe('median', () => {
  it('handles odd, even and empty samples', () => {
    expect(median([])).toBe(0);
    expect(median([30, 10, 20])).toBe(20);
    expect(median([40, 10, 30, 20])).toBe(25);
  });
});

describe('networkVerdict', () => {
  it('is good when latency and headroom both pass', () => {
    expect(networkVerdict(20, 20, 15000)).toBe('good');
  });

  it('is fair when throughput is just under the target', () => {
    expect(networkVerdict(20, 12, 15000)).toBe('fair');
  });

  it('is poor when throughput misses the target', () => {
    expect(networkVerdict(20, 5, 15000)).toBe('poor');
  });

  it('is poor when latency is high', () => {
    expect(networkVerdict(200, 50, 15000)).toBe('poor');
  });

  it('treats a zero bitrate setting as a 15 Mbps reference', () => {
    expect(networkVerdict(30, 17, 0)).toBe('good');
    expect(networkVerdict(30, 8, 0)).toBe('poor');
  });
});

describe('pickResolutionForNetwork', () => {
  it('maps throughput and latency to matching preset tiers', () => {
    expect(pickResolutionForNetwork(20, 25)).toBe('1080p');
    expect(pickResolutionForNetwork(95, 25)).toBe('720p');
    expect(pickResolutionForNetwork(30, 11)).toBe('720p');
    expect(pickResolutionForNetwork(40, 6)).toBe('540p');
    expect(pickResolutionForNetwork(40, 3)).toBe('360p');
  });
});
