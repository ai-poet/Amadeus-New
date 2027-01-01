import schema from '../../../../contracts/bridge.envelope.v2.schema.json';
import manifest from '../../../../contracts/bridge.ops.v2.json';
import type { NsgoNative } from './nsgoTypes';
import { randomId } from './uuid';

type Data = Record<string, unknown>;
type Frame = {
  v: 2;
  id: string;
  epoch: string;
  seq: number;
  ts: number;
  kind: 'request' | 'response' | 'event';
  capability: string;
  op: string;
  traceId: string;
  ttl: number;
  requestId?: string;
  replyTo?: string;
  payload?: Data;
  result?: unknown;
  error?: { code: string; message: string };
};
type Directory = { version: number; receiptScope?: string; epoch?: string; v2Ops?: string[]; ops?: string[] };
type Snapshot = { platform?: string; capabilities?: { bridge?: Directory } };
const ops = new Map(manifest.ops.map((o) => [o.op, o]));
const idPattern = new RegExp(schema.properties.id.pattern);
const ident = (s: unknown): s is string => typeof s === 'string' && idPattern.test(s);
const record = (x: unknown): x is Data => !!x && typeof x === 'object' && !Array.isArray(x);
const integer = (n: unknown): n is number => Number.isSafeInteger(n) && Number(n) >= 0;
const failure = (code: string, message = code) => Object.assign(new Error(message), { code });
function check(ok: unknown): asserts ok {
  if (!ok) throw failure('INVALID_FRAME');
}

// JSON.parse checks the grammar. Scan the original string as well, before
// duplicate keys (including escaped aliases) can be lost in the parsed map.
function uniqueKeys(raw: string) {
  const stack: Set<string>[] = [];
  const token = /"(?:[^"\\]|\\.)*"|[{}[\]]/g;
  for (const match of raw.matchAll(token)) {
    const s = match[0];
    if (s === '{' || s === '[') {
      stack.push(new Set());
      check(stack.length <= 65);
    } else if (s === '}' || s === ']') stack.pop();
    else {
      let i = match.index! + s.length;
      while (/\s/.test(raw.charAt(i))) i++;
      if (raw[i] !== ':') continue;
      const key = JSON.parse(s);
      const seen = stack[stack.length - 1];
      check(seen && !seen.has(key));
      seen.add(key);
    }
  }
}

function fields(data: unknown, types: Record<string, string | undefined>) {
  check(record(data) && Object.keys(data).every((k) => Object.prototype.hasOwnProperty.call(types, k)));
  for (const [k, type] of Object.entries(types)) {
    if (!type || (!Object.prototype.hasOwnProperty.call(data, k) && type.endsWith('?'))) continue;
    const value = data[k];
    switch (type.replace(/\?$/, '')) {
      case 'int':
        check(integer(value));
        break;
      case 'bool':
        check(typeof value === 'boolean');
        break;
      case 'object':
        check(record(value));
        break;
      case 'strings':
        check(Array.isArray(value) && value.every((x) => typeof x === 'string'));
        break;
      case 'string':
        check(typeof value === 'string');
        break;
      default:
        check(false);
    }
  }
}

export function parseEnvelopeV2(input: string | Uint8Array): Frame {
  check(input.length <= 65536);
  const raw =
    typeof input === 'string'
      ? input
      : new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(input);
  check(new TextEncoder().encode(raw).length <= 65536);
  uniqueKeys(raw);
  const f = JSON.parse(raw, (_, value) => {
    if (typeof value === 'number') check(Math.abs(value) <= Number.MAX_SAFE_INTEGER);
    return value;
  });
  check(record(f) && Object.keys(f).every((k) => Object.prototype.hasOwnProperty.call(schema.properties, k)));
  check(schema.required.every((k) => Object.prototype.hasOwnProperty.call(f, k)) && f.v === 2);
  for (const k of ['id', 'epoch', 'traceId', 'requestId', 'replyTo', 'ticket', 'uiProof']) {
    if (k in f) check(ident(f[k]));
  }
  for (const k of ['seq', 'ts', 'ttl']) check(integer(f[k]) && Number(f[k]) > 0);
  const op = ops.get(String(f.op));
  check(typeof f.op === 'string' && op && f.capability === op.capability && Number(f.ttl) <= 300000);
  if (f.kind !== 'request') check(!('uiProof' in f || 'ticket' in f || 'requestId' in f));
  if (f.kind === 'response') {
    check(op.requestResponse && ident(f.replyTo) && f.id !== f.replyTo && !('payload' in f));
    check('result' in f !== 'error' in f);
    if ('error' in f) {
      fields(f.error, { code: 'string', message: 'string' });
      check(record(f.error) && ident(f.error.code) && f.error.message);
    }
  } else {
    check(op.kind === f.kind && !('result' in f || 'error' in f || 'replyTo' in f));
    fields(f.payload, op.fields);
    if (op.mode === 'write') {
      check(
        record(f.payload) &&
          ident(f.requestId) &&
          f.requestId !== f.id &&
          f.requestId !== f.payload.continuationId &&
          (!('requestId' in f.payload) || f.requestId === f.payload.requestId),
      );
    } else check(!('requestId' in f));
  }
  return f as Frame;
}

export function remainingTTL(start: number, now: number, ...limits: number[]) {
  const left = Math.floor(Math.min(...limits) - Math.max(0, now - start));
  if (left < 1) throw failure('EXPIRED');
  return left;
}

// A gap is local to one subscription. Duplicates never restart its timer.
export class OrderedChanges {
  private later = new Set<number>();
  private timer?: ReturnType<typeof setTimeout>;
  private closed = false;
  constructor(
    private high: number,
    private apply: (n: number) => void,
    private reset: () => void,
  ) {}
  push(n: number) {
    if (this.closed || !integer(n) || n <= this.high || this.later.has(n)) return;
    if (n > this.high + 1) {
      if (this.later.size >= 16) return this.required();
      this.later.add(n);
      this.timer ??= setTimeout(() => this.required(), 500);
      return;
    }
    this.apply(++this.high);
    while (this.later.delete(this.high + 1)) this.apply(++this.high);
    if (!this.later.size) {
      clearTimeout(this.timer);
      this.timer = undefined;
    }
  }
  required() {
    if (this.closed) return;
    this.close();
    this.reset();
  }
  close() {
    this.closed = true;
    clearTimeout(this.timer);
    this.later.clear();
  }
}

type Pending = { frame: Frame; resolve: (v: unknown) => void; reject: (e: Error) => void };
const control = ['bridge.negotiate', 'bridge.ready', 'bridge.ack'];
const unknown = () => failure('RESULT_UNKNOWN', '结果待核，请先查看系统记录');
type Receipt = { state: string; code?: string; result?: unknown };

const handoff = '已交接，后续请在系统中取消';
const notices = new Set<(message: string) => void>();
export function onBridgeNotice(listener: (message: string) => void) {
  notices.add(listener);
  return () => {
    notices.delete(listener);
  };
}
function report(message: string) {
  for (const listener of notices) listener(message);
}

// Persist only opaque pending handles, never arguments, results or permissions.
// On a new connection a handle permits a receipt read, never another write.
class PendingActions {
  private prefix: string;
  constructor(scope: string) {
    this.prefix = 'bridge.pending.' + scope + '.';
  }
  key(op: string, id: string) {
    return this.prefix + op + ':' + id;
  }
  has(op: string, id: string) {
    try {
      return !!localStorage.getItem(this.key(op, id));
    } catch {
      return false;
    }
  }
  mark(op: string, id: string, pending: boolean) {
    try {
      const key = this.key(op, id);
      if (pending) localStorage.setItem(key, '1');
      else localStorage.removeItem(key);
    } catch {
      /* the native journal remains authoritative */
    }
  }
  list() {
    const actions: Array<[string, string]> = [];
    try {
      for (let i = 0; i < localStorage.length && actions.length < 64; i++) {
        const key = localStorage.key(i);
        if (!key?.startsWith(this.prefix)) continue;
        const rest = key.slice(this.prefix.length);
        const op = rest.slice(0, rest.indexOf(':'));
        const id = rest.slice(op.length + 1);
        if (ops.get(op)?.mode === 'write' && ident(id)) actions.push([op, id]);
      }
    } catch {
      /* private browsing */
    }
    return actions;
  }
}

export class BridgeV2 {
  private actions?: PendingActions;
  private pending = new Map<string, Pending>();
  private seq = 0;
  private epoch = '';
  private advertised = new Set<string>();
  private opening?: Promise<Snapshot>;
  private snapshot?: Snapshot;
  async directory() {
    if (this.ready) return this.native.call!<Snapshot>('system.capabilities', {});
    try {
      return await (this.opening ??= this.negotiate());
    } catch (error) {
      if (this.snapshot && !this.closed) return this.snapshot;
      throw error;
    }
  }
  private closed = false;
  private sub?: { id: string; changes: OrderedChanges };
  private reading = 0;
  private ready = false;
  constructor(
    private native: NsgoNative,
    private now = () => performance.now(),
  ) {
    globalThis.addEventListener?.('message', this.receive);
  }
  close() {
    this.closed = true;
    this.reading++;
    this.sub?.changes.close();
    globalThis.removeEventListener?.('message', this.receive);
    for (const p of this.pending.values()) p.reject(failure('STALE'));
  }
  private receive = (e: MessageEvent) => {
    if (
      (e.source && e.source !== globalThis.window) ||
      (e.origin && e.origin !== 'null' && e.origin !== globalThis.location?.origin)
    )
      return;
    if (typeof e.data !== 'string' || this.closed) return;
    let f: Frame;
    try {
      f = parseEnvelopeV2(e.data);
    } catch {
      return;
    }
    if (f.epoch !== this.epoch) return;
    if (
      f.kind === 'event' &&
      f.op === 'ability.changed' &&
      this.sub &&
      f.payload?.subscriptionId === this.sub.id
    ) {
      this.sub.changes.push(Number(f.payload.revision));
      return;
    }
    const p = this.pending.get(f.replyTo ?? '');
    if (f.kind !== 'response' || !p || p.frame.traceId !== f.traceId || p.frame.op !== f.op) return;
    if (f.error) p.reject(failure(f.error.code, f.error.message));
    else p.resolve(f.result);
  };
  private send(op: string, payload: Data, ttl: number, requestId?: string): Promise<unknown> {
    if (this.closed) throw failure('STALE');
    const spec = ops.get(op);
    if (!spec || !this.advertised.has(op)) throw failure('UNSUPPORTED');
    const frame: Frame = {
      v: 2,
      id: randomId(),
      epoch: this.epoch,
      seq: ++this.seq,
      ts: Date.now(),
      kind: 'request',
      capability: spec.capability,
      op,
      traceId: randomId(),
      payload,
      ttl,
      requestId,
    };
    const raw = JSON.stringify(frame);
    parseEnvelopeV2(raw);
    return new Promise((resolve, reject) => {
      const done = () => {
        clearTimeout(timer);
        this.pending.delete(frame.id);
      };
      const timer = setTimeout(() => {
        done();
        reject(failure('TIMEOUT'));
      }, ttl);
      this.pending.set(frame.id, {
        frame,
        resolve: (v) => {
          done();
          resolve(v);
        },
        reject: (e) => {
          done();
          reject(e);
        },
      });
      try {
        this.native.postV2!(raw);
      } catch (error) {
        done();
        const code = (error as { code?: string })?.code;
        reject(code === 'DENIED' || code === 'FRAME_TOO_LARGE' ? error : failure('DISCONNECTED'));
      }
    });
  }
  private async negotiate() {
    const start = this.now();
    const dir = this.native.call!<Snapshot>('system.capabilities', { clientId: randomId() });
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const snap = await Promise.race([
        dir,
        new Promise<never>((_, reject) => {
          timer = setTimeout(() => reject(failure('TIMEOUT')), 3000);
        }),
      ]);
      if (this.closed) throw failure('STALE');
      const bridge = snap.capabilities?.bridge;
      if (
        bridge?.version !== 1 ||
        (snap.platform && snap.platform !== this.native.platform) ||
        !ident(bridge.epoch) ||
        !Array.isArray(bridge.v2Ops)
      )
        throw failure('UNSUPPORTED');
      this.snapshot = snap;
      this.epoch = bridge.epoch;
      this.advertised = new Set(bridge.v2Ops);
      for (const op of control) {
        const reply = await this.send(op, {}, remainingTTL(start, this.now(), 3000));
        check(record(reply) && reply.ok === true && reply.version === 2);
      }
      remainingTTL(start, this.now(), 3000);
      this.ready = true;
      if (ident(bridge.receiptScope)) {
        this.actions = new PendingActions(bridge.receiptScope);
        void this.recover();
      }
      return snap;
    } catch (error) {
      // A late handshake can refresh the directory only. Never unblock writes
      // or deliver an old response into a new client.
      if (!this.closed && ['TIMEOUT', 'EXPIRED'].includes((error as Error & { code: string }).code)) {
        void this.native.call!('system.capabilities', {}).catch(() => {});
      }
      throw error;
    } finally {
      clearTimeout(timer);
    }
  }

  private async receipt<T>(op: string, requestId: string, args?: Data): Promise<T> {
    const row = (await this.send('bridge.receipt', { op, requestId, args }, 5000).catch((error) => {
      if (error?.code === 'CONFLICT') throw error;
      return null;
    })) as Receipt | null;
    if (this.closed) throw failure('STALE');
    if (!row || !['committed', 'cancelled', 'handedOff'].includes(row.state)) throw unknown();
    this.actions?.mark(op, requestId, false);
    if (row.state === 'cancelled') throw failure(row.code || 'CANCELLED', '操作已取消');
    if (row.state === 'handedOff') report(handoff);
    return row.result as T;
  }

  private async recover() {
    for (const [op, id] of this.actions?.list() ?? []) {
      if (this.closed) break;
      try {
        await this.receipt(op, id);
      } catch (error) {
        if (!this.closed && (error as { code: string }).code === 'RESULT_UNKNOWN') report(unknown().message);
      }
    }
  }

  async call<T>(op: string, args: Data, requestId?: string): Promise<T> {
    const spec = ops.get(op);
    if (!spec || !spec.requestResponse || control.includes(op)) throw failure('UNSUPPORTED');
    const start = this.now();
    try {
      await (this.opening ??= this.negotiate());
    } catch (error) {
      if (!this.closed && this.epoch && (op === 'ability.list' || spec.mode === 'stop')) {
        return (await this.send(op, args, remainingTTL(start, this.now(), spec.timeout))) as T;
      }
      throw error;
    }
    if (this.closed) throw failure('STALE');
    const write = spec.mode === 'write';
    const id = write ? (requestId ?? (args.requestId as string | undefined) ?? randomId()) : undefined;
    const ttl = remainingTTL(start, this.now(), spec.timeout);
    if (id && this.actions?.has(op, id)) return this.receipt<T>(op, id, args);
    if (id) this.actions?.mark(op, id, true);
    try {
      const result = await this.send(op, args, ttl, id);
      if (this.closed) throw failure('STALE');
      if (id) this.actions?.mark(op, id, false);
      if (record(result) && result.state === 'handedOff') report(handoff);
      return result as T;
    } catch (e) {
      if (!id || this.closed) throw e;
      if (['TIMEOUT', 'DISCONNECTED', 'RESULT_UNKNOWN', 'EXPIRED'].includes((e as { code: string }).code)) {
        return this.receipt<T>(op, id);
      }
      this.actions?.mark(op, id, false);
      throw e;
    }
  }

  async subscribe<T>(apply: (snapshot: T) => void, changed: () => void, retry = true): Promise<void> {
    const generation = ++this.reading;
    try {
      const r = await this.call<{ snapshot: T; subscriptionId: string; highWater: number }>(
        'bridge.subscribe',
        {},
      );
      if (this.closed || generation !== this.reading) return;
      check(ident(r.subscriptionId) && integer(r.highWater));
      this.sub?.changes.close();
      this.sub = {
        id: r.subscriptionId,
        changes: new OrderedChanges(r.highWater, changed, () => {
          if (generation === this.reading) void this.subscribe(apply, changed, false).catch(() => {});
        }),
      };
      apply(r.snapshot);
      await this.call('bridge.confirm', { subscriptionId: r.subscriptionId, highWater: r.highWater });
    } catch (e) {
      if (generation !== this.reading || this.closed) return;
      if (retry && (e as { code: string }).code === 'RESET_REQUIRED')
        return this.subscribe(apply, changed, false);
      throw e;
    }
  }
  unsubscribe() {
    this.reading++;
    this.sub?.changes.close();
    if (this.ready && this.sub)
      void this.call('bridge.unsubscribe', { subscriptionId: this.sub.id }).catch(() => {});
    this.sub = undefined;
  }
}

// Legacy file transfers and media handles outlive individual control
// messages. Check their owner again after awaiting a native result.
let generation = 0;
export function bridgeGeneration() {
  return generation;
}
let active: { native: NsgoNative; bridge: BridgeV2 } | undefined;
export function invalidateBridge() {
  generation++;
  active?.bridge.close();
  active = undefined;
}
export function bridgeFor(native: NsgoNative | null) {
  if (!native) return;
  // Once a transport has started opening, losing its entry point must
  // fail closed. A legacy write could repeat an already delivered action.
  if (active?.native === native) return active.bridge;
  if (!native.postV2 || !native.call) return;
  if (active) invalidateBridge();
  active = { native, bridge: new BridgeV2(native) };
  return active.bridge;
}
export function usesEnvelope(op: string) {
  return ops.has(op) && op !== 'bridge.ready';
}
