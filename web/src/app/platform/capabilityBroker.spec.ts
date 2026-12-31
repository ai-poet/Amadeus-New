import { afterEach, describe, expect, it, vi } from 'vitest';
import { CapabilityBroker, type Outcome } from './capabilityBroker';

const pending: Outcome = {requestId:'r', revision:10, state:'pending_user', missing:['camera'],continuationId:'c'};
const input = {requestId:'r', ability:'vision.camera',operation:'try',args:{}};
const resolution = {requestId:'r',key:'camera',action:'request'} as const;
const ops = ['ability.list','permission.probeMany','ability.prepare','ability.resolve','ability.resume','ability.cancel'];
function native(advertised = ops) {
  const call = vi.fn(async (op:string):Promise<unknown> => {
    if (op === 'system.capabilities') return {capabilities:{bridge:{ops:advertised}}};
    if (op === 'ability.list') return {revision:10,items:[],removed:[]};
    if (op === 'ability.prepare') return pending;
    if (op === 'ability.resolve') return {...pending,state:'pending_settings'};
    if (op === 'ability.resume') return {...pending,state:'ready',missing:[]};
    throw Error('unsupported');
  });
  vi.stubGlobal('__AMADEUS_NATIVE__',{host:'nsgo',platform:'android',call});
  return {broker:new CapabilityBroker(),call};
}
afterEach(() => {vi.unstubAllGlobals();vi.useRealTimers();});

describe('能力目录与按需授权', () => {
  it('旧宿主缺少新操作时保持未知，复查广告，不触发系统弹窗',async () => {
    const {broker,call} = native([]);
    await broker.refresh();
    expect(broker.get('vision.camera')?.systemStatus).toBe('degraded');
    expect(broker.grants.value.camera.state).toBe('unknown');
    await broker.refresh();
    expect(call.mock.calls.map(c=>c[0])).toEqual(['system.capabilities','system.capabilities']);
  });
  it('旧宿主更新后本地修订不覆盖新宿主的第一份快照', async () => {
    const {broker, call} = native([]);
    await broker.refresh();
    await broker.refresh();
    call.mockResolvedValueOnce({capabilities:{bridge:{ops}}});
    call.mockResolvedValueOnce({revision:1,items:[],removed:['vision.camera']});
    await broker.refresh();
    expect(broker.revision).toBe(1);
    expect(broker.get('vision.camera')).toBeUndefined();
  });
  it('双击申请和恢复时都单飞，准备阶段无弹窗',async () => {
    const {broker,call} = native();
    const o = await broker.prepare(input);
    expect(call.mock.calls.some(([op])=>op==='ability.resolve')).toBe(false);
    await Promise.all([broker.resolve(resolution),broker.resolve(resolution)]);
    await Promise.all([broker.resume(o),broker.resume(o)]);
    for (const op of ['ability.resolve','ability.resume']) {
      expect(call.mock.calls.filter(c=>c[0]===op)).toHaveLength(1);
    }
  });
  it('明确拒绝后同一请求不重弹',async () => {
    const {broker,call} = native();
    const o = await broker.prepare(input);
    call.mockResolvedValueOnce({...o,state:'denied'});
    expect((await broker.resolve(resolution)).state).toBe('denied');
    await broker.resolve(resolution);
    expect(call.mock.calls.filter(c=>c[0]==='ability.resolve')).toHaveLength(1);
    expect((await broker.resume(o)).state).toBe('denied');
    expect(call.mock.calls.some(c=>c[0]==='ability.resume')).toBe(false);
  });
  it('迟到的旧修订不能解除暂停，旧授权不覆盖新拒绝', async () => {
    const {broker,call} = native();
    await broker.prepare(input);
    const a = broker.get('vision.camera')!;
    broker.merge({revision:12,items:[{...a,revision:12,agentPolicy:'off'}],removed:[]});
    broker.merge({revision:11,items:[{...a,revision:11,agentPolicy:'on'}],removed:[]});
    expect(broker.get(a.id)?.agentPolicy).toBe('off');
    call.mockResolvedValueOnce({...pending,state:'ready',revision:11});
    expect((await broker.resolve(resolution)).state).not.toBe('ready');
    broker.merge({revision:13,items:[],removed:[a.id]});
    expect(broker.get(a.id)).toBeUndefined();
  });
  it('超时保留复查路径，不写入拒绝，过期同意不复用',async () => {
    vi.useFakeTimers();
    const {broker,call} = native();
    const o = await broker.prepare(input);
    call.mockImplementationOnce(()=>new Promise(()=>{}));
    const stalled = broker.resolve(resolution);
    await vi.advanceTimersByTimeAsync(120001);
    expect(await stalled).toMatchObject({state:'failed',reason:'timeout'});
    expect(await broker.resume({...o,expiresAt:Date.now()-1})).toMatchObject({state:'failed',reason:'timeout'});
    expect((await broker.prepare({...input,requestId:'new'})).state).toBe('pending_user');
  });
  it('主包无驱动时不向宿主发送执行请求，也不传递未知键',async () => {
    const {broker,call} = native();
    await broker.refresh();
    call.mockClear();
    expect((await broker.prepare({...input,ability:'device.control'})).state).toBe('unsupported');
    await expect(broker.probeMany(['random'])).rejects.toThrow();
    await expect(broker.probeMany(Array(33).fill('mic'))).rejects.toThrow();
    expect(call).not.toHaveBeenCalled();
  });
  it('网页摘要只返回所选字段，缺失值保留 null',async () => {
    const b = new CapabilityBroker();
    expect(await b.summary(['batteryPct','platform'],'r')).toMatchObject({
      ok:true,requestId:'r',data:{values:{batteryPct:null,platform:'web'},missing:['batteryPct']},
    });
    expect((await b.summary(['freeBytes','freeBytes'])).ok).toBe(false);
    expect((await b.summary([])).ok).toBe(false);
  });
});
