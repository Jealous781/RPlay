import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionStreamState, SignalingClientMessage, StreamSettings } from '../api/types';
import { StreamSession } from './client';
import { DIRECT_CONNECTION_FAILED } from './direct';

// Minimal stand-ins for the browser objects StreamSession drives. They record
// what the session does and let a test move them through connection states.

class FakeDataChannel {
  readyState = 'open';
  binaryType = 'arraybuffer';
  onmessage: ((ev: MessageEvent) => void) | null = null;
  closed = false;
  send(): void {}
  close(): void {
    this.closed = true;
    this.readyState = 'closed';
  }
}

class FakePeerConnection {
  static instances: FakePeerConnection[] = [];
  static failNextAnswer = false;

  iceConnectionState = 'new';
  connectionState = 'new';
  signalingState = 'stable';
  closed = false;
  rollbacks = 0;
  stats = new Map<string, object>();
  ontrack: unknown = null;
  onicecandidate: unknown = null;
  oniceconnectionstatechange: (() => void) | null = null;
  onconnectionstatechange: (() => void) | null = null;

  constructor(readonly config?: RTCConfiguration) {
    FakePeerConnection.instances.push(this);
  }
  addTransceiver(): void {}
  createDataChannel(): FakeDataChannel {
    return new FakeDataChannel();
  }
  async createOffer(opts?: { iceRestart?: boolean }): Promise<RTCSessionDescriptionInit> {
    return { type: 'offer', sdp: opts?.iceRestart ? 'offer-ice-restart' : 'offer' };
  }
  async setLocalDescription(desc: RTCSessionDescriptionInit): Promise<void> {
    if (desc.type === 'rollback') {
      this.rollbacks += 1;
      this.signalingState = 'stable';
      return;
    }
    this.signalingState = 'have-local-offer';
  }
  async setRemoteDescription(): Promise<void> {
    if (FakePeerConnection.failNextAnswer) {
      FakePeerConnection.failNextAnswer = false;
      throw new Error('answer does not match');
    }
    this.signalingState = 'stable';
  }
  async addIceCandidate(): Promise<void> {}
  async getStats(): Promise<Map<string, object>> {
    return this.stats;
  }
  close(): void {
    this.closed = true;
    this.signalingState = 'closed';
  }
  setIce(state: string): void {
    this.iceConnectionState = state;
    this.oniceconnectionstatechange?.();
  }
}

class FakeWebSocket {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSING = 2;
  static CLOSED = 3;
  static instances: FakeWebSocket[] = [];

  readyState = FakeWebSocket.CONNECTING;
  sent: SignalingClientMessage[] = [];
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: (() => void) | null = null;

  constructor(readonly url: string) {
    FakeWebSocket.instances.push(this);
  }
  send(data: string): void {
    this.sent.push(JSON.parse(data) as SignalingClientMessage);
  }
  close(): void {
    this.readyState = FakeWebSocket.CLOSED;
  }
  open(): void {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
  }
  /** Simulates the connection dropping (as opposed to the client closing it). */
  drop(): void {
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.();
  }
  receive(msg: unknown): void {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
  types(): string[] {
    return this.sent.map((m) => m.type);
  }
}

const settings: StreamSettings = {
  resolution: '720p',
  fps: 60,
  bitrate: 0,
  codec: 'h264',
  hdr: false,
  keyboard: false,
};

/** Answers the pre-stream wake check; tests replace it to simulate a slow or failed wake. */
let awakeResponse: () => Promise<Response>;

function lastSocket(): FakeWebSocket {
  return FakeWebSocket.instances[FakeWebSocket.instances.length - 1];
}
function lastPeer(): FakePeerConnection {
  return FakePeerConnection.instances[FakePeerConnection.instances.length - 1];
}
/** Lets pending promise continuations (offer creation, message handling) run. */
async function settle(): Promise<void> {
  await vi.advanceTimersByTimeAsync(0);
}

interface Harness {
  session: StreamSession;
  statuses: Array<{ state: SessionStreamState; message?: string }>;
}

function createSession(directUDP = false): Harness {
  const statuses: Harness['statuses'] = [];
  const videoEl = document.createElement('video');
  videoEl.play = () => Promise.resolve();
  const session = new StreamSession({
    consoleId: 'console-1',
    settings,
    videoEl,
    directUDP,
    iceServers: directUDP ? [{ urls: 'stun:stun.example.com:3478' }] : undefined,
    callbacks: { onStatus: (state, message) => statuses.push({ state, message }) },
  });
  return { session, statuses };
}

/** Starts a session and brings it to the point where media is flowing. */
async function startStreaming(): Promise<Harness> {
  const h = createSession();
  await h.session.start();
  lastSocket().open();
  await settle();
  lastSocket().receive({ type: 'answer', sdpAnswer: 'answer', sessionId: 'sess-1' });
  await settle();
  lastPeer().setIce('connected');
  lastSocket().receive({ type: 'status', state: 'streaming' });
  await settle();
  return h;
}

describe('StreamSession signaling', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    FakeWebSocket.instances = [];
    FakePeerConnection.instances = [];
    FakePeerConnection.failNextAnswer = false;
    vi.stubGlobal('WebSocket', FakeWebSocket);
    vi.stubGlobal('RTCPeerConnection', FakePeerConnection);
    awakeResponse = async () => new Response('{"status":"ready","woke":false}', { status: 200 });
    vi.stubGlobal(
      'fetch',
      vi.fn(() => awakeResponse()),
    );
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('starts with an offer and no session ID', async () => {
    const h = await startStreaming();
    const start = FakeWebSocket.instances[0].sent[0];
    expect(start).toMatchObject({ type: 'start', sdpOffer: 'offer', settings });
    expect(start).not.toHaveProperty('sessionId');
    expect(start).not.toHaveProperty('takeover');
    expect(h.statuses.map((s) => s.state)).toEqual(['connecting', 'streaming']);
  });

  it('ends direct-only streaming if no verified UDP pair is selected', async () => {
    const h = createSession(true);
    await h.session.start();
    const socket = lastSocket();
    const peer = lastPeer();
    expect(peer.config?.iceServers).toEqual([{ urls: 'stun:stun.example.com:3478' }]);
    socket.open();
    await settle();
    socket.receive({ type: 'answer', sdpAnswer: 'answer', sessionId: 'sess-1' });
    await settle();
    peer.connectionState = 'connected';
    peer.setIce('connected');
    socket.receive({ type: 'status', state: 'streaming' });
    await vi.advanceTimersByTimeAsync(20_000);
    expect(h.statuses.some(({ state }) => state === 'streaming')).toBe(false);
    expect(h.statuses.at(-1)).toEqual({ state: 'error', message: DIRECT_CONNECTION_FAILED });
    expect(socket.types().at(-1)).toBe('stop');
    expect(peer.closed).toBe(true);
  });

  it('rechecks the selected path and closes if it stops being direct', async () => {
    const h = createSession(true);
    await h.session.start();
    const socket = lastSocket();
    const peer = lastPeer();
    socket.open();
    await settle();
    socket.receive({ type: 'answer', sdpAnswer: 'answer', sessionId: 'sess-1' });
    await settle();
    peer.stats.set('transport', { type: 'transport', selectedCandidatePairId: 'pair' });
    peer.stats.set('pair', { type: 'candidate-pair', state: 'succeeded', localCandidateId: 'local', remoteCandidateId: 'remote' });
    peer.stats.set('local', { type: 'local-candidate', protocol: 'udp', candidateType: 'srflx' });
    peer.stats.set('remote', { type: 'remote-candidate', protocol: 'udp', candidateType: 'prflx' });
    peer.connectionState = 'connected';
    peer.setIce('connected');
    await settle();
    expect(h.statuses.at(-1)?.state).toBe('streaming');

    peer.stats.set('remote', { type: 'remote-candidate', protocol: 'udp', candidateType: 'relay' });
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.statuses.at(-1)).toEqual({ state: 'error', message: DIRECT_CONNECTION_FAILED });
    expect(socket.types().at(-1)).toBe('stop');
    expect(peer.closed).toBe(true);
  });

  it('resumes quietly when only the WebSocket drops', async () => {
    const h = await startStreaming();
    const peer = lastPeer();
    h.statuses.length = 0;

    FakeWebSocket.instances[0].drop();
    await vi.advanceTimersByTimeAsync(600);
    expect(FakeWebSocket.instances).toHaveLength(2);
    lastSocket().open();
    await settle();

    // Media never stopped: same peer connection, no ICE restart, no banner.
    expect(lastSocket().sent).toEqual([{ type: 'resume', sessionId: 'sess-1' }]);
    expect(FakePeerConnection.instances).toHaveLength(1);
    expect(peer.closed).toBe(false);
    expect(h.statuses).toEqual([]);
  });

  it('resumes and restarts ICE when media dropped too', async () => {
    const h = await startStreaming();
    h.statuses.length = 0;

    lastPeer().setIce('disconnected');
    FakeWebSocket.instances[0].drop();
    expect(h.statuses.map((s) => s.state)).toEqual(['grace']);

    await vi.advanceTimersByTimeAsync(600);
    lastSocket().open();
    await settle();

    expect(lastSocket().sent).toEqual([
      { type: 'resume', sessionId: 'sess-1' },
      { type: 'iceRestart', sdpOffer: 'offer-ice-restart', sessionId: 'sess-1' },
    ]);
    expect(FakePeerConnection.instances).toHaveLength(1);

    // Recovery: the banner clears even if the server never noticed the blip.
    lastSocket().receive({ type: 'answer', sdpAnswer: 'answer-2', sessionId: 'sess-1', resumed: true });
    await settle();
    lastPeer().setIce('connected');
    expect(h.statuses.map((s) => s.state)).toEqual(['grace', 'streaming']);
  });

  it('rebuilds the peer connection when the server asks for a reset', async () => {
    await startStreaming();
    const first = lastPeer();

    lastSocket().receive({ type: 'reset' });
    await settle();

    expect(first.closed).toBe(true);
    expect(FakePeerConnection.instances).toHaveLength(2);
    const sent = lastSocket().sent;
    expect(sent[sent.length - 1]).toMatchObject({ type: 'start', sessionId: 'sess-1' });
  });

  it('rebuilds when an answer does not fit, and gives up after repeated failures', async () => {
    const h = await startStreaming();
    lastPeer().setIce('disconnected');
    await vi.advanceTimersByTimeAsync(600);
    await settle();

    for (let attempt = 1; attempt <= 3; attempt += 1) {
      FakePeerConnection.failNextAnswer = true;
      lastSocket().receive({ type: 'answer', sdpAnswer: 'bad', sessionId: 'sess-1' });
      await settle();
      expect(FakePeerConnection.instances).toHaveLength(1 + attempt);
    }

    FakePeerConnection.failNextAnswer = true;
    lastSocket().receive({ type: 'answer', sdpAnswer: 'bad', sessionId: 'sess-1' });
    await settle();
    expect(h.statuses[h.statuses.length - 1]).toEqual({
      state: 'error',
      message: 'Could not re-establish the stream',
    });
    expect(FakePeerConnection.instances).toHaveLength(4);
  });

  it('asks before taking over a console that is in use', async () => {
    const h = createSession();
    await h.session.start();
    const ws = lastSocket();
    ws.open();
    await settle();
    ws.receive({ type: 'status', state: 'busy', message: 'console is in use by Alice' });
    await settle();
    expect(h.statuses[h.statuses.length - 1]).toEqual({ state: 'busy', message: 'console is in use by Alice' });

    // No retry and no takeover until the user decides.
    await vi.advanceTimersByTimeAsync(30_000);
    expect(ws.types()).toEqual(['start']);
    expect(FakeWebSocket.instances).toHaveLength(1);

    h.session.takeOver();
    await settle();
    expect(ws.sent[1]).toMatchObject({ type: 'start', takeover: true });
    expect(lastPeer().rollbacks).toBe(1);

    // Once answered, later offers must not keep claiming a takeover.
    ws.receive({ type: 'answer', sdpAnswer: 'answer', sessionId: 'sess-2' });
    await settle();
    ws.receive({ type: 'reset' });
    await settle();
    const last = ws.sent[ws.sent.length - 1];
    expect(last).toMatchObject({ type: 'start', sessionId: 'sess-2' });
    expect(last).not.toHaveProperty('takeover');
  });

  it.each(['ended', 'error', 'superseded'] as const)(
    'treats a server "%s" status as terminal',
    async (state) => {
      const h = await startStreaming();
      const ws = lastSocket();
      const peer = lastPeer();

      ws.receive({ type: 'status', state, message: 'why' });
      await settle();
      expect(h.statuses[h.statuses.length - 1]).toEqual({ state, message: 'why' });
      expect(peer.closed).toBe(true);
      // The server already dropped the session; a "stop" would be noise.
      expect(ws.types()).not.toContain('stop');

      // The peer connection closing must not start a reconnect, and a later
      // stop() from the UI must not overwrite the reason with a bare "ended".
      await vi.advanceTimersByTimeAsync(30_000);
      h.session.stop();
      expect(FakeWebSocket.instances).toHaveLength(1);
      expect(h.statuses[h.statuses.length - 1]).toEqual({ state, message: 'why' });
    },
  );

  it('gives up when the grace window passes without recovery', async () => {
    const h = await startStreaming();
    lastPeer().setIce('disconnected');
    FakeWebSocket.instances[0].drop();

    await vi.advanceTimersByTimeAsync(25_000);
    expect(h.statuses[h.statuses.length - 1]).toEqual({
      state: 'error',
      message: 'Reconnect grace window expired',
    });
    const socketsAtFailure = FakeWebSocket.instances.length;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(FakeWebSocket.instances).toHaveLength(socketsAtFailure);
  });

  it('does not restart ICE more often than every few seconds', async () => {
    await startStreaming();
    const ws = lastSocket();
    lastPeer().setIce('disconnected');

    await vi.advanceTimersByTimeAsync(2_900);
    expect(ws.types().filter((t) => t === 'iceRestart')).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(4_000);
    expect(ws.types().filter((t) => t === 'iceRestart')).toHaveLength(2);
  });

  it('says the console is waking only when the wake check takes a while', async () => {
    let release: (res: Response) => void = () => {};
    awakeResponse = () => new Promise<Response>((resolve) => (release = resolve));
    const h = createSession();
    const started = h.session.start();

    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.statuses.map((s) => s.state)).toEqual(['connecting']);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(h.statuses.map((s) => s.state)).toEqual(['connecting', 'waking']);
    expect(FakeWebSocket.instances).toHaveLength(0);

    release(new Response('{"status":"ready","woke":true}', { status: 200 }));
    await started;
    expect(h.statuses.map((s) => s.state)).toEqual(['connecting', 'waking', 'connecting']);
    expect(FakeWebSocket.instances).toHaveLength(1);
  });

  it('stops when the console refuses to wake', async () => {
    awakeResponse = async () =>
      new Response('{"error":"the console did not wake up in time"}', { status: 504 });
    const h = createSession();
    await h.session.start();

    expect(h.statuses[h.statuses.length - 1]).toEqual({
      state: 'error',
      message: 'the console did not wake up in time',
    });
    expect(FakeWebSocket.instances).toHaveLength(0);
  });

  it('still tries to stream when the wake check itself fails', async () => {
    awakeResponse = async () => new Response('{"error":"console discovery failed"}', { status: 502 });
    const h = createSession();
    await h.session.start();
    expect(FakeWebSocket.instances).toHaveLength(1);

    awakeResponse = () => Promise.reject(new TypeError('network down'));
    const second = createSession();
    await second.session.start();
    expect(FakeWebSocket.instances).toHaveLength(2);
    expect(h.statuses.some((s) => s.state === 'error')).toBe(false);
  });

  it('abandons the wake check when stopped', async () => {
    let aborted = false;
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_url: string, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => {
              aborted = true;
              reject(new DOMException('aborted', 'AbortError'));
            });
          }),
      ),
    );
    const h = createSession();
    const started = h.session.start();
    await settle();
    h.session.stop();
    await started;

    expect(aborted).toBe(true);
    expect(FakeWebSocket.instances).toHaveLength(0);
    expect(h.statuses[h.statuses.length - 1].state).toBe('ended');
  });

  it('sends stop when the user ends the session', async () => {
    const h = await startStreaming();
    const ws = lastSocket();
    h.session.stop();
    expect(ws.types()).toContain('stop');
    expect(h.statuses[h.statuses.length - 1]).toEqual({ state: 'ended', message: undefined });
  });

  it('probes speedtest for auto resolution: picks concrete tier on PS4 and keeps adaptive on PS5', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn((input: string | URL) => {
        const url = String(input);
        if (url.includes('/api/speedtest')) {
          if (url.includes('bytes=0')) {
            return Promise.resolve(new Response(new ArrayBuffer(0), { status: 200 }));
          }
          // 1 MB in >=1ms -> high Mbps (>=16 Mbps) -> 1080p
          return Promise.resolve(new Response(new Uint8Array(1024 * 1024), { status: 200 }));
        }
        return awakeResponse();
      }),
    );

    const videoEl = document.createElement('video');
    videoEl.play = () => Promise.resolve();
    const autoSettings: StreamSettings = { ...settings, resolution: 'auto' };

    const ps4Resolved: Array<StreamSettings['resolution']> = [];
    const ps4Session = new StreamSession({
      consoleId: 'ps4-1',
      consoleType: 'PS4',
      settings: autoSettings,
      videoEl,
      callbacks: { onAutoResolution: (r) => ps4Resolved.push(r) },
    });
    await ps4Session.start();
    lastSocket().open();
    await settle();
    const ps4Start = lastSocket().sent[0];
    expect(ps4Start).toMatchObject({ type: 'start', settings: { ...autoSettings, resolution: '1080p' } });
    expect(ps4Start).not.toHaveProperty('initialBandwidthKbps');
    expect(ps4Resolved).toEqual(['1080p']);
    ps4Session.stop();

    const ps5Resolved: Array<StreamSettings['resolution']> = [];
    const ps5Session = new StreamSession({
      consoleId: 'ps5-1',
      consoleType: 'PS5',
      settings: autoSettings,
      videoEl,
      callbacks: { onAutoResolution: (r) => ps5Resolved.push(r) },
    });
    await ps5Session.start();
    lastSocket().open();
    await settle();
    const ps5Start = lastSocket().sent[0];
    expect(ps5Start).toMatchObject({ type: 'start', settings: { ...autoSettings, resolution: 'auto' } });
    if (ps5Start.type === 'start') {
      expect(ps5Start.initialBandwidthKbps).toBeGreaterThan(0);
    }
    expect(ps5Resolved).toEqual(['auto']);
    ps5Session.stop();
  });

  it('falls back to 720p on PS4 auto if speedtest fails', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn((input: string | URL) => {
        if (String(input).includes('/api/speedtest')) {
          return Promise.reject(new Error('speedtest unavailable'));
        }
        return awakeResponse();
      }),
    );

    const videoEl = document.createElement('video');
    videoEl.play = () => Promise.resolve();
    const ps4Session = new StreamSession({
      consoleId: 'ps4-2',
      consoleType: 'PS4',
      settings: { ...settings, resolution: 'auto' },
      videoEl,
    });
    await ps4Session.start();
    lastSocket().open();
    await settle();
    expect(lastSocket().sent[0]).toMatchObject({
      type: 'start',
      settings: { ...settings, resolution: '720p' },
    });
    ps4Session.stop();
  });
});
