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
