import { OpusDecoder } from 'opus-decoder';

/** opus-decoder 只接受这几个采样率。服务端实测会给 16000 或 24000 */
type DecoderSampleRate = 8000 | 12000 | 16000 | 24000 | 48000;

function asDecoderRate(rate: number): DecoderSampleRate {
  const allowed: DecoderSampleRate[] = [8000, 12000, 16000, 24000, 48000];
  return allowed.includes(rate as DecoderSampleRate) ? (rate as DecoderSampleRate) : 16000;
}

/**
 * Opus 帧 → 扬声器，并顺带产出口型驱动信号。
 *
 * 服务端下发的是裸 Opus 帧，格式由**服务端**决定（hello 响应里的 audio_params）：
 * 默认 16k/60ms，agent 用 xiaozhi TTS 时是 24k/20ms。所以解码器不能写死，
 * 必须按握手结果初始化。
 *
 * 播放用 playbackClock 提前调度：每帧算好绝对起始时间依次排进 AudioContext，
 * 而不是等上一帧 onended 再排下一帧 —— 后者在 WebView 里必然出现帧间空隙。
 */

export interface PlayerOptions {
  sampleRate?: number;
  channels?: number;
  /** 0~1 的音量包络，驱动立绘口型 */
  onLevel?: (level: number) => void;
  onPlaybackEnd?: () => void;
}

/** 提前量。太小会因主线程抖动断音，太大则打断响应变迟钝 */
const SCHEDULE_AHEAD_S = 0.08;

/** 帧间空档的容忍窗：网络抖动造成的短暂断流不该被误判成「播完了」 */
const PLAYBACK_END_DEBOUNCE_MS = 150;

/** 电平采样周期。要跟得上音节包络，所以采得密，平滑与节流在后面做 */
const LEVEL_POLL_MS = 50;

/** 电平的指数平滑系数（对齐老版 webview 的 0.3 量级）。
 *
 * 逐帧 RMS 的毛刺非常多 —— 同一个音节内部就能从 0.5 掉到 0.1 再弹回来。
 * 未平滑的值直接喂给三档口型，嘴会在 small/open 之间每 50ms 抖一次，
 * 看着像贴图故障而不是在说话。注意 AnalyserNode 的 smoothingTimeConstant
 * 帮不上忙：它只作用于频域数据，getByteTimeDomainData 拿到的是原始波形。
 */
const LEVEL_SMOOTHING = 0.4;

/**
 * 本机末轮音频内存缓存上限（绝不落盘、可随时清空）：
 * 仅用于「同一句换语气重说」本地微调 playbackRate 重播，避免重新走模型/TTS。
 * 按 24kHz 单声道 25 秒 ≈ 2.4 MiB 封顶，超限即停止追加，防止长播报撑爆内存。
 */
const MAX_REPLAY_SAMPLES = 24_000 * 25;
const MAX_REPLAY_CHUNKS = 1500;
const MIN_REPLAY_RATE = 0.85;
const MAX_REPLAY_RATE = 1.25;

interface ReplayChunk {
  channels: Float32Array[];
  samples: number;
}

export class AudioPlayer {
  private ctx: AudioContext | null = null;
  private decoder: InstanceType<typeof OpusDecoder> | null = null;
  private gain: GainNode | null = null;
  private analyser: AnalyserNode | null = null;
  private levelTimer: ReturnType<typeof setInterval> | null = null;
  /** 上一拍平滑后的电平，见 LEVEL_SMOOTHING */
  private smoothedLevel = 0;
  private endTimer: ReturnType<typeof setTimeout> | null = null;
  private sources = new Set<AudioBufferSourceNode>();

  /**
   * 所有会碰解码器生命周期的异步操作（configure/push/destroy）都排进这条
   * 串行链。没有它，configure 里的 decoder.free() 和 push 里的 decodeFrame
   * 会交错执行 —— 对已释放的 WASM 内存解码，WebView 直接原生崩溃。
   */
  private chain: Promise<unknown> = Promise.resolve();

  private enqueue<T>(fn: () => Promise<T> | T): Promise<T> {
    const p = this.chain.then(fn);
    // 链本身吞错，避免一次失败让后续操作全部拒绝
    this.chain = p.catch(() => {});
    return p;
  }

  private playbackClock = 0;
  /** 打断时让仍在等解码器就绪的旧帧失效。 */
  private playbackVersion = 0;
  private sampleRate: number;
  private channels: number;
  private configured = false;
  private volume = 1;
  private ready = false;
  /** 最近一轮解码后的有界 PCM 内存缓存（绝不落盘） */
  private replayChunks: ReplayChunk[] = [];
  private replaySamples = 0;
  private replayVersion = 0;
  private capturingReplay = false;
  private pendingFrames = 0;
  private replaySampleRate = 16000;
  private replayChannels = 1;

  constructor(private readonly opts: PlayerOptions = {}) {
    this.sampleRate = opts.sampleRate ?? 16000;
    this.channels = opts.channels ?? 1;
  }

  get isReady(): boolean {
    return this.ready;
  }

  get isPlaying(): boolean {
    return this.sources.size > 0 || this.pendingFrames > 0;
  }

  get hasReplayCache(): boolean {
    return this.replayChunks.length > 0 && this.replaySamples > 0;
  }

  /** 开启新一轮 TTS 缓存：清空上一轮的解码样本，防止跨轮拼接 */
  beginReplayTurn(): void {
    this.clearReplayCache();
    this.capturingReplay = true;
  }

  finishReplayTurn(): void {
    this.capturingReplay = false;
  }

  /** 主动清空本机内存音频缓存（登出、切会话、清空记录、销毁时调用） */
  clearReplayCache(): void {
    this.replayVersion++;
    this.capturingReplay = false;
    this.replayChunks = [];
    this.replaySamples = 0;
  }

  /** 只计真正能播放的队列。挂起时音频时钟不走，排了帧也等不到 ended。 */
  get playbackRemainingMs(): number {
    if (this.ctx?.state !== 'running' || !this.sources.size) return 0;
    return Math.max(0, Math.ceil((this.playbackClock - this.ctx.currentTime) * 1000));
  }

  /** 服务端 hello 决定了真实参数，变了要重建解码器（保留已解锁的 AudioContext） */
  configure(sampleRate: number, channels = 1): Promise<void> {
    return this.enqueue(async () => {
      this.configured = true;
      if (this.ready && this.sampleRate === sampleRate && this.channels === channels) return;
      this.sampleRate = sampleRate;
      this.channels = channels;
      this.freeDecoderInner();
      await this.initInner();
    });
  }

  init(): Promise<void> {
    return this.enqueue(() => this.initInner());
  }

  /**
   * 在用户手势同步栈内创建或唤醒 AudioContext，解除浏览器自动播放限制。
   * hello 握手可能早于或晚于首次交互，且 configure() 内部会 await decoder.ready；
   * 必须在同步手势栈里先拿到/resume AudioContext，避免脱离手势后永远处于 suspended。
   */
  unlock(): void {
    this.ensureAudioContext();
    if (!this.ready && !this.decoder) {
      void this.init().catch(() => {});
    }
  }

  private ensureAudioContext(): AudioContext | null {
    if (this.ctx && this.ctx.state !== 'closed') {
      if (this.ctx.state === 'suspended') {
        void this.ctx.resume().catch(() => {});
      }
      return this.ctx;
    }

    const AudioCtx =
      globalThis.AudioContext ||
      (globalThis as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AudioCtx) return null;

    let ctx: AudioContext;
    try {
      ctx = this.configured ? new AudioCtx({ sampleRate: this.sampleRate }) : new AudioCtx();
    } catch {
      ctx = new AudioCtx();
    }
    // 自动播放受限时 resume 可能一直等用户手势，不能堵住解码、重配和销毁的串行链。
    if (ctx.state === 'suspended') void ctx.resume().catch(() => {});
    this.ctx = ctx;

    this.gain = ctx.createGain();
    if (this.gain.gain) this.gain.gain.value = this.volume;
    this.analyser = ctx.createAnalyser();
    this.analyser.fftSize = 256;

    this.gain.connect(this.analyser);
    this.analyser.connect(ctx.destination);

    this.playbackClock = ctx.currentTime;
    return ctx;
  }

  private async initInner(): Promise<void> {
    if (this.ready) return;

    this.decoder = new OpusDecoder({ sampleRate: asDecoderRate(this.sampleRate), channels: this.channels });
    await this.decoder!.ready;

    const ctx = this.ctx && this.ctx.state !== 'closed' ? this.ctx : this.ensureAudioContext();
    if (ctx) this.playbackClock = ctx.currentTime;
    this.ready = true;
  }

  /** 喂一帧裸 Opus */
  push(frame: ArrayBuffer | Uint8Array): Promise<void> {
    const version = this.playbackVersion;
    const replay = this.capturingReplay ? this.replayVersion : -1;
    this.pendingFrames++;
    return this.enqueue(async () => {
      if (!this.ready) await this.initInner();
      if (version === this.playbackVersion) this.pushInner(frame, replay === this.replayVersion);
    }).catch(error => {
      if (replay === this.replayVersion) this.clearReplayCache();
      throw error;
    }).finally(() => { this.pendingFrames--; });
  }

  private pushInner(frame: ArrayBuffer | Uint8Array, cache: boolean): void {
    const ctx = this.ctx && this.ctx.state !== 'closed' ? this.ctx : this.ensureAudioContext();
    const decoder = this.decoder;
    if (!ctx || !decoder || !this.gain) return;
    if (ctx.state === 'suspended') void ctx.resume().catch(() => {});

    const bytes = frame instanceof Uint8Array ? frame : new Uint8Array(frame);

    let decoded: { channelData: Float32Array[]; samplesDecoded: number };
    try {
      decoded = decoder.decodeFrame(bytes);
    } catch {
      // 单帧损坏不该中断整段播放，重播则只接受完整的一轮。
      if (cache) this.clearReplayCache();
      return;
    }
    if (!decoded.samplesDecoded || !decoded.channelData[0] || decoded.channelData.some(c => c.length < decoded.samplesDecoded)) {
      if (cache) this.clearReplayCache();
      return;
    }

    const buffer = ctx.createBuffer(this.channels, decoded.samplesDecoded, this.sampleRate);
    const cachedChannels: Float32Array[] = [];
    for (let ch = 0; ch < this.channels; ch++) {
      const src = decoded.channelData[ch] ?? decoded.channelData[0];
      // 解码器返回的可能挂在 SharedArrayBuffer 上，拷成独立 ArrayBuffer 再写
      const copy = new Float32Array(src.subarray(0, decoded.samplesDecoded));
      buffer.copyToChannel(copy, ch);
      cachedChannels.push(copy);
    }

    if (cache) {
      if (!this.replayChunks.length) {
        this.replaySampleRate = this.sampleRate;
        this.replayChannels = this.channels;
      }
      // 按所有声道计算总量。超限或格式改变后整轮回退，避免重说半句话。
      if (this.replayChunks.length >= MAX_REPLAY_CHUNKS ||
          this.replaySamples + decoded.samplesDecoded > this.sampleRate * 25 ||
          (this.replaySamples + decoded.samplesDecoded) * this.channels > MAX_REPLAY_SAMPLES ||
          this.replaySampleRate !== this.sampleRate || this.replayChannels !== this.channels) {
        this.clearReplayCache();
      } else {
        this.replayChunks.push({ channels: cachedChannels, samples: decoded.samplesDecoded });
        this.replaySamples += decoded.samplesDecoded;
      }
    }

    const src = ctx.createBufferSource();
    src.buffer = buffer;
    src.connect(this.gain);

    // 落后于当前时间就说明前面断流了，重新对齐到「现在 + 提前量」
    const startAt = Math.max(this.playbackClock, ctx.currentTime + SCHEDULE_AHEAD_S);
    src.start(startAt);
    this.playbackClock = startAt + buffer.duration;

    this.sources.add(src);
    // 有新帧在播就把「播完了」的悬案撤掉
    if (this.endTimer) clearTimeout(this.endTimer);
    this.endTimer = null;
    this.startLevelPolling();

    src.onended = () => {
      if (!this.sources.delete(src) || this.sources.size !== 0) return;
      // 防抖：等一小段，帧间空档里下一帧到了就不算播完
      if (this.endTimer) clearTimeout(this.endTimer);
      this.endTimer = setTimeout(() => {
        this.endTimer = null;
        if (this.sources.size !== 0) return;
        this.stopLevelPolling();
        this.opts.onLevel?.(0);
        this.opts.onPlaybackEnd?.();
      }, PLAYBACK_END_DEBOUNCE_MS);
    };
  }

  /**
   * 仅用本机内存缓存以微调语速重播最近一轮音频（不请求网络/TTS）。
   * - 正在播放中直接拒绝（返回 false），绝不抢话打断；
   * - 无缓存或 AudioContext 不可用/受限时安全回退 false，由上层走纯视觉重演。
   */
  replayLast(rate = 1): boolean {
    if (this.sources.size > 0 || this.pendingFrames || this.endTimer !== null || this.capturingReplay) return false;
    if (!this.hasReplayCache) return false;

    try {
      const ctx = this.ctx;
      if (!ctx || !this.gain) return false;
      if (ctx.state === 'suspended') void ctx.resume().catch(() => {});
      if (ctx.state !== 'running') return false;
      const safeRate = Number.isFinite(rate)
        ? Math.min(MAX_REPLAY_RATE, Math.max(MIN_REPLAY_RATE, rate))
        : 1;
      const chCount = Math.max(1, this.replayChannels);
      const total = this.replaySamples;
      const buffer = ctx.createBuffer(chCount, total, this.replaySampleRate);
      for (let ch = 0; ch < chCount; ch++) {
        const merged = new Float32Array(total);
        let offset = 0;
        for (const chunk of this.replayChunks) {
          const src = chunk.channels[ch] ?? chunk.channels[0];
          merged.set(src.subarray(0, chunk.samples), offset);
          offset += chunk.samples;
        }
        buffer.copyToChannel(merged, ch);
      }

      const src = ctx.createBufferSource();
      src.buffer = buffer;
      if (src.playbackRate) {
        src.playbackRate.value = safeRate;
      }
      src.connect(this.gain);

      const startAt = Math.max(this.playbackClock, ctx.currentTime + SCHEDULE_AHEAD_S);
      src.start(startAt);
      this.playbackClock = startAt + buffer.duration / safeRate;

      this.sources.add(src);
      if (this.endTimer) clearTimeout(this.endTimer);
      this.endTimer = null;
      this.startLevelPolling();

      src.onended = () => {
        if (!this.sources.delete(src) || this.sources.size !== 0) return;
        if (this.endTimer) clearTimeout(this.endTimer);
        this.endTimer = setTimeout(() => {
          this.endTimer = null;
          if (this.sources.size !== 0) return;
          this.stopLevelPolling();
          this.opts.onLevel?.(0);
          this.opts.onPlaybackEnd?.();
        }, PLAYBACK_END_DEBOUNCE_MS);
      };
      return true;
    } catch {
      return false;
    }
  }

  /** 打断播放（用户点了 abort，或她被打断） */
  stop(): void {
    if (this.capturingReplay || this.pendingFrames) this.clearReplayCache();
    this.playbackVersion++;
    this.stopSources();
    // reset 内部先 free 再异步重建，不能与下一帧解码或 destroy 交错。
    void this.enqueue(() => this.decoder?.reset()).catch(() => {});
  }

  private stopSources(): void {
    for (const s of this.sources) {
      try {
        s.stop();
      } catch {
        // 还没开始播的会抛，忽略
      }
    }
    this.sources.clear();
    if (this.endTimer) clearTimeout(this.endTimer);
    this.endTimer = null;
    this.stopLevelPolling();
    if (this.ctx) this.playbackClock = this.ctx.currentTime;
    this.opts.onLevel?.(0);
  }

  setVolume(v: number): void {
    this.volume = Math.max(0, Math.min(1, v));
    if (this.gain?.gain) this.gain.gain.value = this.volume;
  }

  /** 口型同步的信号源：RMS 音量包络，指数平滑后输出 */
  private startLevelPolling(): void {
    if (!this.opts.onLevel || this.levelTimer) return;
    const data = new Uint8Array(this.analyser?.frequencyBinCount ?? 128);
    this.levelTimer = setInterval(() => {
      const analyser = this.analyser;
      if (!analyser) return;
      analyser.getByteTimeDomainData(data);
      let sum = 0;
      for (let i = 0; i < data.length; i++) {
        const v = (data[i] - 128) / 128;
        sum += v * v;
      }
      const raw = Math.min(1, Math.sqrt(sum / data.length) * 6.0);
      this.smoothedLevel += LEVEL_SMOOTHING * (raw - this.smoothedLevel);
      this.opts.onLevel?.(this.smoothedLevel);
    }, LEVEL_POLL_MS);
  }

  /** 播放结束就停：20Hz 的常驻轮询在没声音的时候只是白耗电 */
  private stopLevelPolling(): void {
    if (this.levelTimer) clearInterval(this.levelTimer);
    this.levelTimer = null;
    // 平滑状态跟着归零：留着的话下一段话开口会从上次的余量起跳
    this.smoothedLevel = 0;
  }

  private freeDecoderInner(): void {
    this.stopSources();
    try {
      this.decoder?.free();
    } catch {
      // 已释放
    }
    this.decoder = null;
    this.ready = false;
  }

  private async destroyAllInner(): Promise<void> {
    this.freeDecoderInner();
    this.clearReplayCache();
    await this.ctx?.close().catch(() => {});
    this.ctx = null;
    this.gain = null;
    this.analyser = null;
    this.configured = false;
  }

  destroy(): Promise<void> {
    return this.enqueue(() => this.destroyAllInner());
  }
}
