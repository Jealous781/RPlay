const DIRECT_TYPES = new Set(['host', 'srflx', 'prflx']);

export const DIRECT_CONNECTION_FAILED =
  '无法建立 UDP 直连，串流已停止。请检查双方网络的 NAT 和 UDP 设置。';

export function isDirectCandidate(candidate: string): boolean {
  if (!candidate) return true; // End-of-candidates signal.
  const fields = candidate.trim().split(/\s+/);
  return fields[2]?.toLowerCase() === 'udp' && fields[6] === 'typ' && DIRECT_TYPES.has(fields[7]);
}

export function filterDirectSDP(sdp: string): string {
  return sdp.split(/\r?\n/).filter((line) =>
    !line.startsWith('a=candidate:') || isDirectCandidate(line.slice(2)),
  ).join('\r\n');
}

// An absent report is distinct from an explicitly disallowed selected path.
export function selectedDirectPath(report: RTCStatsReport): 'direct' | 'blocked' | 'pending' {
  let selected = false;
  let pending = false;
  for (const transport of report.values()) {
    if (transport.type !== 'transport' || !transport.selectedCandidatePairId) continue;
    const pair = report.get(transport.selectedCandidatePairId);
    const local = pair && report.get(pair.localCandidateId);
    const remote = pair && report.get(pair.remoteCandidateId);
    if (!local || !remote || !local.protocol || !remote.protocol ||
        !local.candidateType || !remote.candidateType || pair.state !== 'succeeded') {
      pending = true;
      continue;
    }
    if (local.protocol !== 'udp' || remote.protocol !== 'udp' ||
        !DIRECT_TYPES.has(local.candidateType) || !DIRECT_TYPES.has(remote.candidateType)) {
      return 'blocked';
    }
    selected = true;
  }
  return selected && !pending ? 'direct' : 'pending';
}
