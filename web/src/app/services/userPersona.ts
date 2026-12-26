import { AppFilesystem as Filesystem, Directory, Encoding } from '@/app/platform/fs';

/**
 * 用户覆盖设定（本机私有）。
 *
 * 与本地记忆（services/memory/localMemory.ts）采用同一套范式：
 *   - 存储在应用本地私有存储（memories/persona.md），
 *     不写回智能体自身的 systemPrompt，避免改动作者原设定或影响其他端/他人
 *   - 模块级内存镜像：读处处同步，写异步落盘并串行化
 *   - 硬性字数上限（3000 字）：超限拒绝保存并抛错，绝不静默截断
 *   - 语音（listen:start）与文字（text）帧顶层携带 `user_persona`；非空时服务端
 *     用此设定整体替换角色原 system prompt，留空则恢复角色原设定
 */

/** 覆盖设定的字数上限。与本地记忆一样是硬上限，写满报错而不是静默截断 */
export const USER_PERSONA_LIMIT = 3000;

const FILE = 'memories/persona.md';

// 内存镜像：读处处同步，写异步落盘
let cache = '';
let ready = false;
// hydrate 去重：并发调用共享同一次读盘，避免重复 IO 与彼此覆盖
let hydrating: Promise<void> | null = null;

const listeners = new Set<() => void>();

/** 设定变更订阅 */
export function onUserPersonaChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

function emit(): void {
  for (const fn of listeners) fn();
}

/**
 * 区分「文件不存在」与其它读失败。前者是首次启动的正常状态，按空设定处理；
 * 后者（IO 抖动、权限异常）绝不能当空设定 —— 否则下一次 persist 会覆盖磁盘上已有设定。
 */
function isFileMissingError(e: unknown): boolean {
  const msg = e instanceof Error ? e.message : String(e);
  return /does not exist|not exist|not found|ENOENT/i.test(msg);
}

/**
 * 启动时恢复。由 main.ts 在 storage 就绪后调用。
 * 文件不存在 = 首次启动，按空设定就绪；其它读失败则保持未就绪，
 * 后续写操作会被拒绝并触发重试，避免覆盖已有文件。
 */
export async function hydrateUserPersona(): Promise<void> {
  if (ready) return;
  if (hydrating) return hydrating;
  hydrating = (async () => {
    let loaded = '';
    try {
      const r = await Filesystem.readFile({
        path: FILE,
        directory: Directory.Data,
        encoding: Encoding.UTF8,
      });
      loaded = typeof r.data === 'string' ? r.data : '';
    } catch (e) {
      if (!isFileMissingError(e)) {
        // 读失败：不缓存、不置 ready。宁可暂时不可写，也不能覆盖磁盘上已有的设定
        console.warn('[userPersona] 读盘失败，设定保持未就绪，写入将被拒绝', e);
        return;
      }
    }
    cache = loaded;
    ready = true;
    emit();
  })().finally(() => {
    hydrating = null;
  });
  return hydrating;
}

/**
 * 写操作前的安全闸：未就绪说明磁盘内容还没读回来（上次读失败），
 * 此时落盘等于用残缺缓存覆盖真实设定。拒绝本次修改并顺手触发重试 hydrate。
 */
function assertReady(): void {
  if (ready) return;
  void hydrateUserPersona();
  throw new Error('设定还没从磁盘恢复（上次读取失败），为避免覆盖已有设定，本次修改已拒绝，请稍后再试');
}

// 落盘串行化：排队执行，避免连续两次修改时旧写盘后完成覆盖新内容
let persistChain: Promise<void> = Promise.resolve();

function persist(): void {
  // 立刻快照。排队等待期间 cache 可能又变，那属于后续 persist 的责任
  const data = cache;
  persistChain = persistChain.then(async () => {
    try {
      await Filesystem.writeFile({
        path: FILE,
        directory: Directory.Data,
        encoding: Encoding.UTF8,
        data,
        recursive: true,
      });
    } catch (e) {
      console.warn('[userPersona] 写盘失败，仅影响持久化', e);
    }
  });
}

/** 同步读取本机覆盖设定 */
export function getUserPersona(): string {
  return cache;
}

/** 保存用户覆盖设定到本机。超限抛错（不静默截断），空串视为清空 */
export function setUserPersona(content: string): void {
  assertReady();
  const next = content.trim();
  if (next.length > USER_PERSONA_LIMIT) {
    throw new Error(`覆盖设定超出上限（${next.length}/${USER_PERSONA_LIMIT} 字）`);
  }
  cache = next;
  persist();
  emit();
}

/** 超限返回超出的字数，未超返回 0。UI 用它决定能不能保存 */
export function personaOverflow(addition: string): number {
  return Math.max(0, addition.trim().length - USER_PERSONA_LIMIT);
}

/**
 * 归一化为发送给服务端的覆盖设定原文（trim 后原样返回，不加「追加」前缀包装）。
 * 非空时服务端整体替换角色原 system prompt；空串时服务端回落角色原设定。
 */
export function renderUserPersona(raw = getUserPersona()): string {
  return raw.trim();
}
