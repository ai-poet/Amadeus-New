import { AppFilesystem as Filesystem, Directory, Encoding } from '@/app/platform/fs';

/**
 * 本地记忆 —— hermes-agent 记忆范式的移植。
 *
 * 设计要点（与 NousResearch/hermes-agent 对齐）：
 *   - 两个小而全的常驻文档，而不是「一条一文件 + 索引 + 检索」：
 *     记忆全文直接进上下文，她不需要「查记忆」，只需要「记和改」
 *   - 硬性字符上限。写满时报错逼她自己整理（replace 合并 / remove 删除），
 *     绝不静默截断 —— 静默丢记忆比没有记忆更糟
 *   - 完全重复的条目拒绝写入
 *
 * 存储在应用本地私有虚拟文件系统（IndexedDB 持久化），
 * 不经过任何服务器 —— 这份记忆只属于这台设备。
 */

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

/** 记忆变更订阅：工具描述刷新与 UI 都靠它 */
export function onMemoryChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function emit(): void {
  for (const fn of listeners) fn();
}

/**
 * 区分「文件不存在」与其它读失败。前者是首次启动的正常状态，按空记忆处理；
 * 后者（IO 抖动、权限异常）绝不能当空记忆 —— 否则下一次 persist 就会用
 * 只含新条目的空缓存覆盖磁盘上数月的真实记忆。
 * 各端没有统一错误码，按错误文案匹配。
 */
function isFileMissingError(e: unknown): boolean {
  const msg = e instanceof Error ? e.message : String(e);
  return /does not exist|not exist|not found|ENOENT/i.test(msg);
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
        loaded[target] = typeof r.data === 'string' ? r.data : '';
      } catch (e) {
        if (isFileMissingError(e)) continue; // 首次启动还没写过，正常空
        // 读失败：不缓存、不置 ready。宁可暂时不可写，也不能覆盖磁盘记忆
        console.warn('[localMemory] 读盘失败，记忆保持未就绪，写入将被拒绝', e);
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

// 落盘串行化：仍是 fire-and-forget，但排队执行 ——
// 否则连续两次修改可能出现「旧内容后写完」把新内容覆盖掉
let persistChain: Promise<void> = Promise.resolve();

function persist(target: MemoryTarget): void {
  // 立刻快照。排队等待期间 cache 可能又变，那属于后续 persist 的责任
  const data = cache[target];
  persistChain = persistChain.then(async () => {
    try {
      await Filesystem.writeFile({
        path: FILES[target],
        directory: Directory.Data,
        encoding: Encoding.UTF8,
        data,
        recursive: true,
      });
    } catch (e) {
      console.warn('[localMemory] 写盘失败，仅影响持久化', e);
    }
  });
}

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

/** 两档一起清空，订阅者只需刷新一次工具描述。会话原文不在这里。 */
export function clearMemory(): void {
  assertReady();
  cache.user = '';
  cache.notes = '';
  persist('user');
  persist('notes');
  emit();
}

/** 按条目检索，保留档案归属，不匹配渲染时附加的容量头。 */
export function searchMemory(query: string): string[] {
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
export function setMemory(target: MemoryTarget, content: string): void {
  assertReady();
  const next = content.trim();
  if (next.length > MEMORY_LIMITS[target]) {
    throw new Error(`${TARGET_LABEL[target]}超出上限（${next.length}/${MEMORY_LIMITS[target]} 字）`);
  }
  cache[target] = next;
  persist(target);
  emit();
}

/**
 * 追加一条记忆。模型（self.memory.add）与用户在记忆页「添加一条」共用：
 * 每条规范成「- 条目」一行，与旧 md 文件（只有这种行）格式兼容。
 * 超限时抛错并附用量 —— 错误文本会原样返回给她，指引她先整理再记；
 * 在记忆页里则直接 toast 给用户看。
 */
export function addEntry(target: MemoryTarget, content: string): void {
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
        `请先用 replace 合并重叠条目、或用 remove 删除过时条目，再重新记录`,
    );
  }
  cache[target] = next;
  persist(target);
  emit();
}

/** 子串匹配替换一条。匹配不到 / 命中多条都报错，绝不猜 */
export function replaceEntry(target: MemoryTarget, oldText: string, content: string): void {
  assertReady();
  const needle = oldText.trim();
  if (!needle) throw new Error('old_text 不能为空');
  const line = normalizeEntry(content);
  if (!line) throw new Error('新内容不能为空');

  const list = entries(target);
  const hits = list.filter((l) => l.includes(needle));
  if (hits.length === 0) throw new Error(`没有包含「${needle}」的记忆条目`);
  if (hits.length > 1) throw new Error(`「${needle}」命中了 ${hits.length} 条，请用更长的原文片段定位`);

  const next = list.map((l) => (l === hits[0] ? line : l)).join('\n');
  const limit = MEMORY_LIMITS[target];
  if (next.length > limit) {
    throw new Error(`替换后将超出上限（${next.length}/${limit} 字），请精简新内容`);
  }
  cache[target] = next;
  persist(target);
  emit();
}

export function removeEntry(target: MemoryTarget, oldText: string): void {
  assertReady();
  const needle = oldText.trim();
  if (!needle) throw new Error('old_text 不能为空');

  const list = entries(target);
  const hits = list.filter((l) => l.includes(needle));
  if (hits.length === 0) throw new Error(`没有包含「${needle}」的记忆条目，请核对原文后重试`);
  if (hits.length > 1) throw new Error(`「${needle}」命中了 ${hits.length} 条，请用更长的原文片段定位`);

  cache[target] = list.filter((l) => l !== hits[0]).join('\n');
  persist(target);
  emit();
}

function normalizeEntry(content: string): string {
  const t = content.trim().replace(/\s*\n\s*/g, ' ');
  if (!t) return '';
  return t.startsWith('- ') ? t : `- ${t}`;
}

/**
 * 拼成注入文本。头部带用量百分比（hermes 的容量头）——
 * 让她看得到什么时候该整理，而不是撞到上限才知道。
 * 两档都为空时返回空串，调用方据此不注入。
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
