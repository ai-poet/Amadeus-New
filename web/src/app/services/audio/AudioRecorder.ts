import { openMicrophone } from '@/app/platform/media';
import { OpusEncoder } from './OpusEncoder';

/**
 * 麦克风采集 → Opus 帧。
 *
 * 采集链路：getUserMedia(EC/NS/AGC) → AudioContext → AudioWorklet 定长分帧
 *          → 线性插值重采样（浏览器没给到 16k 时）→ OpusEncoder → 回调
 *
 * 收尾时会补一小段静音帧：ASR 对结尾的短促音节容易吃掉，补帧能显著减少
 * 「最后两个字没识别到」的情况。
 */

export interface RecorderOptions {
  sampleRate?: number;
  frameDuration?: number;
  /** 停止时补多少帧静音。15 帧 × 60ms = 900ms */
  tailSilenceFrames?: number;
  onFrame: (frame: Uint8Array) => void;
  /** 0~1 的音量包络，给 UI 波形用 */
  onLevel?: (level: number) => void;
  onError?: (err: Error) => void;
}

export class AudioRecorder {
  private ctx: AudioContext | null = null;
  private stream: MediaStream | null = null;
  private source: MediaStreamAudioSourceNode | null = null;
  private worklet: AudioWorkletNode | null = null;
  private processor: ScriptProcessorNode | null = null;
  private sink: GainNode | null = null;
  private encoder: OpusEncoder | null = null;
  private recording = false;
  private muted = false;

  /** 浏览器不保证给到请求的采样率，拿不到就得自己重采样 */
  private resampleRatio = 1;
  private residual: Float32Array = new Float32Array(0);

  private readonly targetRate: number;
  private readonly frameDuration: number;
  private readonly tailFrames: number;

  constructor(private readonly opts: RecorderOptions) {
    this.targetRate = opts.sampleRate ?? 16000;
    this.frameDuration = opts.frameDuration ?? 60;
    this.tailFrames = opts.tailSilenceFrames ?? 15;
  }

  get isRecording(): boolean {
    return this.recording;
  }

  async start(): Promise<void> {
    if (this.recording) return;
    try {
      await this.startInner();
    } catch (e) {
      // getUserMedia 之后任一步失败（libopus 拉不到、worklet 404、
      // AudioContext 不支持 16k）都必须收干净：不然 MediaStream 的 track
      // 没人 stop，系统麦克风指示灯常亮、下次 getUserMedia 可能直接失败
      this.teardown();
      throw e;
    }
  }

  private async startInner(): Promise<void> {
    this.stream = await openMicrophone({
      echoCancellation: true,
      noiseSuppression: true,
      autoGainControl: true,
      channelCount: 1,
      sampleRate: this.targetRate,
    });

    const AudioCtx =
      globalThis.AudioContext ||
      (globalThis as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AudioCtx) {
      throw new Error('当前浏览器不支持音频处理，请更换浏览器后重试。');
    }

    // Firefox 在 MediaStream 采样率（通常 48k）与指定 16k AudioContext 不一致时，
    // createMediaStreamSource 会抛 NotSupportedError；统一回退到原生采样率再线性重采样。
    let ctx: AudioContext | null = null;
    let source: MediaStreamAudioSourceNode | null = null;
    try {
      ctx = new AudioCtx({ sampleRate: this.targetRate });
      source = ctx.createMediaStreamSource(this.stream);
    } catch {
      void ctx?.close().catch(() => {});
      ctx = new AudioCtx();
      source = ctx.createMediaStreamSource(this.stream);
    }
    this.ctx = ctx;
    this.source = source;

    // iOS/部分 Android 上 AudioContext 初始是 suspended，必须显式 resume
    if (ctx.state === 'suspended') await ctx.resume();

    this.resampleRatio = ctx.sampleRate / this.targetRate;

    this.encoder = new OpusEncoder({
      sampleRate: this.targetRate,
      channels: 1,
      frameDuration: this.frameDuration,
    });
    await this.encoder.init();

    // WebKit/部分浏览器按 destination 拉取音频图：必须接到静音 GainNode → destination，
    // 否则 0 输出的孤立节点不会被调度执行 process()
    const sink = ctx.createGain();
    sink.gain.value = 0;
    sink.connect(ctx.destination);
    this.sink = sink;

    const base = ((import.meta.env.BASE_URL as string | undefined) || '/').replace(/\/$/, '');
    const workletUrl = `${base}/worklets/pcm-capture.js`;
    const workletFrameSize = Math.max(128, Math.round(this.encoder.frameSize * this.resampleRatio));

    let workletReady = false;
    if (ctx.audioWorklet && typeof AudioWorkletNode !== 'undefined') {
      try {
        await ctx.audioWorklet.addModule(workletUrl);
        this.worklet = new AudioWorkletNode(ctx, 'pcm-capture', {
          numberOfInputs: 1,
          numberOfOutputs: 1,
          processorOptions: { frameSize: workletFrameSize },
        });
        this.worklet.port.onmessage = (e: MessageEvent<Float32Array>) => this.onPcm(e.data);
        source.connect(this.worklet);
        this.worklet.connect(sink);
        workletReady = true;
      } catch {
        this.worklet?.disconnect();
        this.worklet = null;
      }
    }

    if (!workletReady) {
      if (typeof ctx.createScriptProcessor !== 'function') {
        throw new Error('当前浏览器不支持音频处理，请用 HTTPS 或 localhost 打开，或更换浏览器。');
      }
      const processor = ctx.createScriptProcessor(4096, 1, 1);
      processor.onaudioprocess = (ev: AudioProcessingEvent) => {
        this.onPcm(new Float32Array(ev.inputBuffer.getChannelData(0)));
      };
      this.processor = processor;
      source.connect(processor);
      processor.connect(sink);
    }

    this.recording = true;
  }

  private onPcm(raw: Float32Array): void {
    const encoder = this.encoder;
    if (!encoder || !this.recording) return;

    const resampled = this.resampleRatio === 1 ? raw : this.resample(raw);
    // 静音在主线程置零并继续送静音 Opus 帧（不通知 worklet 停吐帧，避免电平冻结与服务端无音频超时断连）
    const pcm = this.muted ? new Float32Array(resampled.length) : resampled;

    if (this.opts.onLevel) {
      if (this.muted || pcm.length === 0) {
        this.opts.onLevel(0);
      } else {
        let sum = 0;
        for (let i = 0; i < pcm.length; i++) sum += pcm[i] * pcm[i];
        this.opts.onLevel(Math.min(1, Math.sqrt(sum / pcm.length) * 4));
      }
    }

    // 重采样后长度可能不整除帧长，攒够一帧才编
    const merged = this.residual.length
      ? concat(this.residual, pcm)
      : pcm;

    const size = encoder.frameSize;
    let offset = 0;
    while (merged.length - offset >= size) {
      const frame = merged.subarray(offset, offset + size);
      const encoded = encoder.encode(frame);
      if (encoded) this.opts.onFrame(encoded);
      offset += size;
    }
    this.residual = merged.slice(offset);
  }

  /** 线性插值。语音带宽下听感足够，比多项式插值省一个数量级的 CPU */
  private resample(input: Float32Array): Float32Array {
    if (input.length === 0) return new Float32Array(0);
    const outLen = Math.max(1, Math.round(input.length / this.resampleRatio));
    const out = new Float32Array(outLen);
    const lastIdx = input.length - 1;
    for (let i = 0; i < outLen; i++) {
      const pos = i * this.resampleRatio;
      const idx = Math.min(Math.floor(pos), lastIdx);
      const nextIdx = Math.min(idx + 1, lastIdx);
      const frac = pos - idx;
      const a = input[idx] ?? 0;
      const b = input[nextIdx] ?? a;
      out[i] = a + (b - a) * frac;
    }
    return out;
  }

  /** 停止并补静音尾帧 */
  async stop(): Promise<void> {
    if (!this.recording) return;
    this.recording = false;

    const encoder = this.encoder;
    if (encoder) {
      // 把不足一帧的残留补零凑满，别丢掉最后那点音节
      if (this.residual.length > 0) {
        const padded = new Float32Array(encoder.frameSize);
        padded.set(this.residual.subarray(0, Math.min(this.residual.length, encoder.frameSize)));
        const tail = encoder.encode(padded);
        if (tail) this.opts.onFrame(tail);
      }
      for (let i = 0; i < this.tailFrames; i++) {
        const silence = encoder.encodeSilence();
        if (silence) this.opts.onFrame(silence);
      }
    }

    this.residual = new Float32Array(0);
    this.teardown();
  }

  setMuted(muted: boolean): void {
    this.muted = muted;
    if (muted) this.opts.onLevel?.(0);
  }

  private teardown(): void {
    try {
      if (this.worklet) this.worklet.port.onmessage = null;
      if (this.processor) this.processor.onaudioprocess = null;
      this.source?.disconnect();
      this.worklet?.disconnect();
      this.processor?.disconnect();
      this.sink?.disconnect();
    } catch {
      // 已断开就无所谓
    }
    this.worklet = null;
    this.processor = null;
    this.sink = null;
    this.source = null;

    this.stream?.getTracks().forEach((t) => t.stop());
    this.stream = null;

    void this.ctx?.close().catch(() => {});
    this.ctx = null;

    this.encoder?.destroy();
    this.encoder = null;
  }

  destroy(): void {
    this.recording = false;
    this.muted = false;
    this.residual = new Float32Array(0);
    this.teardown();
  }
}

function concat(a: Float32Array, b: Float32Array): Float32Array {
  const out = new Float32Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}
