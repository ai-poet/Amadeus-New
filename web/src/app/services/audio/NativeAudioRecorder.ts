import { AudioBackground, decodePcmFrame } from '@/app/platform/audioBackground';
import { getPrefs } from '@/app/platform/prefs';
import { OpusEncoder } from './OpusEncoder';

/**
 * 原生前台服务采集 → Opus 帧。
 *
 * 与 AudioRecorder（getUserMedia 路径）暴露完全相同的表面，chat store 按
 * 「后台保活」偏好二选一。原生路径的意义在于锁屏后麦克风还活着 ——
 * WebView 的 getUserMedia 在息屏后会被系统掐掉。
 *
 * 原生侧固定 16k / 60ms（960 样本）送帧；服务端要 20ms 帧时靠 residual
 * 缓冲重新切分，逻辑与 web 路径一致。
 */

export interface NativeRecorderOptions {
  sampleRate?: number;
  frameDuration?: number;
  /** 停止时补多少帧静音，作用同 AudioRecorder */
  tailSilenceFrames?: number;
  onFrame: (frame: Uint8Array) => void;
  onLevel?: (level: number) => void;
  onError?: (err: Error) => void;
}

export class NativeAudioRecorder {
  private encoder: OpusEncoder | null = null;
  private recording = false;
  private muted = false;
  private residual: Float32Array = new Float32Array(0);
  private removeListeners: Array<() => Promise<void>> = [];

  private readonly targetRate: number;
  private readonly frameDuration: number;
  private readonly tailFrames: number;

  constructor(private readonly opts: NativeRecorderOptions) {
    this.targetRate = opts.sampleRate ?? 16000;
    this.frameDuration = opts.frameDuration ?? 60;
    this.tailFrames = opts.tailSilenceFrames ?? 15;
  }

  get isRecording(): boolean {
    return this.recording;
  }

  async start(): Promise<void> {
    if (this.recording) return;
    if (this.targetRate !== 16000) {
      // 原生 AudioRecord 固定 16k，采样率对不上宁可报错也不静默送错格式
      throw new Error(`原生采集固定 16kHz，无法提供 ${this.targetRate}Hz`);
    }
    try {
      await this.startInner();
    } catch (e) {
      // activateCapture 等中途失败时已注册的 pcmFrame/captureError 监听
      // 必须摘掉：重试会叠加监听器，每帧被处理多次
      await this.teardown(false);
      throw e;
    }
  }

  private async startInner(): Promise<void> {
    this.encoder = new OpusEncoder({
      sampleRate: this.targetRate,
      channels: 1,
      frameDuration: this.frameDuration,
    });
    await this.encoder.init();

    const pcm = await AudioBackground.addListener('pcmFrame', (e) => {
      this.onPcm(decodePcmFrame(e.data));
    });
    const err = await AudioBackground.addListener('captureError', (e) => {
      this.opts.onError?.(new Error(e.message));
    });
    this.removeListeners = [pcm.remove, err.remove];

    // 两段式：standby 起服务（含权限请求），activate 才真正开麦。
    // Android 15 要求两步都发生在 App 可见时 —— start() 只会从前台交互触发。
    const status = await AudioBackground.startBackground();
    if (!status.running) {
      throw new Error('后台采集服务未能启动');
    }
    await AudioBackground.activateCapture();
    this.recording = true;
  }

  private onPcm(raw: Float32Array): void {
    const encoder = this.encoder;
    if (!encoder || !this.recording) return;

    const pcm = this.muted ? new Float32Array(raw.length) : raw;

    if (this.opts.onLevel) {
      let sum = 0;
      for (let i = 0; i < pcm.length; i++) sum += pcm[i] * pcm[i];
      this.opts.onLevel(Math.min(1, Math.sqrt(sum / pcm.length) * 4));
    }

    // 原生 60ms 帧、目标可能是 20ms：攒进 residual 按编码器帧长重切
    const merged = this.residual.length ? concat(this.residual, pcm) : pcm;
    const size = encoder.frameSize;
    let offset = 0;
    while (merged.length - offset >= size) {
      const encoded = encoder.encode(merged.subarray(offset, offset + size));
      if (encoded) this.opts.onFrame(encoded);
      offset += size;
    }
    this.residual = merged.slice(offset);
  }

  /** 停止采集并补静音尾帧。服务是否退到 standby 由「常驻通知」偏好决定 */
  async stop(): Promise<void> {
    if (!this.recording) return;
    this.recording = false;

    const encoder = this.encoder;
    if (encoder) {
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
    await this.teardown(true);
  }

  setMuted(muted: boolean): void {
    this.muted = muted;
  }

  destroy(): void {
    this.recording = false;
    this.residual = new Float32Array(0);
    void this.teardown(true);
  }

  private async teardown(stopService: boolean): Promise<void> {
    for (const remove of this.removeListeners) {
      await remove().catch(() => {});
    }
    this.removeListeners = [];
    this.encoder?.destroy();
    this.encoder = null;

    if (!stopService) return;
    try {
      await AudioBackground.deactivateCapture();
      // 常驻通知开着就停在 standby（图标保留）；关着就整个撤掉
      if (!getPrefs().persistentNotification) {
        await AudioBackground.stopBackground();
      }
    } catch {
      // 服务已不在就无所谓
    }
  }
}

function concat(a: Float32Array, b: Float32Array): Float32Array {
  const out = new Float32Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}
