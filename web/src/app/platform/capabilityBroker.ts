import { bridgeFor, invalidateBridge } from './bridgeV2';
import { shallowRef } from 'vue';
import contract from '../../../../contracts/abilities.v1.json';
import { isNsgoHost, nsgoCall, nsgoNative, nsgoPlatform, onNsgoEvent } from './nsgoCore';
import { getStorage, getStorageJson, setStorageJson } from './storage';
import { allowsAbilityProvider } from './platformCapabilities';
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
  available?: boolean; needs?: Need[]; policy?: AgentPolicy; effectiveOps?: string[]; version?: number;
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
type Resolution = { requestId: string; key: string; action: 'request'|'settings'|'decline'|'decline_session'|'confirm'|'confirm_session' };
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
  if (a.reason === 'probe_failed' && !a.supported) return '待核对';
  if (!a.supported) return '不支持';
  if (a.agentPolicy === 'off') return '已暂停';
  if (a.systemStatus !== 'ready') return '未就绪';
  if (!a.available && a.reason==='probe_failed') return '待核对';
  if (!a.available && a.agentPolicy !== 'ask') return '待核对';
  return policyLabel[a.agentPolicy];
}
let seq = 0;
export const requestId = (): string => globalThis.crypto?.randomUUID?.() ?? `web-${Date.now()}-${++seq}`;
export function abilityForTool(name: string) {
  return contract.items.find(item => item.operations.includes(name))?.id;
}
export function nextNeed(a: Ability) {
  return a.needs?.[0] ?? missingBranch(a.alternatives)[0];
}
function missingBranch(branches: Need[][]): Need[] {
  const rank = {ready: 0, action: 1, degraded: 2, unavailable: 3};
  const score = (needs: Need[]) => Math.max(0, ...needs.map(n => rank[n.systemStatus]));
  const cost = (needs: Need[]) => needs.filter(n => n.systemStatus !== 'ready').length;
  return [...branches].sort((x,y) => score(x)-score(y) || cost(x)-cost(y))[0]
    ?.filter(n => n.systemStatus !== 'ready') ?? [];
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
const authorizationOps = ['ability.prepare','ability.resolve','ability.resume','ability.cancel'];
const androidOps = ['screen.lookOnce','screen.lookAck','alarm.capabilities','alarm.sync','call.consumePending'];
const publicOps = ['dialer.open','apps.launch','reminder.createLocal','draft.compose','context.busy','window.focus','research.open','files.plan','profile.transfer'];
const requiresPublic = (d: Definition) => d.bridgeOps?.includes('ability.execute');

function branchesFor(d: Definition, platform: string) {
  return d.alternatives.filter((_,i) => !d.branchPlatforms || d.branchPlatforms[i].includes(platform));
}
function localList(revision: number, grants: Record<string, GrantState> = {}): Ability[] {
  const platform = nsgoPlatform() || 'web';
  const native = isNsgoHost();
  const policies = getStorageJson<Policies>(policyKey(), {});
  const needs = (keys: string[]) => keys.map(k => ({ ...unknown(k, revision), ...grants[k] }));
  return contract.items.map(d => {
    let supported = !d.manualOnly && !requiresPublic(d) && d.platforms.includes(platform);
    if (!native && typeof navigator !== 'undefined') {
      if (d.id === 'vibrate') supported = !!navigator.vibrate;
      if (d.id === 'clipboard') supported = !!navigator.clipboard;
      if (d.id === 'location') supported = !!navigator.geolocation;
      if (d.id === 'notify.send') supported = typeof Notification !== 'undefined';
    }
    const alternatives = branchesFor(d,platform).map(needs);
    const optional = needs(d.optional.filter(k => !permissionKeys[k].platforms.length || permissionKeys[k].platforms.includes(platform)));
    const missing = missingBranch(alternatives);
    const saved = policies[d.id];
    const agentPolicy = d.manualOnly ? 'off' : saved?.agentPolicy ?? (legacyPaused(d.id) ? 'off' : d.agentPolicy as AgentPolicy);
    const systemStatus = !supported ? 'unavailable' : native || missing.some(n=>n.systemStatus==='degraded') ? 'degraded' : missing.length ? 'action' : 'ready';
    const available = supported && agentPolicy !== 'off' && systemStatus === 'ready';
    const effectiveOps = !supported || native || agentPolicy === 'off' ? [] : d.operations.filter(op =>
      !publicOps.includes(op) && !androidOps.includes(op) && op !== 'stage.syncState');
    const reason = d.manualOnly ? 'not_implemented' : !supported ? 'unavailable' : native ? 'missing_operation'
      : agentPolicy === 'off' ? 'level_not_allowed' : missing[0]?.reason;
    return { ...d, supported:supported && !native, revision, alternatives, optional, agentPolicy, policy:agentPolicy, needs:missing,
      available, effectiveOps, reason, intent: agentPolicy === 'off' ? 'paused' : 'available', systemStatus,
      policyRevision: saved?.policyRevision ?? 0,
      state: !supported ? 'unsupported' : agentPolicy === 'off' ? 'paused' : available ? 'ready' : 'needs_action' };
  });
}

// Preserve local routes, group names and platform constraints on old shells.
// A legacy "ready" states only that the OS is ready. It is not an approval.
function normalize(raw: Ability, ops: Set<string>): Ability | undefined {
  const d = contract.items.find(x=>x.id===raw.id);
  if (!d) return;
  const platform = nsgoPlatform() || 'web';
  const required = branchesFor(d,platform);
  const alternatives = (raw.alternatives ?? []).filter(branch=>
    branch.every(n=>n.systemStatus!=='ready'||n.state==='granted'||n.state==='not-gated') && required.some(keys=>
    keys.length===branch.length && keys.every(k=>branch.some(n=>n.key===k))));
  const agentPolicy = raw.agentPolicy==='off' || raw.policy==='off' || (raw.policyRevision===0 && legacyPaused(d.id))
    ? 'off' : raw.policy ?? raw.agentPolicy;
  const advertised = !isNsgoHost() || [...authorizationOps,...(d.bridgeOps ?? []),
    ...(d.id==='screen.look' && platform==='android' ? ['screen.lookOnce','screen.lookAck','screen.stopSession'] : [])].every(op=>ops.has(op));
  const declared = raw.effectiveOps ?? raw.operations ?? [];
  const filtered = d.operations.filter(op=>declared.includes(op)
    && (!publicOps.includes(op) || (ops.has('ability.execute') && ops.has('ability.stopTask') && raw.effectiveOps?.includes(op)))
    && (!['dialer.open','apps.launch'].includes(op) || platform==='android')
    && (!androidOps.includes(op) || platform==='android')
    && (!isNsgoHost() || ((!androidOps.includes(op) && op!=='stage.syncState') || ops.has(op)))
    && (op!=='self.phone.read_clipboard'||!isNsgoHost()||ops.has('clipboard.read'))
    && (op!=='self.phone.write_clipboard'||!isNsgoHost()||ops.has('clipboard.write')));
  const provided = allowsAbilityProvider(d.id,platform,nsgoNative()?.capabilities);
  const supported = provided && raw.supported===true && !d.manualOnly && d.platforms.includes(platform) && advertised
    && alternatives.length>0 && raw.systemStatus!=='unavailable' && ['ask','on','off'].includes(agentPolicy)
    && (agentPolicy==='off'||filtered.length>0) && (raw.version===undefined||raw.version===contract.version);
  const effectiveOps = supported && agentPolicy!=='off' ? filtered : [];
  const missing = missingBranch(alternatives);
  const needs = raw.needs?.length && raw.needs.every(n=>missing.some(m=>m.key===n.key))
    && raw.needs.length===missing.length ? raw.needs : missing;
  const available = supported && !raw.needs?.length && raw.available===true && agentPolicy!=='off' && !needs.length &&
    raw.systemStatus==='ready' && raw.state==='ready' && raw.intent!=='paused';
  const reason = d.manualOnly ? 'not_implemented' : !provided ? 'provider_unavailable' : !advertised ? 'missing_operation'
    : agentPolicy==='off' ? 'level_not_allowed' : raw.reason ?? (!supported || raw.available===undefined ? 'probe_failed' : undefined);
  return {...d, ...raw, scene:d.scene, route:d.route, risk:d.risk, platforms:d.platforms, fallback:raw.fallback || d.fallback,
    agentPolicy, policy:agentPolicy, available, supported, effectiveOps, needs, alternatives, optional:raw.optional ?? [], reason,
    state: !supported ? 'unsupported' : agentPolicy==='off' ? 'paused' : available ? 'ready' : 'needs_action',
    intent:agentPolicy==='off'?'paused':'available'};
}
const permissionNames: Record<string, string> = { mic:'microphone',camera:'camera',location:'geolocation','notification.post':'notifications' };
const confirmedByDesign = new Set(['vision.camera','vision.video','realtime.voice','session.search','screen.look',
  'screen.session','video.watch','app.open','clipboard','location','dial','email','call.incoming','file.pickFiles']);
export function needsConfirmation(id: string, operation: string) {
  return publicOps.includes(operation) || confirmedByDesign.has(id) || ['alarm.sync','create','reminder.createLocal','self.audio_speaker.set_volume'].includes(operation) || /(?:delete|remove|replace|clear_all|update_alarm|add_alarm|cancel_task|memory_search)/.test(operation);
}

export class CapabilityBroker {
  readonly items = shallowRef<Ability[]>(localList(0));
  readonly grants = shallowRef<Record<string, GrantState>>({});
  revision = 0;
  private ops = shallowRef(new Set<string>());
  private inFlight = new Map<string, Promise<Outcome>>();
  private outcomes = new Map<string, Outcome>();
  private pending = new Map<string, Invocation>();
  private subscriptions = new Map<string,PermissionStatus>();
  private generation = 0;
  private initialized = false;
  private listening = false;
  private subscribed = false;
  private epoch = 0;
  private identity = '';
  bindIdentity(value: string) {
    if (this.identity!==value) {
      this.identity=value;
      this.remembered.clear();
      this.declined.clear();
    }
  }
  private remembered = new Set<string>();
  private declined = new Set<string>();
  private consumed = new Set<string>();
  private bindings = new Map<string,string>();
  reset() {
    invalidateBridge();
    this.subscribed = false;
    this.epoch++; this.generation++;
    this.remembered.clear(); this.declined.clear(); this.consumed.clear(); this.bindings.clear();
    this.outcomes.clear(); this.pending.clear(); this.inFlight.clear(); this.grants.value = {};
    this.ops.value = new Set(); this.revision = 0; this.initialized = false; this.items.value = localList(0);
  }
  private scope(input: Invocation) {
    return JSON.stringify([policyKey(),this.identity,input.ability,input.operation,input.args,this.get(input.ability)?.policyRevision]);
  }
  canRemember(input: Invocation) {
    const v = input.args.volume;
    return input.ability==='volume' && input.operation==='self.audio_speaker.set_volume' &&
      this.get('volume')?.agentPolicy==='on' && Object.keys(input.args).length===1 &&
      typeof v==='number' && Number.isInteger(v) && v>=0 && v<=100;
  }
  rememberedFor(input: Invocation) { return this.canRemember(input) && this.remembered.has(this.scope(input)); }
  canRun(a: Ability, op: string) {
    return a.supported && a.agentPolicy!=='off' && !!a.effectiveOps?.includes(op)
      && allowsAbilityProvider(a.id,nsgoPlatform(),nsgoNative()?.capabilities);
  }

  get(id: string) { return this.items.value.find(a => a.id === id); }
  supports(op: string) { return this.ops.value.has(op); }

  merge(list: List) {
    if (list.revision < this.revision) return;
    const current = new Map(this.items.value.map(a => [a.id, a]));
    for (const id of list.removed ?? []) current.delete(id);
    for (const a of list.items) {
      if (a.revision < (current.get(a.id)?.revision ?? 0)) continue;
      const item = normalize(a,this.ops.value);
      if (item) current.set(a.id,item);
    }
    this.revision = list.revision;
    this.items.value = [...current.values()];
    const grants = {...this.grants.value};
    for (const a of current.values()) {
      if (!a.supported || a.revision===0) continue;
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
    if (isNsgoHost()) {
      try {
        if (!this.initialized || force || !this.supports('ability.list')) {
          const snap = await (bridgeFor(nsgoNative())?.directory() ??
            nsgoCall<{platform?:string;capabilities?: {bridge?: {version?:number;ops?:string[]}}}>('system.capabilities'));
          if (gen !== this.generation) return;
          const bridge = snap?.capabilities?.bridge;
          const incompatible = (bridge?.version!==undefined && bridge.version!==1) ||
            (snap?.platform && snap.platform!==nsgoPlatform());
          const advertised = new Set(incompatible ? [] : bridge?.ops ?? []);
          const v2 = bridge as { v2Ops?: string[] } | undefined;
          for (const op of ['ability.execute','ability.stopTask']) {
            advertised.delete(op);
            if (!incompatible && bridgeFor(nsgoNative()) && v2?.v2Ops?.includes(op)) advertised.add(op);
          }
          if (advertised.has('ability.list') !== this.supports('ability.list')) {
            this.revision = 0;
            this.items.value = localList(0);
            this.grants.value = {};
            this.outcomes.clear(); this.pending.clear(); this.remembered.clear();
            force = true;
          }
          this.ops.value = advertised;
        }
        if (this.supports('ability.list')) {
          const bridge = bridgeFor(nsgoNative());
          if (bridge && this.listening && !this.subscribed) {
            const epoch = this.epoch;
            this.subscribed = true;
            try {
              await bridge.subscribe<List>(snapshot => {
                if (epoch === this.epoch && this.listening) this.merge(snapshot);
              }, () => {
                if (epoch === this.epoch && this.listening) void this.refresh().catch(() => {});
              });
              if (epoch !== this.epoch || !this.listening || gen !== this.generation) return;
              this.initialized = true;
              return;
            } catch (error) {
              if (epoch !== this.epoch || gen !== this.generation) return;
              this.subscribed = false;
              if (!['TIMEOUT', 'EXPIRED', 'UNSUPPORTED'].includes((error as {code: string}).code)) throw error;
              // A timed-out negotiation still permits a v2 directory read.
            }
          }
          const sinceRevision = force || !this.initialized ? 0 : this.revision;
          const list = await nsgoCall<List>('ability.list', {sinceRevision});
          if (gen !== this.generation) return;
          if (!Array.isArray(list?.items) || !Number.isSafeInteger(list.revision)) throw Error('设备状态待核对');
          if (list.revision<this.revision) throw Error('目录已过期');
          if (!sinceRevision) {
            this.items.value = localList(0);
            this.grants.value = {};
          }
          this.merge(list);
        } else {
          this.grants.value = Object.fromEntries(Object.keys(permissionNames).map(key=>[key,unknown(key,0)]));
          this.items.value = localList(0);
        }
      } catch (error) {
        if (gen!==this.generation) return;
        this.initialized=false;
        this.subscribed=false;
        this.grants.value={};
        this.items.value=localList(0).map(a=>({...a,supported:false,reason:'probe_failed'}));
        throw error;
      }
    } else await this.probeMany(Object.keys(permissionNames));
    if (gen === this.generation) this.initialized = true;
  }

  private refreshEvent = () => { if (!globalThis.document?.hidden) void this.refresh(true).catch(() => {}); };
  listen() {
    this.listening = true;
    const offs = ['system.capabilities','ability.changed','host.ready'].map(event => onNsgoEvent(event, this.refreshEvent));
    offs.push(onNsgoEvent('backend.changed', () => {
      this.reset(); this.refreshEvent();
    }));
    document.addEventListener('visibilitychange',this.refreshEvent);
    window.addEventListener('focus',this.refreshEvent);
    this.refreshEvent();
    return () => {
      this.generation++;
      this.listening = false;
      this.subscribed = false;
      bridgeFor(nsgoNative())?.unsubscribe();
      offs.forEach(off => off());
      document.removeEventListener('visibilitychange',this.refreshEvent);
      window.removeEventListener('focus',this.refreshEvent);
      this.subscriptions.forEach(s => s.removeEventListener('change',this.refreshEvent));
    };
  }

  async setPolicy(a: Ability, agentPolicy: AgentPolicy) {
    if (!a.supported || this.get(a.id)?.policyRevision !== a.policyRevision) throw Error('请刷新后再试');
    if (this.supports('ability.setPolicy')) {
      const epoch=this.epoch;
      const updated = await nsgoCall<Ability>('ability.setPolicy',{id:a.id,agentPolicy,ifPolicyRevision:a.policyRevision});
      if (epoch!==this.epoch || updated.id!==a.id) throw Error('请求已失效');
      this.merge({revision:updated.revision,items:[updated],removed:[]});
      return;
    }
    if (isNsgoHost()) throw Error('当前宿主无法更改策略');
    const key = policyKey();
    await setStorageJson(key,{...getStorageJson<Policies>(key,{}),[a.id]:{agentPolicy,policyRevision:a.policyRevision+1}},true);
    await this.refresh(true);
  }

  private once(key: string, id: string, task: () => Promise<Outcome>) {
    const epoch = this.epoch;
    const running = this.inFlight.get(key);
    if (running) return running;
    const run = async ():Promise<Outcome> => {
      let timer: ReturnType<typeof setTimeout> | undefined;
      try {
        const o = await Promise.race([task(), new Promise<Outcome>(resolve => {
          timer = setTimeout(() => resolve({requestId:id,state:'failed',revision:this.revision,missing:[],reason:'timeout'}),120000);
        })]);
        if (epoch!==this.epoch || o.requestId!==id) return {requestId:id,state:'cancelled',revision:this.revision,missing:[],reason:'stale'};
        const old = this.outcomes.get(id);
        if (old && ((o.revision < old.revision && !['denied','cancelled'].includes(o.state)) || old.state === 'cancelled' || old.state === 'denied')) return old;
        if (o.revision < this.revision && o.state === 'ready') return {...o,state:'failed',reason:'stale'};
        this.outcomes.set(id,o);
        if (this.outcomes.size > 256) {
          const first = this.outcomes.keys().next().value!;
          this.outcomes.delete(first); this.pending.delete(first); this.bindings.delete(first); this.consumed.delete(first);
        }
        return o;
      } catch {
        return {requestId:id,state:'failed',revision:this.revision,missing:[],reason:'request_failed'};
      } finally { clearTimeout(timer); if(epoch===this.epoch) this.inFlight.delete(key); }
    };
    const promise = run();
    this.inFlight.set(key,promise);
    return promise;
  }

  prepare(input: Invocation): Promise<Outcome> {
    input = JSON.parse(JSON.stringify(input)) as Invocation;
    const binding = JSON.stringify(input);
    const previous = this.bindings.get(input.requestId);
    const cached = this.outcomes.get(input.requestId);
    if (cached && (cached.state==='denied'||cached.state==='cancelled')) return Promise.resolve(cached);
    if (!input.requestId || input.requestId.length>128 || (previous && previous!==binding) || this.consumed.has(input.requestId)) {
      return Promise.resolve({requestId:input.requestId,state:'failed',reason:'stale',revision:this.revision,missing:[]});
    }
    this.bindings.set(input.requestId,binding);
    return this.once('prepare:'+input.requestId, input.requestId, async () => {
      if (!this.initialized) await this.refresh();
      const a = this.get(input.ability);
      const base = {requestId:input.requestId,revision:this.revision,missing:[]};
      if (!a?.supported) return {...base,state:'unsupported'};
      if (a.agentPolicy === 'off' || !a.operations.includes(input.operation) || this.declined.has(this.scope(input))) return {...base,state:'denied'};
      if (!this.canRun(a,input.operation)) return {...base,state:'unsupported',reason:'missing_operation'};
      this.pending.set(input.requestId,input);
      if (isNsgoHost()) {
        if (!authorizationOps.every(op=>this.supports(op))) return {...base,state:'unsupported',reason:'missing_operation'};
        return nsgoCall<Outcome>('ability.prepare',{...input});
      }
      const need = nextNeed(a);
      const confirm = a.agentPolicy === 'ask' || (needsConfirmation(a.id,input.operation) && !this.rememberedFor(input));
      if (need || confirm) return {...base,state:'pending_user',continuationId:input.requestId,
        expiresAt:Date.now()+120000,missing:need ? [need.key] : [],reason:need ? 'os_denied' : 'confirm'};
      return {...base,state:'ready'};
    });
  }

  resolve(r: Resolution) {
    return this.once((r.action.startsWith('decline')?'decline:':'resolve:')+r.requestId,r.requestId,async () => {
      const old = this.outcomes.get(r.requestId);
      if (!old) throw Error('请求已失效');
      if (old.state==='ready' && !r.action.startsWith('decline')) throw Error('请求已处理');
      if (!old.state.startsWith('pending') && old.state!=='ready') return old;
      if (old.expiresAt && Date.now() >= old.expiresAt) return {...old,state:'failed',reason:'timeout'};
      const input = this.pending.get(r.requestId);
      if (!input || this.consumed.has(r.requestId)) throw Error('请求已失效');
      const scope = this.scope(input);
      if (r.action.startsWith('decline')) {
        this.remembered.delete(scope);
        if (r.action==='decline_session') this.declined.add(scope);
        this.outcomes.set(r.requestId,{...old,state:'denied'});
      }
      if (r.action==='confirm_session' && !this.canRemember(input)) return {...old,state:'denied'};
      if (isNsgoHost()) {
        if (!this.supports('ability.resolve')) throw Error('宿主不可用');
        const o = await nsgoCall<Outcome>('ability.resolve',{...r});
        if (r.action==='confirm_session' && o.requestId===r.requestId && o.state==='ready' && o.revision>=this.revision &&
          this.pending.get(r.requestId)===input && this.outcomes.get(r.requestId)===old && !this.declined.has(scope)) this.remembered.add(scope);
        return o;
      }
      const a = this.get(input.ability);
      if (r.action.startsWith('decline') || a?.agentPolicy === 'off') return {...old,state:'denied'};
      if ((r.action==='confirm'||r.action==='confirm_session') && !r.key && !old.missing.length && old.reason==='confirm' && a?.available && !nextNeed(a)) {
        if (r.action==='confirm_session') this.remembered.add(scope);
        return {...old,state:'ready',revision:this.revision};
      }
      if (r.action!=='request' || !old.missing.includes(r.key) || nextNeed(a!)?.action!=='request') return {...old,state:'failed',reason:'manual'};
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
      if (isNsgoHost()) throw Error('宿主不可用');
      return this.prepare(this.pending.get(o.requestId)!);
    });
  }

  async refuse(o: Outcome) {
    if (!o.state.startsWith('pending')) return this.cancel(o);
    return this.resolve({requestId:o.requestId,key:'',action:'decline'});
  }

  async cancel(o: Outcome) {
    this.outcomes.set(o.requestId,{...o,state:'cancelled'});
    if (o.continuationId && this.supports('ability.cancel')) await nsgoCall('ability.cancel',{continuationId:o.continuationId});
  }

  async consume(input: Invocation, outcome: Outcome) {
    const {requestId:id} = input;
    if (outcome.state!=='ready' || outcome.requestId!==id || this.outcomes.get(id)?.state!=='ready' ||
      this.bindings.get(id)!==JSON.stringify(input) || this.consumed.has(id)) return false;
    this.consumed.add(id);
    const epoch = this.epoch;
    if (isNsgoHost()) {
      if (!this.supports('ability.resume') || !outcome.continuationId) return false;
      // Summary and public phone targets consume at their native provider boundary.
      const provider = (input.ability==='notify.send' && !!nsgoNative()?.postV2) || ['device.summary','app.open','dial','clipboard'].includes(input.ability);
      const fresh = await nsgoCall<Outcome>('ability.resume',{continuationId:outcome.continuationId,
        ...(provider ? {} : {consume:input})});
      if (fresh.requestId!==id || fresh.state!=='ready' || fresh.revision<this.revision) return false;
    }
    const a = this.get(input.ability);
    return epoch===this.epoch && !!a && this.canRun(a,input.operation) && !this.declined.has(this.scope(input)) &&
      this.outcomes.get(id)?.state==='ready' && (!outcome.expiresAt || Date.now()<outcome.expiresAt);
  }

  async summary(fields: DeviceField[], id = requestId()): Promise<ControlResult<DeviceData>> {
    const base = {requestId:id,revision:this.revision};
    if (!Array.isArray(fields) || !fields.length || fields.length>5 || new Set(fields).size!==fields.length ||
      fields.some(f=>!contract.types.DeviceField.includes(f))) {
      return {...base,ok:false,error:{code:'INVALID_ARGUMENT',message:'设备字段无效',reason:'invalid_fields',retryable:false}};
    }
    const device = this.get('device.summary');
    const policy = device?.agentPolicy;
    const consent = this.pending.get(id);
    if (policy === 'off' || (policy === 'ask' && (this.outcomes.get(id)?.state !== 'ready' ||
      consent?.ability !== 'device.summary' || JSON.stringify(consent.args.fields) !== JSON.stringify(fields)))) {
      return {...base,ok:false,error:{code:'PERMISSION_DENIED',message:'已暂停',reason:'level_not_allowed',retryable:false}};
    }
    if (isNsgoHost()) {
      if (!device || !this.supports('device.summary') || !this.canRun(device,'read')) {
        return {...base,ok:false,error:{code:'UNSUPPORTED',message:'设备状态待核对',reason:'missing_operation',retryable:true}};
      }
      return nsgoCall('device.summary',{requestId:id,fields});
    }
    if (!device || !this.canRun(device,'read')) {
      return {...base,ok:false,error:{code:'UNSUPPORTED',message:'设备状态待核对',reason:'missing_operation',retryable:true}};
    }
    const values = Object.fromEntries(fields.map(f=>[f,f==='platform'? nsgoPlatform()||'web':null]));
    return {...base,ok:true,data:{values,missing:fields.filter(f=>values[f]===null),checkedAt:Date.now()}};
  }
}
export const capabilityBroker = new CapabilityBroker();
