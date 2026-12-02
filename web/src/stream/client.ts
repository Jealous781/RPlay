import type {
  ConsoleType,
  ControlClientMessage,
  ControlServerMessage,
  SessionStreamState,
  SignalingClientMessage,
  SignalingServerMessage,
  StreamSettings,
  StreamStats,
} from '../api/types';
import { HevcVideoRenderer } from './hevc';
import { MicCapturer } from './mic';
import { measureAutoStartProbe } from './network_test';
import { DIRECT_CONNECTION_FAILED, filterDirectSDP, isDirectCandidate, selectedDirectPath } from './direct';

export interface StreamCallbacks {
  onStatus?: (state: SessionStreamState, message?: string) => void;
  onStats?: (stats: StreamStats) => void;
  onControl?: (msg: ControlServerMessage) => void;
  onAutoResolution?: (resolution: StreamSettings['resolution']) => void;
}

export interface StreamSessionOptions {
  consoleId: string;
  consoleType?: ConsoleType;
  settings: StreamSettings;
  videoEl: HTMLVideoElement;
  canvasEl?: HTMLCanvasElement | null;
  callbacks?: StreamCallbacks;
  iceServers?: RTCIceServer[];
  directUDP?: boolean;
}

interface WakeLockSentinelLike {
  released: boolean;
  release(): Promise<void>;
}

interface NavigatorWakeLockLike {
  wakeLock?: {
    request(type: 'screen'): Promise<WakeLockSentinelLike>;
  };
}

interface WindowWithWebkitAudio {
  AudioContext?: typeof AudioContext;
  webkitAudioContext?: typeof AudioContext;
}

const GRACE_WINDOW_MS = 20_000;
const STATS_INTERVAL_MS = 1_000;
const RECONNECT_INITIAL_DELAY_MS = 500;
const RECONNECT_MAX_DELAY_MS = 3_000;
// ICE needs a moment to check candidates; restarting it again sooner only resets that work.
const ICE_RESTART_MIN_INTERVAL_MS = 3_000;
// How often one interruption may rebuild the peer connection before giving up.
const MAX_PEER_REBUILDS = 3;
// A console that is already on answers the wake check within about a second.
// Only tell the user it is waking once the wait is clearly longer than that.
const WAKING_NOTICE_DELAY_MS = 1_500;

export class StreamSession {
  private readonly consoleId: string;
  private readonly consoleType: ConsoleType;
  private readonly settings: StreamSettings;
  private resolvedSettings: StreamSettings;
  private initialBandwidthKbps = 0;
  private readonly videoEl: HTMLVideoElement;
  private readonly canvasEl: HTMLCanvasElement | null;
  private readonly callbacks: StreamCallbacks;
  private readonly iceServers: RTCIceServer[];
  private readonly directUDP: boolean;

  private pc: RTCPeerConnection | null = null;
  private ws: WebSocket | null = null;
  private inputChannel: RTCDataChannel | null = null;
  private controlChannel: RTCDataChannel | null = null;
  private micChannel: RTCDataChannel | null = null;
  private videoChannel: RTCDataChannel | null = null;
  private micCapturer: MicCapturer | null = null;
  private micDesired = false;
  private hevcRenderer: HevcVideoRenderer | null = null;
  private fallbackStream: MediaStream | null = null;

  private audioCtx: AudioContext | null = null;
  private wakeLock: WakeLockSentinelLike | null = null;

  private statsTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private directTimer: ReturnType<typeof setTimeout> | null = null;
  private directVerified = false;
  private wakeAbort: AbortController | null = null;

  private stopped = false;
  // Issued by the server in its answer. Presenting it on a new WebSocket proves
  // this client owns the session, so the server keeps its peer connection.
  private sessionId: string | null = null;
  private takeover = false;
  // True while the server reported "busy" and the user has not decided yet.
  private awaitingUser = false;
  private iceRestartInFlight = false;
  private lastIceRestartAt = 0;
  private peerRebuilds = 0;
  private hasRemoteDescription = false;
  private pendingIceCandidates: RTCIceCandidateInit[] = [];
  private graceStartedAt: number | null = null;
  private reconnectAttempts = 0;

  private prevStatsTimeMs = 0;
  private prevBytesReceived = 0;
  private prevPacketsReceived = 0;
  private prevPacketsLost = 0;
  private prevFramesDecoded = 0;

  private readonly handleVisibilityChange = () => {
    if (this.stopped) return;
    if (document.visibilityState === 'visible') {
      void this.acquireWakeLock();
      // iOS can leave the element paused after the app was in the background.
      void this.videoEl.play().catch(() => {});
      void this.ensureConnected();
    }
  };

  constructor(options: StreamSessionOptions) {
    this.consoleId = options.consoleId;
    this.consoleType = options.consoleType ?? 'PS5';
    this.settings = options.settings;
    this.resolvedSettings = options.settings;
    this.videoEl = options.videoEl;
    this.canvasEl = options.canvasEl ?? null;
    this.callbacks = options.callbacks ?? {};
    this.iceServers = options.iceServers ?? [];
    this.directUDP = options.directUDP ?? false;
    if (this.directUDP) {
      const urls = this.iceServers.flatMap((server) => server.urls);
      if (urls.length === 0 || urls.some((url) => !url.startsWith('stun:'))) {
        throw new Error('UDP 直连需要至少一个 STUN 地址，并且禁止 TURN。');
      }
    }
  }

  async start(): Promise<void> {
    if (this.stopped) {
      throw new Error('StreamSession has already been stopped');
    }

    this.callbacks.onStatus?.('connecting');
    document.addEventListener('visibilitychange', this.handleVisibilityChange);

    this.setupPeerConnection();
    this.startStatsLoop();
    await this.wakeConsole();
    if (this.stopped) return;
    if (this.settings.resolution === 'auto') {
      await this.prepareAutoSettings();
      if (this.stopped) return;
    }
    this.connectWebSocket();
  }

  private async prepareAutoSettings(): Promise<void> {
    let probe: Awaited<ReturnType<typeof measureAutoStartProbe>> | null = null;
    try {
      if (!this.directUDP) probe = await measureAutoStartProbe();
    } catch {
      // Speed probe failures must never prevent starting the stream.
    }
    if (this.stopped) return;

    if (this.consoleType === 'PS4') {
      const picked = probe?.resolution ?? '720p';
      this.resolvedSettings = { ...this.settings, resolution: picked };
      this.initialBandwidthKbps = 0;
      this.callbacks.onAutoResolution?.(picked);
      return;
    }

    // PS5 uses live adaptive resize via Takion congestion feedback, seeded with
    // the pre-stream bandwidth estimate.
    this.resolvedSettings = { ...this.settings, resolution: 'auto' };
    this.initialBandwidthKbps = probe?.initialBandwidthKbps ?? 0;
    this.callbacks.onAutoResolution?.('auto');
  }

  /**
   * Asks the server to wake the console from rest mode if needed and waits until
   * it can accept a session. Only a console that refuses to wake, or a server
   * that refuses this client, stops the session here; any other failure is left
   * for signaling to report, since streaming may still work.
   */
  private async wakeConsole(): Promise<void> {
    const controller = new AbortController();
    this.wakeAbort = controller;
    let announced = false;
    const notice = setTimeout(() => {
      if (!this.stopped) {
        announced = true;
        this.callbacks.onStatus?.('waking');
      }
    }, WAKING_NOTICE_DELAY_MS);

    try {
      const res = await fetch(`/api/consoles/${encodeURIComponent(this.consoleId)}/awake`, {
        method: 'POST',
        signal: controller.signal,
      });
      if (res.status === 504 || res.status === 403 || res.status === 401) {
        let message = res.status === 504 ? 'The console did not wake up' : 'Access denied';
        try {
          const body = (await res.json()) as { error?: unknown };
          if (typeof body.error === 'string' && body.error) {
            message = body.error;
          }
        } catch {
          // Keep the generic message.
        }
        this.finish('error', message);
        return;
      }
    } catch {
      // Aborted by stop(), or the server is unreachable; signaling handles the latter.
    } finally {
      clearTimeout(notice);
      this.wakeAbort = null;
    }

    if (announced && !this.stopped) {
      this.callbacks.onStatus?.('connecting');
    }
  }

  /** Claims a console that reported "busy" because another device is streaming it. */
  takeOver(): void {
    if (this.stopped) return;
    this.takeover = true;
    this.awaitingUser = false;
    this.callbacks.onStatus?.('connecting');
    if (this.ws?.readyState === WebSocket.OPEN) {
      void this.sendStartOffer();
    } else {
      this.connectWebSocket();
    }
  }

  unlockMedia(): void {
    // Synchronously create/resume AudioContext and play a 1-sample silent buffer inside user gesture.
    const win = window as unknown as WindowWithWebkitAudio;
    const AudioCtx = win.AudioContext ?? win.webkitAudioContext;
    if (AudioCtx) {
      if (!this.audioCtx) {
        this.audioCtx = new AudioCtx();
      }
      if (this.audioCtx.state === 'suspended') {
        void this.audioCtx.resume().catch(() => {});
      }
      try {
        const silent = this.audioCtx.createBuffer(1, 1, 22050);
        const src = this.audioCtx.createBufferSource();
        src.buffer = silent;
        src.connect(this.audioCtx.destination);
        src.start(0);
      } catch {
        // Ignore if AudioContext is in an invalid state.
      }
    }

    this.videoEl.muted = false;
    void this.videoEl.play().catch(() => {});
    void this.acquireWakeLock();
  }

  sendInput(frame: Uint8Array): void {
    if (!this.inputChannel || this.inputChannel.readyState !== 'open') {
      return;
    }
    try {
      const payload = new Uint8Array(new ArrayBuffer(frame.byteLength));
      payload.set(frame);
      this.inputChannel.send(payload);
    } catch {
      // Drop transient DataChannel send errors during ICE restart.
    }
  }

  sendControl(msg: ControlClientMessage): void {
    if (!this.controlChannel || this.controlChannel.readyState !== 'open') {
      return;
    }
    try {
      this.controlChannel.send(JSON.stringify(msg));
    } catch {
      // Ignore transient DataChannel errors.
    }
  }

  requestKeyframe(): void {
    this.sendControl({ type: 'keyframe' });
  }

  sendSleep(): void {
    this.sendControl({ type: 'sleep' });
  }

  sendMicFrame(frame: Uint8Array): boolean {
    const ch = this.micChannel;
    if (!ch || ch.readyState !== 'open') {
      return false;
    }
    try {
      const payload =
        frame.byteOffset === 0 && frame.byteLength === frame.buffer.byteLength
          ? (frame.buffer as ArrayBuffer)
          : frame.slice().buffer;
      ch.send(payload);
      return true;
    } catch {
      return false;
    }
  }

  async setMicEnabled(enabled: boolean): Promise<void> {
    if (!enabled) {
      this.micDesired = false;
      this.micCapturer?.stop();
      this.micCapturer = null;
      this.sendControl({ type: 'mic', enabled: false });
      return;
    }

    this.micDesired = true;
    if (this.micCapturer) {
      this.sendControl({ type: 'mic', enabled: true });
      return;
    }

    const capturer = new MicCapturer((frame) => {
      this.sendMicFrame(frame);
    });
    this.micCapturer = capturer;
    try {
      await capturer.start();
    } catch (err) {
      if (this.micCapturer === capturer) {
        this.micCapturer = null;
      }
      this.micDesired = false;
      capturer.stop();
      throw err;
    }

    if (this.micCapturer !== capturer || !this.pc || !this.micDesired) {
      capturer.stop();
      return;
    }
    this.sendControl({ type: 'mic', enabled: true });
  }

  stop(): void {
    if (this.stopped) return;
    this.teardown(true);
    this.callbacks.onStatus?.('ended');
  }

  /**
   * Ends the session locally and reports why. Used when the server says the
   * session is over, or when this client hits an error it cannot recover from
   * (`notifyServer`), so no reconnect attempt can follow a terminal state.
   */
  private finish(state: SessionStreamState, message?: string, notifyServer = false): void {
    if (this.stopped) return;
    this.teardown(notifyServer);
    this.callbacks.onStatus?.(state, message);
  }

  private teardown(notifyServer: boolean): void {
    this.stopped = true;
    this.clearDirectTimeout();

    document.removeEventListener('visibilitychange', this.handleVisibilityChange);

    if (this.statsTimer !== null) {
      clearInterval(this.statsTimer);
      this.statsTimer = null;
    }
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.wakeAbort?.abort();
    this.wakeAbort = null;

    if (notifyServer) {
      this.sendSignaling({ type: 'stop' });
    }

    if (this.ws) {
      this.ws.onopen = null;
      this.ws.onmessage = null;
      this.ws.onerror = null;
      this.ws.onclose = null;
      if (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING) {
        this.ws.close(1000, 'session stopped');
      }
      this.ws = null;
    }

    this.micDesired = false;
    this.micCapturer?.stop();
    this.micCapturer = null;

    this.closePeerConnection();

    if (this.wakeLock && !this.wakeLock.released) {
      void this.wakeLock.release().catch(() => {});
    }
    this.wakeLock = null;

    if (this.audioCtx) {
      void this.audioCtx.close().catch(() => {});
      this.audioCtx = null;
    }

    this.videoEl.srcObject = null;
  }

  private closePeerConnection(): void {
    this.hevcRenderer?.stop();
    this.hevcRenderer = null;

    this.inputChannel?.close();
    this.controlChannel?.close();
    this.micChannel?.close();
    this.videoChannel?.close();
    this.inputChannel = null;
    this.controlChannel = null;
    this.micChannel = null;
    this.videoChannel = null;

    if (this.pc) {
      this.pc.ontrack = null;
      this.pc.onicecandidate = null;
      this.pc.oniceconnectionstatechange = null;
      this.pc.onconnectionstatechange = null;
      this.pc.close();
      this.pc = null;
    }
    this.fallbackStream = null;
  }

  private setupPeerConnection(): void {
    const pc = new RTCPeerConnection({ iceServers: this.iceServers });
    this.pc = pc;
    this.hasRemoteDescription = false;
    this.pendingIceCandidates = [];

    const isHEVC = this.settings.codec === 'h265';
    if (!isHEVC) {
      // Request recvonly video + audio m-lines in H.264 RTP mode.
      pc.addTransceiver('video', { direction: 'recvonly' });
    }
    pc.addTransceiver('audio', { direction: 'recvonly' });

    // Create DataChannels before createOffer() so SDP includes SCTP m-line.
    const inputDc = pc.createDataChannel('input', {
      ordered: false,
      maxRetransmits: 0,
    });
    inputDc.binaryType = 'arraybuffer';
    this.inputChannel = inputDc;

    const controlDc = pc.createDataChannel('control', {
      ordered: true,
    });
    controlDc.onopen = () => {
      if (!this.stopped && this.controlChannel === controlDc && this.micDesired) {
        this.sendControl({ type: 'mic', enabled: true });
      }
    };
    controlDc.onmessage = (ev: MessageEvent) => {
      if (typeof ev.data !== 'string') return;
      try {
        const parsed = JSON.parse(ev.data) as ControlServerMessage;
        this.callbacks.onControl?.(parsed);
      } catch {
        // Ignore malformed control payload.
      }
    };
    this.controlChannel = controlDc;

    const micDc = pc.createDataChannel('mic', {
      ordered: false,
      maxRetransmits: 0,
    });
    micDc.binaryType = 'arraybuffer';
    this.micChannel = micDc;

    this.hevcRenderer?.stop();
    this.hevcRenderer = null;
    if (isHEVC) {
      if (this.canvasEl) {
        this.hevcRenderer = new HevcVideoRenderer(this.canvasEl, {
          hdr: this.settings.hdr,
          onRequestKeyframe: () => this.requestKeyframe(),
          onError: (msg) => this.finish('error', msg, true),
        });
      }
      const videoDc = pc.createDataChannel('video', {
        ordered: true,
      });
      videoDc.binaryType = 'arraybuffer';
      videoDc.onmessage = (ev: MessageEvent) => {
        if (this.stopped || !this.hevcRenderer) return;
        if (ev.data instanceof ArrayBuffer) {
          void this.hevcRenderer.pushPacket(ev.data);
        } else if (ev.data instanceof Blob) {
          void ev.data.arrayBuffer().then((buf) => {
            if (!this.stopped) {
              void this.hevcRenderer?.pushPacket(buf);
            }
          });
        }
      };
      this.videoChannel = videoDc;
    }

    pc.ontrack = (ev: RTCTrackEvent) => {
      // Minimize WebRTC receive jitter buffer / playout delay for low-latency game streaming.
      const receiver = ev.receiver as RTCRtpReceiver & {
        playoutDelayHint?: number;
        jitterBufferTarget?: number | null;
      };
      if (receiver) {
        if ('playoutDelayHint' in receiver) {
          receiver.playoutDelayHint = 0;
        }
        if ('jitterBufferTarget' in receiver) {
          receiver.jitterBufferTarget = 0;
        }
      }

      if (ev.streams && ev.streams[0]) {
        if (this.videoEl.srcObject !== ev.streams[0]) {
          this.videoEl.srcObject = ev.streams[0];
        }
      } else {
        if (!this.fallbackStream) {
          this.fallbackStream = new MediaStream();
        }
        const alreadyAdded = this.fallbackStream
          .getTracks()
          .some((t) => t.id === ev.track.id);
        if (!alreadyAdded) {
          this.fallbackStream.addTrack(ev.track);
        }
        if (this.videoEl.srcObject !== this.fallbackStream) {
          this.videoEl.srcObject = this.fallbackStream;
        }
      }
      void this.videoEl.play().catch(() => {});
    };

    pc.onicecandidate = (ev: RTCPeerConnectionIceEvent) => {
      if (!ev.candidate) return;
      if (this.directUDP && !isDirectCandidate(ev.candidate.candidate)) return;
      this.sendSignaling({
        type: 'ice',
        candidate: ev.candidate.toJSON(),
      });
    };

    pc.oniceconnectionstatechange = () => {
      if (this.stopped || this.pc !== pc) return;
      const state = pc.iceConnectionState;

      if (state === 'connected' || state === 'completed') {
        if (this.directUDP) {
          void this.pollStats();
          return;
        }
        this.peerRebuilds = 0;
        this.reconnectAttempts = 0;
        if (this.graceStartedAt !== null) {
          // The server only reports "streaming" if it noticed the interruption too.
          this.graceStartedAt = null;
          this.callbacks.onStatus?.('streaming');
        }
      } else if (state === 'disconnected' || state === 'failed') {
        this.requireDirectPath();
        this.markGraceAndRecover();
      }
    };

    pc.onconnectionstatechange = () => {
      if (this.stopped || this.pc !== pc) return;
      if (pc.connectionState === 'failed') {
        this.requireDirectPath();
        this.markGraceAndRecover();
      }
    };
  }

  private connectWebSocket(): void {
    if (this.stopped) return;

    if (this.ws) {
      this.ws.onopen = null;
      this.ws.onmessage = null;
      this.ws.onerror = null;
      this.ws.onclose = null;
      if (this.ws.readyState === WebSocket.OPEN || this.ws.readyState === WebSocket.CONNECTING) {
        this.ws.close();
      }
    }

    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${proto}//${window.location.host}/ws/session/${encodeURIComponent(this.consoleId)}`;
    const ws = new WebSocket(url);
    this.ws = ws;

    ws.onopen = () => {
      if (this.stopped || this.ws !== ws) return;
      this.reconnectAttempts = 0;
      if (this.sessionId) {
        // Tell the server this socket now speaks for our session. The peer
        // connection is separate and may not have noticed the drop at all.
        this.sendSignaling({ type: 'resume', sessionId: this.sessionId });
        if (this.mediaNeedsRecovery()) {
          void this.sendIceRestartOffer();
        }
      } else {
        void this.sendStartOffer();
      }
    };

    ws.onmessage = (ev: MessageEvent) => {
      if (this.stopped || typeof ev.data !== 'string') return;
      let msg: SignalingServerMessage;
      try {
        msg = JSON.parse(ev.data) as SignalingServerMessage;
      } catch {
        return;
      }
      void this.handleSignalingMessage(msg);
    };

    ws.onerror = () => {
      // onclose handles reconnect scheduling.
    };

    ws.onclose = () => {
      if (this.stopped || this.ws !== ws) return;
      this.handleSignalingLost();
    };
  }

  /** Drops an offer the server never answered so that a new one can replace it. */
  private async rollbackPendingOffer(pc: RTCPeerConnection): Promise<void> {
    if (pc.signalingState !== 'have-local-offer') return;
    try {
      await pc.setLocalDescription({ type: 'rollback' });
    } catch {
      // Browsers without rollback accept a new offer over the pending one.
    }
  }

  private async sendStartOffer(): Promise<void> {
    const pc = this.pc;
    if (!pc || pc.signalingState === 'closed') return;
    try {
      await this.rollbackPendingOffer(pc);
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      if (this.stopped || this.pc !== pc) return;
      this.requireDirectPath();
      this.sendSignaling({
        type: 'start',
        settings: this.resolvedSettings,
        ...(this.initialBandwidthKbps > 0 ? { initialBandwidthKbps: this.initialBandwidthKbps } : {}),
        sdpOffer: this.directUDP ? filterDirectSDP(offer.sdp ?? '') : offer.sdp ?? '',
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
        ...(this.takeover ? { takeover: true } : {}),
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to create WebRTC offer';
      this.finish('error', msg, true);
    }
  }

  private async sendIceRestartOffer(): Promise<void> {
    const pc = this.pc;
    if (!pc || pc.signalingState === 'closed' || this.iceRestartInFlight) return;
    if (Date.now() - this.lastIceRestartAt < ICE_RESTART_MIN_INTERVAL_MS) return;
    this.iceRestartInFlight = true;
    this.lastIceRestartAt = Date.now();
    try {
      await this.rollbackPendingOffer(pc);
      const offer = await pc.createOffer({ iceRestart: true });
      await pc.setLocalDescription(offer);
      if (this.stopped || this.pc !== pc) return;
      this.requireDirectPath();
      this.sendSignaling({
        type: 'iceRestart',
        sdpOffer: this.directUDP ? filterDirectSDP(offer.sdp ?? '') : offer.sdp ?? '',
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
      });
    } catch {
      // The reconnect loop retries while the grace window is open.
    } finally {
      this.iceRestartInFlight = false;
    }
  }

  private async handleSignalingMessage(msg: SignalingServerMessage): Promise<void> {
    const pc = this.pc;
    if (!pc) return;

    if (msg.type === 'answer') {
      if (msg.sessionId) {
        this.sessionId = msg.sessionId;
      }
      this.takeover = false;
      if (pc.signalingState !== 'have-local-offer') {
        return; // Answers an offer this client has already replaced.
      }
      try {
        await pc.setRemoteDescription({
          type: 'answer',
          sdp: this.directUDP ? filterDirectSDP(msg.sdpAnswer) : msg.sdpAnswer,
        });
      } catch {
        // The answer does not fit this peer connection, so start a clean one.
        if (this.pc === pc) {
          this.rebuildPeerConnection();
        }
        return;
      }
      if (this.stopped || this.pc !== pc) return;
      this.hasRemoteDescription = true;
      const queued = this.pendingIceCandidates.splice(0);
      for (const candidate of queued) {
        await pc.addIceCandidate(candidate).catch(() => {});
      }
      return;
    }

    if (msg.type === 'reset') {
      this.rebuildPeerConnection();
      return;
    }

    if (msg.type === 'ice') {
      if (this.directUDP && !isDirectCandidate(msg.candidate.candidate ?? '')) return;
      if (!this.hasRemoteDescription) {
        this.pendingIceCandidates.push(msg.candidate);
      } else {
        await pc.addIceCandidate(msg.candidate).catch(() => {});
      }
      return;
    }

    if (msg.type === 'status') {
      switch (msg.state) {
        case 'streaming':
          if (this.directUDP && !this.directVerified) break;
          this.graceStartedAt = null;
          this.reconnectAttempts = 0;
          this.callbacks.onStatus?.('streaming', msg.message);
          break;
        case 'grace':
          if (this.graceStartedAt === null) {
            this.graceStartedAt = Date.now();
          }
          this.callbacks.onStatus?.('grace', msg.message);
          break;
        case 'busy':
          // Wait for the user to decide; reconnecting would only ask again.
          this.awaitingUser = true;
          this.clearDirectTimeout();
          if (this.reconnectTimer !== null) {
            clearTimeout(this.reconnectTimer);
            this.reconnectTimer = null;
          }
          this.callbacks.onStatus?.('busy', msg.message);
          break;
        case 'ended':
          this.finish(msg.state, this.directTimer !== null ? DIRECT_CONNECTION_FAILED : msg.message);
          break;
        case 'error':
        case 'superseded':
          // Terminal: the server no longer has this session for us.
          this.finish(msg.state, msg.message);
          break;
        default:
          this.callbacks.onStatus?.(msg.state, msg.message);
      }
    }
  }

  /** Replaces the peer connection and re-attaches to the session with a fresh offer. */
  private rebuildPeerConnection(): void {
    if (this.stopped) return;
    this.peerRebuilds += 1;
    if (this.peerRebuilds > MAX_PEER_REBUILDS) {
      this.finish('error', 'Could not re-establish the stream', true);
      return;
    }
    this.closePeerConnection();
    this.setupPeerConnection();
    void this.sendStartOffer();
  }

  private sendSignaling(msg: SignalingClientMessage): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    this.ws.send(JSON.stringify(msg));
  }

  private mediaIsFlowing(): boolean {
    const state = this.pc?.iceConnectionState;
    return state === 'connected' || state === 'completed';
  }

  private mediaNeedsRecovery(): boolean {
    const pc = this.pc;
    if (!pc) return false;
    return (
      pc.iceConnectionState === 'disconnected' ||
      pc.iceConnectionState === 'failed' ||
      pc.connectionState === 'failed'
    );
  }

  private async ensureConnected(): Promise<void> {
    if (this.stopped || this.awaitingUser) return;

    const wsState = this.ws?.readyState;
    if (wsState === WebSocket.CONNECTING) return;
    if (wsState !== WebSocket.OPEN) {
      this.connectWebSocket();
      return;
    }
    if (this.mediaNeedsRecovery()) {
      await this.sendIceRestartOffer();
    }
  }

  /**
   * The WebSocket closed. Media runs over WebRTC and is often unaffected, in
   * which case the socket is re-established without interrupting the user.
   */
  private handleSignalingLost(): void {
    if (this.stopped) return;
    if (this.mediaIsFlowing()) {
      this.scheduleReconnect();
      return;
    }
    this.markGraceAndRecover();
  }

  private markGraceAndRecover(): void {
    if (this.stopped || this.awaitingUser) return;

    const now = Date.now();
    if (this.graceStartedAt === null) {
      this.graceStartedAt = now;
      this.callbacks.onStatus?.('grace', 'Reconnecting stream...');
    }

    if (now - this.graceStartedAt > GRACE_WINDOW_MS) {
      this.finish(
        'error',
        this.directUDP ? DIRECT_CONNECTION_FAILED :
          this.sessionId ? 'Reconnect grace window expired' : 'Could not reach the RPlay server',
        true,
      );
      return;
    }

    this.scheduleReconnect();
  }

  private scheduleReconnect(): void {
    if (this.stopped || this.reconnectTimer !== null) return;

    const delay = Math.min(
      RECONNECT_MAX_DELAY_MS,
      RECONNECT_INITIAL_DELAY_MS * Math.pow(1.5, this.reconnectAttempts),
    );
    this.reconnectAttempts += 1;

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.stopped || this.awaitingUser) return;

      const wsState = this.ws?.readyState;
      if (wsState !== WebSocket.OPEN && wsState !== WebSocket.CONNECTING) {
        this.connectWebSocket();
      } else if (wsState === WebSocket.OPEN && this.mediaNeedsRecovery()) {
        void this.sendIceRestartOffer();
      }

      // Keep checking until signaling and media are both healthy again.
      if (this.ws?.readyState !== WebSocket.OPEN || this.mediaNeedsRecovery()) {
        if (this.graceStartedAt !== null) {
          this.markGraceAndRecover();
        } else {
          this.scheduleReconnect();
        }
      }
    }, delay);
  }

  private async acquireWakeLock(): Promise<void> {
    if (this.stopped || typeof navigator === 'undefined') return;
    if (this.wakeLock && !this.wakeLock.released) return;

    const nav = navigator as unknown as NavigatorWakeLockLike;
    if (!nav.wakeLock || typeof nav.wakeLock.request !== 'function') {
      return;
    }

    try {
      this.wakeLock = await nav.wakeLock.request('screen');
    } catch {
      // WakeLock may fail on low battery or unsupported contexts.
    }
  }

  private startStatsLoop(): void {
    this.prevStatsTimeMs = performance.now();
    this.statsTimer = setInterval(() => {
      void this.pollStats();
    }, STATS_INTERVAL_MS);
  }

  private requireDirectPath(): void {
    if (!this.directUDP) return;
    this.directVerified = false;
    if (this.directTimer !== null) return;
    this.directTimer = setTimeout(() => this.finish('error', DIRECT_CONNECTION_FAILED, true), GRACE_WINDOW_MS);
  }

  private clearDirectTimeout(): void {
    if (this.directTimer !== null) clearTimeout(this.directTimer);
    this.directTimer = null;
  }

  private async pollStats(): Promise<void> {
    if (this.stopped || !this.pc) return;
    const pc = this.pc;

    let report: RTCStatsReport;
    try {
      report = await pc.getStats();
    } catch {
      return;
    }
    if (this.stopped || this.pc !== pc) return;
    if (this.directUDP && !this.awaitingUser && this.mediaIsFlowing()) {
      const path = selectedDirectPath(report);
      if (path === 'blocked') {
        this.finish('error', DIRECT_CONNECTION_FAILED, true);
        return;
      }
      if (path === 'pending') {
        this.requireDirectPath();
      } else if (pc.connectionState === 'connected' && !this.directVerified) {
        this.directVerified = true;
        this.clearDirectTimeout();
        this.peerRebuilds = 0;
        this.reconnectAttempts = 0;
        this.graceStartedAt = null;
        this.callbacks.onStatus?.('streaming');
      }
    }

    const nowMs = performance.now();
    const dtSec = Math.max(0.001, (nowMs - this.prevStatsTimeMs) / 1000);

    let fps = 0;
    let jitterMs = 0;
    let bitrateKbps = 0;
    let packetLossPct = 0;
    let rttMs = 0;
    let codec = '';
    let resolution = '';

    const codecs = new Map<string, string>();
    report.forEach((stat) => {
      if (stat.type === 'codec') {
        const mime = (stat as { mimeType?: string }).mimeType;
        if (mime) {
          codecs.set(stat.id, mime.replace(/^video\//i, ''));
        }
      }
    });

    report.forEach((stat) => {
      if (stat.type === 'inbound-rtp') {
        const rtp = stat as RTCInboundRtpStreamStats & {
          mediaType?: string;
          frameWidth?: number;
          frameHeight?: number;
          framesPerSecond?: number;
          framesDecoded?: number;
          bytesReceived?: number;
          packetsReceived?: number;
          packetsLost?: number;
          jitter?: number;
          codecId?: string;
        };
        const kind = rtp.kind ?? rtp.mediaType;
        if (kind !== 'video') {
          if (typeof rtp.jitter === 'number' && jitterMs === 0) {
            jitterMs = Number((rtp.jitter * 1000).toFixed(1));
          }
          return;
        }

        if (typeof rtp.framesPerSecond === 'number') {
          fps = Math.round(rtp.framesPerSecond);
        } else if (typeof rtp.framesDecoded === 'number') {
          const dFrames = Math.max(0, rtp.framesDecoded - this.prevFramesDecoded);
          fps = Math.round(dFrames / dtSec);
        }
        if (typeof rtp.framesDecoded === 'number') {
          this.prevFramesDecoded = rtp.framesDecoded;
        }

        if (typeof rtp.jitter === 'number') {
          jitterMs = Number((rtp.jitter * 1000).toFixed(1));
        }

        if (typeof rtp.bytesReceived === 'number') {
          const dBytes = Math.max(0, rtp.bytesReceived - this.prevBytesReceived);
          bitrateKbps = Math.round((dBytes * 8) / dtSec / 1000);
          this.prevBytesReceived = rtp.bytesReceived;
        }

        const rx = rtp.packetsReceived ?? 0;
        const lost = rtp.packetsLost ?? 0;
        const dRx = Math.max(0, rx - this.prevPacketsReceived);
        const dLost = Math.max(0, lost - this.prevPacketsLost);
        this.prevPacketsReceived = rx;
        this.prevPacketsLost = lost;
        if (dRx + dLost > 0) {
          packetLossPct = Number(((dLost / (dRx + dLost)) * 100).toFixed(2));
        }

        if (rtp.frameWidth && rtp.frameHeight) {
          resolution = `${rtp.frameWidth}x${rtp.frameHeight}`;
        }
        if (rtp.codecId && codecs.has(rtp.codecId)) {
          codec = codecs.get(rtp.codecId) ?? '';
        }
      } else if (stat.type === 'candidate-pair') {
        const pair = stat as RTCIceCandidatePairStats;
        if (
          (pair.state === 'succeeded' || pair.nominated) &&
          typeof pair.currentRoundTripTime === 'number'
        ) {
          rttMs = Math.round(pair.currentRoundTripTime * 1000);
        }
      }
    });

    if (this.hevcRenderer) {
      const hevcStats = this.hevcRenderer.pollStats(dtSec);
      fps = hevcStats.fps;
      bitrateKbps = hevcStats.bitrateKbps;
      resolution = hevcStats.resolution || this.settings.resolution;
      codec = hevcStats.codec;
    }

    this.prevStatsTimeMs = nowMs;
    this.callbacks.onStats?.({
      fps,
      rttMs,
      jitterMs,
      bitrateKbps,
      packetLossPct,
      codec,
      resolution,
    });
  }
}
