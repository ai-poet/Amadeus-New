import { consumePendingLookFrame, getWidgetStatus } from './nsgoMobileBridge';
import { afterEach, describe, expect, it, vi } from 'vitest';
import cases from '../../../../contracts/fixtures/bridge.v2.cases.json';
import manifest from '../../../../contracts/bridge.ops.v2.json';
import { BridgeV2, invalidateBridge, OrderedChanges, parseEnvelopeV2, remainingTTL } from './bridgeV2';
import { nsgoCall } from './nsgoCore';
import type { NsgoNative } from './nsgoTypes';

afterEach(() => {
  invalidateBridge();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
describe('bridge contract', () => {
  it.each(cases)('$name', ({ raw, valid }) => {
    if (valid) expect(parseEnvelopeV2(raw)).toBeTruthy();
    else expect(() => parseEnvelopeV2(raw)).toThrow();
  });
  it('limits bytes and requires UTF-8', () => {
    expect(() => parseEnvelopeV2(new Uint8Array([0xff]))).toThrow();
    expect(() => parseEnvelopeV2(cases[0].raw + ' '.repeat(65536))).toThrow();
    expect(remainingTTL(100, 500, 5000, 1000, 800)).toBe(400);
    expect(() => remainingTTL(0, 5000, 5000)).toThrow();
  });
});

function shell() {
  const bus = new EventTarget();
  vi.stubGlobal('addEventListener', bus.addEventListener.bind(bus));
  vi.stubGlobal('removeEventListener', bus.removeEventListener.bind(bus));
  const sent: string[] = [];
  const legacy = vi.fn().mockResolvedValue({
    platform: 'linux',
    capabilities: {
      bridge: {
        version: 1,
        epoch: 'e',
        v2Ops: manifest.ops.map((o) => o.op),
      },
    },
  });
  const reply = (raw: string, result: unknown, error?: string, epoch = 'e') => {
    const f = parseEnvelopeV2(raw);
    const data = JSON.stringify({
      ...f,
      epoch,
      id: 'reply',
      replyTo: f.id,
      kind: 'response',
      requestId: undefined,
      payload: undefined,
      result: error ? undefined : result,
      error: error ? { code: error, message: error } : undefined,
    });
    bus.dispatchEvent(new MessageEvent('message', { data }));
  };
  const handlers: Record<string, (raw: string) => void> = {};
  const native: NsgoNative = {
    host: 'nsgo',
    version: 1,
    platform: 'linux',
    call: legacy,
    postV2(raw) {
      const f = parseEnvelopeV2(raw);
      sent.push(f.op);
      if (handlers[f.op]) handlers[f.op](raw);
      else reply(raw, { ok: true, version: 2 });
    },
  };
  vi.stubGlobal('__AMADEUS_NATIVE__', native);
  return { native, handlers, reply, sent, legacy };
}

it('negotiates once and queries a lost write by business ID only', async () => {
  const { handlers, reply, legacy, sent } = shell();
  handlers.notify = (raw) => {
    expect(parseEnvelopeV2(raw).requestId).toBe('business');
    throw Error('lost');
  };
  handlers['bridge.receipt'] = (raw) => {
    expect(parseEnvelopeV2(raw).payload).toEqual({ op: 'notify', requestId: 'business' });
    reply(raw, { state: 'handedOff', result: { shown: true } });
  };
  await expect(nsgoCall('notify', { body: 'x' }, 'business')).resolves.toEqual({ shown: true });
  expect(sent).toEqual(['bridge.negotiate', 'bridge.ready', 'bridge.ack', 'notify', 'bridge.receipt']);
  handlers['bridge.receipt'] = (raw) => reply(raw, {}, 'RESULT_UNKNOWN');
  await expect(nsgoCall('notify', { body: 'x' })).rejects.toMatchObject({ code: 'RESULT_UNKNOWN' });
  expect(legacy).toHaveBeenCalledTimes(1);
  expect(sent.filter((x) => x === 'notify')).toHaveLength(2);
});
it('ignores old epochs and stops negotiation at the shared three second limit', async () => {
  vi.useFakeTimers();
  const { handlers, reply, legacy, sent } = shell();
  let late = '';
  handlers['bridge.ready'] = (raw) => {
    late = raw;
    reply(raw, { ok: true, version: 2 }, undefined, 'old');
  };
  const result = expect(nsgoCall('notify', { body: 'x' })).rejects.toMatchObject({ code: 'TIMEOUT' });
  await vi.advanceTimersByTimeAsync(3001);
  await result;
  reply(late, { ok: true, version: 2 });
  expect(sent).toEqual(['bridge.negotiate', 'bridge.ready']);
  expect(legacy.mock.calls.map((c) => c[0])).toEqual(['system.capabilities', 'system.capabilities']);
});
it('keeps the legacy call on an old shell and does not probe in a browser', async () => {
  const { native, legacy } = shell();
  delete native.postV2;
  await nsgoCall('ability.list');
  expect(legacy).toHaveBeenCalledWith('ability.list', {});
  vi.stubGlobal('__AMADEUS_NATIVE__', undefined);
  await expect(nsgoCall('clipboard.read')).rejects.toThrow();
  expect(legacy).toHaveBeenCalledTimes(1);
});
it('bounds disorder and waits 500 ms before a single reread', () => {
  vi.useFakeTimers();
  const applied = vi.fn(),
    reset = vi.fn();
  const changes = new OrderedChanges(7, applied, reset);
  changes.push(9);
  changes.push(9);
  changes.push(7);
  vi.advanceTimersByTime(499);
  expect(reset).not.toHaveBeenCalled();
  changes.push(8);
  expect(applied.mock.calls).toEqual([[8], [9]]);
  changes.push(12);
  vi.advanceTimersByTime(500);
  changes.push(13);
  vi.advanceTimersByTime(501);
  expect(reset).toHaveBeenCalledTimes(1);
  const overflow = new OrderedChanges(0, applied, reset);
  for (let i = 2; i < 18; i++) overflow.push(i);
  expect(reset).toHaveBeenCalledTimes(1);
  overflow.push(18);
  expect(reset).toHaveBeenCalledTimes(2);
});
it('applies snapshot before confirmation and rereads RESET_REQUIRED only once', async () => {
  const { native, handlers, reply, sent } = shell();
  const bridge = new BridgeV2(native);
  const apply = vi.fn();
  handlers['bridge.subscribe'] = (raw) => reply(raw, { snapshot: 42, highWater: 9, subscriptionId: 'sub' });
  handlers['bridge.confirm'] = (raw) => {
    expect(apply).toHaveBeenCalledWith(42);
    expect(parseEnvelopeV2(raw).payload?.highWater).toBe(9);
    reply(raw, {}, 'RESET_REQUIRED');
  };
  await expect(bridge.subscribe(apply, vi.fn())).rejects.toMatchObject({ code: 'RESET_REQUIRED' });
  expect(sent.filter((op) => op === 'bridge.subscribe')).toHaveLength(2);
  bridge.close();
});

it('a replacement page recovers opaque handles without replaying commands', async () => {
  const { native, legacy, handlers, reply, sent } = shell();
  const storage = new Map<string, string>();
  vi.stubGlobal('localStorage', {
    get length() {
      return storage.size;
    },
    key: (i: number) => Array.from(storage.keys())[i],
    getItem: (k: string) => storage.get(k),
    setItem: (k: string, v: string) => storage.set(k, v),
    removeItem: (k: string) => storage.delete(k),
  });
  legacy.mockResolvedValue({
    platform: 'linux',
    capabilities: {
      bridge: {
        version: 1,
        epoch: 'e',
        receiptScope: 'user',
        v2Ops: manifest.ops.map((o) => o.op),
      },
    },
  });
  const first = new BridgeV2(native);
  handlers.notify = () => {
    first.close();
  };
  await expect(first.call('notify', { body: 'private' }, 'biz')).rejects.toMatchObject({ code: 'STALE' });
  expect(JSON.stringify([...storage])).not.toContain('private');
  expect(storage.size).toBe(1);
  const next = new BridgeV2(native);
  handlers['bridge.receipt'] = (raw) => reply(raw, { state: 'handedOff', result: { shown: true } });
  await next.call('device.status', {});
  expect(sent.filter((x) => x === 'notify')).toHaveLength(1);
  expect(sent.indexOf('bridge.receipt')).toBeLessThan(sent.indexOf('device.status'));
  expect(storage.size).toBe(0);
  next.close();
});

it('does not query a receipt for a gesture rejected before delivery', async () => {
  const { handlers, sent } = shell();
  handlers['ability.setPolicy'] = () => {
    throw Object.assign(new Error('denied'), { code: 'DENIED' });
  };
  await expect(
    nsgoCall('ability.setPolicy', { id: 'location', ifPolicyRevision: 1, agentPolicy: 'off' }),
  ).rejects.toMatchObject({ code: 'DENIED' });
  expect(sent).not.toContain('bridge.receipt');
});

it('checks the target on pending business IDs and never resends an uncertain write', async () => {
  const { legacy, handlers, sent, reply } = shell();
  const storage = new Map<string, string>();
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => storage.get(k),
    setItem: (k: string, v: string) => storage.set(k, v),
    removeItem: (k: string) => storage.delete(k),
  });
  legacy.mockResolvedValue({
    platform: 'linux',
    capabilities: {
      bridge: {
        version: 1,
        epoch: 'e',
        receiptScope: 'a',
        v2Ops: manifest.ops.map((o) => o.op),
      },
    },
  });
  handlers.openUrl = () => {
    throw Error('lost');
  };
  handlers['bridge.receipt'] = (raw) => {
    const args = parseEnvelopeV2(raw).payload?.args;
    reply(raw, {}, args ? 'CONFLICT' : 'RESULT_UNKNOWN');
  };
  await expect(nsgoCall('openUrl', { url: 'https://example.test' }, 'abc')).rejects.toMatchObject({
    code: 'RESULT_UNKNOWN',
  });
  await expect(nsgoCall('openUrl', { url: 'https://other.test' }, 'abc')).rejects.toMatchObject({
    code: 'CONFLICT',
  });
  expect(sent.filter((x) => x === 'openUrl')).toHaveLength(1);
});

it('uses v2 for mobile status and discards a previous generation RAM handle', async () => {
  const { legacy, handlers, reply, sent } = shell();
  handlers['widget.status'] = (raw) => reply(raw, { available: true });
  await expect(getWidgetStatus()).resolves.toEqual({ available: true });
  expect(sent.at(-1)).toBe('widget.status');
  legacy.mockResolvedValueOnce({ pending: true, requestId: 'old' });
  const result = consumePendingLookFrame();
  invalidateBridge();
  await expect(result).resolves.toEqual({ pending: false });
});

it('restricts the old transport to advertised operations and never downgrades after a v2 failure', async () => {
  const { native, legacy } = shell();
  const post = native.postV2;
  delete native.postV2;
  legacy.mockResolvedValueOnce({ capabilities: { bridge: { version: 1, ops: ['ability.list'] } } });
  await nsgoCall('system.capabilities');
  await expect(nsgoCall('clipboard.read', { requestId: 'a' })).rejects.toThrow('unsupported');
  native.postV2 = post;
  await nsgoCall('device.status');
  delete native.postV2;
  await expect(nsgoCall('openUrl', { url: 'https://example.test' })).rejects.toMatchObject({
    code: 'RESULT_UNKNOWN',
  });
  expect(legacy.mock.calls.map((c) => c[0])).toEqual(['system.capabilities', 'system.capabilities']);
});

it('只在完整 v2 广告上开放公开入口，旧壳不能降级发起',async()=>{
  const { CapabilityBroker }=await import('./capabilityBroker');
  const { handlers,reply,legacy,sent }=shell();
  const broker=new CapabilityBroker();
  const item={...broker.get('draft.compose')!,revision:1,policy:'ask',agentPolicy:'ask',
    alternatives:[[]],supported:true,available:true,state:'ready',intent:'available',
    systemStatus:'ready',effectiveOps:['try','draft.compose']};
  const ops=['ability.list','ability.prepare','ability.resolve','ability.resume','ability.cancel'];
  legacy.mockResolvedValue({platform:'linux',capabilities:{bridge:{
    version:1,epoch:'e',ops,v2Ops:manifest.ops.map(o=>o.op),
  }}});
  handlers['ability.list']=raw=>reply(raw,{revision:1,items:[item],removed:[]});
  await broker.refresh(true);
  expect(broker.get('draft.compose')?.effectiveOps).toContain('draft.compose');
  await nsgoCall('ability.execute',{operation:'draft.compose',args:{}},'id');
  await nsgoCall('ability.stopTask',{taskId:'id'});
  expect(sent.slice(-2)).toEqual(['ability.execute','ability.stopTask']);
  broker.reset();
  const call=vi.fn();
  vi.stubGlobal('__AMADEUS_NATIVE__',{host:'nsgo',platform:'linux',call});
  await expect(nsgoCall('ability.execute',{operation:'draft.compose',args:{}})).rejects.toThrow('unsupported');
  expect(call).not.toHaveBeenCalled();
});
