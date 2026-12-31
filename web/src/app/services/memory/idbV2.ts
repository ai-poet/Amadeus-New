import sha256 from 'crypto-js/sha256';
import { requestValue, transaction, type StorageState } from '@/app/platform/fs';
import {
  bytes, failure, pathAllowed, topic, validResult, validateInput,
  type Change, type Hit, type MemoryClient, type MemoryInputs, type Meta, type Op, type Result,
} from '@/app/platform/memoryClient';

type Options = {
  profileAlias: string;
  actor: string;
  session: string;
  authorized: () => boolean;
  // 仅供显式启用的测试/影子库。未封装密钥前生产客户端保持锁定。
  plaintextShadow?: boolean;
  onState?: (state: StorageState) => void;
  // 宿主在事务之外显示改前、改后全文。等待用户期间绝不持有 IDB 事务。
  confirm?: (preview: Readonly<{ op: Op; path: string; to?: string; before: string; after: string }>) => Promise<boolean>;
};
type Receipt = { until: number; digest: string; result: Result };
type Commit = {
  schemaVersion: 2;
  revision: number;
  files: Record<string, Meta>;
  receipts: Record<string, Receipt>;
  trash: Record<string, { until: number; meta: Meta }>;
};
type Mutation = MemoryInputs['write'] | MemoryInputs['delete'] | MemoryInputs['rename'];
type Cursor = { binding: string; offset: number; until: number };
const stores = ['heads', 'commits', 'objects', 'migrations'];
const day = 86400000;
const uid = () => crypto.randomUUID();
const hash = (...values: unknown[]) => sha256(JSON.stringify(values)).toString();
const fold = (text: string) => text.normalize('NFC').toLowerCase();
const compare = (a: Meta, b: Meta) => a.path < b.path ? -1 : a.path > b.path ? 1 : 0;

function openDatabase(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open('amadeus-memory-v2', 1);
    req.onupgradeneeded = () => { for (const name of stores) req.result.createObjectStore(name); };
    req.onerror = () => reject(req.error);
    req.onblocked = () => reject(new Error('BUSY'));
    req.onsuccess = () => resolve(req.result);
  });
}

function keyOf(op: Op, args: MemoryInputs[Op]) {
  return hash(op, Object.entries(args).sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0));
}
function append(old: string, text: string) {
  return old + (old && !old.endsWith('\n') && !text.startsWith('\n') ? '\n' : '') + text;
}
function checkBody(path: string, text: string) {
  if (bytes(text) > 65536) return failure('TOO_LARGE');
  if (topic(path)) return;
  if (text.length > (path === 'memories/user.md' ? 1200 : 2000)) return failure('TOO_LARGE');
  const lines = text.split('\n').map(l => l.trim()).filter(Boolean);
  if (new Set(lines).size !== lines.length) return failure('DUPLICATE');
}

export class IDBMemoryClient implements MemoryClient {
  private db?: Promise<IDBDatabase>;
  private channel?: BroadcastChannel;
  private listeners = new Set<(c: Change) => void>();
  private tickets = new Map<string, number>();
  private cursors = new Map<string, Cursor>();
  private readonly options: Readonly<Options>;

  constructor(options: Options) {
    this.options = Object.freeze({ ...options });
    if (typeof window !== 'undefined' && window.BroadcastChannel) {
      try {
        this.channel = new BroadcastChannel('amadeus-memory-v2');
        this.channel.onmessage = ({ data }) => {
          if (data?.profileAlias === this.options.profileAlias && Number.isSafeInteger(data.revision) &&
              Array.isArray(data.paths) && data.paths.every((p: unknown) => typeof p === 'string' && pathAllowed(p))) {
            this.emit({ revision: data.revision, paths: data.paths });
          }
        };
      } catch { /* 无跨窗口通知时仍有事务 CAS */ }
    }
  }
  watch(fn: (c: Change) => void) {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }
  close() {
    this.channel?.close();
    this.listeners.clear();
    this.tickets.clear();
    this.cursors.clear();
    void this.db?.then(db => db.close(), () => {});
    this.db = undefined;
  }
  private emit(change: Change) {
    if (!this.options.authorized()) return;
    for (const fn of this.listeners) {
      try { fn(change); } catch { /* 订阅者不能改变已提交回执 */ }
    }
  }
  // 仅本机宿主展示差异并获得用户同意后调用。实例绑定身份、角色和会话。
  approve(op: 'delete' | 'rename' | 'write' | 'append', args: Mutation) {
    if (!this.options.authorized() || validateInput(op, args)) return false;
    this.tickets.set(keyOf(op, args), Date.now() + 60000);
    return true;
  }

  async call<T extends Op>(op: T, input: MemoryInputs[T]): Promise<Result<T>> {
    const args = { ...input };
    const result = await this.run(op, input);
    const { confirm, authorized } = this.options;
    if (result.ok || result.code !== 'NEED_CONFIRMATION' || !confirm || !('requestId' in args)) return result;
    const previous = args.ifRevision ? await this.run('read', { path: args.path }) : undefined;
    if (previous && !previous.ok) return previous;
    if (previous && previous.fileRevision !== args.ifRevision) return failure('CONFLICT', previous.fileRevision);
    const before = previous?.content ?? '';
    const content = 'content' in args ? args.content.replace(/\r\n?/g, '\n') : '';
    const after = op === 'rename' ? before : op === 'append' ? append(before, content) : content;
    const expires = Date.now() + 60000;
    if (!await confirm({ op, path: args.path, to: 'to' in args ? args.to : undefined, before, after })) {
      return failure('CANCELLED');
    }
    if (!authorized()) return failure('FORBIDDEN');
    if (Date.now() >= expires) return failure('NEED_CONFIRMATION');
    this.tickets.set(keyOf(op, args), expires);
    return this.run(op, args);
  }

  private async run<T extends Op>(op: T, input: MemoryInputs[T]): Promise<Result<T>> {
    const { authorized, profileAlias, actor, session, plaintextShadow, onState } = this.options;
    const invalid = validateInput(op, input);
    if (invalid) return invalid;
    if (!authorized() || !actor || !session || !/^[a-zA-Z0-9_-]{16,64}$/.test(profileAlias)) return failure('FORBIDDEN');
    if (!plaintextShadow) return failure('LOCKED');
    const args = { ...input };
    let db: IDBDatabase;
    try {
      db = await (this.db ??= openDatabase());
    } catch (e) {
      this.db = undefined;
      if ((e as Error)?.message === 'BUSY') return failure('BUSY');
      onState?.('volatile');
      return failure('NOT_READY');
    }
    let change: Change | undefined;
    const writing = 'requestId' in args;
    const ticket = keyOf(op, args);
    try {
      const result = await transaction(db, stores, writing ? 'readwrite' : 'readonly', async tx => {
        const heads = tx.objectStore('heads');
        const commits = tx.objectStore('commits');
        const objects = tx.objectStore('objects');
        const head = await requestValue(heads.get(profileAlias));
        const state: Commit = head === undefined ?
          { schemaVersion: 2, revision: 0, files: {}, trash: {}, receipts: {} } :
          await requestValue(commits.get([profileAlias, head]));
        if (!state || (head !== undefined && state.revision !== head)) return failure('CORRUPT');
        if (state.schemaVersion !== 2) return failure('UNSUPPORTED_VERSION');
        if (!authorized()) return failure('FORBIDDEN');
        const body = async (meta: Meta) => {
          const text = await requestValue(objects.get([profileAlias, meta.fileRevision]));
          if (typeof text !== 'string' || bytes(text) !== meta.bytes) throw new Error('CORRUPT');
          return text as string;
        };
        if ('requestId' in args) {
          const now = Date.now();
          const key = hash(actor, op, args.requestId);
          const receipt = state.receipts[key];
          if (receipt?.until > now) return receipt.digest === ticket ? receipt.result : failure('IDEMPOTENCY_MISMATCH');
          const prev = state.files[args.path];
          if (prev && !args.ifRevision) return failure('ALREADY_EXISTS');
          if (!prev && args.ifRevision) return failure('NOT_FOUND');
          if (prev && args.ifRevision !== prev.fileRevision) return failure('CONFLICT', prev.fileRevision);
          const requiresApproval = op === 'delete' || op === 'rename' || (op === 'write' && !!prev) ||
            args.path === 'memories/user.md';
          if (requiresApproval && (this.tickets.get(ticket) ?? 0) <= now) return failure('NEED_CONFIRMATION');
          const revision = state.revision + 1;
          const { requestId, path } = args;
          const paths = [path];
          let out: Result;
          if (op === 'delete') {
            const deleteId = uid();
            const restoreUntilMs = now + 30 * day;
            state.trash[deleteId] = { until: restoreUntilMs, meta: prev };
            delete state.files[path];
            out = { ok: true, revision, path, requestId, deleteId, restoreUntilMs };
          } else {
            let nextPath = path;
            let text: string;
            if ('to' in args) {
              if (state.files[args.to]) return failure('ALREADY_EXISTS');
              text = await body(prev);
              nextPath = args.to;
              paths.push(nextPath);
              delete state.files[path];
            } else if ('content' in args) {
              text = args.content.replace(/\r\n?/g, '\n');
              if (op === 'append') {
                const old = await body(prev);
                text = append(old, text);
              }
            } else return failure('INVALID_ARGUMENT');
            if (!prev && topic(path) && Object.keys(state.files).filter(topic).length >= 256) return failure('TOO_LARGE');
            const error = checkBody(nextPath, text);
            if (error) return error;
            const meta = { fileRevision: revision, path: nextPath, bytes: bytes(text), modifiedAtMs: now };
            state.files[nextPath] = meta;
            await requestValue(objects.add(text, [profileAlias, revision]));
            out = { ok: true, requestId, revision, ...meta, ...(op === 'rename' ? { from: path } : {}) };
          }
          if (!validResult(op, out)) throw new Error('CORRUPT');
          for (const [key, r] of Object.entries(state.receipts)) if (r.until <= now) delete state.receipts[key];
          for (const [key, t] of Object.entries(state.trash)) if (t.until <= now) delete state.trash[key];
          state.receipts[key] = { until: now + 7 * day, digest: ticket, result: out };
          state.revision = revision;
          await requestValue(commits.add(state, [profileAlias, revision]));
          if (!authorized()) throw new Error('FORBIDDEN');
          await requestValue(heads.put(revision, profileAlias));
          change = { revision, paths };
          return out;
        }
        if (op === 'read' && 'path' in args && args.path) {
          const doc = state.files[args.path];
          if (!doc) return failure('NOT_FOUND');
          return { ok: true, revision: state.revision, ...doc, content: await body(doc) };
        }
        return this.page(state, args as MemoryInputs['search'] | MemoryInputs['list'], body);
      });
      if (!validResult(op, result)) return failure('CORRUPT');
      if (change) {
        this.tickets.delete(ticket);
        try { this.channel?.postMessage({ profileAlias, ...change }); } catch { /* 已提交 */ }
        this.emit(change);
      }
      if (!authorized()) return failure('FORBIDDEN');
      return result as Result<T>;
    } catch (e) {
      if ((e as DOMException)?.name === 'QuotaExceededError') {
        onState?.('quota');
        return failure('QUOTA_EXCEEDED');
      }
      if (e instanceof Error && ['CORRUPT', 'FORBIDDEN'].includes(e.message)) return failure(e.message);
      onState?.(writing ? 'write-error' : 'read-error');
      return failure('IO_ERROR');
    }
  }

  private async page(state: Commit, args: MemoryInputs['search'] | MemoryInputs['list'], body: (m: Meta) => Promise<string>) {
    const { revision } = state;
    const { limit = 20, cursor } = args;
    const query = 'query' in args ? fold(args.query.trim()) : '';
    const path = 'path' in args ? args.path : '';
    const prefix = ('prefix' in args && args.prefix) || 'memories/';
    const binding = hash(revision, query, path, prefix, limit);
    const page = cursor && this.cursors.get(cursor);
    if (cursor && (!page || page.binding !== binding || page.until <= Date.now())) return failure('CURSOR_STALE');
    const offset = page ? page.offset : 0;
    let skip = offset;
    const items: (Hit | Meta)[] = [];
    for (const doc of Object.values(state.files).sort(compare)) {
      if (!doc.path.startsWith(prefix) || (path && doc.path !== path)) continue;
      if (!query) {
        if (skip > 0) { skip--; continue; }
        items.push(doc);
      } else {
        const lines = (await body(doc)).split('\n');
        for (let i = 0; i < lines.length; i++) {
          const lower = fold(lines[i]);
          const pos = lower.indexOf(query);
          if (pos < 0) continue;
          if (skip > 0) { skip--; continue; }
          const start = Math.max(0, [...lower.slice(0, pos)].length - 56);
          const snippet = [...lines[i]].slice(start, start + 240).join('');
          items.push({ path: doc.path, fileRevision: doc.fileRevision, line: i + 1, snippet });
          if (items.length > limit) break;
        }
      }
      if (items.length > limit) break;
    }
    if (items.length <= limit) return { ok: true, revision, items };
    const next = uid();
    if (this.cursors.size >= 1024) this.cursors.clear();
    this.cursors.set(next, { binding, offset: offset + limit, until: Date.now() + 300000 });
    return { ok: true, revision, items: items.slice(0, limit), cursor: next };
  }
}
