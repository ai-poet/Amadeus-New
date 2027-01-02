import type { ClientListen, ClientText, Emotion, ListenMode } from '@/app/services/websocket';
import type { MotionAction } from '@/app/stage';
import { getPrefs } from '@/app/platform/prefs';
import { buildHistoryContext, loadHistory } from '@/app/services/chat/localHistory';
import { modelContext } from '@/app/services/memory/modelContext';
import { beginRecallTurn } from '@/app/services/memory/recallSources';
import { getUserPersona, renderUserPersona } from '@/app/services/userPersona';
import { useAmAuthStore } from '@/app/stores/auth';

/**
 * 后端额度/订阅不足时的固定提示文案。
 * 服务端额度耗尽错误文案匹配。
 */
export const BILLING_QUOTA_EXHAUSTED_TEXT =
  '不好意思，我现在有点事情要忙，明天这个时候我们再聊，约好了哦！明天不见不散，拜拜！您可以开通订阅，购买积分或者等待明天继续。';

const QUOTA_ERROR_CODE_RE = /INSUFFICIENT_CREDITS|OUTSTANDING_DEBT|INSUFFICIENT_QUOTA|QUOTA_EXCEEDED/i;
const QUOTA_ERROR_DETAIL_RE = /INSUFFICIENT_CREDITS|OUTSTANDING_DEBT|积分不足|余额不足|欠费|欠额|额度|订阅/i;

/**
 * 识别后端额度/订阅不足时的固定播报文案（speakOmniBillingFailedPrompt）。
 * 规则保守收窄，避免误伤正常聊天中偶然提及积分或订阅的句子。
 */
export function isQuotaExhaustedPrompt(text: string | undefined): boolean {
  const normalized = text?.trim();
  if (!normalized) return false;
  if (normalized === BILLING_QUOTA_EXHAUSTED_TEXT) return true;
  return (
    (normalized.includes('开通订阅') && normalized.includes('购买积分')) ||
    (normalized.includes('明天这个时候我们再聊') && normalized.includes('开通订阅'))
  );
}

export function isQuotaErrorFrame(code?: string, message?: string, text?: string): boolean {
  if (code && QUOTA_ERROR_CODE_RE.test(code)) return true;
  const combined = `${message ?? ''} ${text ?? ''}`;
  return QUOTA_ERROR_DETAIL_RE.test(combined);
}

// ---------------------------------------------------------------- 独处模式

/**
 * 老版是长按立绘后每 5-9 秒随机播一句本地 ogg；这里每句都是真 LLM 调用
 * （花积分），所以节奏放缓到 45-90 秒、每次进入最多 10 句 —— 拟真让位给钱包。
 */
export const LONER_MIN_MS = 45_000;
export const LONER_SPAN_MS = 45_000;
export const LONER_MAX_LINES = 10;
export const LONER_PROMPT =
  '【系统提示】用户开启了独处陪伴模式：他没有说话，只是想让你在旁边。' +
  '请你随口说一句就好——此刻的想法、最近聊过的话题、或者一句无关紧要的牢骚，' +
  '一到两句，别提问，别等回应。';

// ---------------------------------------------------------------- 说话手势与闲置搭话

export const GESTURE_CHANCE = 0.16;
export const GESTURE_UNPOSED_CHANCE = 0.45;
export const GESTURE_COOLDOWN_MS = 12_000;
export const GESTURE_UNPOSED_COOLDOWN_MS = 6_000;
export const GESTURE_POOL: Partial<Record<Emotion, MotionAction[]>> = {
  happy: ['giggle', 'cheer'],
  laughing: ['giggle', 'cheer'],
  funny: ['giggle'],
  sad: ['droop', 'sob'],
  crying: ['sob'],
  thinking: ['think'],
  confused: ['think', 'shrug'],
  surprised: ['surprise'],
  angry: ['angry'],
  embarrassed: ['shy'],
  loving: ['shy', 'hug'],
  winking: ['wink'],
  cool: ['salute'],
  neutral: ['sayhi', 'shrug', 'stretch'],
  relaxed: ['stretch', 'sayhi'],
};

/** 空闲搭话阈值：设置页承诺的「超过 2 小时无互动」 */
export const IDLE_MS = 2 * 60 * 60 * 1000;
export const IDLE_PROMPT =
  '【系统提示】用户已经很久没有说话也没有操作了。\n\n' +
  '(用户可能在忙别的事，请用关心的语气简短问候一下，可以参考最近聊的话题和长期记忆，不要太打扰~)';

export const CAMERA_GREET_PROMPT =
  '（用户刚打开了摄像头，你现在能看到对方了。请自然地主动开口，简短一句打招呼或对看到的画面做出反应，不要提到系统提示或摄像头开关。）';

// ---------------------------------------------------------------- 自我审查（hermes 第三层）

export const REVIEW_TURNS = 10;
export const REVIEW_COOLDOWN_MS = 20 * 60 * 1000;
export const REVIEW_PROMPT =
  '【系统提示】请回顾刚才的对话：如果用户透露了值得长期记住的信息' +
  '（偏好、约定、对你的纠正），仅在用户明确要求且提供相应工具时才可记录。' +
  '只记用户本人透露的这类信息，不要把你自己的人设或你的回复原文写进去，也不要重复用户自己写的设定。' +
  '没有就什么都不用做。完成后只回复一个字：嗯。不要说别的。';

/**
 * 构建当前登录用户的身份提示（注入当轮 diary_context，不落历史）。
 * 后端 ClientMessage 没有独立 user_name 字段，只能借 diary_context 注入，
 * 因此文案显式声明这是「当前对话用户的称呼」而非日记条目。
 */
export function buildCurrentUserContext(): string {
  const auth = useAmAuthStore() as {
    token?: string;
    isLoggedIn?: boolean;
    displayName?: string;
    user?: { username?: string | null; nickname?: string | null } | null;
  };
  if (auth.isLoggedIn === false) return '';
  if (!auth.token && auth.isLoggedIn !== true) return '';
  const nickname = auth.user?.nickname?.trim() || '';
  const username = auth.user?.username?.trim() || '';
  const displayName = auth.displayName?.trim() || nickname || username;
  if (!displayName) return '';
  if (nickname && username && nickname !== username) {
    return `以下是当前与你对话的用户身份信息（并非日记条目）：当前用户的昵称是「${nickname}」，用户名是「${username}」，请优先使用昵称「${nickname}」称呼对方。`;
  }
  if (nickname) {
    return `以下是当前与你对话的用户身份信息（并非日记条目）：当前用户的昵称是「${nickname}」，请使用「${nickname}」称呼对方。`;
  }
  const name = username || displayName;
  return `以下是当前与你对话的用户身份信息（并非日记条目）：当前用户的用户名是「${name}」，请使用「${name}」称呼对方。`;
}

/**
 * 固定回复风格约束（注入当轮 diary_context，不落历史）。
 * 每次普通文本发送与重新生成均追加，保持自然口语、简短拟人的回应风格。
 */
const REPLY_STYLE_CONTEXT = {
  id: 'reply-style',
  title: '回复风格',
  content:
    '请像真实熟悉的人聊天一样自然口语、简短回应：先直接回应对方，一两句话即可；不要写长篇大论或说明书式清单，不要复述对方的话，不要客服腔，不要主动发散。',
} as const;

/**
 * 拼一帧文本消息：当前用户身份 + 本地记忆 + 近期对话 + 回复风格约束走 diary_context 注入当轮补充上下文，
 * 用户覆盖设定单独走顶层 `user_persona` 字段（与 listen:start 同契约，空串显式清空服务端缓存）。
 */
export function buildTextTurn(
  text: string,
  agentId: string,
  sessionId: string,
  sessionHandoff = '',
): ClientText {
  const now = Date.now();
  const context: Array<{ id: string; title: string; content: string; createdAt: number }> = [];
  const currentUser = buildCurrentUserContext();
  if (currentUser) {
    context.push({ id: 'current-user', title: '当前用户名', content: currentUser, createdAt: now });
  }
  beginRecallTurn();
  const memory = modelContext(text);
  if (memory) {
    context.push({ id: 'local-memory', title: '本地记忆', content: memory, createdAt: now });
  }
  if (sessionHandoff) {
    context.push({ id: 'session-history', title: '该会话最近的对话', content: sessionHandoff, createdAt: now });
  }
  const history = buildHistoryContext(loadHistory(useAmAuthStore().userId, agentId), {
    // 0/缺省 = 用默认预算；设置里填了数字就按它截
    ...(getPrefs().historyContextTokens > 0 ? { budgetTokens: getPrefs().historyContextTokens } : {}),
    excludeSessionId: sessionId || undefined,
  });
  if (history.text) {
    context.push({ id: 'recent-history', title: '近期对话', content: history.text, createdAt: now });
  }
  context.push({ ...REPLY_STYLE_CONTEXT, createdAt: now });
  return {
    type: 'text',
    text,
    user_persona: renderUserPersona(getUserPersona()),
    diary_context: context,
  };
}

/**
 * 构造 listen:start 控制帧，实时携带用户本地覆盖设定。
 * 服务端靠「字段存在且为空串」清空缓存并回落角色原设定、缺省保留旧值，因此无论设定是否为空均带上 user_persona。
 */
export function listenStartFrame(mode: ListenMode): ClientListen {
  return {
    type: 'listen',
    state: 'start',
    mode,
    user_persona: renderUserPersona(getUserPersona()),
  };
}
