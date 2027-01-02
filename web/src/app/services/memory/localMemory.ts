import { ref, shallowRef } from 'vue';
import { randomId } from '@/app/platform/uuid';
import type { ProfilePort } from '@/app/platform/profile';
import { migrateArchive } from './migrate';

import { AppFilesystem as Filesystem, Directory, Encoding, legacyClaim, purgeLegacyReplicas } from '@/app/platform/fs';
import { createTextFileQueue, isFileMissingError, serialQueue, writeFailure } from './textFileStore';

// 旧版双档案仅供本机用户维护。模型走单独的授权出口。
export type MemoryTarget = 'notes' | 'user';

export const MEMORY_LIMITS: Record<MemoryTarget, number> = {
  /** 她的笔记：环境事实、你们之间的约定、纠正过的事 */
  notes: 2000,
  /** 用户档案：对方是谁——身份、偏好、沟通风格（只写对方，不写你的设定或回复） */
  user: 1200,
};

const TARGET_LABEL: Record<MemoryTarget, string> = {
  notes: '她的笔记',
  user: '用户档案',
};

const DIR = 'memories';
const FILES: Record<MemoryTarget, string> = {
  notes: `${DIR}/notes.md`,
  user: `${DIR}/user.md`,
};

// 内存镜像：读处处同步，写异步落盘（与 platform/storage.ts 同哲学）
const cache: Record<MemoryTarget, string> = { notes: '', user: '' };
let ready = false;
// hydrate 去重：并发调用共享同一次读盘，避免重复 IO 与彼此覆盖
let hydrating: Promise<void> | null = null;

const listeners = new Set<() => void>();

/** 记忆变更订阅：仅用于本机视图 */
export function onMemoryChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function emit(): void {
  for (const fn of listeners) fn();
}

/**
 * 启动时恢复。由 main.ts 在 storage 就绪后调用。
 * 文件不存在 = 首次启动，按空记忆就绪；其它读失败则保持未就绪，
 * 后续写操作会被拒绝并触发重试 —— 静默丢记忆比没有记忆更糟（见文件头）。
 */
export async function hydrateLocalMemory(): Promise<void> {
  if (ready) return;
  if (hydrating) return hydrating;
  hydrating = (async () => {
    // 先读进临时对象，两档都读成功才一次性生效：避免半份记忆 + 半份空白
    const loaded: Record<MemoryTarget, string> = { notes: '', user: '' };
    for (const target of ['notes', 'user'] as MemoryTarget[]) {
      try {
        const r = await Filesystem.readFile({
          path: FILES[target],
          directory: Directory.Data,
          encoding: Encoding.UTF8,
        });
        if (typeof r.data !== 'string') throw new Error('CORRUPT');
        loaded[target] = r.data;
      } catch (e) {
        if (isFileMissingError(e)) continue; // 首次启动还没写过，正常空
        // 读失败：不缓存、不置 ready。宁可暂时不可写，也不能覆盖磁盘记忆
        console.warn('[localMemory] 读盘失败，记忆保持未就绪，写入将被拒绝');
        return;
      }
    }
    cache.notes = loaded.notes;
    cache.user = loaded.user;
    ready = true;
    emit();
  })().finally(() => {
    hydrating = null;
  });
  return hydrating;
}

/**
 * 写操作前的安全闸：未就绪说明磁盘内容还没读回来（上次读失败），
 * 此时落盘等于用残缺缓存覆盖真实记忆。拒绝本次修改，同时顺手触发一次
 * 重试 hydrate —— 磁盘恢复后下一次操作就能成功。
 */
function assertReady(): void {
  if (ready) return;
  void hydrateLocalMemory();
  throw new Error('记忆还没从磁盘恢复（上次读取失败），为避免覆盖已有记忆，本次修改已拒绝，请稍后再试');
}

const enqueuePersist = createTextFileQueue();
const queueEdit = serialQueue();
function edit(run: () => Promise<void>) {
  const epoch = archiveOwner.value;
  return queueEdit(async () => {
    if (epoch !== archiveOwner.value) throw Error('FORBIDDEN');
    try {
      await run();
    } catch (error) {
      if (epoch === archiveOwner.value && archiveState.value === 'primary') {
        const code = (error as Error).message;
        if (['LOCKED', 'CORRUPT', 'NOT_READY', 'IO_ERROR', 'FORBIDDEN'].includes(code)) lockArchive();
        else if (code === 'CONFLICT' || code === 'RESULT_UNKNOWN') await refreshArchive();
        if (code === 'RESULT_UNKNOWN') throw Error('记忆操作结果待核，请核对档案，勿重复提交。');
      }
      throw error;
    }
  });
}

async function commit(target: MemoryTarget, next: string, confirm?: () => Promise<boolean>) {
  if (archiveState.value === 'primary' && port) await savePrimary(port, target, next, confirm);
  else if (archiveState.value === 'legacy') {
    const epoch = archiveOwner.value;
    if (confirm && !await confirm()) throw Error('已取消');
    if (epoch !== archiveOwner.value) throw Error('FORBIDDEN');
    await enqueuePersist(FILES[target], next, cache[target]);
    if (epoch !== archiveOwner.value) throw Error('FORBIDDEN');
  }
  else throw Error('旧档案只读');
  cache[target] = next;
  emit();
}

export function memoryReady() { return ready; }

function entries(target: MemoryTarget): string[] {
  return cache[target].split('\n').filter((l) => l.trim());
}

function usageOf(target: MemoryTarget): { used: number; limit: number; percent: number } {
  const used = cache[target].length;
  const limit = MEMORY_LIMITS[target];
  return { used, limit, percent: Math.min(100, Math.round((used / limit) * 100)) };
}

export function getMemory(target: MemoryTarget): string {
  return cache[target];
}

// 仅设置页在用户确认后调用。两个旧键必须同时提交。
export function clearMemory(action: '确认清空长期档案') {
  return edit(async () => {
    assertReady();

    if (action !== '确认清空长期档案') throw new Error('NEED_CONFIRMATION');
    if (archiveState.value === 'primary' && port) {
      const epoch = archiveOwner.value;
      const client = port;
      await client('clear', { revision, requestId: randomId() });
      await reloadPrimary(client,epoch);
      return;
    }
    if (archiveState.value !== 'legacy') throw Error('旧档案只读');
    try {
      await Filesystem.writeBatch((['user', 'notes'] as const).map(t => ({
        path: FILES[t], data: '', expected: cache[t],
      })));
    } catch (e) { throw writeFailure(e); }
    cache.user = cache.notes = '';
    emit();
  });
}

/** 按条目检索，保留档案归属，不匹配渲染时附加的容量头。 */
export function searchMemory(query: string): string[] {
  if (!['primary','legacy'].includes(archiveState.value)) return [];
  const needle = query.trim().toLowerCase();
  if (!needle) return [];
  return (['user', 'notes'] as const).flatMap((target) =>
    entries(target)
      .filter((line) => line.toLowerCase().includes(needle))
      .map((line) => `[${TARGET_LABEL[target]}] ${line}`),
  );
}

export function memoryUsage(target: MemoryTarget) {
  return usageOf(target);
}

/** UI 直接整篇编辑时用。超限抛错，与 addEntry 同一条纪律 */
export function setMemory(target: MemoryTarget, content: string) {
  return setMemoryIfUnchanged(target, content);
}

// 卡片按行修改时，在原有串行队列内检查快照，避免覆盖先入队的编辑。
export function setMemoryIfUnchanged(
  target: MemoryTarget, content: string, expected?: string, confirm?: () => Promise<boolean>, current?: () => boolean,
) {
  return edit(async () => {
    assertReady();
    if ((current && !current()) || (expected !== undefined && cache[target] !== expected)) throw Error('档案已变更，请重新核对');
    const next = content.trim();
    if (next.length > MEMORY_LIMITS[target]) {
      throw new Error(`${TARGET_LABEL[target]}超出上限（${next.length}/${MEMORY_LIMITS[target]} 字）`);
    }
    await commit(target, next, confirm);
  });
}

/**
 * 追加一条记忆。用户在记忆页「添加一条」：
 * 每条规范成「- 条目」一行，与旧 md 文件（只有这种行）格式兼容。
 * 超限时抛错并附用量，保留草稿。
 * 在记忆页里则直接 toast 给用户看。
 */
export function addEntry(target: MemoryTarget, content: string) {
  return edit(async () => {
    assertReady();
    const line = normalizeEntry(content);
    if (!line) throw new Error('记忆内容不能为空');

    if (entries(target).includes(line)) {
      throw new Error('这条已经记过了，一字不差');
    }

    const next = cache[target] ? `${cache[target]}\n${line}` : line;
    const { used, limit } = usageOf(target);
    if (next.length > limit) {
      throw new Error(
        `${TARGET_LABEL[target]}已满（${used}/${limit} 字，本条需 ${line.length} 字）。` +
          `请先合并重叠条目或删除过时条目，再重新记录`,
      );
    }
    await commit(target, next);
  });
}

function normalizeEntry(content: string): string {
  const t = content.trim().replace(/\s*\n\s*/g, ' ');
  if (!t) return '';
  return t.startsWith('- ') ? t : `- ${t}`;
}

/**
 * 仅供本机预览，禁止用于模型消息或工具描述。
 */
export function renderMemory(): string {
  const parts: string[] = [];
  for (const target of ['user', 'notes'] as MemoryTarget[]) {
    const body = cache[target].trim();
    if (!body) continue;
    const { used, limit, percent } = usageOf(target);
    parts.push(`[${TARGET_LABEL[target]} ${percent}% ${used}/${limit}字]\n${body}`);
  }
  return parts.join('\n\n');
}

export const archiveState = ref<'legacy' | 'readonly' | 'primary' | 'locked' | 'migrating'>('legacy');
let port: ProfilePort | undefined;
let alias = '';
let cleanupEpoch = -1;
let revision = 0;
const revisions = { user: 0, notes: 0 };
export const notesModified = ref(0);
export const archiveDiff = shallowRef<{
  title: string;
  before: string;
  after: string;
  resolve: (ok: boolean) => void;
}>();
export function decideArchiveChange(ok: boolean) {
  const diff = archiveDiff.value;
  archiveDiff.value = undefined;
  diff?.resolve(ok);
}
export const legacyVisible = ref(false);
export const archiveOwner = ref(0);
let legacy: typeof cache;

// Installed by the application shell even for pure Web. The standalone
// legacy adapter stays available for reading and testing old-format files.
export async function connectArchive(next?: ProfilePort) {
  decideArchiveChange(false);
  const epoch = ++archiveOwner.value;
  if (!legacy) legacy = { ...cache };
  port = next;
  alias = '';
  notesModified.value = 0;
  archiveState.value = 'readonly';
  legacyVisible.value = false;
  cache.notes = cache.user = '';
  emit();
  try {
    const existing = await legacyClaim();
    if (epoch !== archiveOwner.value) return;
    if (!next) {
      if (!existing) {
        legacyVisible.value = true;
        Object.assign(cache, legacy);
        emit();
      }
      return;
    }
    const status = await next<{ primary: boolean; alias: string }>('status');
    if (epoch !== archiveOwner.value) return;
    alias = status.alias;
    legacyVisible.value = !existing || existing === alias;
    if (!status.primary) {
      if (legacyVisible.value) Object.assign(cache, legacy);
      emit();
      return;
    }
    await reloadPrimary(next, epoch);
  } catch {
    if (epoch === archiveOwner.value) lockArchive();
  }
}
function lockArchive() {
  if (port) void port('revoke').catch(() => {});
  decideArchiveChange(false);
  archiveState.value = 'locked';
  cache.notes = cache.user = '';
  notesModified.value = 0;
  emit();
}
async function reloadPrimary(client: ProfilePort, epoch: number) {
  const loaded = { notes: '', user: '' };
  const rev = { notes: 0, user: 0 };
  let modified = 0;
  const start = await client<{ primary: boolean; revision: number }>('status');
  if (!start.primary) throw Error('LOCKED');
  for (const t of ['notes', 'user'] as const) {
    try {
      const doc = await client<{ content: string; fileRevision: number; modifiedAtMs: number }>('read', {
        tool: 'memory_read',
        input: { path: FILES[t] },
      });
      loaded[t] = doc.content;
      rev[t] = doc.fileRevision;
      if (t === 'notes' && doc.fileRevision > 1) modified = doc.modifiedAtMs;
    } catch (e) {
      if ((e as Error).message !== 'NOT_FOUND') throw e;
    }
  }
  const end = await client<{ revision: number }>('status');
  if (epoch !== archiveOwner.value || start.revision !== end.revision) throw Error('CONFLICT');
  revision = end.revision;
  Object.assign(cache, loaded);
  Object.assign(revisions, rev);
  notesModified.value = modified;
  archiveState.value = 'primary';
  ready = true;
  emit();
  if (alias && cleanupEpoch !== epoch && epoch === archiveOwner.value) {
    cleanupEpoch = epoch;
    // A failed legacy transaction must not lock a verified native archive.
    if (await purgeLegacyReplicas(Date.now(), alias).catch(() => false)) legacy = { notes: '', user: '' };
  }
}

export async function claimArchive() {
  if (!port || archiveState.value !== 'readonly') throw Error('NOT_READY');
  const client = port;
  const epoch = archiveOwner.value;
  archiveState.value = 'migrating';
  try {
    if (!alias) throw Error('LOCKED');
    const key = 'memory.pending.v2.' + alias;
    const pending = JSON.parse(localStorage.getItem(key) || 'null') ?? {
      migrationId: randomId(),
      exportedAt: new Date().toISOString(),
    };
    localStorage.setItem(key, JSON.stringify(pending));
    const fresh = !legacyVisible.value;
    await migrateArchive(client, true, {
      alias,
      expected: fresh ? undefined : legacy,
      ...(fresh ? { snapshot: async () => new Map<string, string>(), freeze: async () => {} } : {}),
      migrationId: pending.migrationId,
      exportedAt: pending.exportedAt,
    });
    await reloadPrimary(client, epoch);
    localStorage.removeItem(key);
  } catch (e) {
    if (epoch === archiveOwner.value) lockArchive();
    throw e;
  }
}

async function savePrimary(client: ProfilePort, target: MemoryTarget, next: string, confirm?: () => Promise<boolean>) {
  const epoch = archiveOwner.value;
  const previous = cache[target];
  const ifRevision = revisions[target];
  const input = { path: FILES[target], content: next, ifRevision, requestId: randomId() };
  if (confirm || ifRevision || target === 'user') {
    const confirmed = confirm ? await confirm() : await new Promise<boolean>((resolve) => {
      archiveDiff.value = {
        title: TARGET_LABEL[target] + ' · 修订 ' + ifRevision,
        before: previous,
        after: next,
        resolve,
      };
    });
    if (!confirmed) throw Error('已取消');
    if (epoch !== archiveOwner.value || revisions[target] !== ifRevision) throw Error('档案已变更，请重新核对');
  }
  const result = await client<{ fileRevision: number; modifiedAtMs: number; revision: number }>(
    ifRevision || target === 'user' ? 'approve' : 'write',
    { tool: 'memory_write', input },
  );
  if (epoch !== archiveOwner.value) throw Error('FORBIDDEN');
  if (confirm && (!Number.isSafeInteger(result?.fileRevision) || result.fileRevision <= ifRevision ||
    !Number.isSafeInteger(result.revision) || result.revision <= revision)) throw Error('RESULT_UNKNOWN');
  revision = result.revision;
  revisions[target] = result.fileRevision;
  if (target === 'notes') notesModified.value = result.modifiedAtMs;
}

export async function refreshArchive() {
  if (archiveState.value !== 'primary' || !port) return;
  const epoch = archiveOwner.value;
  try {
    await reloadPrimary(port, epoch);
  } catch {
    if (epoch === archiveOwner.value) lockArchive();
  }
}
