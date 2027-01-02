import { ref } from 'vue';
import { getPrefs } from '@/app/platform/prefs';
import { randomId } from '@/app/platform/uuid';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { localDay, type Activity } from '@/app/stores/companion';

/**
 * B3「她的信 / 留言条」本机纯逻辑模块（默认手动、离线本机、零网络、零后台定时器、零模型调用）。
 *
 * 设计约束：
 * - 按账号/角色 profile 隔离存储于本机（不写第二套聊天原文，只存用户主动写下的便签与延迟小纸条）；
 * - 延迟展露、不秒回焦虑：用户写下「先记下，我晚点看」或留言后，由本地时间在隔天或超过柔和延迟窗口且用户回来查看时才展示 2–3 句小纸条；
 * - 内容只基于真实记录与本地模板，绝不编造隐私、绝不写“等你多久了/你忘了我”等施压内疚文案；
 * - 同一条留言最多生成一次小纸条（严格幂等，不重复生成）；
 * - 纳入长期记忆前必须经过显式确认（confirmed: true）；
 * - 开关关闭时不生成新纸条；支持单删与一键清空。
 */

export type LetterKind = 'save-for-later' | 'user-letter';

export interface LetterReplyNote {
  readonly generatedAt: number;
  readonly day: string;
  /** 2–3 句温和本地小纸条 */
  readonly lines: readonly string[];
  readonly emotion: 'normal' | 'happy' | 'blush';
}

export interface LetterEntry {
  readonly id: string;
  readonly kind: LetterKind;
  /** 用户主动留下的便签正文（截断至 240 字，绝不自动抓取聊天原文） */
  readonly content: string;
  readonly createdAt: number;
  readonly createdDay: string;
  /** 建议开始展露的最早本地时间戳（例如延迟 6 小时或次日 08:00），不催促 */
  readonly deliverAfterAt: number;
  readonly deliverAfterDay: string;
  /** 她在合适时间留下的 2–3 句小纸条（未到时间或未生成前为 null） */
  readonly reply: LetterReplyNote | null;
  /** 是否已由用户确认纳入长期记忆 */
  readonly archivedToMemory: boolean;
  readonly archivedAt?: number;
}

export interface LetterBoxOptions {
  profile?: string;
  now?: () => number;
  storage?: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;
  /** 可显式覆写开关状态（默认读取 prefs.letters） */
  enabled?: boolean;
}

const STORAGE_PREFIX = 'amadeus.letters.v1.';
const MAX_LETTERS = 120;
const MAX_CONTENT_CHARS = 240;
/** 柔和延迟窗口：默认至少等待 6 小时或跨到本地次日，不制造秒回焦虑 */
export const LETTER_SOFT_DELAY_MS = 6 * 3_600_000;

export const letterBoxRevision = ref(0);

function resolveProfile(profile?: string): string {
  const p = (profile ?? contactProfile() ?? '').trim();
  return p;
}

function storageKey(profile?: string): string {
  return `${STORAGE_PREFIX}${resolveProfile(profile)}`;
}

function getStore(opts?: LetterBoxOptions): Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null {
  if (!resolveProfile(opts?.profile)) return null;
  if (opts && 'storage' in opts) return opts.storage ?? null;
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

function sanitizeText(raw: string): string {
  return raw.replace(/[\r\n\t]+/g, ' ').replace(/\s+/g, ' ').trim().slice(0, MAX_CONTENT_CHARS);
}

function hashSeed(input: string): number {
  let h = 2166136261;
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

function pick<T>(arr: readonly T[], seed: number, salt = 0): T {
  return arr[Math.abs((seed + salt * 17) % arr.length)];
}

/** 计算下一次柔和展露时间：取「次日 08:00」与「当前 + 6 小时」中更自然的一个 */
export function computeNextDeliverAt(createdAt: number, kind: LetterKind): number {
  const d = new Date(createdAt);
  const nextMorning = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1, 8, 0, 0, 0).getTime();
  if (kind === 'user-letter') {
    // 给她的信默认隔天早上或至少 6 小时后回，保持从容节奏
    return Math.max(nextMorning, createdAt + LETTER_SOFT_DELAY_MS);
  }
  // 「先记下，我晚点看」在 6 小时后或次日早间自然出现
  return Math.min(nextMorning, createdAt + LETTER_SOFT_DELAY_MS);
}

function readRawList(opts?: LetterBoxOptions): LetterEntry[] {
  const store = getStore(opts);
  if (!store) return [];
  try {
    const raw = store.getItem(storageKey(opts?.profile));
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter(
      (item): item is LetterEntry =>
        Boolean(item) &&
        typeof item.id === 'string' &&
        (item.kind === 'save-for-later' || item.kind === 'user-letter') &&
        typeof item.content === 'string' &&
        typeof item.createdAt === 'number' &&
        typeof item.deliverAfterAt === 'number',
    );
  } catch {
    return [];
  }
}

function writeRawList(list: readonly LetterEntry[], opts?: LetterBoxOptions): boolean {
  const store = getStore(opts);
  if (!store) return false;
  try {
    store.setItem(storageKey(opts?.profile), JSON.stringify(list.slice(0, MAX_LETTERS)));
    letterBoxRevision.value += 1;
    return true;
  } catch {
    return false;
  }
}

export function listLetters(opts?: LetterBoxOptions): LetterEntry[] {
  return readRawList(opts).sort((a, b) => b.createdAt - a.createdAt);
}

/**
 * 手动留下一条便签或「先记下，我晚点看」：
 * - 严格手动调用，不抓取聊天记录、不触发网络；
 * - 若开关关闭（enabled=false），不创建也不生成。
 */
export function leaveLetter(
  input: {
    content: string;
    kind?: LetterKind;
    id?: string;
  },
  opts?: LetterBoxOptions,
): LetterEntry | null {
  const enabled = opts?.enabled ?? getPrefs().letters;
  if (!enabled) return null;

  const content = sanitizeText(input.content);
  if (!content) return null;

  const nowMs = (opts?.now ?? Date.now)();
  const kind: LetterKind = input.kind ?? 'user-letter';
  const createdDay = localDay(new Date(nowMs));
  const deliverAfterAt = computeNextDeliverAt(nowMs, kind);
  const deliverAfterDay = localDay(new Date(deliverAfterAt));
  const list = readRawList(opts);
  const id = input.id?.trim() || 'letter-' + randomId();

  // 同 ID 幂等去重
  const existing = list.find((item) => item.id === id);
  if (existing) return existing;

  const entry: LetterEntry = {
    id,
    kind,
    content,
    createdAt: nowMs,
    createdDay,
    deliverAfterAt,
    deliverAfterDay,
    reply: null,
    archivedToMemory: false,
  };

  if (!writeRawList([entry, ...list], opts)) return null;
  return entry;
}

/**
 * 基于真实记录与本地温和模板生成 2–3 句小纸条。
 * 绝不编造隐私、绝不出现“等你多久了/你忘了我/怎么不理我”等施压文案。
 */
export function composeLocalReplyNote(
  entry: LetterEntry,
  context: { nowMs: number; activities?: readonly Activity[] },
): LetterReplyNote {
  const seed = hashSeed(`${entry.id}|${entry.createdDay}|${entry.content}`);
  const day = localDay(new Date(context.nowMs));
  const topic = entry.content.length > 24 ? `${entry.content.slice(0, 24)}…` : entry.content;

  const line1 =
    entry.kind === 'save-for-later'
      ? pick(
          [
            `你之前托我先收好的那条「${topic}」，我一直替你放在手边。`,
            `上次记下的「${topic}」，等你现在有空刚好可以顺手看一眼。`,
          ],
          seed,
          1,
        )
      : pick(
          [
            `你留下的那段话「${topic}」，我认真看完了。`,
            `翻开你写的「${topic}」，能感觉到当时你在认真记下这件事。`,
          ],
          seed,
          1,
        );

  const recent = (context.activities ?? []).filter((a) => a.at <= context.nowMs);
  const hasFocus = recent.some((a) => a.kind === 'focus');
  const hasMusic = recent.some((a) => a.kind === 'music');
  let line2: string;
  if (hasFocus) {
    line2 = '前阵子看你专心推进手头的事挺稳的，不急，按自己的节奏慢慢来就行。';
  } else if (hasMusic) {
    line2 = '放首喜欢的歌缓口气，再决定要不要继续处理这件事也不迟。';
  } else {
    line2 = pick(
      [
        '不用急着马上给答复，什么时候方便再来翻看都可以。',
        '先把思绪放轻松一点，需要我接着帮你记着的话随时告诉我。',
      ],
      seed,
      2,
    );
  }

  const line3 = pick(
    [
      '这张小纸条只留在你这台设备里，看完了想留着或删掉都随你。',
      '如果觉得值得放进长期记忆，点一下确认我再替你收好。',
    ],
    seed,
    3,
  );

  return {
    generatedAt: context.nowMs,
    day,
    lines: [line1, line2, line3],
    emotion: entry.kind === 'user-letter' ? 'happy' : 'normal',
  };
}

/**
 * 用户回来打开留言盒时按需评估：
 * - 无后台定时器、无轮询；仅在调用本函数时检查哪些已到展露时刻且尚未回信的留言；
 * - 严格幂等：同一条留言只生成一次 `reply`，绝不重复覆盖；
 * - 开关关闭（enabled=false）时立即返回空变更，绝不生成。
 */
export function revealDueLetters(
  context: { activities?: readonly Activity[] } = {},
  opts?: LetterBoxOptions,
): { letters: LetterEntry[]; newlyRevealed: LetterEntry[] } {
  const enabled = opts?.enabled ?? getPrefs().letters;
  const list = readRawList(opts);
  if (!enabled) {
    return { letters: list.sort((a, b) => b.createdAt - a.createdAt), newlyRevealed: [] };
  }

  const nowMs = (opts?.now ?? Date.now)();
  const newlyRevealed: LetterEntry[] = [];
  let changed = false;

  const updated = list.map((entry) => {
    if (entry.reply) return entry;
    if (nowMs < entry.deliverAfterAt) return entry;

    const reply = composeLocalReplyNote(entry, { nowMs, activities: context.activities });
    const nextEntry: LetterEntry = { ...entry, reply };
    newlyRevealed.push(nextEntry);
    changed = true;
    return nextEntry;
  });

  if (changed && !writeRawList(updated, opts)) {
    return { letters: list, newlyRevealed: [] };
  }
  return {
    letters: updated.sort((a, b) => b.createdAt - a.createdAt),
    newlyRevealed,
  };
}

/**
 * 纳入长期记忆前必须显式确认（confirmed === true），绝不静默写入记忆库。
 */
export function archiveLetterToMemory(
  id: string,
  deps: {
    confirmed: boolean;
    writeMemory: (content: string) => boolean;
  },
  opts?: LetterBoxOptions,
): { ok: boolean; reason?: string } {
  if (deps.confirmed !== true) {
    return { ok: false, reason: 'confirmation-required' };
  }
  const list = readRawList(opts);
  const idx = list.findIndex((item) => item.id === id);
  if (idx < 0) return { ok: false, reason: 'not-found' };
  const target = list[idx];
  if (target.archivedToMemory) return { ok: true };

  const noteLine = `留言条（${target.createdDay}）：${target.content}`;
  const written = deps.writeMemory(noteLine);
  if (!written) return { ok: false, reason: 'memory-write-failed' };

  const next = [...list];
  next[idx] = { ...target, archivedToMemory: true, archivedAt: (opts?.now ?? Date.now)() };
  return writeRawList(next, opts) ? { ok: true } : { ok: false, reason: 'archive-flag-failed' };
}

/**
 * 异步版「纳入长期记忆」（供直接对接异步 localMemory.addEntry 使用，同样要求显式确认）。
 */
const archiving = new Set<string>();

export async function archiveLetterToMemoryAsync(
  id: string,
  deps: {
    confirmed: boolean;
    writeMemory: (content: string) => Promise<void>;
  },
  opts?: LetterBoxOptions,
): Promise<{ ok: boolean; reason?: string }> {
  if (deps.confirmed !== true) {
    return { ok: false, reason: 'confirmation-required' };
  }
  const list = readRawList(opts);
  const idx = list.findIndex((item) => item.id === id);
  if (idx < 0) return { ok: false, reason: 'not-found' };
  const target = list[idx];
  if (target.archivedToMemory) return { ok: true };

  const noteLine = `留言条（${target.createdDay}）：${target.content}`;
  const owner = subjectGeneration.value;
  const pinned = { ...opts, profile: resolveProfile(opts?.profile) };
  const key = JSON.stringify([owner, pinned.profile, id]);
  if (archiving.has(key)) return { ok: false, reason: 'pending' };
  archiving.add(key);
  try {
    await deps.writeMemory(noteLine);
    if (subjectGeneration.value !== owner) return { ok: false, reason: 'owner-changed' };
    // 确认期间用户仍可清空、删信或写新信。只合并原信的归档标志。
    const latest = readRawList(pinned);
    const pos = latest.findIndex(item => item.id === id && item.createdAt === target.createdAt && item.content === target.content);
    if (pos < 0) return { ok: true };
    latest[pos] = { ...latest[pos], archivedToMemory: true, archivedAt: (opts?.now ?? Date.now)() };
    return writeRawList(latest, pinned) ? { ok: true } : { ok: false, reason: 'archive-flag-failed' };
  } catch {
    return { ok: false, reason: 'memory-write-failed' };
  } finally {
    archiving.delete(key);
  }
}

export function deleteLetter(id: string, opts?: LetterBoxOptions): boolean {
  const list = readRawList(opts);
  const filtered = list.filter((item) => item.id !== id);
  if (filtered.length === list.length) return true;
  return writeRawList(filtered, opts);
}

export function clearAllLetters(opts?: LetterBoxOptions): boolean {
  const store = getStore(opts);
  if (!store) return false;
  try {
    store.removeItem(storageKey(opts?.profile));
    letterBoxRevision.value += 1;
    return true;
  } catch {
    return false;
  }
}
