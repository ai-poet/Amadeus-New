import { ref, type Ref } from 'vue';
import { contactProfile } from '@/app/platform/quoteProjection';
import { getStorageJson, setStorageJson } from '@/app/platform/storage';
import { isSensitiveMemoryText, maskSensitive } from '@/app/services/memory/recallSources';
import type { Kind } from '@/app/stores/companion';

/**
 * 来电体验增强（A6，纯本地、不新增拨号/网络请求、不绕过免扰/安静档/预算、不落盘通话音频）。
 *
 * 包含 5 块纯逻辑：
 * 1. 来电理由卡（buildCallReasonCard）— 不泄露脱敏原文、不编造隐私推断；
 * 2. 快捷拒接理由（busy / later / typing / notNeeded）— 温和无内疚回执 + 7 天不追冷却；
 * 3. 未接来电本地卡（recordMissedCall / readMissedCalls / dismissMissedCall）— 按 profile 隔离、按 occurrenceId 严格去重、不编造留言；
 * 4. 挂断后余韵（createCallAfterglow，默认 15s）— 可续聊/回拨、绝不中途挂断进行中通话；
 * 5. 通话一行小结（buildCallSummaryLine / saveCallSummaryToMemories）— 本地脱敏、复用现有陪伴档案 kind 白名单。
 */

export type CallReasonSource = 'alarm' | 'reminder' | 'amadeus' | 'incoming';

export interface CallReasonCard {
  source: CallReasonSource;
  label: string;
  tag: string;
  reason: string;
}

export interface BuildCallReasonInput {
  source?: string | null;
  text?: string | null;
  /** D15 原话外显权限关闭或已脱敏时必须为 true：绝不泄露原话正文 */
  redacted?: boolean;
  /** 可选来自通知/事件的结构化理由字段 */
  explicitReason?: string | null;
}

const GENERIC_CALL_FALLBACKS = new Set(['', '有一通来电', '来电', '通话邀请']);

export function normalizeCallSource(raw?: string | null): {
  source: CallReasonSource;
  label: string;
  tag: string;
} {
  const s = typeof raw === 'string' ? raw.trim().toLowerCase() : '';
  if (['alarm', '闹钟', '定时闹钟'].includes(s)) {
    return { source: 'alarm', label: '定时闹钟', tag: 'ALARM' };
  }
  if (['reminder', '提醒', '日程提醒'].includes(s)) {
    return { source: 'reminder', label: '日程提醒', tag: 'REMINDER' };
  }
  if (['amadeus', 'proactive', 'llm', '主动来电'].includes(s)) {
    return { source: 'amadeus', label: '主动来电', tag: 'AMADEUS' };
  }
  return { source: 'incoming', label: '实时通话', tag: 'INCOMING' };
}

function defaultReasonForSource(source: CallReasonSource): string {
  switch (source) {
    case 'alarm':
      return '到了你设定的闹钟时间，来叫你一下。';
    case 'reminder':
      return '你之前记好的日程提醒到点了。';
    case 'amadeus':
      return '主动通话邀请';
    default:
      return '有一通来自牧濑红莉栖的通话邀请。';
  }
}

function sanitizeShortReason(raw?: string | null, maxRunes = 44): string {
  if (typeof raw !== 'string' || raw.length > 2048) return '';
  const trimmed = raw.replace(/\s+/g, ' ').trim();
  if (!trimmed || GENERIC_CALL_FALLBACKS.has(trimmed)) return '';
  if (isSensitiveMemoryText(trimmed)) return '';
  const masked = maskSensitive(trimmed);
  if (masked.sensitive || masked.masked || !masked.text) return '';
  const chars = [...masked.text];
  return chars.length > maxRunes ? `${chars.slice(0, maxRunes).join('')}…` : masked.text;
}

/**
 * 构建结构化来电理由卡：
 * - redacted=true 时绝不读取 text/explicitReason，只返回来源内置安全理由；
 * - 未脱敏时优先展示已有的非敏感理由文本，否则回落来源内置理由，绝不编造隐私推断。
 */
export function buildCallReasonCard(input: BuildCallReasonInput): CallReasonCard {
  const meta = normalizeCallSource(input.source);
  if (input.redacted) {
    return {
      source: meta.source,
      label: meta.label,
      tag: meta.tag,
      reason: defaultReasonForSource(meta.source),
    };
  }
  const reason =
    sanitizeShortReason(input.explicitReason) ||
    sanitizeShortReason(input.text) ||
    defaultReasonForSource(meta.source);
  return {
    source: meta.source,
    label: meta.label,
    tag: meta.tag,
    reason,
  };
}

// ---------------------------------------------------------------- 快捷拒接理由 + 7 天不追

export type QuickRejectKey = 'busy' | 'later' | 'typing' | 'notNeeded';

export interface QuickRejectOption {
  key: QuickRejectKey;
  label: string;
  /** 本地回执文案：温和体贴，不追问、不施压、无内疚话术 */
  reply: string;
}

export const QUICK_REJECT_REASONS: readonly QuickRejectOption[] = Object.freeze([
  Object.freeze({
    key: 'busy',
    label: '在忙',
    reply: '好，你先忙自己的事，不用管我。',
  }),
  Object.freeze({
    key: 'later',
    label: '在外面',
    reply: '没关系，等你方便的时候再叫我就好。',
  }),
  Object.freeze({
    key: 'typing',
    label: '晚点打字聊',
    reply: '明白，那我们在聊天框里打字说吧。',
  }),
  Object.freeze({
    key: 'notNeeded',
    label: '不需要',
    reply: '好的，那我先安静待着，不打扰你。',
  }),
]);

export const CALL_REJECT_COOLDOWN_DAYS = 7;
export const CALL_REJECT_COOLDOWN_MS = CALL_REJECT_COOLDOWN_DAYS * 24 * 60 * 60 * 1000;

export interface QuickRejectRecord {
  key: QuickRejectKey;
  label: string;
  reply: string;
  at: number;
  cooldownUntil: number;
}

function resolveProfile(profile?: string): string {
  const p = profile ?? contactProfile();
  return typeof p === 'string' ? p.trim() : '';
}

function rejectCooldownStorageKey(profile?: string): string {
  return `call.rejectCooldown.v1.${resolveProfile(profile)}`;
}

export function planQuickReject(key: QuickRejectKey, now = Date.now()): QuickRejectRecord {
  const opt = QUICK_REJECT_REASONS.find((item) => item.key === key) ?? QUICK_REJECT_REASONS[0];
  return {
    key: opt.key,
    label: opt.label,
    reply: opt.reply,
    at: now,
    cooldownUntil: now + CALL_REJECT_COOLDOWN_MS,
  };
}

/** 记录快捷拒接原因与 7 天不追冷却（按 profile 隔离），实际期限由宿主 declined 账本执行 */
export function recordQuickReject(
  key: QuickRejectKey,
  opts: { now?: number; profile?: string } = {},
): QuickRejectRecord {
  const now = opts.now ?? Date.now();
  const record = planQuickReject(key, now);
  if (resolveProfile(opts.profile)) void setStorageJson(rejectCooldownStorageKey(opts.profile), record);
  return record;
}

export function readCallRejectCooldown(profile?: string): QuickRejectRecord | null {
  const stored = getStorageJson<QuickRejectRecord | null>(rejectCooldownStorageKey(profile), null);
  if (!stored || typeof stored.cooldownUntil !== 'number') return null;
  return stored;
}

export function isCallRejectCooldownActive(now = Date.now(), profile?: string): boolean {
  const rec = readCallRejectCooldown(profile);
  return Boolean(rec && rec.cooldownUntil > now);
}

// ---------------------------------------------------------------- 未接来电本地卡

export const MAX_MISSED_CALLS = 10;

export interface MissedCallRecord {
  occurrenceId: string;
  source: CallReasonSource;
  label: string;
  reason: string;
  at: number;
}

export interface RecordMissedCallInput {
  occurrenceId: string;
  source?: string | null;
  text?: string | null;
  redacted?: boolean;
  explicitReason?: string | null;
  at?: number;
  profile?: string;
}

function missedCallsStorageKey(profile?: string): string {
  return `call.missed.v1.${resolveProfile(profile)}`;
}

function validTime(at: number) {
  return Number.isSafeInteger(at) && at >= 0 && at <= 8_640_000_000_000_000;
}

function validId(id: string) {
  return typeof id === 'string' && /^[a-zA-Z0-9_.:-]{1,128}$/.test(id);
}

export const missedCalls = ref<MissedCallRecord[]>([]);

export function readMissedCalls(profile?: string): MissedCallRecord[] {
  if (!resolveProfile(profile)) return [];
  const list = getStorageJson<MissedCallRecord[]>(missedCallsStorageKey(profile), []);
  if (!Array.isArray(list)) return [];
  return list
    .filter((item) => item && validId(item.occurrenceId))
    .filter(item => validTime(item.at))
    .slice(0, MAX_MISSED_CALLS)
    .map(({ occurrenceId, source, at }) => {
      const { label, source: kind } = normalizeCallSource(source);
      return { occurrenceId, at, source: kind, label, reason: '未接来电' };
    });
}

export function syncMissedCalls(profile?: string): MissedCallRecord[] {
  const list = readMissedCalls(profile);
  missedCalls.value = list;
  return list;
}

/**
 * 记录一次未接来电：
 * - 按 occurrenceId 严格去重，同一通来电绝不记两次；
 * - 只显示未接状态，绝不把来电理由当成留言；
 * - 按账号/角色 profile 隔离，最多保留 MAX_MISSED_CALLS 条。
 */
export function recordMissedCall(input: RecordMissedCallInput, onFirst?: (id: string) => void): MissedCallRecord | null {
  const at = input.at ?? Date.now();
  if (!validId(input.occurrenceId) || !validTime(at) || !resolveProfile(input.profile)) return null;
  const occurrenceId = input.occurrenceId.trim();

  const existing = readMissedCalls(input.profile);
  const dup = existing.find((item) => item.occurrenceId === occurrenceId);
  if (dup) {
    if (resolveProfile(input.profile) === contactProfile()) missedCalls.value = existing;
    return dup;
  }

  // 通知原话及显式理由只在来电当下展示；本机未接卡只存发生号、来源枚举与时间。
  const key = missedCallsStorageKey(input.profile);
  const seen = getStorageJson<string[]>(key + '.seen', []);
  if (Array.isArray(seen) && seen.includes(occurrenceId)) return null;
  const card = normalizeCallSource(input.source);

  const entry: MissedCallRecord = {
    occurrenceId,
    source: card.source,
    label: card.label,
    reason: '未接来电',
    at,
  };
  const next = [entry, ...existing].slice(0, MAX_MISSED_CALLS);
  persistMissed(next, input.profile);
  void setStorageJson(key + '.seen', [occurrenceId, ...(Array.isArray(seen) ? seen : [])].slice(0, 100));
  onFirst?.(occurrenceId);
  return entry;
}

function persistMissed(next: MissedCallRecord[], profile?: string) {
  if (!resolveProfile(profile)) return;
  void setStorageJson(missedCallsStorageKey(profile), next.map(({ occurrenceId, source, at }) =>
    ({ occurrenceId, source, at })));
  if (resolveProfile(profile) === contactProfile()) missedCalls.value = next;
}

export function dismissMissedCall(occurrenceId: string, profile?: string): MissedCallRecord[] {
  const id = occurrenceId.trim();
  const next = readMissedCalls(profile).filter((item) => item.occurrenceId !== id);
  persistMissed(next, profile);
  return next;
}

export function clearMissedCalls(profile?: string): void {
  persistMissed([], profile);
  if (resolveProfile(profile)) void setStorageJson(missedCallsStorageKey(profile) + '.seen', []);
}

// ---------------------------------------------------------------- 通话一行小结

export type CallOutcome = 'ended' | 'declined' | 'missed';

export interface CallSummaryInput {
  startedAt?: number;
  endedAt: number;
  source?: string | null;
  outcome: CallOutcome;
  /** 可选主题提示：会经过本地脱敏，含敏感信息时直接舍弃，绝不外泄敏感原文 */
  topicHint?: string | null;
  occurrenceId?: string;
}

export interface CallSummaryLine {
  id: string;
  outcome: CallOutcome;
  source: CallReasonSource;
  label: string;
  endedAt: number;
  durationSec: number;
  /** 最终脱敏后的一行展示文案 */
  text: string;
  /** 映射至陪伴档案现有 Kind 白名单（绝不造破坏契约的新 kind） */
  companionKind: Extract<Kind, 'answered' | 'missed'>;
  saved: boolean;
}

function formatHHMM(ts: number): string {
  const d = new Date(ts);
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  return `${hh}:${mm}`;
}

function sanitizeSummaryTopic(raw?: string | null): string {
  if (typeof raw !== 'string' || raw.length > 2048) return '';
  const trimmed = raw.replace(/\s+/g, ' ').trim();
  if (!trimmed) return '';
  if (isSensitiveMemoryText(trimmed)) return '';
  const masked = maskSensitive(trimmed);
  if (masked.sensitive || masked.masked) return '';
  const chars = [...masked.text];
  return chars.length > 20 ? `${chars.slice(0, 20).join('')}…` : masked.text;
}

/**
 * 生成一行通话小结（纯本地脱敏，绝不含敏感原文或隐私推断，不自动外发）。
 */
export function buildCallSummaryLine(input: CallSummaryInput): CallSummaryLine {
  const meta = normalizeCallSource(input.source);
  const endedAt = validTime(input.endedAt) ? input.endedAt : Date.now();
  const durationSec =
    input.outcome === 'ended' && input.startedAt !== undefined && validTime(input.startedAt) && validTime(input.endedAt) && endedAt > input.startedAt
      ? Math.max(1, Math.round((endedAt - input.startedAt) / 1000))
      : 0;

  const clock = formatHHMM(endedAt);
  let statusPart: string;
  if (input.outcome === 'ended') {
    if (durationSec >= 60) {
      statusPart = `聊了 ${Math.round(durationSec / 60)} 分钟`;
    } else if (durationSec > 0) {
      statusPart = `聊了 ${durationSec} 秒`;
    } else {
      statusPart = '刚结束通话';
    }
  } else if (input.outcome === 'declined') {
    statusPart = '已拒接';
  } else {
    statusPart = '未接来电';
  }

  const topic = sanitizeSummaryTopic(input.topicHint);
  const parts = [`📞 ${clock}`, statusPart, `来自${meta.label}`];
  if (topic) parts.push(topic);

  const companionKind: Extract<Kind, 'answered' | 'missed'> =
    input.outcome === 'ended' ? 'answered' : 'missed';

  return {
    id: input.occurrenceId && validId(input.occurrenceId) ? `call-summary-${input.occurrenceId}` : `call-summary-${endedAt}`,
    outcome: input.outcome,
    source: meta.source,
    label: meta.label,
    endedAt,
    durationSec,
    text: parts.join(' · '),
    companionKind,
    saved: false,
  };
}

export const MAX_SAVED_CALL_SUMMARIES = 20;

export interface SavedCallSummary {
  id: string;
  text: string;
  endedAt: number;
  kind: Extract<Kind, 'answered' | 'missed'>;
}

function savedSummariesStorageKey(profile?: string): string {
  return `call.summaries.v1.${resolveProfile(profile)}`;
}

export function readSavedCallSummaries(profile?: string): SavedCallSummary[] {
  if (!resolveProfile(profile)) return [];
  const list = getStorageJson<SavedCallSummary[]>(savedSummariesStorageKey(profile), []);
  if (!Array.isArray(list)) return [];
  return list.filter(item => item && typeof item.id === 'string' && item.id.startsWith('call-summary-') &&
    Number.isFinite(item.endedAt) && ['answered', 'missed'].includes(item.kind) &&
    typeof item.text === 'string' && item.text.startsWith('📞 ') && item.text.length <= 160 &&
    !maskSensitive(item.text).masked).slice(0, MAX_SAVED_CALL_SUMMARIES);
}

// 存储层会先更新内存镜像。并发点击必须共享真实回执，不能把镜像当作写入成功。
const pendingSaves = new Map<string, { id: string; result: Promise<boolean> }>();

export async function deleteSavedCallSummary(id: string): Promise<boolean> {
  const profile = resolveProfile();
  if (!profile || pendingSaves.has(profile)) return false;
  const next = readSavedCallSummaries(profile).filter(item => item.id !== id);
  try {
    await setStorageJson(savedSummariesStorageKey(profile), next, true);
    return true;
  } catch {
    return false;
  }
}

/**
 * 将一行小结存到回忆册：
 * - 调用现有陪伴档案 `recordActivity`（仅使用现有 `answered` / `missed` 白名单 kind）；
 * - 同步在本机 profile 隔离存储中保留脱敏后的一行文本供展示，不伪造后端成功、不外发原文。
 */
export function saveCallSummaryToMemories(
  summary: CallSummaryLine,
  deps: {
    recordActivity?: (kind: Kind, id?: string, result?: number, at?: number) => void;
    profile?: string;
  } = {},
): { ok: boolean; message: string; persisted?: Promise<boolean> } {
  const profile = resolveProfile(deps.profile);
  if (!profile) return { ok: false, message: '无法确认当前账号，未保存小结' };
  const pending = pendingSaves.get(profile);
  if (pending) return pending.id === summary.id
    ? { ok: true, message: '正在保存到本机', persisted: pending.result }
    : { ok: false, message: '请等待上一个小结保存完成' };
  const safeCheck = maskSensitive(summary.text);
  if (safeCheck.sensitive || safeCheck.masked || !safeCheck.text.startsWith('📞 ') ||
      safeCheck.text.length > 160 || !validTime(summary.endedAt) ||
      typeof summary.id !== 'string' || !summary.id.startsWith('call-summary-') ||
      !validId(summary.id.slice('call-summary-'.length)) ||
      !['answered', 'missed'].includes(summary.companionKind)) {
    return { ok: false, message: '小结含敏感内容，已取消保存' };
  }
  const resultCount = Math.max(1, summary.outcome === 'ended' ? Math.max(1, Math.round(summary.durationSec / 60)) : 1);
  const existing = readSavedCallSummaries(profile);
  if (existing.some(s => s.id === summary.id)) {
    return { ok: true, message: '小结已在本机', persisted: Promise.resolve(true) };
  }
  const next: SavedCallSummary[] = [
    { id: summary.id, text: safeCheck.text, endedAt: summary.endedAt, kind: summary.companionKind },
    ...existing,
  ].slice(0, MAX_SAVED_CALL_SUMMARIES);
  const persisted = setStorageJson(savedSummariesStorageKey(profile), next, true)
    .then(() => {
      if (profile === resolveProfile(deps.profile)) {
        deps.recordActivity?.(summary.companionKind, summary.id, resultCount, summary.endedAt);
      }
      return true;
    }, () => false)
    .finally(() => pendingSaves.delete(profile));
  pendingSaves.set(profile, { id: summary.id, result: persisted });
  return { ok: true, message: '正在保存到本机', persisted };
}

// ---------------------------------------------------------------- 挂断后余韵（默认 15s）

export const CALL_AFTERGLOW_MS = 15_000;

export interface CallAfterglowState {
  active: boolean;
  prompt: string;
  remainingSeconds: number;
  expiresAt: number;
  summary: CallSummaryLine | null;
}

export interface StartAfterglowInput extends CallSummaryInput {
  /** 若当前仍在通话/录音中，严禁触发或打断 */
  isInActiveCall?: () => boolean;
  reply?: string;
}

export interface CallAfterglowController {
  state: Ref<CallAfterglowState>;
  start(input: StartAfterglowInput): boolean;
  resume(): { resumed: boolean; summary: CallSummaryLine | null };
  markSummarySaved(): void;
  dismiss(): void;
  dispose(): void;
}

function emptyAfterglow(): CallAfterglowState {
  return {
    active: false,
    prompt: '还想说什么可以继续',
    remainingSeconds: 0,
    expiresAt: 0,
    summary: null,
  };
}

/**
 * 挂断后余韵状态机（默认 15s）：
 * - 用户结束通话/拒接后不立刻断言结束，给 15s 缓冲条「还想说什么可以继续」；
 * - 15s 内点击「继续聊 / 回拨」或开始输入/说话即可接回，超时自动安静收起；
 * - 绝不干预或强制挂断正在进行中的通话/录音。
 */
export function createCallAfterglow(opts: {
  durationMs?: number;
  now?: () => number;
  onExpire?: () => void;
} = {}): CallAfterglowController {
  const durationMs = Number.isFinite(opts.durationMs) ? Math.max(1000, opts.durationMs!) : CALL_AFTERGLOW_MS;
  const nowFn = opts.now ?? (() => Date.now());

  const state = ref<CallAfterglowState>(emptyAfterglow());
  let endTimer: ReturnType<typeof setTimeout> | null = null;
  let tickTimer: ReturnType<typeof setInterval> | null = null;

  function clearTimers() {
    if (endTimer !== null) {
      clearTimeout(endTimer);
      endTimer = null;
    }
    if (tickTimer !== null) {
      clearInterval(tickTimer);
      tickTimer = null;
    }
  }

  function expire() {
    clearTimers();
    if (!state.value.active) return;
    state.value = emptyAfterglow();
    opts.onExpire?.();
  }

  let lastTick = 0;
  function remainingMs() {
    const now = nowFn();
    if (!Number.isFinite(now) || now < lastTick) return 0;
    lastTick = now;
    return state.value.expiresAt - now;
  }

  function start(input: StartAfterglowInput): boolean {
    // 绝不中断进行中的通话
    if (input.isInActiveCall?.()) return false;
    const now = nowFn();
    if (!Number.isFinite(now)) return false;
    const previous = state.value.summary;
    if (state.value.active && input.occurrenceId && previous?.id === 'call-summary-' + input.occurrenceId) return false;
    clearTimers();
    lastTick = now;
    const expiresAt = now + durationMs;
    const summary = buildCallSummaryLine({
      ...input,
      endedAt: Number.isFinite(input.endedAt) ? input.endedAt : now,
    });

    state.value = {
      active: true,
      prompt: input.reply || '还想说什么可以继续',
      remainingSeconds: Math.ceil(durationMs / 1000),
      expiresAt,
      summary,
    };

    tickTimer = setInterval(() => {
      if (!state.value.active) {
        clearTimers();
        return;
      }
      const leftMs = remainingMs();
      if (leftMs <= 0) return expire();
      state.value = {
        ...state.value,
        remainingSeconds: Math.ceil(leftMs / 1000),
      };
    }, 500);

    endTimer = setTimeout(expire, durationMs);

    return true;
  }

  function resume() {
    if (!state.value.active || remainingMs() <= 0) {
      dismiss();
      return { resumed: false, summary: null };
    }
    const summary = state.value.summary;
    dismiss();
    return { resumed: true, summary };
  }

  function markSummarySaved() {
    if (!state.value.summary) return;
    state.value = {
      ...state.value,
      summary: { ...state.value.summary, saved: true },
    };
  }

  function dismiss() {
    clearTimers();
    state.value = emptyAfterglow();
  }

  function dispose() {
    dismiss();
  }

  return {
    state,
    start,
    resume,
    markSummarySaved,
    dismiss,
    dispose,
  };
}

/** 全局余韵状态单例（TogetherView 挂断 → StageView 承接 15s 余韵与小结） */
export const callAfterglow = createCallAfterglow();
