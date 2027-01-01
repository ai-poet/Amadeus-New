import { WebMediaLease } from './mediaLease';
import { openMicrophone } from './media';

// A single owner across chat, native service, voice cloning and permission
// checks. Never preempt a live call. A replacement waits for teardown, not
// just for the UI's "recording" flag to clear.
let owner: MicrophoneSession | null = null;
// If even the emergency service stop failed, retry release before any
// future owner gets the mic rather than falling through to WebView.
let retryCleanup: (() => void | Promise<void>) | undefined;

export function microphoneInUse(): boolean {
  return owner !== null;
}

export class MicrophoneSession {
  private readonly controller = new AbortController();
  private opening?: Promise<void>;
  private closing?: Promise<void>;
  private readonly lease: WebMediaLease;

  constructor(
    private readonly cleanup: () => void | Promise<void> = () => {},
    private readonly interrupted?: () => void,
  ) {
    this.lease = new WebMediaLease('mic', () => {
      this.interrupted?.();
      void this.close().catch(() => {});
    }, !!interrupted);
  }

  // Silence still produces encoded frames. Check progress without allocating
  // a new timer for every frame. Closing the session retires its own timer.
  private lastFrame = 0;

  frameReceived() {
    this.lastFrame = performance.now();
  }

  watchFrames(fail: (error: Error) => void) {
    const limit = 10_000;
    this.frameReceived();
    const check = () => {
      if (this.cancelled) return;
      const remaining = limit - (performance.now() - this.lastFrame);
      if (remaining > 0) timer = setTimeout(check, remaining);
      else fail(new DOMException('麦克风采集超时，请重新开启。', 'TimeoutError'));
    };
    let timer = setTimeout(check, limit);
    this.controller.signal.addEventListener('abort', () => clearTimeout(timer), { once: true });
  }

  get cancelled(): boolean {
    return this.controller.signal.aborted;
  }

  check(): void {
    if (this.cancelled) throw new Error('录音已取消');
  }

  start(setup: () => Promise<void>): Promise<void> {
    if (this.cancelled) return Promise.reject(new Error('录音已取消'));
    return this.opening ??= this.acquire(setup);
  }

  private async acquire(setup: () => Promise<void>): Promise<void> {
    if (owner?.closing) await owner.closing;
    this.check();
    if (owner) throw new Error('请先结束当前录音或通话');
    if (retryCleanup) {
      const retry = retryCleanup;
      await retry();
      if (retryCleanup === retry) retryCleanup = undefined;
      this.check();
      if (owner) throw new Error('请先结束当前录音或通话');
    }
    owner = this;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const cancelled = new Promise<never>((_, reject) => {
      this.controller.signal.addEventListener('abort', () => reject(new Error('录音已取消')), { once: true });
      timer = setTimeout(() => reject(new Error('麦克风启动超时，请重试')), 30_000);
    });
    try {
      await Promise.race([setup(), cancelled]);
      this.check();
    } catch (err) {
      await this.close();
      throw err;
    } finally {
      clearTimeout(timer);
    }
  }

  async openStream(audio: MediaTrackConstraints | true = true): Promise<MediaStream> {
    const stream = await this.lease.open(() => openMicrophone(audio));
    // The browser's permission prompt cannot be aborted.
    if (this.cancelled) {
      this.lease.drop(stream);
      this.check();
    }

    return stream;
  }

  close(): Promise<void> {
    if (this.closing) return this.closing;
    this.controller.abort();
    void this.lease.close();
    this.closing = this.release();
    return this.closing;
  }

  private async release(): Promise<void> {
    if (owner !== this) return;
    try {
      await Promise.all([this.cleanup(), this.lease.close()]);
    } catch (err) {
      let retrying: Promise<void> | undefined;
      retryCleanup = () => retrying ??= Promise.resolve().then(this.cleanup).catch((error) => {
        retrying = undefined;
        throw error;
      });
      throw err;
    } finally {
      owner = null;
    }
  }
}
