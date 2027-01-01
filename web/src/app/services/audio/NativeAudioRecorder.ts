import { nsgoCapabilities, onNsgoEvent } from '@/app/platform/nsgoCore';
import { MicrophoneSession } from '@/app/platform/microphone';
import { AudioBackground, decodePcmFrame } from '@/app/platform/audioBackground';
import { getPrefs } from '@/app/platform/prefs';
import { OpusEncoder } from './OpusEncoder';
import { concatFloat32 } from './pcm';

/**
 * 原生前台服务采集 → Opus 帧。
 *
 * 与 AudioRecorder（getUserMedia 路径）暴露完全相同的表面，chat store 按
 * 「后台保活」偏好二选一。切到后台时停麦，按常驻通知偏好保留待机服务。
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

let sequence = 0;
export class NativeAudioRecorder {
  private readonly sessionId = `${Date.now()}-${++sequence}`;
  private encoder: OpusEncoder | null = null;
  private readonly session = new MicrophoneSession(() => this.teardown());
  private recording = false;
  private epoch?: number;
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
    await this.session.start(() => this.startInner());
  }

  private async startInner(): Promise<void> {
    const encoder = new OpusEncoder({
      sampleRate: this.targetRate,
      channels: 1,
      frameDuration: this.frameDuration,
    });
    await encoder.init().catch((err) => {
      encoder.destroy();
      throw err;
    });
    if (this.session.cancelled) encoder.destroy();
    this.session.check();
    this.encoder = encoder;

    const pcm = await AudioBackground.addListener('pcmFrame', (e) => {
      if (!this.recording || e.epoch !== this.epoch) return;
      try {
        this.onPcm(decodePcmFrame(e.data));
      } catch (error) {
        this.fail(error instanceof Error ? error : new Error('音频编码失败'));
      }
    });
    if (this.session.cancelled) await pcm.remove();
    this.session.check();
    this.removeListeners.push(pcm.remove);
    const err = await AudioBackground.addListener('captureError', (e) => { if (e.epoch === this.epoch) this.fail(new Error(e.message)); });
    if (this.session.cancelled) await err.remove();
    this.session.check();
    this.removeListeners.push(err.remove);

    // Standby/activation resolve only after the host reports the actual state.
    const off = onNsgoEvent<{ owner: string; sessionId: string; epoch: number }>('media.stop', (lease) => {
      if (lease.owner === 'native' && lease.sessionId === this.sessionId &&
          (this.epoch === undefined || this.epoch === lease.epoch)) this.fail(new Error('后台录音已停止'));
    });
    this.removeListeners.push(async () => off());
    const status = await AudioBackground.startBackground();
    this.session.check();
    if (!status.running) throw new Error('后台采集服务未能启动');
    const active = await AudioBackground.activateCapture(this.sessionId);
    this.session.check();
    if (!active.capturing) throw new Error('后台麦克风未能启动');
    if (!Number.isSafeInteger(active.epoch) || (active.epoch ?? 0) <= 0 || active.released) {
      throw new Error('录音代次未确认');
    }
    this.epoch = active.epoch;
    this.recording = true;
    this.session.watchFrames(error => this.fail(error));
  }

  private fail(error: Error): void {
    if (this.session.cancelled) return;
    const started = this.recording;
    void this.destroy().catch(() => {});
    // Startup errors reject start() and allow fallback instead.
    if (started) this.opts.onError?.(error);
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
    const merged = this.residual.length ? concatFloat32(this.residual, pcm) : pcm;
    const size = encoder.frameSize;
    let offset = 0;
    while (merged.length - offset >= size) {
      const encoded = encoder.encode(merged.subarray(offset, offset + size));
      if (encoded) {
        this.session.frameReceived();
        this.opts.onFrame(encoded);
      }
      offset += size;
    }
    this.residual = merged.slice(offset);
  }

  /** 停止采集并补静音尾帧。服务是否退到 standby 由「常驻通知」偏好决定 */
  async stop(): Promise<void> {
    if (!this.recording) return this.destroy();
    this.recording = false;
    try {
      this.flushTail();
    } finally {
      await this.destroy();
    }
  }

  private flushTail(): void {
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
  }

  destroy(): Promise<void> {
    this.recording = false;
    this.muted = false;
    this.residual = new Float32Array(0);
    return this.session.close();
  }

  setMuted(muted: boolean): void {
    this.muted = muted;
  }

  private async teardown(): Promise<void> {
    const removals = this.removeListeners.splice(0).map(async (remove) => {
      try { await remove(); } catch { /* already detached */ }
    });
    try {
      this.encoder?.destroy();
      this.encoder = null;
    } finally {
      // Initiate native release immediately, including on pagehide and
      // startup failure. Listener disposal must not delay this command.
      await Promise.all([...removals, this.releaseService()]);
    }
  }

  private checkReceipt(status: { capturing?: boolean; released?: boolean; epoch?: number }) {
    const missing = nsgoCapabilities()?.mediaLease && this.epoch !== undefined &&
      (status.released !== true || status.epoch !== this.epoch);
    if (missing || status.capturing || status.released === false ||
        (this.epoch !== undefined && status.epoch !== undefined && status.epoch !== this.epoch)) {
      throw new Error('麦克风等待释放确认');
    }
  }

  private async releaseService(): Promise<void> {
    try {
      const status = await AudioBackground.deactivateCapture(this.sessionId, this.epoch);
      this.checkReceipt(status);
    } catch {
      this.checkReceipt(await AudioBackground.stopBackground(this.sessionId, this.epoch));
      return;
    }
    if (!getPrefs().persistentNotification) await AudioBackground.stopBackground(this.sessionId, this.epoch);
  }
}
