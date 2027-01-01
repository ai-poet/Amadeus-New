import {
  ackMobileScreenLook,
  showDesktopPetBubble,
  type NsgoMobileLookAck,
  type NsgoMobileLookLastResult,
  type NsgoPendingLookFrame,
  type NsgoSensitiveAppEntry,
} from '@/app/platform/nsgo';
import { SCREEN_PLAY_UNTRUSTED_NOTICE } from '@/app/views/chat/stageScreenPlay';

export const VIDEO_WATCH_THRESHOLD_PRESETS = [
  { label: '5 / 15 / 30 分', value: [5, 15, 30] },
  { label: '3 / 10 / 20 分', value: [3, 10, 20] },
  { label: '10 / 30 / 60 分', value: [10, 30, 60] },
] as const;

export const MOBILE_LOOK_SESSION_PRESETS = [
  { label: '单次用完即停', keepSession: false, ttlSec: 0 },
  { label: '短时会话 · 3 分钟', keepSession: true, ttlSec: 180 },
] as const;

export function formatWatchDuration(totalSeconds?: number | null): string {
  const sec = Math.max(0, Math.floor(Number.isFinite(totalSeconds ?? 0) ? Number(totalSeconds) : 0));
  if (sec === 0) return '0 分钟';
  if (sec < 60) return `${sec} 秒`;
  const mins = Math.floor(sec / 60);
  if (mins < 60) return `${mins} 分钟`;
  const hours = Math.floor(mins / 60);
  const remMins = mins % 60;
  return remMins > 0 ? `${hours} 小时 ${remMins} 分钟` : `${hours} 小时`;
}

export function formatThresholdList(thresholds?: number[] | null): string {
  const list = Array.isArray(thresholds) && thresholds.length > 0 ? thresholds : [5, 15, 30];
  return list.join(', ');
}

export function parseVideoWatchThresholds(raw: string): number[] | null {
  const parts = raw
    .split(/[,，/\s]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  if (parts.length === 0 || parts.length > 8) return null;
  const nums: number[] = [];
  for (const p of parts) {
    if (!/^\d+$/.test(p)) return null;
    const n = Number.parseInt(p, 10);
    if (!Number.isFinite(n) || n < 1 || n > 240) return null;
    if (!nums.includes(n)) nums.push(n);
  }
  if (nums.length === 0) return null;
  nums.sort((a, b) => a - b);
  return nums;
}

export function thresholdsEqual(a?: number[] | null, b?: readonly number[] | null): boolean {
  if (!a || !b || a.length !== b.length) return false;
  return a.every((v, idx) => v === b[idx]);
}

const BLACKLIST_CATEGORY_LABELS: Record<string, string> = {
  payment_im: '即时通讯与支付',
  banking: '银行与证券金融',
  password_2fa: '密码管理器与双重验证',
  sms: '短信与验证码',
  system_settings: '系统设置与权限页',
};

export interface SensitiveBlacklistGroup {
  category: string;
  title: string;
  entries: NsgoSensitiveAppEntry[];
}

export function groupSensitiveBlacklist(
  entries?: NsgoSensitiveAppEntry[] | null,
): SensitiveBlacklistGroup[] {
  if (!Array.isArray(entries) || entries.length === 0) return [];
  const order = ['payment_im', 'banking', 'password_2fa', 'sms', 'system_settings'];
  const byCat = new Map<string, NsgoSensitiveAppEntry[]>();
  for (const e of entries) {
    const list = byCat.get(e.category) ?? [];
    list.push(e);
    byCat.set(e.category, list);
  }
  const groups: SensitiveBlacklistGroup[] = [];
  for (const cat of order) {
    const list = byCat.get(cat);
    if (list && list.length > 0) {
      groups.push({
        category: cat,
        title: BLACKLIST_CATEGORY_LABELS[cat] ?? cat,
        entries: list,
      });
      byCat.delete(cat);
    }
  }
  for (const [cat, list] of byCat.entries()) {
    groups.push({
      category: cat,
      title: BLACKLIST_CATEGORY_LABELS[cat] ?? cat,
      entries: list,
    });
  }
  return groups;
}

export interface MobileLookOutcomeView {
  tone: 'success' | 'amber' | 'danger' | 'neutral';
  label: string;
  detail: string;
}

export function describeMobileLookOutcome(
  res?: NsgoMobileLookLastResult | null,
): MobileLookOutcomeView {
  if (!res || !res.status) {
    return {
      tone: 'neutral',
      label: '暂无记录',
      detail: '点击「看看这条」或悬浮窗上的「看看」按钮，即可让红莉栖点评当前画面。',
    };
  }
  switch (res.status) {
    case 'ok':
      return {
        tone: 'success',
        label: res.mode === 'direct-go' ? '已点评（本机直连）' : '已点评',
        detail: res.commentary || '红莉栖已完成本条画面点评。',
      };
    case 'blocked_sensitive':
      return {
        tone: 'amber',
        label: '敏感页面已拦截',
        detail: res.message || '这个页面不方便看哦（已触发隐私黑名单，未截屏也未发送任何画面）',
      };
    case 'usage_permission_required':
      return {
        tone: 'amber',
        label: '需先授使用情况权限',
        detail: res.message || '请先授予「使用情况访问权限」，启用隐私黑名单保护后再使用「看看这条」',
      };
    case 'black_screen':
      return {
        tone: 'amber',
        label: '黑屏保护',
        detail: res.message || '当前画面受版权或隐私保护（FLAG_SECURE 黑屏），未发送给模型',
      };
    case 'cancelled':
      return {
        tone: 'neutral',
        label: '已取消授权',
        detail: res.message || '你取消了本次屏幕共享授权',
      };
    case 'denied':
      return {
        tone: 'danger',
        label: '权限被拒',
        detail: res.message || '未授予屏幕共享权限，请在系统弹窗中允许后重试',
      };
    case 'pending_foreground':
      return {
        tone: 'amber',
        label: '待回主窗完成',
        detail: res.message || '已抓到画面，当前云端会话需回到主界面完成模型点评',
      };
    case 'timeout':
      return {
        tone: 'amber',
        label: '请求超时',
        detail: res.message || '等待截屏或模型点评超时，请重试',
      };
    case 'disabled':
      return {
        tone: 'neutral',
        label: '未开启开关',
        detail: res.message || '请先开启「看看这条」按需单帧看屏开关',
      };
    default:
      return {
        tone: 'danger',
        label: '截屏失败',
        detail: res.message || '本次截屏点评未能完成，请稍后重试',
      };
  }
}

export interface MobileLookChatRunnerDeps {
  isCurrent?: () => boolean;
  claimSend?: (requestId: string) => Promise<boolean>;
  isLoggedIn: () => boolean;
  isConnected: () => boolean;
  ensureSession: () => Promise<void>;
  isSpeaking: () => boolean;
  isAwaitingReply: () => boolean;
  abort: () => void;
  sendImage: (dataUrl: string, prompt: string) => void;
  getLastAssistant: () => { id?: string; text?: string; pending?: boolean } | null | undefined;
  getEmotion: () => string;
  getError?: () => string;
  ack?: (ack: NsgoMobileLookAck) => Promise<unknown>;
  showPetBubble?: (text: string, opts?: { emotion?: string; durationMs?: number }) => Promise<unknown>;
  notify?: (text: string, kind: 'info' | 'success' | 'error', ms?: number) => void;
  replyTimeoutMs?: number;
  pollIntervalMs?: number;
}

export interface MobileLookFrameDeduper {
  tryAcquire: (requestId?: string | null) => boolean;
  markDone: (requestId?: string | null) => void;
  hasHandled: (requestId?: string | null) => boolean;
  clear: () => void;
}

/**
 * Deduplicates L1 `screen.lookFrame` replay and foreground `consumePendingLookFrame()`
 * by `requestId` so the same captured frame can never be sent twice or self-abort (C8).
 */
export function createMobileLookFrameDeduper(maxEntries = 64): MobileLookFrameDeduper {
  const inFlight = new Set<string>();
  const completed: string[] = [];
  const completedSet = new Set<string>();

  const norm = (id?: string | null) => (id || '').trim();

  return {
    tryAcquire(requestId?: string | null): boolean {
      const id = norm(requestId);
      if (!id) return true;
      if (inFlight.has(id) || completedSet.has(id)) return false;
      inFlight.add(id);
      return true;
    },
    markDone(requestId?: string | null): void {
      const id = norm(requestId);
      if (!id) return;
      inFlight.delete(id);
      if (!completedSet.has(id)) {
        completedSet.add(id);
        completed.push(id);
        while (completed.length > maxEntries) {
          const evicted = completed.shift();
          if (evicted) completedSet.delete(evicted);
        }
      }
    },
    hasHandled(requestId?: string | null): boolean {
      const id = norm(requestId);
      if (!id) return false;
      return inFlight.has(id) || completedSet.has(id);
    },
    clear(): void {
      inFlight.clear();
      completed.length = 0;
      completedSet.clear();
    },
  };
}

/**
 * Handles an L1 captured frame pushed from Go (`screen.lookFrame` or `consumePendingLookFrame`):
 *   1. Acknowledges receipt to Go immediately (`accepted`).
 *   2. Ensures chat session is connected (with one automatic reconnect retry).
 *   3. Enforces the E5 anti-prompt-injection notice before calling `chat.sendImage`.
 *   4. Waits for Kurisu's complete reply (`!latest.pending`) or chat error and forwards
 *      the final result back to the overlay bubble + Go status.
 */
export async function runMobileLookFrameInChat(
  frame: NsgoPendingLookFrame,
  deps: MobileLookChatRunnerDeps,
): Promise<{ ok: boolean; replyText?: string; error?: string }> {
  const reqId = (frame.requestId || '').trim();
  const ack = deps.ack ?? ackMobileScreenLook;
  const bubble = deps.showPetBubble ?? showDesktopPetBubble;
  const b64 = (frame.imageBase64 || '').trim();

  if (!b64) {
    const msg = '截屏图片数据为空';
    if (reqId) await ack({ requestId: reqId, status: 'error', message: msg }).catch(() => {});
    return { ok: false, error: msg };
  }
  if (!deps.isLoggedIn()) {
    const msg = '请先登录后再让红莉栖点评屏幕画面';
    if (reqId) await ack({ requestId: reqId, status: 'error', message: msg }).catch(() => {});
    deps.notify?.(msg, 'info', 4000);
    return { ok: false, error: msg };
  }

  const cancelled = { ok: false, error: '本次看屏已结束' };
  const current = () => deps.isLoggedIn() && (deps.isCurrent?.() ?? true);
  if (!reqId || !current()) return cancelled;
  try {
    await ack({ requestId: reqId, status: 'accepted' });
  } catch {
    return cancelled;
  }
  if (!current()) return cancelled;

  // Ensure session is connected with one retry for mobile background reconnects.
  if (!deps.isConnected()) {
    for (let attempt = 0; attempt < 2 && !deps.isConnected(); attempt += 1) {
      try {
        await deps.ensureSession();
      } catch {
        // retry once
      }
      if (!current()) return cancelled;
    }
  }
  if (!deps.isConnected()) {
    const msg = '对话连接尚未就绪，请检查网络或模型配置后重试';
    if (reqId) await ack({ requestId: reqId, status: 'error', message: msg }).catch(() => {});
    deps.notify?.(msg, 'error', 4200);
    return { ok: false, error: msg };
  }

  if (deps.claimSend && !await deps.claimSend(reqId).catch(() => false)) return cancelled;
  if (!current() || !deps.isConnected()) return cancelled;
  const mime = (frame.mime || 'image/jpeg').trim() || 'image/jpeg';
  const dataUrl = b64.startsWith('data:') ? b64 : `data:${mime};base64,${b64}`;
  const rawPrompt = (frame.prompt || '').trim();
  const safePrompt = rawPrompt.includes(SCREEN_PLAY_UNTRUSTED_NOTICE)
    ? rawPrompt
    : `${SCREEN_PLAY_UNTRUSTED_NOTICE}${rawPrompt || '（看看这条视频画面，用简短自然的口吻吐槽一句吧）'}`;

  const baselineId = deps.getLastAssistant()?.id ?? '';
  const baselineError = (deps.getError?.() || '').trim();
  if (deps.isSpeaking() || deps.isAwaitingReply()) {
    deps.abort();
  }
  deps.sendImage(dataUrl, safePrompt);

  const timeoutMs = Math.max(1_000, deps.replyTimeoutMs ?? 18_000);
  const pollMs = Math.max(50, deps.pollIntervalMs ?? 200);
  const startedAt = Date.now();
  const deadline = startedAt + timeoutMs;

  while (Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, pollMs));
    if (!current() || !deps.isConnected()) return cancelled;
    const latest = deps.getLastAssistant();
    const isNewAssistant = Boolean(latest?.id && latest.id !== baselineId);
    const text = (latest?.text || '').trim();
    const isPending = latest?.pending === true;

    // Wait until streaming finishes (!latest.pending) so multi-sentence cloud replies
    // are never truncated on the first sentence (C8).
    if (isNewAssistant && text && !isPending) {
      const emotion = deps.getEmotion() || 'happy';
      if (reqId) {
        await ack({ requestId: reqId, status: 'reply', text, emotion }).catch(() => {});
      }
      if (!current()) return cancelled;
      await bubble(text, { emotion, durationMs: 10_000 }).catch(() => {});
      return { ok: true, replyText: text };
    }

    const chatErr = (deps.getError?.() || '').trim();
    if (chatErr && chatErr !== baselineError && !isPending) {
      if (reqId) {
        await ack({ requestId: reqId, status: 'error', message: chatErr }).catch(() => {});
      }
      return { ok: false, error: chatErr };
    }

    if (!deps.isAwaitingReply() && !deps.isSpeaking() && !isPending && Date.now() - startedAt > 2_000) {
      break;
    }
  }

  // Fallback on deadline/early settle: prefer any fresh error, or finalize partial text if present.
  const finalErr = (deps.getError?.() || '').trim();
  if (finalErr && finalErr !== baselineError) {
    if (reqId) {
      await ack({ requestId: reqId, status: 'error', message: finalErr }).catch(() => {});
    }
    return { ok: false, error: finalErr };
  }
  const latestAfter = deps.getLastAssistant();
  const partialText = (latestAfter?.text || '').trim();
  if (latestAfter?.id && latestAfter.id !== baselineId && partialText) {
    const emotion = deps.getEmotion() || 'happy';
    if (reqId) {
      await ack({ requestId: reqId, status: 'reply', text: partialText, emotion }).catch(() => {});
    }
    if (!current()) return cancelled;
    await bubble(partialText, { emotion, durationMs: 10_000 }).catch(() => {});
    return { ok: true, replyText: partialText };
  }

  const timeoutMsg = '等待模型点评超时，可回到对话页查看回复';
  if (reqId) {
    await ack({ requestId: reqId, status: 'error', message: timeoutMsg }).catch(() => {});
  }
  return { ok: false, error: timeoutMsg };
}
