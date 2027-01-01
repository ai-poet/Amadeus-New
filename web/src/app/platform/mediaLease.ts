import { getMediaDevices } from './media';
import { nsgoCall, nsgoCapabilities, onNsgoEvent } from './nsgoCore';

type Resource = 'mic' | 'camera';
interface Receipt { sessionId: string; epoch: number }

const slots = new Map<Resource, WebMediaLease>();
let sequence = 0;

export function stopWebMedia() {
  for (const lease of [...slots.values()]) lease.stop();
}

// A browser prompt cannot be cancelled. Keep its slot until any late stream
// has been stopped. A camera switch shares one owner across its two tracks.
export class WebMediaLease {
  private readonly sessionId = `${Date.now()}-${++sequence}`;
  private receipt?: Receipt;
  private detached?: () => void;
  private unwatchPermission?: () => void;

  private async probe() {
    const name = this.resource === 'mic' ? 'microphone' : 'camera';
    let status: PermissionStatus;
    try {
      status = await navigator.permissions.query({ name: name as PermissionName });
    } catch {
      // Browsers without Permissions API still check each getUserMedia call.
      return;
    }
    if (this.closed) throw new Error('采集已取消');
    if (!status) return;
    if (status.state === 'denied') {
      const device = this.resource === 'mic' ? '麦克风' : '摄像头';
      throw new DOMException(device + '权限已拒绝，请在系统设置中重新授权。', 'NotAllowedError');
    }
    const changed = () => {
      if (!this.closed && status.state !== 'granted') this.stop();
    };
    this.unwatchPermission?.();
    status.addEventListener?.('change', changed);
    this.unwatchPermission = () => status.removeEventListener?.('change', changed);
  }
  private closed = false;
  private pending = 0;
  private streams = new Set<MediaStream>();
  private opening?: Promise<void>;
  private closing?: Promise<void>;

  constructor(private resource: Resource, readonly stop: () => void, private readonly monitor = false) {}

  private async reserve() {
    const old = slots.get(this.resource);
    if (old && old !== this) {
      if (!old.closed) old.stop();
      if (old.closed) void old.close();
      await old.closing;
      if (slots.has(this.resource)) throw new Error('设备正在停止，请稍后重试');
    }
    if (this.closed) throw new Error('采集已取消');
    slots.set(this.resource, this);
    if (!nsgoCapabilities()?.mediaLease) return;
    this.detached = onNsgoEvent<Receipt>('media.stop', (l) => {
      if (!this.closed && l.sessionId === this.sessionId && (!this.receipt || this.receipt.epoch === l.epoch)) this.stop();
    });
    const receipt = await nsgoCall<Receipt>('media.acquire', { resource: this.resource, sessionId: this.sessionId });
    if (receipt.sessionId !== this.sessionId || !Number.isSafeInteger(receipt.epoch) || receipt.epoch <= 0) throw new Error('未获采集授权');
    this.receipt = receipt;
  }

  // Keep browser video metadata listeners in the same microtask as the
  // getUserMedia result. No native round trip exists in a standalone tab.
  openVideo(get: () => Promise<MediaStream>) {
    if (nsgoCapabilities()?.mediaLease || (this.monitor && globalThis.navigator?.permissions)) return this.open(get);
    const old = slots.get(this.resource);
    if (old && old !== this) {
      if (!old.closed) old.stop();
      if (slots.has(this.resource)) throw new Error('摄像头正在停止');
    }
    slots.set(this.resource, this);
    return get();
  }

  track(stream: MediaStream) {
    this.streams.add(stream);
  }

  async open(get: () => Promise<MediaStream>) {
    this.pending++;
    try {
      this.opening ??= this.reserve();
      if (nsgoCapabilities()?.mediaLease || slots.get(this.resource) !== this) await this.opening;
      if (this.closed) throw new Error('采集已取消');
      if (this.monitor && globalThis.navigator?.permissions && getMediaDevices()) await this.probe();
      if (this.closed) throw new Error('采集已取消');
      const stream = await get();
      this.streams.add(stream);
      try {
        const live = !this.receipt || (!this.closed && await nsgoCall<boolean>('media.check', this.args()));
        if (!live || this.closed) throw new Error('采集已取消');
        return stream;
      } catch (error) {
        this.drop(stream);
        throw error;
      }
    } finally {
      this.pending--;
      if (this.closed) void this.close();
    }
  }

  drop(stream: MediaStream) {
    if (!this.streams.has(stream)) return;
    let ended = true;
    for (const track of stream.getTracks()) {
      try { track.stop(); } catch { ended = false; }
      if (track.readyState === 'live') ended = false;
    }
    if (ended) this.streams.delete(stream);
  }

  private args() {
    return { resource: this.resource, sessionId: this.sessionId, epoch: this.receipt?.epoch };
  }

  close(): Promise<void> {
    this.closed = true;
    this.unwatchPermission?.();
    this.unwatchPermission = undefined;
    for (const stream of this.streams) this.drop(stream);
    if (this.pending || this.streams.size) {
      if (this.receipt) void nsgoCall('media.release', { ...this.args(), released: false }).catch(() => {});
      return Promise.resolve();
    }
    return this.closing ??= this.release();
  }

  private async release() {
    this.detached?.();
    if (this.receipt) {
      try {
        const released = await nsgoCall<boolean>('media.release', { ...this.args(), released: true });
        if (released !== true) {
          this.closing = undefined;
          return;
        }
      } catch {
        // The host keeps the slot isolated until the receipt can be retried.
        this.closing = undefined;
        return;
      }
    }
    if (slots.get(this.resource) === this) slots.delete(this.resource);
  }
}
