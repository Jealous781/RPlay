export const MIC_TARGET_SAMPLE_RATE = 48_000;
export const MIC_FRAME_SAMPLES = 480; // 10 ms @ 48 kHz mono

export function resampleFloatToInt1648k(
  input: Float32Array,
  inputSampleRate: number,
  targetRate = MIC_TARGET_SAMPLE_RATE,
): Int16Array {
  if (input.length === 0) {
    return new Int16Array(0);
  }

  const floatToInt16 = (v: number): number => {
    const clamped = Math.max(-1, Math.min(1, Number.isFinite(v) ? v : 0));
    return clamped < 0 ? Math.round(clamped * 32768) : Math.round(clamped * 32767);
  };

  if (!Number.isFinite(inputSampleRate) || inputSampleRate <= 0 || inputSampleRate === targetRate) {
    const out = new Int16Array(input.length);
    for (let i = 0; i < input.length; i++) {
      out[i] = floatToInt16(input[i]);
    }
    return out;
  }

  const ratio = inputSampleRate / targetRate;
  const outLength = Math.max(1, Math.floor(input.length / ratio));
  const out = new Int16Array(outLength);

  for (let i = 0; i < outLength; i++) {
    const pos = i * ratio;
    const idx = Math.floor(pos);
    const frac = pos - idx;
    const s0 = input[idx] ?? 0;
    const s1 = input[Math.min(idx + 1, input.length - 1)] ?? s0;
    out[i] = floatToInt16(s0 + (s1 - s0) * frac);
  }
  return out;
}

/** Chunks 48 kHz mono Int16 samples into 480-sample (960-byte) frames matching Chiaki's 10 ms Opus encoder. */
export class MicFrameBatcher {
  private readonly pending: number[] = [];

  pushSamples(samples: Int16Array, onFrame: (frameBytes: Uint8Array) => void): void {
    for (let i = 0; i < samples.length; i++) {
      this.pending.push(samples[i]);
    }

    while (this.pending.length >= MIC_FRAME_SAMPLES) {
      const frame = new Int16Array(MIC_FRAME_SAMPLES);
      for (let i = 0; i < MIC_FRAME_SAMPLES; i++) {
        frame[i] = this.pending[i];
      }
      this.pending.splice(0, MIC_FRAME_SAMPLES);
      onFrame(new Uint8Array(frame.buffer, frame.byteOffset, frame.byteLength));
    }
  }

  reset(): void {
    this.pending.length = 0;
  }
}

const MIC_WORKLET_NAME = 'rplay-mic-capture';
const MIC_WORKLET_SOURCE = `
class RPlayMicCaptureProcessor extends AudioWorkletProcessor {
  process(inputs) {
    const channel = inputs[0] && inputs[0][0];
    if (channel && channel.length > 0) {
      const copy = new Float32Array(channel.length);
      copy.set(channel);
      this.port.postMessage(copy, [copy.buffer]);
    }
    return true;
  }
}
registerProcessor('${MIC_WORKLET_NAME}', RPlayMicCaptureProcessor);
`;

export class MicCapturer {
  private stream: MediaStream | null = null;
  private audioCtx: AudioContext | null = null;
  private sourceNode: MediaStreamAudioSourceNode | null = null;
  private workletNode: AudioWorkletNode | null = null;
  private processorNode: ScriptProcessorNode | null = null;
  private gainNode: GainNode | null = null;
  private readonly batcher = new MicFrameBatcher();
  private running = false;
  // Bumped by stop(), so a start() still awaiting permission or audio setup
  // knows to release what it acquired instead of keeping the microphone open.
  private generation = 0;

  constructor(private readonly onFrame: (frameBytes: Uint8Array) => void) {}

  static isSupported(): boolean {
    return (
      typeof navigator !== 'undefined' &&
      Boolean(navigator.mediaDevices && typeof navigator.mediaDevices.getUserMedia === 'function')
    );
  }

  async start(): Promise<void> {
    if (this.running) return;
    if (!MicCapturer.isSupported()) {
      throw new Error('Microphone capture is not supported in this browser');
    }

    const gen = ++this.generation;
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
        channelCount: 1,
        sampleRate: MIC_TARGET_SAMPLE_RATE,
      },
      video: false,
    });
    if (gen !== this.generation) {
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    // Owned from here on: stop() releases it, including when setup below throws.
    this.stream = stream;

    try {
      await this.setUpAudioGraph(stream, gen);
    } catch (err) {
      if (gen === this.generation) {
        this.stop();
      }
      throw err;
    }
  }

  private async setUpAudioGraph(stream: MediaStream, gen: number): Promise<void> {
    const win = window as unknown as {
      AudioContext?: typeof AudioContext;
      webkitAudioContext?: typeof AudioContext;
    };
    const AudioCtx = win.AudioContext ?? win.webkitAudioContext;
    if (!AudioCtx) {
      throw new Error('Web Audio API is unavailable for microphone capture');
    }

    const ctx = new AudioCtx({ sampleRate: MIC_TARGET_SAMPLE_RATE });
    this.audioCtx = ctx;
    if (ctx.state === 'suspended') {
      await ctx.resume().catch(() => {});
    }
    if (gen !== this.generation) {
      return;
    }

    const source = ctx.createMediaStreamSource(stream);
    const silentGain = ctx.createGain();
    silentGain.gain.value = 0;

    this.sourceNode = source;
    this.gainNode = silentGain;
    this.batcher.reset();
    this.running = true;

    const pushInputChunk = (chunk: Float32Array) => {
      if (!this.running) return;
      const samples = resampleFloatToInt1648k(chunk, ctx.sampleRate);
      this.batcher.pushSamples(samples, this.onFrame);
    };

    if (
      typeof AudioWorkletNode === 'function' &&
      ctx.audioWorklet &&
      typeof ctx.audioWorklet.addModule === 'function'
    ) {
      const blob = new Blob([MIC_WORKLET_SOURCE], { type: 'application/javascript' });
      const workletUrl = URL.createObjectURL(blob);
      try {
        await ctx.audioWorklet.addModule(workletUrl);
        if (!this.running) {
          return;
        }
        const worklet = new AudioWorkletNode(ctx, MIC_WORKLET_NAME, {
          numberOfInputs: 1,
          numberOfOutputs: 1,
          channelCount: 1,
        });
        worklet.port.onmessage = (ev: MessageEvent<Float32Array>) => {
          if (ev.data instanceof Float32Array) {
            pushInputChunk(ev.data);
          }
        };
        this.workletNode = worklet;
        source.connect(worklet);
        worklet.connect(silentGain);
        silentGain.connect(ctx.destination);
        return;
      } catch {
        // Fallback to ScriptProcessorNode if CSP or WebKit blocks blob AudioWorklet modules.
        if (!this.running) {
          return;
        }
      } finally {
        URL.revokeObjectURL(workletUrl);
      }
    }

    const processor = ctx.createScriptProcessor(1024, 1, 1);
    this.processorNode = processor;
    processor.onaudioprocess = (ev: AudioProcessingEvent) => {
      pushInputChunk(ev.inputBuffer.getChannelData(0));
    };

    source.connect(processor);
    processor.connect(silentGain);
    silentGain.connect(ctx.destination);
  }

  stop(): void {
    this.generation += 1;
    this.running = false;
    this.batcher.reset();

    if (this.workletNode) {
      this.workletNode.port.onmessage = null;
      this.workletNode.disconnect();
      this.workletNode = null;
    }
    if (this.processorNode) {
      this.processorNode.onaudioprocess = null;
      this.processorNode.disconnect();
      this.processorNode = null;
    }
    if (this.sourceNode) {
      this.sourceNode.disconnect();
      this.sourceNode = null;
    }
    if (this.gainNode) {
      this.gainNode.disconnect();
      this.gainNode = null;
    }
    if (this.stream) {
      this.stream.getTracks().forEach((t) => t.stop());
      this.stream = null;
    }
    if (this.audioCtx) {
      void this.audioCtx.close().catch(() => {});
      this.audioCtx = null;
    }
  }
}
