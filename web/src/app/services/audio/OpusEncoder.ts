/**
 * libopus 编码器封装。
 *
 * 用 Emscripten 编译的 libopus.js（844KB，位于 public/static/vendor/libopus.js），
 * 直接调 C 函数而不是走某个 npm 包 —— 上行必须严格控制帧长和比特率，
 * 现成的 JS 封装大多不给这个粒度。
 *
 * 服务端要的是**裸 Opus 帧**，没有任何封装头，一帧一个 WebSocket binary message。
 */

interface LibopusModule {
  _opus_encoder_get_size(channels: number): number;
  _opus_encoder_init(ptr: number, rate: number, channels: number, application: number): number;
  _opus_encoder_ctl(ptr: number, request: number, value: number): number;
  _opus_encode(ptr: number, pcm: number, frameSize: number, out: number, maxBytes: number): number;
  _malloc(size: number): number;
  _free(ptr: number): void;
  HEAP16: Int16Array;
  HEAPU8: Uint8Array;
}

/**
 * 这份 libopus.js 是 MODULARIZE 构建，文件末尾自己执行了 `Module.instance = Module()`。
 * 所以真正的实例挂在 `window.Module.instance` 上，而不是 `window.ModuleInstance`
 * （该构建中挂载在全局 Module 上而非独立导出）。
 * 已在浏览器实测：initRc=0，编 100 帧全部有效，60ms 帧耗时 5.8ms。
 */
type LibopusFactory = { instance?: LibopusModule } & ((opts?: unknown) => LibopusModule);

declare global {
  interface Window {
    Module?: LibopusFactory;
    ModuleInstance?: LibopusModule;
  }
}

function pickInstance(): LibopusModule | null {
  const candidates: Array<LibopusModule | undefined> = [
    window.Module?.instance,
    window.ModuleInstance,
    window.Module as unknown as LibopusModule | undefined,
  ];
  for (const m of candidates) {
    if (
      m &&
      typeof m._opus_encoder_init === 'function' &&
      typeof m._malloc === 'function' &&
      m.HEAP16 &&
      m.HEAPU8
    ) {
      return m;
    }
  }
  return null;
}

/** OPUS_APPLICATION_AUDIO。语音用 2048(VOIP) 会削掉高频，人声偏闷 */
const OPUS_APPLICATION_AUDIO = 2049;
const CTL_SET_BITRATE = 4002;
const CTL_SET_COMPLEXITY = 4010;
const CTL_RESET_STATE = 4028;

const DEFAULT_BITRATE = 32_000;
const DEFAULT_COMPLEXITY = 5;
const MAX_PACKET_BYTES = 4000;

let modulePromise: Promise<LibopusModule> | null = null;

/** 加载 libopus。多次调用共享同一个实例；失败时清缓存以允许下次重试 */
export function loadLibopus(): Promise<LibopusModule> {
  const existingNow = pickInstance();
  if (existingNow) return Promise.resolve(existingNow);
  if (modulePromise) return modulePromise;

  const base = ((import.meta.env.BASE_URL as string | undefined) || '/').replace(/\/$/, '');
  const url = (import.meta.env.VITE_LIBOPUS_URL as string) || `${base}/static/vendor/libopus.js`;

  modulePromise = new Promise<LibopusModule>((resolve, reject) => {
    const existing = pickInstance();
    if (existing) {
      resolve(existing);
      return;
    }

    const script = document.createElement('script');
    script.src = url;
    script.async = true;

    script.onload = () => {
      // Emscripten runtime 初始化是异步的，轮询等它把导出挂上
      const started = Date.now();
      const poll = () => {
        const m = pickInstance();
        if (m) {
          resolve(m);
          return;
        }
        if (Date.now() - started > 10_000) {
          script.remove();
          reject(new Error('libopus runtime 初始化超时'));
          return;
        }
        setTimeout(poll, 50);
      };
      poll();
    };

    script.onerror = () => {
      script.remove();
      reject(new Error(`libopus 加载失败: ${url}`));
    };
    document.head.appendChild(script);
  }).catch((err) => {
    modulePromise = null;
    throw err;
  });

  return modulePromise;
}

export interface OpusEncoderOptions {
  sampleRate?: number;
  channels?: number;
  /** 毫秒。服务端默认 60ms */
  frameDuration?: number;
  bitrate?: number;
  complexity?: number;
}

export class OpusEncoder {
  private mod: LibopusModule | null = null;
  private encoderPtr = 0;
  private pcmPtr = 0;
  private outPtr = 0;

  readonly sampleRate: number;
  readonly channels: number;
  readonly frameDuration: number;
  /** 每帧样本数 = sampleRate × frameDuration / 1000 */
  readonly frameSize: number;

  private readonly bitrate: number;
  private readonly complexity: number;

  constructor(opts: OpusEncoderOptions = {}) {
    this.sampleRate = opts.sampleRate ?? 16000;
    this.channels = opts.channels ?? 1;
    this.frameDuration = opts.frameDuration ?? 60;
    this.frameSize = (this.sampleRate * this.frameDuration) / 1000;
    this.bitrate = opts.bitrate ?? DEFAULT_BITRATE;
    this.complexity = opts.complexity ?? DEFAULT_COMPLEXITY;
  }

  get isReady(): boolean {
    return this.encoderPtr !== 0;
  }

  async init(): Promise<void> {
    if (this.encoderPtr) return;
    const mod = await loadLibopus();
    this.mod = mod;

    const size = mod._opus_encoder_get_size(this.channels);
    this.encoderPtr = mod._malloc(size);
    const rc = mod._opus_encoder_init(
      this.encoderPtr,
      this.sampleRate,
      this.channels,
      OPUS_APPLICATION_AUDIO,
    );
    if (rc !== 0) {
      mod._free(this.encoderPtr);
      this.encoderPtr = 0;
      throw new Error(`opus_encoder_init 失败: ${rc}`);
    }

    mod._opus_encoder_ctl(this.encoderPtr, CTL_SET_BITRATE, this.bitrate);
    mod._opus_encoder_ctl(this.encoderPtr, CTL_SET_COMPLEXITY, this.complexity);

    this.pcmPtr = mod._malloc(this.frameSize * this.channels * 2);
    this.outPtr = mod._malloc(MAX_PACKET_BYTES);
  }

  /** 编一帧。传入的 Float32 长度必须等于 frameSize */
  encode(pcm: Float32Array): Uint8Array | null {
    const mod = this.mod;
    if (!mod || !this.encoderPtr) return null;
    if (pcm.length !== this.frameSize) return null;

    // Float32 [-1,1] → Int16，写进 WASM 堆
    const heap16Offset = this.pcmPtr >> 1;
    for (let i = 0; i < pcm.length; i++) {
      const s = Math.max(-1, Math.min(1, pcm[i]));
      mod.HEAP16[heap16Offset + i] = s < 0 ? s * 0x8000 : s * 0x7fff;
    }

    const len = mod._opus_encode(
      this.encoderPtr,
      this.pcmPtr,
      this.frameSize,
      this.outPtr,
      MAX_PACKET_BYTES,
    );
    if (len <= 0) return null;

    // 必须拷贝：HEAPU8 是 WASM 堆视图，下一帧就被覆写
    return new Uint8Array(mod.HEAPU8.subarray(this.outPtr, this.outPtr + len));
  }

  /** 编一段静音帧。收尾补帧用 */
  encodeSilence(): Uint8Array | null {
    return this.encode(new Float32Array(this.frameSize));
  }

  reset(): void {
    if (this.mod && this.encoderPtr) {
      this.mod._opus_encoder_ctl(this.encoderPtr, CTL_RESET_STATE, 0);
    }
  }

  destroy(): void {
    const mod = this.mod;
    if (!mod) return;
    if (this.pcmPtr) mod._free(this.pcmPtr);
    if (this.outPtr) mod._free(this.outPtr);
    if (this.encoderPtr) mod._free(this.encoderPtr);
    this.pcmPtr = 0;
    this.outPtr = 0;
    this.encoderPtr = 0;
    this.mod = null;
  }
}
