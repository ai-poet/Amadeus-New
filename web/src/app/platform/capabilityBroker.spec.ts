import { afterEach, describe, expect, it, vi } from 'vitest';
import { CapabilityBroker, type Outcome } from './capabilityBroker';

const pending: Outcome = {requestId:'r', revision:10, state:'pending_user', missing:['camera'],continuationId:'c'};
const input = {requestId:'r', ability:'vision.camera',operation:'try',args:{}};
const resolution = {requestId:'r',key:'camera',action:'request'} as const;
const ops = ['camera.takePhoto','ability.list','permission.probeMany','ability.prepare','ability.resolve','ability.resume','ability.cancel'];
function native(advertised = ops) {
  const call = vi.fn(async (op:string,args?:{requestId?:string}):Promise<unknown> => {
    if (op === 'system.capabilities') return {capabilities:{bridge:{ops:advertised}}};
    if (op === 'ability.list') {
      const a = new CapabilityBroker().get('vision.camera')!;
      return {revision:10,items:[{...a,revision:10,supported:true,effectiveOps:a.operations}],removed:[]};
    }
    if (op === 'ability.prepare') return {...pending,requestId:args?.requestId};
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

describe('B1 执行交集',()=>{
  it('新壳、旧字段、缺失广告和快照失败都不能沿用上次的可用状态',async()=>{
    const {broker,call}=native();
    const d=broker.get('vision.camera')!;
    const grant={...d.alternatives[0][0],state:'granted',systemStatus:'ready',revision:11};
    const ready={...d,supported:true,available:true,state:'ready',reason:undefined,revision:11,
      effectiveOps:d.operations,needs:[],alternatives:[[grant]],systemStatus:'ready'};
    const load=async (opsNow:string[],row:object)=>{
      call.mockResolvedValueOnce({capabilities:{bridge:{ops:opsNow}}});
      call.mockResolvedValueOnce({revision:11,items:[row],removed:[]});
      await broker.refresh(true);
      return broker.get(d.id)!;
    };
    expect((await load(ops,ready)).available).toBe(true);
    expect(await load(ops,{...ready,available:undefined,needs:undefined,policy:undefined,effectiveOps:undefined}))
      .toMatchObject({available:false,policy:'ask',supported:true});
    expect((await load(ops,{...ready,supported:undefined})).available).toBe(false);
    expect(await load(ops.filter(x=>x!=='camera.takePhoto'),ready)).toMatchObject({reason:'missing_operation',available:false,effectiveOps:[]});
    expect(await load(ops.filter(x=>x!=='ability.resolve'),ready)).toMatchObject({reason:'missing_operation',available:false});
    expect((await broker.prepare(input)).state).toBe('unsupported');
    expect(call.mock.calls.some(([name])=>name==='ability.prepare')).toBe(false);
    await load(ops,ready);
    call.mockResolvedValueOnce({capabilities:{bridge:{ops}}}).mockRejectedValueOnce(Error('offline'));
    await expect(broker.refresh(true)).rejects.toThrow();
    expect(broker.get(d.id)).toMatchObject({available:false,supported:false});
  });
  it('缺失一半的跨端必选分支不可拼接，不接受错号或旧会话回包',async()=>{
    const {broker,call}=native();
    await broker.refresh();
    const a=broker.get('vision.video')!;
    broker.merge({revision:11,items:[{...a,revision:11,state:'ready',systemStatus:'ready',supported:true,available:true,
      effectiveOps:a.operations,alternatives:a.alternatives[0].map(n=>[n])}],removed:[]});
    expect(broker.get(a.id)?.available).toBe(false);
    call.mockResolvedValueOnce({...pending,requestId:'wrong',state:'ready'});
    expect((await broker.prepare(input)).state).toBe('cancelled');
    call.mockResolvedValueOnce({...pending,requestId:'next'});
    const running=broker.prepare({...input,requestId:'next'});
    broker.reset();
    expect((await running).state).toBe('cancelled');
  });
  it('仅本应用的相同音量能明确记住，换角色、换参数、会话拒绝都优先复核',async()=>{
    const b=new CapabilityBroker();
    const v={requestId:'one',ability:'volume',operation:'self.audio_speaker.set_volume',args:{volume:30}};
    expect((await b.prepare(v)).reason).toBe('confirm');
    const o=await b.resolve({requestId:'one',key:'',action:'confirm_session'});
    expect(o.state).toBe('ready');
    expect(await b.consume({...v,args:{volume:60}},o)).toBe(false);
    expect(await Promise.all([b.consume(v,o),b.consume(v,o)])).toEqual([true,false]);
    expect((await b.prepare(v)).state).toBe('failed');
    expect((await b.prepare({...v,requestId:'two'})).state).toBe('ready');
    expect((await b.prepare({...v,requestId:'three',args:{volume:50}})).reason).toBe('confirm');
    b.bindIdentity('new-agent');
    expect((await b.prepare({...v,requestId:'four'})).reason).toBe('confirm');
    await b.resolve({requestId:'four',key:'',action:'decline_session'});
    expect((await b.prepare({...v,requestId:'five'})).state).toBe('denied');
  });
  it('逐次外发不可记住，申请前冻结参数，同号异参拒绝，业务拒绝不改系统状态',async()=>{
    const b=new CapabilityBroker();
    const mail={requestId:'m1',ability:'email',operation:'self.email.send',args:{to:'a'}};
    const p=b.prepare(mail);
    mail.args.to='b';
    expect((await b.prepare(mail)).state).toBe('failed');
    expect((await p).reason).toBe('confirm');
    expect((await b.resolve({requestId:'m1',action:'confirm_session',key:''})).state).toBe('denied');
    for(const requestId of ['m2','m3']){
      const m={...mail,requestId};
      expect((await b.prepare(m)).reason).toBe('confirm');
      const allowed=await b.resolve({requestId,action:'confirm',key:''});
      expect(await b.consume(m,allowed)).toBe(true);
    }
    expect(b.get('email')?.systemStatus).toBe('ready');
  });
  it('1–32 键只读批探测，主动取消优先于迟到的系统结果',async()=>{
    const {broker,call}=native();
    await broker.refresh();
    await expect(broker.probeMany([])).rejects.toThrow();
    call.mockResolvedValueOnce({revision:10,items:[]});
    await broker.probeMany(Array(32).fill('mic'));
    const o=await broker.prepare(input);
    call.mockResolvedValueOnce({...pending,state:'ready',missing:[]}).mockResolvedValueOnce({...pending,state:'cancelled'});
    const promise=broker.resolve(resolution);
    await broker.cancel(o);
    expect((await promise).state).toBe('cancelled');
    expect(call).toHaveBeenCalledWith('ability.cancel',{continuationId:'c'});
  });
});

it('宿主 Provider 明确撤销高于操作广告，授权交接携带原始参数且仅一次',async()=>{
  const {broker,call}=native();
  const d=broker.get('email')!;
  const row={...d,supported:true,available:true,revision:10,state:'ready',intent:'available',
    effectiveOps:d.operations,systemStatus:'ready',reason:undefined};
  call.mockResolvedValueOnce({capabilities:{bridge:{version:1,ops}}})
    .mockResolvedValueOnce({revision:10,items:[row],removed:[]});
  await broker.refresh();
  const mail={ability:'email',operation:'self.email.send',args:{to:'me'},requestId:'r'};
  call.mockResolvedValueOnce({...pending,missing:[],reason:'confirm'});
  await broker.prepare(mail);
  const ready={...pending,missing:[],state:'ready'};
  call.mockResolvedValueOnce(ready);
  const o=await broker.resolve({requestId:'r',action:'confirm',key:''});
  call.mockResolvedValueOnce(ready);
  expect(await broker.consume(mail,o)).toBe(true);
  expect(await broker.consume(mail,o)).toBe(false);
  expect(call).toHaveBeenCalledWith('ability.resume',{continuationId:'c',consume:mail});
  vi.stubGlobal('__AMADEUS_NATIVE__',{host:'nsgo',platform:'android',call,capabilities:{camera:false}});
  await broker.refresh(true);
  expect(broker.get('vision.camera')).toMatchObject({supported:false,reason:'provider_unavailable'});
});
