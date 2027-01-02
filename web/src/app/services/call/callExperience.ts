import { ref, type Ref } from 'vue';
import { setPrefs } from '@/app/platform/prefs';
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
  const s = (raw ?? '').trim();
  const lower = s.toLowerCase();
  if (!s || lower === 'alarm' || s === '闹钟' || s.includes('闹钟')) {
    return { source: 'alarm', label: s && s.includes('闹钟') ? s : '定时闹钟', tag: 'ALARM' };
  }
  if (lower === 'reminder' || s.includes('提醒')) {
    return { source: 'reminder', label: lower === 'reminder' ? '日程提醒' : s, tag: 'REMINDER' };
  }
  if (lower === 'amadeus' || lower === 'proactive' || lower === 'llm') {
    return { source: 'amadeus', label: '主动来电', tag: 'AMADEUS' };
  }
  return { source: 'incoming', label: s, tag: 'INCOMING' };
}

function defaultReasonForSource(source: CallReasonSource): string {
  switch (source) {
    case 'alarm':
      return '到了你设定的闹钟时间，来叫你一下。';
    case 'reminder':
      return '你之前记好的日程提醒到点了。';
    case 'amadeus':
      return '想听听你的声音，方便聊两句吗？';
    default:
      return '有一通来自牧濑红莉栖的通话邀请。';
  }
}

function sanitizeShortReason(raw?: string | null, maxRunes = 44): string {
  const trimmed = (raw ?? '').replace(/\s+/g, ' ').trim();
  if (!trimmed || GENERIC_CALL_FALLBACKS.has(trimmed)) return '';
  if (isSensitiveMemoryText(trimmed)) return '';
  const masked = maskSensitive(trimmed);
  if (masked.sensitive || !masked.text) return '';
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
    label: '稍后再打',
    reply: '没关系，等你方便的时候再叫我就好。',
  }),
  Object.freeze({
    key: 'typing',
    label: '想打字聊',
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
  const p = (profile ?? contactProfile() ?? '').trim();
  return p || 'local';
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

/** 记录快捷拒接原因与 7 天不追冷却（按 profile 隔离），可选同步暂停来电偏好（与 pauseContacts('call') 同语义，不绕过免扰/安静档） */
export function recordQuickReject(
  key: QuickRejectKey,
  opts: { now?: number; profile?: string; pauseCalls?: boolean } = {},
): QuickRejectRecord {
  const now = opts.now ?? Date.now();
  const record = planQuickReject(key, now);
  void setStorageJson(rejectCooldownStorageKey(opts.profile), record);
  if (opts.pauseCalls) {
    setPrefs({ pauseCalls: true });
  }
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

export const missedCalls = ref<MissedCallRecord[]>([]);

export function readMissedCalls(profile?: string): MissedCallRecord[] {
  const list = getStorageJson<MissedCallRecord[]>(missedCallsStorageKey(profile), []);
  if (!Array.isArray(list)) return [];
  return list
    .filter((item) => item && typeof item.occurrenceId === 'string' && item.occurrenceId.trim() !== '')
    .slice(0, MAX_MISSED_CALLS);
}

export function syncMissedCalls(profile?: string): MissedCallRecord[] {
  const list = readMissedCalls(profile);
  missedCalls.value = list;
  return list;
}

/**
 * 记录一次未接来电：
 * - 按 occurrenceId 严格去重，同一通来电绝不记两次；
 * - 不编造留言内容；理由经 buildCallReasonCard 安全脱敏/回落；
 * - 按账号/角色 profile 隔离，最多保留 MAX_MISSED_CALLS 条。
 */
export function recordMissedCall(input: RecordMissedCallInput): MissedCallRecord | null {
  const occurrenceId = (input.occurrenceId ?? '').trim();
  if (!occurrenceId) return null;

  const existing = readMissedCalls(input.profile);
  const dup = existing.find((item) => item.occurrenceId === occurrenceId);
  if (dup) {
    missedCalls.value = existing;
    return dup;
  }

  const card = buildCallReasonCard({
    source: input.source,
    text: input.text,
    redacted: input.redacted,
    explicitReason: input.explicitReason,
  });

  const entry: MissedCallRecord = {
    occurrenceId,
    source: card.source,
    label: card.label,
    reason: card.reason,
    at: input.at ?? Date.now(),
  };
  const next = [entry, ...existing].slice(0, MAX_MISSED_CALLS);
  void setStorageJson(missedCallsStorageKey(input.profile), next);
  missedCalls.value = next;
  return entry;
}

export function dismissMissedCall(occurrenceId: string, profile?: string): MissedCallRecord[] {
  const id = occurrenceId.trim();
  const next = readMissedCalls(profile).filter((item) => item.occurrenceId !== id);
  void setStorageJson(missedCallsStorageKey(profile), next);
  missedCalls.value = next;
  return next;
}

export function clearMissedCalls(profile?: string): void {
  void setStorageJson(missedCallsStorageKey(profile), []);
  missedCalls.value = [];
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
  const trimmed = (raw ?? '').replace(/\s+/g, ' ').trim();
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
  const endedAt = input.endedAt;
  const durationSec =
    input.outcome === 'ended' && input.startedAt && endedAt > input.startedAt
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
    statusPart = '暂未接听';
  } else {
    statusPart = '未接来电';
  }

  const topic = sanitizeSummaryTopic(input.topicHint);
  const parts = [`📞 ${clock}`, statusPart, `来自${meta.label}`];
  if (topic) parts.push(topic);

  const companionKind: Extract<Kind, 'answered' | 'missed'> =
    input.outcome === 'ended' ? 'answered' : 'missed';

  return {
    id: input.occurrenceId ? `call-summary-${input.occurrenceId}` : `call-summary-${endedAt}`,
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
  const list = getStorageJson<SavedCallSummary[]>(savedSummariesStorageKey(profile), []);
  return Array.isArray(list) ? list : [];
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
): { ok: boolean; message: string } {
  const safeCheck = maskSensitive(summary.text);
  if (safeCheck.sensitive) {
    return { ok: false, message: '小结含敏感内容，已取消保存' };
  }
  const resultCount = Math.max(1, summary.outcome === 'ended' ? Math.max(1, Math.round(summary.durationSec / 60)) : 1);
  if (deps.recordActivity) {
    deps.recordActivity(summary.companionKind, summary.id, resultCount, summary.endedAt);
  }
  const existing = readSavedCallSummaries(deps.profile).filter((s) => s.id !== summary.id);
  const next: SavedCallSummary[] = [
    { id: summary.id, text: safeCheck.text, endedAt: summary.endedAt, kind: summary.companionKind },
    ...existing,
  ].slice(0, MAX_SAVED_CALL_SUMMARIES);
  void setStorageJson(savedSummariesStorageKey(deps.profile), next);
  return {
    ok: true,
    message: deps.recordActivity ? '已存到本机回忆册与陪伴档案' : '已存到本机通话小结',
  };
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
  const durationMs = Math.max(1_000, opts.durationMs ?? CALL_AFTERGLOW_MS);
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

  function start(input: StartAfterglowInput): boolean {
    // 绝不中断进行中的通话
    if (input.isInActiveCall?.()) return false;
    clearTimers();

    const now = nowFn();
    const expiresAt = now + durationMs;
    const summary = buildCallSummaryLine({
      ...input,
      endedAt: input.endedAt || now,
    });

    state.value = {
      active: true,
      prompt: '还想说什么可以继续',
      remainingSeconds: Math.ceil(durationMs / 1000),
      expiresAt,
      summary,
    };

    tickTimer = setInterval(() => {
      if (!state.value.active) {
        clearTimers();
        return;
      }
      const leftMs = Math.max(0, state.value.expiresAt - nowFn());
      state.value = {
        ...state.value,
        remainingSeconds: Math.ceil(leftMs / 1000),
      };
    }, 500);

    endTimer = setTimeout(() => {
      clearTimers();
      if (!state.value.active) return;
      state.value = {
        ...state.value,
        active: false,
        remainingSeconds: 0,
      };
      opts.onExpire?.();
    }, durationMs);

    return true;
  }

  function resume() {
    if (!state.value.active) return { resumed: false, summary: state.value.summary };
    const summary = state.value.summary;
    clearTimers();
    state.value = {
      ...state.value,
      active: false,
      remainingSeconds: 0,
    };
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
