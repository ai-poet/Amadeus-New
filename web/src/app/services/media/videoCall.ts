import { WebMediaLease } from '@/app/platform/mediaLease';
import { getMediaDevices, MEDIA_UNAVAILABLE } from '@/app/platform/media';
import type { ClientMessage } from '@/app/services/websocket/types';

const SIZE = 500;

type FacingMode = 'user' | 'environment';

interface CameraSource {
  stream: MediaStream;
  video: HTMLVideoElement;
  mode: FacingMode;
}

interface VideoCallOptions {
  send: (message: ClientMessage) => void;
  intervalMs?: number;
  now?: () => number;
  onFirstFrame?: () => void;
  onError?: (message: string) => void;
}

function cameraError(cause: unknown): Error {
  if (cause instanceof Error && cause.message === MEDIA_UNAVAILABLE) return cause;
  switch ((cause as { name?: string } | null)?.name) {
    case 'TimeoutError':
      return new Error('摄像头启动超时，请重试。', { cause });
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return new Error('摄像头权限被拒绝，请在浏览器或系统设置中允许使用摄像头。', { cause });
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return new Error('未找到可用的摄像头设备。', { cause });
    case 'NotReadableError':
      return new Error('摄像头被其他应用占用，无法启动。', { cause });
    default:
      return new Error('摄像头启动失败，请检查设备是否连接后重试。', { cause });
  }
}

/** 仅管理摄像头；麦克风和 realtime listen 由通话页独立控制。 */
export class VideoCall {
  private controller: AbortController | null = null;
  private switching: AbortController | null = null;
  private lease?: WebMediaLease;
  private camera: CameraSource | null = null;
  private timer?: ReturnType<typeof setInterval>;

  constructor(private readonly options: VideoCallOptions) {}

  get active(): boolean {
    return this.timer !== undefined;
  }

  get stream(): MediaStream | null {
    return this.camera?.stream ?? null;
  }

  get currentFacingMode(): FacingMode {
    return this.camera?.mode ?? 'user';
  }

  /** 每路采集独立管理监听与资源，切换时旧画面继续供定时器使用。 */
  private async openCamera(mode: FacingMode, controller: AbortController): Promise<CameraSource | null> {
    // Cover permission, metadata and playback. Both callers abort their own
    // controller on rejection, so a late stream cannot start sending frames.
    let timer: ReturnType<typeof setTimeout> | undefined;
    const deadline = new Promise<null>((resolve, reject) => {
      controller.signal.addEventListener('abort', () => resolve(null), { once: true });
      timer = setTimeout(() => reject(new DOMException('', 'TimeoutError')), 30_000);
    });
    try {
      return await Promise.race([this.prepareCamera(mode, controller), deadline]);
    } finally {
      clearTimeout(timer);
    }
  }

  private async prepareCamera(mode: FacingMode, controller: AbortController): Promise<CameraSource | null> {
    const { signal } = controller;
    const devices = getMediaDevices();
    if (!devices) throw new Error(MEDIA_UNAVAILABLE);
    const lease = this.lease!;
    const stream = await lease.openVideo(() => devices.getUserMedia({
      video: { width: { ideal: SIZE }, height: { ideal: SIZE }, facingMode: { ideal: mode } },
      audio: false,
    }));
    lease.track(stream);
    // 授权框不能主动撤回。挂断后才交付的流只能释放，不能覆盖新通话。
    const stopTracks = () => lease.drop(stream);
    if (signal.aborted) {
      stopTracks();
      return null;
    }
    signal.addEventListener('abort', stopTracks, { once: true });
    const video = document.createElement('video');
    signal.addEventListener('abort', () => {
      video.srcObject = null;
      video.remove?.();
    }, { once: true });

    // ideal 并非硬约束：只有一枚摄像头时，浏览器可能仍返回原朝向。
    const actualMode = stream.getTracks()[0]?.getSettings?.().facingMode;
    if (actualMode === 'user' || actualMode === 'environment') mode = actualMode;
    const source = { stream, video, mode };
    if (controller === this.controller) this.camera = source;
    for (const track of stream.getTracks()) {
      const interrupted = () => {
        if (signal.aborted) return;
        if (controller !== this.controller) {
          // 候选设备在就绪前断开，只放弃本次切换。
          controller.abort();
          return;
        }
        this.stop();
        this.options.onError?.('摄像头已断开，请检查设备或权限后重试。');
      };
      track.addEventListener?.('ended', interrupted, { once: true, signal });
      track.addEventListener?.('mute', interrupted, { once: true, signal });
    }
    video.autoplay = true;
    video.playsInline = true;
    video.muted = true;
    video.srcObject = stream;
    if (!video.readyState) {
      await new Promise<void>((resolve, reject) => {
        video.addEventListener('loadedmetadata', () => resolve(), { once: true, signal });
        video.addEventListener('error', reject, { once: true, signal });
        signal.addEventListener('abort', () => resolve(), { once: true });
      });
      if (signal.aborted) return null;
    }
    await video.play();
    return source;
  }

  async start(): Promise<void> {
    if (this.controller) return;
    this.controller = new AbortController();
    this.lease = new WebMediaLease('camera', () => {
      if (!this.controller) return;
      this.stop();
      this.options.onError?.('摄像头已停止，请检查权限后重新开启。');
    }, true);
    const { signal } = this.controller;
    const { send, now = Date.now, intervalMs = 3000 } = this.options;
    try {
      send({ type: 'video_control', state: 'start' });
      await this.openCamera('user', this.controller);
      if (signal.aborted) return;

      const canvas = document.createElement('canvas');
      canvas.width = canvas.height = SIZE;
      const context = canvas.getContext('2d');
      if (!context) throw new Error('Canvas 初始化失败');
      let frameIndex = 0;
      const capture = () => {
        if (!this.camera) return;
        context.drawImage(this.camera.video, 0, 0, SIZE, SIZE);
        const image = canvas.toDataURL('image/jpeg', 0.7).split(',')[1] ?? '';
        send({ type: 'video_frame', frame_index: frameIndex++, timestamp: now(), image });
      };
      capture();
      if (signal.aborted) return;
      this.timer = setInterval(() => {
        try {
          capture();
        } catch {
          this.stop();
          this.options.onError?.('摄像头采集失败，请重新开启摄像头。');
        }
      }, intervalMs);
      if (frameIndex > 0) {
        try {
          this.options.onFirstFrame?.();
        } catch (err) {
          console.warn('[videoCall] onFirstFrame callback failed', err);
        }
      }
    } catch (cause) {
      if (signal.aborted) return;
      this.stop();
      throw cameraError(cause);
    }
  }

  async switchCamera(): Promise<void> {
    if (!this.active || !this.camera || !this.controller || this.switching) return;
    const previous = this.controller;
    const mode = this.currentFacingMode === 'user' ? 'environment' : 'user';
    const next = new AbortController();
    this.switching = next;
    let source: CameraSource | null;
    try {
      source = await this.openCamera(mode, next);
    } catch (cause) {
      next.abort();
      if (previous.signal.aborted) return;
      throw cameraError(cause);
    } finally {
      if (this.switching === next) this.switching = null;
    }
    if (previous.signal.aborted) return;
    if (!source || next.signal.aborted) throw new Error('切换失败，摄像头已断开。');
    if (source.mode !== mode) {
      next.abort();
      throw new Error(mode === 'environment' ? '未找到可用的后置摄像头。' : '未找到可用的前置摄像头。');
    }
    this.camera = source;
    this.controller = next;
    previous.abort();
  }

  stop(): void {
    if (!this.controller) return;
    this.controller.abort();
    this.controller = null;
    this.switching?.abort();
    void this.lease?.close();
    this.switching = null;
    clearInterval(this.timer);
    this.timer = undefined;
    this.camera = null;
    try {
      this.options.send({ type: 'video_control', state: 'stop' });
    } catch {
      // 连接可能已经断开，不能让复位失败影响本地挂断或覆盖原始错误。
    }
  }
}
