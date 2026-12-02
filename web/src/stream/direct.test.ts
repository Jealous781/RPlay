import { describe, expect, it } from 'vitest';
import { filterDirectSDP, isDirectCandidate, selectedDirectPath } from './direct';

const host = 'candidate:1 1 UDP 2122260223 192.0.2.1 41642 typ host';
const tcp = 'candidate:2 1 TCP 2122260223 192.0.2.1 9 typ host tcptype active';
const relay = 'candidate:3 1 UDP 1677734911 198.51.100.10 3478 typ relay';

describe('direct UDP policy', () => {
  it('filters both embedded and trickled TCP and relay candidates', () => {
    expect([host, tcp, relay].map(isDirectCandidate)).toEqual([true, false, false]);
    expect(filterDirectSDP(`v=0\r\na=${tcp}\r\na=${host}\r\na=${relay}\r\n`))
      .toBe(`v=0\r\na=${host}\r\n`);
  });

  it('verifies the actual selected pair and treats unavailable stats as pending', () => {
    const stats = new Map([
      ['transport', { type: 'transport', selectedCandidatePairId: 'selected' }],
      ['other', { type: 'candidate-pair', state: 'succeeded', nominated: true }],
      ['selected', {
        type: 'candidate-pair', state: 'succeeded', localCandidateId: 'local', remoteCandidateId: 'remote',
      }],
      ['local', { type: 'local-candidate', protocol: 'udp', candidateType: 'srflx' }],
      ['remote', { type: 'remote-candidate', protocol: 'udp', candidateType: 'prflx' }],
    ]);
    const report = stats as unknown as RTCStatsReport;
    expect(selectedDirectPath(report)).toBe('direct');
    stats.set('remote', { type: 'remote-candidate', protocol: 'udp', candidateType: 'relay' });
    expect(selectedDirectPath(report)).toBe('blocked');
    stats.set('remote', { type: 'remote-candidate', protocol: 'tcp', candidateType: 'host' });
    expect(selectedDirectPath(report)).toBe('blocked');
    stats.delete('remote');
    expect(selectedDirectPath(report)).toBe('pending');
  });
});
