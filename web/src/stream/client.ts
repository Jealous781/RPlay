import type {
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

export interface StreamCallbacks {
  onStatus?: (state: SessionStreamState, message?: string) => void;
  onStats?: (stats: StreamStats) => void;
  onControl?: (msg: ControlServerMessage) => void;
}

export interface StreamSessionOptions {
  consoleId: string;
  settings: StreamSettings;
  videoEl: HTMLVideoElement;
  canvasEl?: HTMLCanvasElement | null;
  callbacks?: StreamCallbacks;
  iceServers?: RTCIceServer[];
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

export class StreamSession {
  private readonly consoleId: string;
  private readonly settings: StreamSettings;
  private readonly videoEl: HTMLVideoElement;
  private readonly canvasEl: HTMLCanvasElement | null;
  private readonly callbacks: StreamCallbacks;
  private readonly iceServers: RTCIceServer[];

  private pc: RTCPeerConnection | null = null;
  private ws: WebSocket | null = null;
  private inputChannel: RTCDataChannel | null = null;
  private controlChannel: RTCDataChannel | null = null;
  private micChannel: RTCDataChannel | null = null;
  private videoChannel: RTCDataChannel | null = null;
  private micCapturer: MicCapturer | null = null;
  private hevcRenderer: HevcVideoRenderer | null = null;
  private fallbackStream: MediaStream | null = null;

  private audioCtx: AudioContext | null = null;
  private wakeLock: WakeLockSentinelLike | null = null;

  private statsTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;

  private stopped = false;
  private startedSession = false;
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
      void this.ensureConnected();
    }
  };

  constructor(options: StreamSessionOptions) {
    this.consoleId = options.consoleId;
    this.settings = options.settings;
    this.videoEl = options.videoEl;
    this.canvasEl = options.canvasEl ?? null;
    this.callbacks = options.callbacks ?? {};
    this.iceServers = options.iceServers ?? [];
  }

  async start(): Promise<void> {
    if (this.stopped) {
      throw new Error('StreamSession has already been stopped');
    }

    this.callbacks.onStatus?.('connecting');
    document.addEventListener('visibilitychange', this.handleVisibilityChange);

    this.setupPeerConnection();
    this.startStatsLoop();
    this.connectWebSocket(false);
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
      this.micCapturer?.stop();
      this.micCapturer = null;
      this.sendControl({ type: 'mic', enabled: false });
      return;
    }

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
      capturer.stop();
      throw err;
    }

    if (this.micCapturer !== capturer || !this.pc) {
      capturer.stop();
      return;
    }
    this.sendControl({ type: 'mic', enabled: true });
  }

  stop(): void {
    if (this.stopped) return;
    this.stopped = true;

    document.removeEventListener('visibilitychange', this.handleVisibilityChange);

    if (this.statsTimer !== null) {
      clearInterval(this.statsTimer);
      this.statsTimer = null;
    }
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    this.sendSignaling({ type: 'stop' });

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

    this.micCapturer?.stop();
    this.micCapturer = null;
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
      this.pc.close();
      this.pc = null;
    }

    if (this.wakeLock && !this.wakeLock.released) {
      void this.wakeLock.release().catch(() => {});
    }
    this.wakeLock = null;

    if (this.audioCtx) {
      void this.audioCtx.close().catch(() => {});
      this.audioCtx = null;
    }

    this.fallbackStream = null;
    this.videoEl.srcObject = null;
    this.callbacks.onStatus?.('ended');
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
          onError: (msg) => this.callbacks.onStatus?.('error', msg),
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
      this.sendSignaling({
        type: 'ice',
        candidate: ev.candidate.toJSON(),
      });
    };

    pc.oniceconnectionstatechange = () => {
      if (this.stopped || !this.pc) return;
      const state = this.pc.iceConnectionState;

      if (state === 'connected' || state === 'completed') {
        this.graceStartedAt = null;
        this.reconnectAttempts = 0;
      } else if (state === 'disconnected' || state === 'failed') {
        this.markGraceAndRecover();
      }
    };
  }

  private connectWebSocket(isIceRestart: boolean): void {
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
      if (isIceRestart && this.startedSession) {
        void this.sendIceRestartOffer();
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
      this.markGraceAndRecover();
    };
  }

  private async sendStartOffer(): Promise<void> {
    if (!this.pc || this.pc.signalingState === 'closed') return;
    try {
      const offer = await this.pc.createOffer();
      await this.pc.setLocalDescription(offer);
      this.startedSession = true;
      this.sendSignaling({
        type: 'start',
        settings: this.settings,
        sdpOffer: offer.sdp ?? '',
      });
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to create WebRTC offer';
      this.callbacks.onStatus?.('error', msg);
    }
  }

  private async sendIceRestartOffer(): Promise<void> {
    if (!this.pc || this.pc.signalingState === 'closed') return;
    try {
      const offer = await this.pc.createOffer({ iceRestart: true });
      await this.pc.setLocalDescription(offer);
      this.sendSignaling({
        type: 'iceRestart',
        sdpOffer: offer.sdp ?? '',
      });
    } catch {
      // Let reconnect loop retry if still within grace window.
    }
  }

  private async handleSignalingMessage(msg: SignalingServerMessage): Promise<void> {
    if (!this.pc) return;

    if (msg.type === 'answer') {
      await this.pc.setRemoteDescription({
        type: 'answer',
        sdp: msg.sdpAnswer,
      });
      this.hasRemoteDescription = true;
      const queued = this.pendingIceCandidates.splice(0);
      for (const candidate of queued) {
        await this.pc.addIceCandidate(candidate).catch(() => {});
      }
      return;
    }

    if (msg.type === 'ice') {
      if (!this.hasRemoteDescription) {
        this.pendingIceCandidates.push(msg.candidate);
      } else {
        await this.pc.addIceCandidate(msg.candidate).catch(() => {});
      }
      return;
    }

    if (msg.type === 'status') {
      if (msg.state === 'streaming') {
        this.graceStartedAt = null;
        this.reconnectAttempts = 0;
      } else if (msg.state === 'grace' && this.graceStartedAt === null) {
        this.graceStartedAt = Date.now();
      }
      this.callbacks.onStatus?.(msg.state, msg.message);
      if (msg.state === 'ended' || msg.state === 'error') {
        if (this.reconnectTimer !== null) {
          clearTimeout(this.reconnectTimer);
          this.reconnectTimer = null;
        }
      }
    }
  }

  private sendSignaling(msg: SignalingClientMessage): void {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return;
    }
    this.ws.send(JSON.stringify(msg));
  }

  private async ensureConnected(): Promise<void> {
    if (this.stopped) return;

    const wsOpen = this.ws?.readyState === WebSocket.OPEN;
    const iceState = this.pc?.iceConnectionState;

    if (!wsOpen) {
      this.connectWebSocket(this.startedSession);
      return;
    }

    if (iceState === 'disconnected' || iceState === 'failed') {
      await this.sendIceRestartOffer();
    }
  }

  private markGraceAndRecover(): void {
    if (this.stopped) return;

    const now = Date.now();
    if (this.graceStartedAt === null) {
      this.graceStartedAt = now;
      this.callbacks.onStatus?.('grace', 'Reconnecting stream...');
    }

    if (now - this.graceStartedAt > GRACE_WINDOW_MS) {
      this.callbacks.onStatus?.('error', 'Reconnect grace window expired');
      this.stop();
      return;
    }

    if (this.reconnectTimer !== null) {
      return;
    }

    const delay = Math.min(
      RECONNECT_MAX_DELAY_MS,
      RECONNECT_INITIAL_DELAY_MS * Math.pow(1.5, this.reconnectAttempts),
    );
    this.reconnectAttempts += 1;

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (this.stopped) return;

      if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
        this.connectWebSocket(this.startedSession);
      } else if (
        this.pc &&
        (this.pc.iceConnectionState === 'disconnected' || this.pc.iceConnectionState === 'failed')
      ) {
        void this.sendIceRestartOffer();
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

  private async pollStats(): Promise<void> {
    if (this.stopped || !this.pc) return;

    let report: RTCStatsReport;
    try {
      report = await this.pc.getStats();
    } catch {
      return;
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
