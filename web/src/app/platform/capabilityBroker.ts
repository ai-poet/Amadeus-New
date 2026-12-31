import { shallowRef } from 'vue';
import contract from '../../../../contracts/abilities.v1.json';
import { isNsgoHost, nsgoCall, nsgoNative, nsgoPlatform, onNsgoEvent } from './nsgoCore';
import { getStorage, getStorageJson, setStorageJson } from './storage';
import { requestMediaGrant } from './mediaPermissions';

export type Grant = 'unknown'|'prompt'|'granted'|'denied'|'blocked'|'restricted'|'unavailable'|'not-gated'|'limited'|'expired';
export type SystemStatus = 'ready'|'action'|'degraded'|'unavailable';
export type AgentPolicy = 'on'|'ask'|'off';
export type GrantState = {
  key: string; state: Grant; checkedAt: number; systemStatus: SystemStatus; revision: number;
  route: 'none'|'request'|'special_settings'|'app_info'|'manual'|'retry'|'wait'; reason?: string;
};
export type Need = GrantState & { kind: string; action: 'request'|'settings'|'retry'|'none' };
type Definition = typeof contract.items[number];
export type Ability = Omit<Definition,'agentPolicy'|'alternatives'|'optional'> & {
  supported: boolean; systemStatus: SystemStatus; agentPolicy: AgentPolicy; policyRevision: number;
  state: 'ready'|'needs_action'|'active'|'busy'|'unsupported'|'paused'|'error';
  intent: 'available'|'paused'; alternatives: Need[][]; optional: Need[]; revision: number; reason?: string;
};
export type Invocation = { requestId: string; ability: string; operation: string; args: Record<string, unknown> };
export type Outcome = {
  requestId: string; revision: number; missing: string[]; branch?: string[]; continuationId?: string; expiresAt?: number;
  state: 'ready'|'pending_user'|'pending_settings'|'denied'|'unsupported'|'cancelled'|'failed'; reason?: string;
};
type List = { revision: number; items: Ability[]; removed: string[] };
type Resolution = { requestId: string; key: string; action: 'request'|'settings'|'decline'|'confirm' };
type DeviceValues = {platform: string; osMajor: number; batteryPct: number; charging: boolean; freeBytes: string};
export type DeviceField = keyof DeviceValues;
export type DeviceData = {
  checkedAt: number; missing: DeviceField[]; values: { [K in DeviceField]?: DeviceValues[K] | null };
};
export type ControlResult<T> = {requestId: string; revision: number} & (
  {ok: true; data: T} | {ok: false; error: {code: string; message: string; reason: string; retryable: boolean}}
);
type Policies = Record<string, {agentPolicy: AgentPolicy; policyRevision: number}>;
export const permissionKeys: Record<string, {kind: string; title: string; platforms: string[]}> = contract.keys;
export const policyLabel = {on: '可发起', ask: '执行前询问', off: '已暂停'};
export function statusLabel(a?: Ability) {
  if (!a) return '待核对';
  if (!a.supported) return '不支持';
  if (a.agentPolicy === 'off') return '已暂停';
  return a.systemStatus === 'ready' ? policyLabel[a.agentPolicy] : '未就绪';
}
let seq = 0;
export const requestId = (): string => globalThis.crypto?.randomUUID?.() ?? `web-${Date.now()}-${++seq}`;
export function abilityForTool(name: string) {
  return contract.items.find(item => item.operations.includes(name))?.id;
}
export function nextNeed(a: Ability) {
  const rank = {ready: 0, action: 1, degraded: 2, unavailable: 3};
  const score = (needs: Need[]) => Math.max(0, ...needs.map(n => rank[n.systemStatus]));
  const cost = (needs: Need[]) => needs.filter(n => n.systemStatus !== 'ready').length;
  return [...a.alternatives].sort((x,y) => score(x)-score(y) || cost(x)-cost(y))[0]
    ?.find(n => n.systemStatus !== 'ready');
}
function policyKey() {
  return 'abilityPolicy.v1:' + JSON.stringify([nsgoNative()?.info?.profileId, getStorage('userId')]);
}
const legacyKeys: Record<string, string> = {
  'vision.camera':'camera', 'notify.send':'notify', 'memory.local':'memory', 'session.search':'memory',
};
// alpha5 wrote the entire defaults object on every edit. Only deviations
// from a true default are evidence of an explicit pause.
function legacyPaused(id: string) {
  const key = legacyKeys[id];
  return !!key && getStorageJson<Record<string,boolean>>('toolPermissions', {})[key] === false;
}

function unknown(key: string, revision: number): Need {
  return { key, revision, kind: permissionKeys[key].kind, checkedAt: Date.now(), systemStatus:'degraded',
    state:'unknown', route:'retry', action:'retry' };
}
function localList(revision: number, grants: Record<string, GrantState> = {}): Ability[] {
  const platform = nsgoPlatform() || 'web';
  const policies = getStorageJson<Policies>(policyKey(), {});
  const needs = (keys: string[]) => keys.filter(k => !permissionKeys[k].platforms.length ||
    permissionKeys[k].platforms.includes(platform)).map(k => ({ ...unknown(k, revision), ...grants[k] }));
  return contract.items.map(d => {
    let supported = d.platforms.includes(platform);
    if (platform === 'web' && typeof navigator !== 'undefined') {
      if (d.id === 'vibrate') supported = !!navigator.vibrate;
      if (d.id === 'clipboard') supported = !!navigator.clipboard;
      if (d.id === 'location') supported = !!navigator.geolocation;
      if (d.id === 'notify.send') supported = typeof Notification !== 'undefined';
    }
    const alternatives = d.alternatives.map(needs);
    const policy = policies[d.id];
    const agentPolicy = policy?.agentPolicy ?? (legacyPaused(d.id) ? 'off' : d.agentPolicy as AgentPolicy);
    const status = alternatives.some(branch => branch.every(n => n.systemStatus === 'ready')) ? 'ready'
      : alternatives.some(branch => branch.every(n => ['ready','action'].includes(n.systemStatus))) ? 'action' : 'degraded';
    const systemStatus = !supported ? 'unavailable' : isNsgoHost() ? 'degraded' : status;
    return { ...d, supported, revision, alternatives, optional: needs(d.optional), agentPolicy,
      intent: agentPolicy === 'off' ? 'paused' : 'available', systemStatus, policyRevision: policy?.policyRevision ?? 0,
      state: !supported ? 'unsupported' : agentPolicy === 'off' ? 'paused' : systemStatus === 'ready' ? 'ready' : 'needs_action' };
  });
}
const permissionNames: Record<string, string> = { mic:'microphone',camera:'camera',location:'geolocation','notification.post':'notifications' };
const confirmedByDesign = new Set(['vision.camera','vision.video','realtime.voice','session.search','screen.look',
  'screen.session','video.watch','app.open','clipboard','location','dial','email','call.incoming']);
export function needsConfirmation(id: string, operation: string) {
  return confirmedByDesign.has(id) || /(?:delete|remove|replace|clear_all|update_alarm|add_alarm|cancel_task|memory_search)/.test(operation);
}

export class CapabilityBroker {
  readonly items = shallowRef<Ability[]>(localList(0));
  readonly grants = shallowRef<Record<string, GrantState>>({});
  revision = 0;
  private ops = new Set<string>();
  private inFlight = new Map<string, Promise<Outcome>>();
  private outcomes = new Map<string, Outcome>();
  private pending = new Map<string, Invocation>();
  private subscriptions = new Map<string,PermissionStatus>();
  private generation = 0;
  private initialized = false;

  get(id: string) { return this.items.value.find(a => a.id === id); }
  supports(op: string) { return this.ops.has(op); }

  merge(list: List) {
    if (list.revision < this.revision) return;
    const current = new Map(this.items.value.map(a => [a.id, a]));
    for (const id of list.removed) current.delete(id);
    for (const a of list.items) {
      if (a.revision < (current.get(a.id)?.revision ?? 0)) continue;
      current.set(a.id, a.policyRevision === 0 && legacyPaused(a.id)
        ? { ...a, agentPolicy:'off', intent:'paused', state:'paused' } : a);
    }
    this.revision = list.revision;
    this.items.value = [...current.values()];
    const grants = {...this.grants.value};
    for (const a of list.items.filter(item => item.supported)) {
      for (const n of [...a.alternatives.flat(), ...a.optional]) {
        if ((grants[n.key]?.revision ?? 0) <= n.revision) grants[n.key] = n;
      }
    }
    this.grants.value = grants;
  }

  async probeMany(keys: string[]) {
    if (!keys.length || keys.length > 32 || keys.some(k => !Object.prototype.hasOwnProperty.call(permissionKeys, k))) throw Error('权限键无效');
    const generation = this.generation;
    if (this.supports('permission.probeMany')) {
      const list = await nsgoCall<{revision: number; items: GrantState[]}>('permission.probeMany', {keys});
      if (generation !== this.generation || list.revision < this.revision) return;
      const grants = {...this.grants.value};
      for (const g of list.items) if ((grants[g.key]?.revision ?? 0) <= g.revision) grants[g.key] = g;
      this.grants.value = grants;
      return;
    }
    const grants = {...this.grants.value};
    await Promise.all(keys.map(async key => {
      const g = unknown(key, this.revision + 1);
      grants[key] = g;
      if (isNsgoHost() || typeof navigator === 'undefined' || !permissionNames[key]) return;
      try {
        const status = await navigator.permissions.query({name:permissionNames[key] as PermissionName});
        if (generation !== this.generation) return;
        this.subscriptions.get(key)?.removeEventListener('change', this.refreshEvent);
        this.subscriptions.set(key,status);
        status.addEventListener('change', this.refreshEvent);
        g.state = status.state;
      } catch {
        if (key === 'notification.post' && typeof Notification !== 'undefined') {
          g.state = Notification.permission === 'default' ? 'prompt' : Notification.permission;
        }
      }
      if (g.state === 'granted') Object.assign(g,{systemStatus:'ready',action:'none',route:'none'});
      else if (g.state === 'denied') Object.assign(g,{route:'manual',action:'none'});
      else Object.assign(g,{systemStatus:'action',route:'request',action:'request'});
    }));
    if (generation !== this.generation) return;
    this.grants.value = grants;
    this.items.value = localList(++this.revision, grants);
  }

  async refresh(force = false) {
    const gen = ++this.generation;
    if (isNsgoHost() && (!this.initialized || !this.supports('ability.list'))) {
      const snap = await nsgoCall<{capabilities?: {bridge?: {ops?:string[]}}}>('system.capabilities').catch(() => null);
      if (gen !== this.generation) return;
      const advertised = new Set(snap?.capabilities?.bridge?.ops || []);
      if (advertised.has('ability.list') && !this.supports('ability.list')) {
        // A local fallback snapshot and a new host have independent clocks.
        this.revision = 0;
        this.items.value = localList(0);
        this.grants.value = {};
        this.outcomes.clear();
        this.pending.clear();
        force = true;
      }
      this.ops = advertised;
    }
    if (this.supports('ability.list')) {
      const list = await nsgoCall<List>('ability.list', {sinceRevision:force || !this.initialized ? 0 : this.revision});
      if (gen !== this.generation) return;
      this.merge(list);
    } else await this.probeMany(Object.keys(permissionNames));
    if (gen === this.generation) this.initialized = true;
  }

  private refreshEvent = () => { if (!globalThis.document?.hidden) void this.refresh(true).catch(() => {}); };
  listen() {
    const offs = ['system.capabilities','ability.changed','host.ready'].map(event => onNsgoEvent(event, this.refreshEvent));
    offs.push(onNsgoEvent('backend.changed', () => {
      this.outcomes.clear(); this.pending.clear(); this.grants.value = {}; this.items.value = localList(0);
      this.ops.clear(); this.revision = 0; this.initialized = false; this.refreshEvent();
    }));
    document.addEventListener('visibilitychange',this.refreshEvent);
    window.addEventListener('focus',this.refreshEvent);
    this.refreshEvent();
    return () => {
      this.generation++;
      offs.forEach(off => off());
      document.removeEventListener('visibilitychange',this.refreshEvent);
      window.removeEventListener('focus',this.refreshEvent);
      this.subscriptions.forEach(s => s.removeEventListener('change',this.refreshEvent));
    };
  }

  async setPolicy(a: Ability, agentPolicy: AgentPolicy) {
    if (!a.supported || this.get(a.id)?.policyRevision !== a.policyRevision) throw Error('请刷新后再试');
    if (this.supports('ability.setPolicy')) {
      const updated = await nsgoCall<Ability>('ability.setPolicy',{id:a.id,agentPolicy,ifPolicyRevision:a.policyRevision});
      this.merge({revision:updated.revision,items:[updated],removed:[]});
      return;
    }
    if (isNsgoHost() && this.supports('ability.list')) throw Error('当前宿主无法更改策略');
    const key = policyKey();
    await setStorageJson(key,{...getStorageJson<Policies>(key,{}),[a.id]:{agentPolicy,policyRevision:a.policyRevision+1}},true);
    await this.refresh(true);
  }

  private once(key: string, id: string, task: () => Promise<Outcome>) {
    const running = this.inFlight.get(key);
    if (running) return running;
    const run = async ():Promise<Outcome> => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        const o = await Promise.race([task(), new Promise<Outcome>(resolve => {
          timer = setTimeout(() => resolve({requestId:id,state:'failed',revision:this.revision,missing:[],reason:'timeout'}),120000);
        })]);
        const old = this.outcomes.get(id);
        if (old && (o.revision < old.revision || old.state === 'cancelled' || old.state === 'denied')) return old;
        if (o.revision < this.revision && o.state === 'ready') return {...o,state:'failed',reason:'stale'};
        this.outcomes.set(id,o);
        if (this.outcomes.size > 256) {
          const first = this.outcomes.keys().next().value!;
          this.outcomes.delete(first); this.pending.delete(first);
        }
        return o;
      } catch {
        return {requestId:id,state:'failed',revision:this.revision,missing:[],reason:'request_failed'};
      } finally { clearTimeout(timer); this.inFlight.delete(key); }
    };
    const promise = run();
    this.inFlight.set(key,promise);
    return promise;
  }

  prepare(input: Invocation): Promise<Outcome> {
    return this.once('prepare:'+input.requestId, input.requestId, async () => {
      if (!this.initialized) await this.refresh();
      const a = this.get(input.ability);
      const base = {requestId:input.requestId,revision:this.revision,missing:[]};
      if (!a?.supported) return {...base,state:'unsupported'};
      if (a.agentPolicy === 'off' || !a.operations.includes(input.operation)) return {...base,state:'denied'};
      this.pending.set(input.requestId,input);
      if (this.supports('ability.prepare')) return nsgoCall<Outcome>('ability.prepare',{...input});
      const need = nextNeed(a);
      const confirm = a.agentPolicy === 'ask' || needsConfirmation(a.id,input.operation);
      if (need || confirm) return {...base,state:'pending_user',continuationId:input.requestId,
        expiresAt:Date.now()+120000,missing:need ? [need.key] : [],reason:need ? 'os_denied' : 'confirm'};
      return {...base,state:'ready'};
    });
  }

  resolve(r: Resolution) {
    return this.once('resolve:'+r.requestId,r.requestId,async () => {
      const old = this.outcomes.get(r.requestId);
      if (!old) throw Error('请求已失效');
      if (!old.state.startsWith('pending')) return old;
      if (old.expiresAt && Date.now() >= old.expiresAt) return {...old,state:'failed',reason:'timeout'};
      if (this.supports('ability.resolve')) return nsgoCall<Outcome>('ability.resolve',{...r});
      const input = this.pending.get(r.requestId)!;
      const a = this.get(input.ability);
      if (r.action === 'decline' || a?.agentPolicy === 'off') return {...old,state:'denied'};
      if (r.action === 'confirm' && !old.missing.length && old.reason === 'confirm' && a?.supported && !nextNeed(a))
        return {...old,state:'ready',revision:this.revision};
      if (isNsgoHost() || !old.missing.includes(r.key)) return {...old,state:'failed',reason:'manual'};
      if (r.key === 'camera' || r.key === 'mic') {
        const state = await requestMediaGrant(r.key,{inNsgo:false,isMobile:false},new AbortController().signal);
        if (state !== 'granted') return {...old,state:state === 'denied' ? 'denied' : 'failed'};
      } else if (r.key === 'notification.post') {
        if (await Notification.requestPermission() !== 'granted') return {...old,state:'denied'};
      } else if (r.key === 'location') {
        const allowed = await new Promise<boolean>(resolve => navigator.geolocation.getCurrentPosition(
          () => resolve(true),() => resolve(false),{timeout:15000,enableHighAccuracy:false}));
        if (!allowed) return {...old,state:'failed'};
      } else return {...old,state:'unsupported'};
      await this.refresh(true);
      return this.prepare(input);
    });
  }

  resume(o: Outcome) {
    return this.once('resume:'+o.continuationId,o.requestId,async () => {
      const latest = this.outcomes.get(o.requestId);
      if (latest && !latest.state.startsWith('pending')) return latest;
      if (!o.continuationId || !o.state.startsWith('pending')) return o;
      if (o.expiresAt && o.expiresAt <= Date.now()) return {...o,state:'failed',reason:'timeout'};
      if (this.supports('ability.resume')) return nsgoCall<Outcome>('ability.resume',{continuationId:o.continuationId});
      return this.prepare(this.pending.get(o.requestId)!);
    });
  }

  async cancel(o: Outcome) {
    this.outcomes.set(o.requestId,{...o,state:'cancelled'});
    if (o.continuationId && this.supports('ability.cancel')) await nsgoCall('ability.cancel',{continuationId:o.continuationId});
  }

  async summary(fields: DeviceField[], id = requestId()): Promise<ControlResult<DeviceData>> {
    const base = {requestId:id,revision:this.revision};
    if (!Array.isArray(fields) || !fields.length || fields.length>5 || new Set(fields).size!==fields.length ||
      fields.some(f=>!contract.types.DeviceField.includes(f))) {
      return {...base,ok:false,error:{code:'INVALID_ARGUMENT',message:'设备字段无效',reason:'invalid_fields',retryable:false}};
    }
    const policy = this.get('device.summary')?.agentPolicy;
    const consent = this.pending.get(id);
    if (policy === 'off' || (policy === 'ask' && (this.outcomes.get(id)?.state !== 'ready' ||
      consent?.ability !== 'device.summary' || JSON.stringify(consent.args.fields) !== JSON.stringify(fields)))) {
      return {...base,ok:false,error:{code:'PERMISSION_DENIED',message:'已暂停',reason:'level_not_allowed',retryable:false}};
    }
    if (this.supports('device.summary')) return nsgoCall('device.summary',{requestId:id,fields});
    const values = Object.fromEntries(fields.map(f=>[f,f==='platform'? nsgoPlatform()||'web':null]));
    return {...base,ok:true,data:{values,missing:fields.filter(f=>values[f]===null),checkedAt:Date.now()}};
  }
}
export const capabilityBroker = new CapabilityBroker();
