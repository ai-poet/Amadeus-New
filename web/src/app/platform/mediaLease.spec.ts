import { afterEach, expect, it, vi } from 'vitest';
import { WebMediaLease, stopWebMedia } from './mediaLease';

afterEach(() => { stopWebMedia(); vi.unstubAllGlobals(); });

function host(check = true) {
  const ops: string[] = [];
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', capabilities: { mediaLease: true },
    call: async (op: string, args: Record<string, unknown>) => {
      ops.push(op);
      if (op === 'media.acquire') return { ...args, epoch: 7 };
      if (op === 'media.check') return check;
      if (!args.released) ops[ops.length - 1] = 'stopping';
      expect(args).toMatchObject({ epoch: 7 });
      return true;
    },
  });
  return ops;
}

it('迟到授权只清轨道，同代释放确认前不重新打开', async () => {
  const ops = host();
  const lease = new WebMediaLease('mic', () => { void lease.close(); });
  let grant!: (stream: MediaStream) => void;
  const pending = lease.open(() => new Promise(resolve => { grant = resolve; }));
  await vi.waitFor(() => expect(grant).toBeDefined());
  stopWebMedia();
  const next = new WebMediaLease('mic', () => {});
  const get = vi.fn();
  await expect(next.open(get)).rejects.toThrow();
  expect(get).not.toHaveBeenCalled();
  expect(ops[0]).toBe('media.acquire');
  expect(ops).toContain('stopping');
  expect(ops).not.toContain('media.release');
  grant({ getTracks: () => [{ stop: () => ops.push('stop') }] } as unknown as MediaStream);
  await expect(pending).rejects.toThrow();
  expect(ops.filter(op => op !== 'stopping')).toEqual(['media.acquire', 'stop', 'media.release']);
});

it('撤权后对账失败则立刻关相机', async () => {
  const ops = host(false);
  const camera = new WebMediaLease('camera', () => { void camera.close(); });
  await expect(camera.open(async () => ({
    getTracks: () => [{ stop: () => ops.push('stop') }],
  } as unknown as MediaStream))).rejects.toThrow();
  await camera.close();
  expect(ops).toEqual(['media.acquire', 'media.check', 'stop', 'media.release']);
});

it.each(['mic', 'camera'] as const)('%s 撤权立刻停止，重新申请必须重新探针', async resource => {
  const status = Object.assign(new EventTarget(), { state: 'granted' });
  const query = vi.fn(async () => status);
  vi.stubGlobal('navigator', { permissions: { query }, mediaDevices: { getUserMedia: vi.fn() } });
  const stop = vi.fn();
  const get = vi.fn(async () => ({ getTracks: () => [{ stop }] } as unknown as MediaStream));
  const first = new WebMediaLease(resource, () => { void first.close(); }, true);
  await first.open(get);
  status.state = 'denied';
  status.dispatchEvent(new Event('change'));
  expect(stop).toHaveBeenCalledOnce();
  const second = new WebMediaLease(resource, () => { void second.close(); }, true);
  await expect(second.open(get)).rejects.toThrow();
  await second.close();
  expect(get).toHaveBeenCalledOnce();
  status.state = 'granted';
  status.dispatchEvent(new Event('change'));
  expect(get).toHaveBeenCalledOnce();
  const third = new WebMediaLease(resource, () => { void third.close(); }, true);
  await third.open(get);
  expect(query).toHaveBeenCalledTimes(3);
  await third.close();
});

it('拒绝释放回执时隔离旧租约，重试对账成功才允许替换', async () => {
  let confirmed = false;
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', capabilities: { mediaLease: true },
    call: async (op: string, args: Record<string, unknown>) =>
      op === 'media.acquire' ? { ...args, epoch: 9 } : op === 'media.check' || confirmed,
  });
  const get = vi.fn(async () => ({ getTracks: () => [] } as unknown as MediaStream));
  const old = new WebMediaLease('mic', () => { void old.close(); });
  await old.open(get);
  await old.close();
  const blocked = new WebMediaLease('mic', () => {});
  await expect(blocked.open(get)).rejects.toThrow();
  expect(get).toHaveBeenCalledOnce();
  confirmed = true;
  const fresh = new WebMediaLease('mic', () => {});
  await fresh.open(get);
  expect(get).toHaveBeenCalledTimes(2);
  await fresh.close();
});
