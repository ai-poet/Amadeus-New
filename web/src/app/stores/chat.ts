import { endMusic, musicPlaying } from './companion';
import { contactEnabled, requestGreeting } from '@/app/platform/contacts';
import { clearQuotes, projectionSubject, quote } from '@/app/platform/quoteProjection';
import { requestLocalConfirmation } from '@/app/services/mcp/toolConfirm';
import {
  DEFAULT_AUDIO_PARAMS,
  wsManager,
  type ClientImage,
  type ClientText,
  type ConnectionState,
  type ConnectOptions,
  type Emotion,
  type ServerError,
  type ServerMessage,
} from '@/app/services/websocket';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { defineStore } from 'pinia';
import { agentApi } from '@/app/api';
import { AudioPlayer, AudioRecorder, NativeAudioRecorder } from '@/app/services/audio';
import { audioBus } from '@/app/services/audio/bus';
import {
  findMatchingTimelineEntry,
  mergeChatMessages,
  nextMonotonicTimestamp,
  parseHistoryTimestamp,
  sortMessagesChronologically,
  toChatMessageFromHistory,
} from '@/app/services/chat/chatHistory';
import { buildImagePayload } from '@/app/services/chat/imagePayload';
import { appendHistory, buildHistoryContext, clearHistory, dropLastAssistant } from '@/app/services/chat/localHistory';
import { planRegenerate } from '@/app/services/chat/regenerate';
import { farewell, onFarewellSilence } from '@/app/services/call/farewell';
import { innerOsBus } from '@/app/services/chat/innerOs';
import { planRetone, type RetonePlan, type RetoneTone } from '@/app/services/chat/retone';
import { beginRecallTurn, clearRecallSources, commitRecallForAssistant, maskSensitive } from '@/app/services/memory/recallSources';
import { isNullpo, shouldPlayEasterEggAudio, triggerChatEasterEgg, triggerNullpo } from '@/app/services/easterEgg';
import { toast } from '@/app/platform/feedback';
import { getCachedClientLocation, requestClientLocation } from '@/app/services/geo';
import { logSessionMessage, markUserPlaceholderReplaced, readRecentEntries } from '@/app/services/memory/sessionLog';
import { personify } from '@/app/services/personaText';
import { playSfx, stopSfx } from '@/app/services/audio/sfx';
import { stageBus } from '@/app/stage/bus';
import { isSingingEmotion } from '@/app/stage/singingFx';
import { unwrapPaged } from '@/app/platform/http';
import { contactPolicy, getPrefs, isInDndPeriod } from '@/app/platform/prefs';
import { getStorage, removeStorage, setStorage, setStorageJson } from '@/app/platform/storage';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';
import {
  BILLING_QUOTA_EXHAUSTED_TEXT,
  buildTextTurn,
  CAMERA_GREET_PROMPT,
  GESTURE_CHANCE,
  GESTURE_COOLDOWN_MS,
  GESTURE_POOL,
  GESTURE_UNPOSED_CHANCE,
  GESTURE_UNPOSED_COOLDOWN_MS,
  IDLE_MS,
  isQuotaErrorFrame,
  isQuotaExhaustedPrompt,
  listenStartFrame,
  LONER_MAX_LINES,
  LONER_MIN_MS,
  LONER_PROMPT,
  LONER_SPAN_MS,
  REVIEW_COOLDOWN_MS,
  REVIEW_PROMPT,
  REVIEW_TURNS,
} from './chatPrompts';
import {
  chatClearedKey,
  chatStorageKey,
  CLOUD_SYNC_SESSIONS,
  LAST_SESSION_KEY,
  loadPersistedChatMessages,
  MAX_MESSAGES,
  persistChatMessages,
  restoreSessionId,
  type ChatMessage,
  type SendOptions,
} from './chatStorage';

export { BILLING_QUOTA_EXHAUSTED_TEXT, isQuotaExhaustedPrompt, listenStartFrame, type ChatMessage };

/**
 * 会话状态。
 *
 * 有两条实测得到的服务端行为决定了这里的写法：
 *
 *  1. client_type=app 时服务端**不回显 STT** —— 用户气泡必须本地渲染，
 *     发出去的那一刻就上屏，不能等服务端回声。
 *  2. AI 气泡靠 tts:sentence_start 的 text 逐句拼。普通轮用 tts:start
 *     开空气泡，纯文字轮由首句直接开气泡。
 */

// 单例放模块作用域：Pinia state 里塞这些带 WASM/AudioContext 的对象会被
// 响应式代理包一层，导致 WebAudio 节点行为异常
let player: AudioPlayer | null = null;
let recorder: AudioRecorder | NativeAudioRecorder | null = null;
let captureMode: 'manual' | 'realtime' | null = null;
let captureVersion = 0;
let releasing: Promise<void> | null = null;
let detach: Array<() => void> = [];
let idleTimer: ReturnType<typeof setTimeout> | null = null;
/** ensureSession 的 in-flight 去重：多屏同时挂载只该起一次会话 */
let sessionInFlight: { target?: string; promise: Promise<void> } | null = null;
/** 云端历史同步序号与 in-flight 去重：避免切角色/切会话或重开页面时的旧响应覆盖新状态 */
let cloudSyncSeq = 0;
let cloudSyncInFlight: {
  agentId: string;
  sessionId: string;
  gap: boolean;
  current: () => boolean;
  promise: Promise<void>;
} | null = null;
let localLogSyncInFlight: { agentId: string; promise: Promise<void> } | null = null;
/** 本次运行中显式新建的空会话号：在有新消息前不从云端旧会话反灌覆盖 */
let explicitEmptySessionId = '';
/** 显式断开（如登出）后，未完成的设备准备或切换回滚不能重新连上旧账号。 */
let disconnectVersion = 0;
/** 实时通话异步建连/开麦代际：挂断或离屏时使在途流程立即作废，避免迟到开麦 */
let realtimeCallToken = 0;
let realtimeStarting = false;
let discardReplyAudio = false;
let lastRealtimeActivityAt = 0;
let lastMicLevel = 0;
/** 服务端 chat.max_idle_duration 默认 30s 静默回收 ChatSession（不断 WS）；超过 25s 静默后再次发声时补发幂等 listen:start 自愈 */
const REALTIME_IDLE_REVIVE_MS = 25_000;
const REALTIME_SPEECH_LEVEL = 0.03;

/**
 * 切换会话后的第一轮要补上的「该会话」历史。
 *
 * 打开历史会话时界面直接显示旧消息，但服务端新连接未必持有这段内容；
 * 在用户切换后说的第一句把这段补上就够了，之后靠连接自身的上下文。
 * 另一种历史（别的会话）走每轮的 token 预算注入，二者互补。
 */
let pendingSessionContext = '';

/** 发起连接时还没有服务端会话号，切换面板要等到 hello 确认后才能提示成功。 */
function waitForSession(): Promise<void> {
  if (wsManager.currentState === 'connected') return Promise.resolve();
  if (wsManager.currentState === 'closed' || wsManager.currentState === 'failed') {
    return Promise.reject(new Error('会话连接失败，请重试'));
  }
  return new Promise((resolve, reject) => {
    const offReady = wsManager.on('ready', () => {
      cleanup();
      resolve();
    });
    const offState = wsManager.on('state', (state) => {
      if (state !== 'failed' && state !== 'closed') return;
      cleanup();
      reject(new Error('会话连接失败，请重试'));
    });
    // 连接打开却收不到 hello 时还没有心跳，不能一直锁住面板。
    const timeout = setTimeout(() => {
      cleanup();
      reject(new Error('会话连接超时，请检查网络后重试'));
    }, 15_000);
    function cleanup() {
      offReady();
      offState();
      clearTimeout(timeout);
    }
  });
}

/** reviewing 的保险丝：服务端这轮出错不回 tts:stop 时靠它解除静默 */
let reviewTimer: ReturnType<typeof setTimeout> | null = null;
/** 播放彻底静默后延迟发起自审，避免在引导语→媒体流/工具音频间隙发静默文本打断后端播放 */
const REVIEW_IDLE_DELAY_MS = 2_500;
let reviewDelayTimer: ReturnType<typeof setTimeout> | null = null;
/** 打断后的静默窗定时器，见 ABORT_GUARD_MS */
let abortTimer: ReturnType<typeof setTimeout> | null = null;
/** tts:stop 只表示服务端发完了。给末帧解码和播放器的 ended 防抖留出余量。 */
const PLAYBACK_GRACE_MS = 500;
/** 纯文字轮若只有逐句帧、没有 stop，给后续句子留出拼接时间。 */
const TEXT_ONLY_IDLE_MS = 2_000;
const MAX_PLAYBACK_WAIT_MS = 60_000;
/** tts:stop 后连续到达超过该帧数，视为新的无 start 音频流（如媒体播放），解除上轮收口态 */
const LATE_TAIL_FRAME_LIMIT = 2;
let playbackTimer: ReturnType<typeof setTimeout> | null = null;
/** 只追踪 stop 后迟到的帧；用对象身份隔离上一轮尚未完成的 push。 */
let stoppedTts: { pendingFrames: number; receivedFrames: number; restoreEmotion: Emotion | null } | null = null;

function cancelScheduledReview(): void {
  if (reviewDelayTimer !== null) clearTimeout(reviewDelayTimer);
  reviewDelayTimer = null;
}

function clearPlaybackTimer(): void {
  if (playbackTimer !== null) clearTimeout(playbackTimer);
  playbackTimer = null;
}

function resetPlaybackFallback(): void {
  clearPlaybackTimer();
  stoppedTts = null;
}

/** 同一轮内防止服务端重复下发相同 sentence_start（对齐 AgentTestChat.handleTts） */
let lastTtsSentence = '';
let lastTtsSentenceCompleted = false;
/** text-only 等待纯文字回复；discard 只屏蔽额度提示或收尾后的残余音频。 */
let suppressAudioForTurn: false | 'text-only' | 'discard' = false;
/** 非 nullpo 聊天彩蛋刚播了本地原声，服务端 TTS <2s 到达时立即 stopSfx() 防双声叠音（C13）。 */
let activeEasterEggSfx = false;

function resetTtsDedup(): void {
  lastTtsSentence = '';
  lastTtsSentenceCompleted = false;
}

/** 语音输入落库的延迟判定（等服务端可能的 STT 回显） */
let voiceLogTimer: ReturnType<typeof setTimeout> | null = null;

/** 同毫秒发两条消息 id 会撞车，补一个进程内自增序号 */
let msgSeq = 0;
const nextId = (prefix: string): string => `${prefix}-${Date.now()}-${++msgSeq}`;

/** reviewing 的最长静默时间，超时自动解除（见 P1：卡死会让 App 变哑巴） */
const REVIEW_TIMEOUT_MS = 30_000;

/**
 * 打断后的静默窗。
 *
 * `abort` 只是把消息发出去，服务端要过一会儿才真的停 —— 这期间还会继续
 * 涌来音频帧和 tts:sentence_start。不挡住的话：残余音频帧把 speaking 一次次
 * 顶回 true，输入区在「发送 / 停止」之间来回跳；残余句子撞上已经收尾的气泡，
 * 又开一个新的，看着就是刚才吐出来的字凭空没了。
 *
 * 服务端的 tts:stop 一到就提前解除，这个时长只是它不回时的兜底。
 */
const ABORT_GUARD_MS = 2_500;

/** 等回复的最长时间：服务端这轮彻底没响应时，指示气泡不能永远闪下去 */
const AWAIT_REPLY_TIMEOUT_MS = 30_000;
/** awaitingReply 的保险丝定时器 */
let awaitTimer: ReturnType<typeof setTimeout> | null = null;
/**
 * 进入「思考中」之前她是什么表情。
 *
 * 等回复期间切到 thinking（立绘是 sided_thinking + 手托下巴），
 * 但服务端这轮若一个 emotion 都没下发，回复到了她还托着下巴就很怪 ——
 * 那种情况下还原回原来的表情。
 */
let emotionBeforeThinking: Emotion | null = null;
let lonerTimer: ReturnType<typeof setTimeout> | null = null;
let lonerLines = 0;
let lastGestureAt = 0;
let replayMessageId = '';
let replaying = false;
let previousTone: { key: string; tone: RetoneTone } | null = null;
let retoneClearTimer: ReturnType<typeof setTimeout> | null = null;
const RETONE_DISPLAY_MS = 4_500;

export interface ActiveRetoneView {
  key: string;
  tone: RetoneTone;
  label: string;
  prefix: string;
  emotion: Emotion;
  fallbackVisual: boolean;
  restoreEmotion: Emotion;
  at: number;
}

/** 取走切换交接：只给切换后的第一轮，读过即清 */
function takeSessionContext(): string {
  const text = pendingSessionContext;
  pendingSessionContext = '';
  return text;
}

export const useAmChatStore = defineStore('am-chat', {
  state: () => ({
    connection: 'idle' as ConnectionState,
    sessionId: '',
    /** 清空后仍可续聊，但在有新消息前，重连不能把旧会话写回刷新恢复点。 */
    clearedSessionId: '',
    agentId: '',
    /** 当前运行时已完成云端历史同步的角色 ID */
    historySyncedAgentId: '',
    messages: [] as ChatMessage[],
    /** 自审计数（进 state 而不是模块变量：登出/断开要跟着复位） */
    userTurnsSinceReview: 0,
    lastReviewAt: 0,
    /** 她正在说话 */
    speaking: false,
    /** 等她回复中：消息已发出、还没有任何可见反馈（首句文本/语音） */
    awaitingReply: false,
    /** 正在录音 */
    recording: false,
    /** 0~1，录音时是麦克风电平，播放时是 TTS 包络（驱动立绘口型） */
    level: 0,
    emotion: 'neutral' as Emotion,
    /** 同值情绪重发计数（如 sing 重申）：通知组件即使 emotion 值相同也重新 apply */
    emotionSeq: 0,
    error: '',
    /** 上游鉴权失败（401）后暂停自动建连，直到 Provider 变化或新建连接 */
    authBlocked: false,
    /** 静默自我审查进行中：她的这轮回复不上屏、不出声 */
    reviewing: false,
    /** 刚被打断：服务端还没停下，这段时间的残余帧与句子一律丢弃 */
    aborted: false,
    /** 独处模式：她隔一阵自己说一句（长按立绘进出） */
    loner: false,
    /** 通话静音：采集继续但送出去的是静音帧 */
    muted: false,
    /** 是否处于全屏实时通话（#/voice）：持续开麦 + 服务端 VAD 判轮 */
    realtimeCall: false,
    voiceInterrupted: false,
    capturePending: false,
    recoveredDraft: '',
    /** 当前实时通话是否已因打开摄像头触发过主动打招呼 */
    cameraGreeted: false,
    /** 本地换语气重说的瞬时演出态（纯内存、不落盘、绝不修改 messages） */
    activeRetone: null as ActiveRetoneView | null,
  }),

  getters: {
    isConnected: (s) => s.connection === 'connected',
    canSend: (s) => s.connection === 'connected' && !s.recording,
    lastAssistant: (s) => {
      let emptySettled: ChatMessage | null = null;
      for (let i = s.messages.length - 1; i >= 0; i -= 1) {
        const m = s.messages[i];
        if (m.role !== 'assistant') continue;
        if (m.text.trim()) return m;
        // pending 且正文为空的占位气泡不算最新回复；仅在全场没有任何有正文回复时才回落已收口空气泡
        if (!m.pending && !emptySettled) emptySettled = m;
      }
      return emptySettled;
    },
    hasVisibleAssistant: (s) =>
      s.messages.some((m) => m.role === 'assistant' && Boolean(m.text.trim())),
    /** hello 之前 agentId 还是空串，本机历史要按「最终生效的角色」分桶 */
    chatAgentId(): string {
      return this.agentId || useAmDeviceStore().activeAgentId || '';
    },
  },

  actions: {
    resolveAgentId(): string {
      return (this.agentId || useAmDeviceStore().activeAgentId || '').trim();
    },

    /** 单调递增时间戳：防止客户端时钟落后于服务端或同毫秒连发导致旧消息压过新回复 */
    nextTimestamp(): number {
      const id = this.resolveAgentId();
      const clearedAt = id ? Number(getStorage(chatClearedKey(id)) ?? 0) : 0;
      return nextMonotonicTimestamp(this.messages, Date.now(), clearedAt);
    },

    /** 从本地键值缓存同步恢复指定角色的最近消息（跨角色与跨账号不串味） */
    load(agentId: string): boolean {
      const id = agentId.trim();
      if (!id) return false;
      const switchingAgent = Boolean(this.agentId && this.agentId !== id);
      if (switchingAgent) {
        this.clearLocalPresentation();
        cloudSyncSeq += 1;
        this.historySyncedAgentId = '';
        explicitEmptySessionId = '';
      }
      this.agentId = id;
      const savedSessionId = restoreSessionId(id);
      if (!this.sessionId && savedSessionId && savedSessionId !== this.clearedSessionId) {
        this.sessionId = savedSessionId;
      }

      const restored = loadPersistedChatMessages(id, savedSessionId, nextId);

      if (!restored.length) {
        if (switchingAgent) this.messages = [];
        return false;
      }
      if (switchingAgent) {
        this.messages = sortMessagesChronologically(restored).slice(-MAX_MESSAGES);
      } else {
        this.messages = mergeChatMessages(this.messages, restored).slice(-MAX_MESSAGES);
      }
      return true;
    },

    /** 确保当前角色已从本地缓存水合（已在内存中则零开销跳过） */
    hydrate(agentId?: string): boolean {
      const id = (agentId ?? this.resolveAgentId()).trim();
      if (!id) return false;
      if (this.agentId === id && this.messages.length > 0) return true;
      return this.load(id);
    },

    /** 将有正文的消息持久化到键值缓存（Preferences / localStorage），中途关页不丢最新句 */
    persist() {
      const id = this.resolveAgentId();
      if (!id) return;
      persistChatMessages(id, this.sessionId, this.messages);
    },

    /** 合并外部历史（本机 sessionLog 或云端历史），跨角色隔离并尊重本地清空时间点 */
    mergeHistory(history: ChatMessage[], targetAgentId?: string) {
      const id = (targetAgentId ?? this.resolveAgentId()).trim();
      if (id) {
        if (this.agentId && this.agentId !== id) return;
        if (!this.agentId) this.agentId = id;
      }
      if (!history.length) return;
      const clearedAt = id ? Number(getStorage(chatClearedKey(id)) ?? 0) : 0;
      const filtered = clearedAt > 0 ? history.filter((m) => m.at > clearedAt) : history;
      if (!filtered.length) return;
      this.messages = mergeChatMessages(this.messages, filtered).slice(-MAX_MESSAGES);
      this.persist();
    },

    /** 本地键值缓存为空时，用本机 sessionLog 兜底恢复最近对话（离线同样可用） */
    async hydrateLocalSessionLog(targetAgentId?: string): Promise<void> {
      const id = (targetAgentId ?? this.resolveAgentId()).trim();
      if (localLogSyncInFlight && localLogSyncInFlight.agentId === id) {
        return localLogSyncInFlight.promise;
      }
      if (typeof readRecentEntries !== 'function') return;
      const task = (async () => {
        const lastLogoutAt = Number(getStorage('lastLogoutAt') ?? 0);
        const targetSessionId = (this.sessionId || (id ? restoreSessionId(id) : '')).trim();
        let recent = targetSessionId
          ? await readRecentEntries(60, undefined, targetSessionId).catch(() => [])
          : [];
        if (!recent.length) {
          recent = await readRecentEntries(60).catch(() => []);
        }
        if (!recent.length) return;
        if (id && this.agentId && this.agentId !== id) return;
        const mapped: ChatMessage[] = [];
        for (let i = 0; i < recent.length; i += 1) {
          const entry = recent[i];
          if (!entry.text?.trim()) continue;
          // 登出前的旧账号本机日志不回灌给新登录账号
          if (lastLogoutAt > 0 && entry.at <= lastLogoutAt) continue;
          mapped.push({
            id: `log-${entry.role}-${entry.at}-${i}`,
            role: entry.role,
            text: entry.text,
            at: parseHistoryTimestamp(entry.at, 0),
            ...(entry.sessionId ? { sessionId: entry.sessionId } : {}),
            pending: false,
            hydrated: true,
          });
        }
        if (mapped.length) {
          this.mergeHistory(mapped, id || undefined);
        }
      })().finally(() => {
        if (localLogSyncInFlight?.promise === task) localLogSyncInFlight = null;
      });
      localLogSyncInFlight = { agentId: id, promise: task };
      return task;
    },

    /**
     * 补拉云端历史并合并到本地 store/缓存：
     * 1. 先同步恢复键值缓存，必要时用本机 sessionLog 兜底；
     * 2. 若当前已有明确会话号，优先只拉该会话历史，避免把其他会话混进当前会话；
     * 3. 若当前会话无云端记录且本机无可见回复（如换浏览器冷启动），回落拉取近期非空会话；
     * 4. 与 WS 握手并行执行，不阻塞底部字幕条显示最新 AI 回复。
     */
    async syncCloudHistory(targetAgentId?: string, opts?: { force?: boolean }): Promise<void> {
      const account = historyAccount();
      if (!account) return;

      const device = useAmDeviceStore();
      let id = (targetAgentId ?? this.agentId ?? device.activeAgentId).trim();
      if (!id) {
        if (typeof device.ensureAgent !== 'function') {
          if (!this.hasVisibleAssistant) await this.hydrateLocalSessionLog();
          return;
        }
        try {
          id = await device.ensureAgent();
        } catch {
          if (!this.hasVisibleAssistant) await this.hydrateLocalSessionLog();
          return;
        }
      }
      if (!id || account !== historyAccount()) return;

      this.hydrate(id);
      if (!opts?.force && explicitEmptySessionId && explicitEmptySessionId === this.sessionId) {
        this.historySyncedAgentId = id;
        return;
      }
      if (!opts?.force && this.historySyncedAgentId === id && this.hasVisibleAssistant) {
        return;
      }
      return pullCloudHistory(this, id, false);
    },

    /**
     * 会话生命周期属于 App 级，不属于某一屏。
     *
     * 曾经只有舞台屏 connect 且卸载即 disconnect —— 结果切到实时通话/
     * 视觉/沉浸屏时 WS 已断（全是死屏），切个 Tab 回来就是全新 session。
     * 页面挂载不指定目标，沿用现有连接。显式切换必须带着新目标重新握手。
     */
    async ensureSession(sessionId?: string, fromAppointment = false): Promise<void> {
      const version = disconnectVersion;
      if (this.authBlocked && sessionId !== '') return;
      if (sessionId === '') this.authBlocked = false;
      if (sessionInFlight) {
        const { target, promise } = sessionInFlight;
        if (sessionId === undefined || target === sessionId) return promise;
        // 旧目标准备失败也不能阻止新请求；等 finally 释放后再按新目标建连。
        await promise.catch(() => {});
        if (version !== disconnectVersion) return;
        // 旧任务可能刚刚才发起连接，不能让它的 hello 在下一次设备准备期间改写会话号。
        if (!sessionInFlight) wsManager.disconnect();
        return this.ensureSession(sessionId, fromAppointment);
      }
      const device = useAmDeviceStore();
      if (sessionId === undefined && device.activeAgentId) {
        this.hydrate(device.activeAgentId);
      }
      const active = ['connecting', 'handshaking', 'reconnecting', 'connected'].includes(this.connection);
      if (sessionId === undefined && active) return;
      if (sessionId === '') removeStorage(LAST_SESSION_KEY);
      const promise = (async () => {
        // 老版的加载态就是拨号音：不显示 spinner，音响着 = 在连接。
        // 音量放低当氛围，接通（connected 回调里）或失败即停
        if (!fromAppointment) playSfx('call-tone.ogg', { loop: true, volume: 0.35, dialing: true });
        try {
          const auth = useAmAuthStore();
          await device.loadAgents();
          if (version !== disconnectVersion) return;
          const agentId = device.activeAgentId;
          if (!agentId) throw new Error('当前账号下没有可用角色');
          if (sessionId === undefined) this.hydrate(agentId);
          // 无参挂载优先续接内存或上次保存的会话；显式空串只能新建。
          this.sessionId = sessionId ?? (this.sessionId || restoreSessionId(agentId));
          const d = await device.ensureChatDevice(agentId);
          if (version !== disconnectVersion) return;
          const mac = device.activeMac;
          if (!mac) throw new Error(`设备 ${d.id} 没有合法 MAC，无法建立会话`);
          const cachedLocation = fromAppointment ? undefined : getCachedClientLocation();
          await this.connect({
            deviceId: mac,
            clientId: device.clientId(),
            agentId,
            sessionId: this.sessionId,
            token: auth.token,
            listenMode: this.realtimeCall ? 'realtime' : 'manual',
            ...(cachedLocation ? { location: cachedLocation } : {}),
          });
          // 不阻塞建连：后台预热定位缓存，尚未发 hello 或下次重连/换会话时自动带上
          if (!fromAppointment) void requestClientLocation().then((loc) => {
            if (version === disconnectVersion && loc) wsManager.updateLocation(loc);
          });
        } catch (e) {
          if (version === disconnectVersion) stopSfx('dialing');
          throw e;
        }
      })().finally(() => {
        if (version === disconnectVersion) sessionInFlight = null;
      });
      sessionInFlight = { target: sessionId, promise };
      return promise;
    },

    /** 历史会话号用于本机归档，不随服务端的物理连接变化。 */
    async openSession(sessionId: string, messages: ChatMessage[]): Promise<void> {
      await this.replaceSession(sessionId, messages);
    },

    /** 新会话由服务端分配会话号，不能复用上一次握手的目标。 */
    async newSession(): Promise<void> {
      await this.replaceSession('', []);
    },

    async returnToAppointment(sessionId: string) {
      if (!sessionId || sessionId === this.sessionId || sessionId === this.clearedSessionId ||
          this.recording || this.realtimeCall || this.awaitingReply || this.authBlocked) return;
      const id = this.resolveAgentId();
      if (!id || id !== useAmDeviceStore().activeAgentId) return;
      const messages = loadPersistedChatMessages(id, sessionId, nextId).filter(m => m.sessionId === sessionId);
      await this.replaceSession(sessionId, messages, true);
    },

    async replaceSession(sessionId: string, messages: ChatMessage[], fromAppointment = false): Promise<void> {
      const version = disconnectVersion;
      const previous = {
        messages: this.messages,
        sessionId: this.sessionId,
        turns: this.userTurnsSinceReview,
        context: pendingSessionContext,
      };
      this.stopIdleTimer();
      this.stopLoner();
      if (this.realtimeCall || captureMode) {
        await this.stopRealtimeCall({ abort: false });
      }
      this.setReviewing(false);
      this.setAborted(false);
      this.setAwaitingReply(false);
      suppressAudioForTurn = false;
      resetTtsDedup();
      cloudSyncSeq += 1;
      this.stopPlayback();
      wsManager.disconnect();
      this.clearLocalPresentation();
      this.messages = messages;
      this.recoveredDraft = '';
      this.sessionId = sessionId;
      this.error = '';
      this.emotion = 'neutral';
      if (!sessionId) this.userTurnsSinceReview = 0;
      // 切换会话补一次上下文：服务端新连接未必续接了旧消息。
      pendingSessionContext = sessionId
        ? buildHistoryContext(
            messages.map((m) => ({ role: m.role, text: m.text, at: m.at })),
            { budgetTokens: 1200 },
          ).text
        : '';
      try {
        await this.ensureSession(sessionId, fromAppointment);
        if (version !== disconnectVersion) throw new Error('会话已断开');
        await waitForSession();
        if (!this.sessionId) throw new Error('服务端未分配会话号，请重试');
        const id = this.resolveAgentId();
        explicitEmptySessionId = sessionId ? '' : this.sessionId;
        if (id) this.historySyncedAgentId = id;
        this.persist();
      } catch (error) {
        if (version !== disconnectVersion) throw error;
        wsManager.disconnect();
        stopSfx('dialing');
        this.messages = previous.messages;
        this.sessionId = previous.sessionId;
        this.userTurnsSinceReview = previous.turns;
        pendingSessionContext = previous.context;
        if (!sessionId && previous.sessionId && previous.sessionId !== this.clearedSessionId) {
          // 新建前已清除持久化记录；打开历史则要等 ready 才会写入目标。
          setStorageJson(LAST_SESSION_KEY, { agentId: useAmDeviceStore().activeAgentId, sessionId: previous.sessionId });
        }
        // 后台尝试恢复原连接，不让重试延迟或吞掉切换错误提示。
        void this.ensureSession().catch(() => {});
        throw error;
      }
    },

    async connect(opts: ConnectOptions) {
      this.teardownListeners();
      this.ensurePlayer();
      const account = historyAccount();
      const agentId = opts.agentId || this.resolveAgentId();

      detach = [
        wsManager.on('state', (s) => {
          this.connection = s;
          if (s === 'failed' || s === 'reconnecting') stopSfx('dialing');
          if (s !== 'connected') {
            if (cloudSyncInFlight?.gap) {
              cloudSyncSeq += 1;
              cloudSyncInFlight = null;
            }
            discardReplyAudio = false;
            this.finishAssistant();
            suppressAudioForTurn = false;
            if (this.speaking || stoppedTts) this.stopPlayback();
            else this.finishSinging();
            // 掉线时解除静默：断线期间到达不了的 tts:stop 不能把她永远闭嘴
            this.setReviewing(false);
            // 断线后旧连接的打断残余帧不可能再到达，解除 2.5s 静默窗避免误吞新连接首帧（如 llm/greeting）
            this.setAborted(false);
            // 断线也等不到回复了，别让指示气泡一直闪
            this.setAwaitingReply(false);
            // No capture on a dead socket, even during automatic retries.
            // Reconnect text only. Resuming capture requires another user action.
            if (captureMode === 'manual') {
              void this.cancelRecording();
            } else if (captureMode === 'realtime' || (realtimeStarting && (s === 'failed' || s === 'reconnecting'))) {
              void this.interruptVoice();
            }
          }
          // 恢复在线后旧的错误条不该继续挂着
          if (s === 'connected') {
            this.error = '';
            this.authBlocked = false;
            this.resetIdleTimer();
            // 拨号音的使命到「接通」为止
            stopSfx('dialing');
          }
        }),
        wsManager.on('ready', (info) => {
          // hello 确认的是连接。只有首次新建才用物理会话号作为本机时间线的身份。
          this.sessionId ||= info.sessionId;
          if (info.agentId) {
            if (info.agentId !== this.agentId) {
              this.hydrate(info.agentId);
            } else {
              this.agentId = info.agentId;
            }
          }
          if (this.sessionId && this.sessionId !== this.clearedSessionId) {
            setStorageJson(LAST_SESSION_KEY, { agentId: opts.agentId, sessionId: this.sessionId });
          }
          // 下行格式由服务端决定：16k/60ms 或 24k/20ms，解码器照它初始化
          void player?.configure(info.audioParams.sample_rate, info.audioParams.channels);
        }),
        wsManager.on('audio', async (frame) => {
          // 审查回复、打断后的残余、纯文字轮与额度提示的音频帧直接丢弃。
          // 必须挡住 —— 否则下面那句 speaking = true 会把状态一次次顶回去
          if (discardReplyAudio || this.reviewing || this.aborted || suppressAudioForTurn) return;
          // 未携带 start 的新音频也优先于本机重播。
          if (replaying) this.stopPlayback();
          if (activeEasterEggSfx) {
            activeEasterEggSfx = false;
            stopSfx('egg');
          }
          cancelScheduledReview();
          // 口型闸门不能只信 tts:start：它漏发/晚于首批音频帧时，
          // 音频照播、level 却被 speaking=false 拦死，嘴永远不动。
          // 音频帧到达 = 她在说，结束交给 onPlaybackEnd 关
          clearPlaybackTimer();
          this.speaking = true;
          let stopped = stoppedTts;
          if (stopped) {
            stopped.receivedFrames += 1;
            if (stopped.receivedFrames > LATE_TAIL_FRAME_LIMIT) {
              // 持续涌入的音频帧代表新的无 start 流（如媒体播放），不能继续按上轮 stop 兜底停播；
              // 若 stop 前是唱歌态，在新的媒体流真正续上时恢复 sing（不能在建流前误清）
              if (stopped.restoreEmotion && this.emotion === 'neutral') this.emotion = stopped.restoreEmotion;
              resetPlaybackFallback();
              stopped = null;
            } else {
              stopped.pendingFrames += 1;
            }
          }
          try {
            await player?.push(frame);
          } catch {
            // 单帧失败也要收尾，不能指望它触发 ended。
          }
          if (stopped && stopped === stoppedTts) {
            stopped.pendingFrames -= 1;
            if (stopped.pendingFrames === 0 && !stopped.restoreEmotion) this.armPlaybackFallback();
          }
        }),
        wsManager.on('gap', ({ sessionId }) => {
          const id = this.resolveAgentId();
          if (!account || account !== historyAccount() || !this.isConnected || this.authBlocked ||
              !id || id !== agentId || !sessionId || sessionId !== this.sessionId ||
              sessionId === this.clearedSessionId || sessionId.startsWith('legacy-')) return;
          void pullCloudHistory(this, id, true).catch(() => {});
        }),
        wsManager.on('message', (m) => this.onServerMessage(m)),
        // 用户看到的是她的口吻，console 保留技术原文（personaText 的约定）
        wsManager.on('error', (e) => {
          if (/HTTP 401|鉴权失败/.test(e.message)) {
            this.error = 'API Key 未通过鉴权（401），请到「连接与模型」检查或更换密钥';
            return;
          }
          this.error = personify(e.message);
        }),
      ];

      wsManager.connect(opts);
    },

    ensurePlayer(): AudioPlayer {
      if (!player) {
        player = new AudioPlayer({
          onLevel: (v) => {
            // 播放中才让它驱动口型，避免录音电平和 TTS 包络打架
            if (this.speaking && v > 0 && isSingingEmotion(this.emotion)) musicPlaying();
            if (this.speaking) this.level = v;
          },
          onPlaybackEnd: () => {
            if (replaying) {
              replaying = false;
              clearPlaybackTimer();
              this.speaking = false;
              this.level = 0;
              return;
            }
            endMusic();
            const hadStoppedTts = stoppedTts !== null;
            // 句间短暂断流也可能排空播放器；等服务端确认结束再退唱歌态。
            if (hadStoppedTts) this.finishSinging();
            resetPlaybackFallback();
            this.speaking = false;
            this.level = 0;
            // 说都说完了，肯定不在「等回复」——纯语音无文本的回复也能收掉指示
            this.setAwaitingReply(false);
            if (hadStoppedTts) this.scheduleReview();
          },
        });
        // 让 self.audio_speaker.set_volume 能真的改到播放音量
        audioBus.bindVolume(() => audioBus.volume, (v) => player?.setVolume(v));
        player.setVolume(audioBus.volume);
      }
      return player;
    },

    onServerMessage(m: ServerMessage) {
      switch (m.type) {
        case 'tts': {
          const tts = m as { state: string; text?: string; emotion?: Emotion; interrupted?: boolean };
          // A VAD interruption can arrive without a local abort. Never send
          // an abort back: the upstream is already receiving the new turn.
          if (tts.state === 'stop' && tts.interrupted) {
            if (!discardReplyAudio) this.interruptReply();
            return;
          }
          if (farewell.ready.value && (tts.state === 'start' || tts.state === 'sentence_start')) farewell.cancel();
          if (tts.state === 'start') discardReplyAudio = false;
          if (discardReplyAudio && tts.state === 'sentence_start' && suppressAudioForTurn !== 'text-only') return;
          lastRealtimeActivityAt = Date.now();
          // 静默审查：这轮回复不上屏、不驱动口型，stop 即收尾
          if (this.reviewing) {
            if (tts.state === 'stop') this.setReviewing(false);
            break;
          }
          // 打断后的残余句子属于已被丢弃的那一轮。放进来的话，它会撞上
          // 刚收尾的气泡再开一个新的 —— 屏幕上就是刚吐出的字忽然被顶掉了。
          // 但 tts:start 只会标志全新一轮回复开始（残余帧不会重发 start），必须立即解除静默窗。
          if (this.aborted) {
            if (tts.state === 'stop') {
              this.setAborted(false);
              break;
            }
            if (tts.state === 'start') {
              this.setAborted(false);
            } else {
              break;
            }
          }
          // tts 消息也可能带 emotion（types 里一直声明着却从没消费）——
          // 多一条表情信号源，句级切换比整轮一次更生动
          if (tts.emotion) this.setEmotion(tts.emotion);
          if (tts.state === 'start') {
            cancelScheduledReview();
            // 旧服务端可能忽略 suppress_tts，不能让它在首句前重新打开本轮播放。
            if (suppressAudioForTurn === 'text-only' && (this.awaitingReply || this.messages.some((m) => m.role === 'assistant' && m.pending))) break;
            if (activeEasterEggSfx) {
              activeEasterEggSfx = false;
              stopSfx('egg');
            }
            suppressAudioForTurn = false;
            resetTtsDedup();
            resetPlaybackFallback();
            if (replaying) this.stopPlayback();
            this.clearRetoneState();
            this.pushAssistant('', true);
            const pending = this.messages.at(-1);
            replayMessageId = !this.realtimeCall && !isSingingEmotion(this.emotion) && !pending?.screenLook && pending?.pending ? pending.id : '';
            if (replayMessageId) player?.beginReplayTurn?.();
            else player?.clearReplayCache?.();
          } else if (tts.state === 'sentence_start' && tts.text) {
            cancelScheduledReview();
            resetPlaybackFallback();
            // 首句文本 = 第一个可见反馈，「等回复」指示到此为止，
            // 由流式气泡无缝接棒
            this.setAwaitingReply(false);
            let quotaPrompt = isQuotaExhaustedPrompt(tts.text);
            if (!(lastTtsSentence === tts.text && !lastTtsSentenceCompleted)) {
              this.appendAssistant(tts.text);
              lastTtsSentence = tts.text;
              lastTtsSentenceCompleted = false;
              const last = this.messages[this.messages.length - 1];
              if (!quotaPrompt && last?.role === 'assistant' && last.pending) {
                quotaPrompt = isQuotaExhaustedPrompt(last.text);
              }
              if (!quotaPrompt && !suppressAudioForTurn) this.maybeGesture();
            }
            if (quotaPrompt) {
              // 额度/订阅不足：仅保留文字气泡，立即停播并屏蔽本轮后续音频帧，不显示「在说」
              suppressAudioForTurn ||= 'discard';
              this.stopPlayback();
            } else if (!suppressAudioForTurn) {
              this.speaking = true;
            }
          } else if (tts.state === 'sentence_end') {
            lastTtsSentenceCompleted = true;
            if (suppressAudioForTurn === 'text-only') {
              // 下一句、stop 或打断都会通过 resetPlaybackFallback 撤销兜底。
              clearPlaybackTimer();
              playbackTimer = setTimeout(() => {
                playbackTimer = null;
                this.finishAssistant();
              }, TEXT_ONLY_IDLE_MS);
            }
          } else if (tts.state === 'stop') {
            player?.finishReplayTurn?.();
            const wasAwaitingReply = this.awaitingReply;
            const stoppedEmotion = isSingingEmotion(this.emotion) ? this.emotion : null;
            resetTtsDedup();
            this.setAwaitingReply(false);
            const ending = this.messages.at(-1);
            const wasPending = ending?.role === 'assistant' && ending.pending;
            this.finishAssistant();
            if (this.realtimeCall && this.recording && wasPending && !suppressAudioForTurn && !stoppedEmotion && !isQuotaExhaustedPrompt(tts.text)) {
              farewell.finish(ending.text);
            }
            if (suppressAudioForTurn || isQuotaExhaustedPrompt(tts.text)) {
              suppressAudioForTurn = 'discard';
              resetPlaybackFallback();
              if (this.speaking) player?.stop();
              this.speaking = false;
              this.level = 0;
              this.finishSinging();
            } else {
              stoppedTts ??= { pendingFrames: 0, receivedFrames: 0, restoreEmotion: null };
              if (stoppedEmotion && !stoppedTts.restoreEmotion) stoppedTts.restoreEmotion = stoppedEmotion;
              if (!this.speaking) {
                this.finishSinging();
                // stop 前是唱歌态时可能是引导语结束、媒体流尚未到达：保留记录等待续流恢复 sing，
                // 不要立即清掉兜底记录或触发静默自审（后端会因静默 text 挂起媒体播放）。
                if (!stoppedTts.restoreEmotion) {
                  resetPlaybackFallback();
                  if (!wasAwaitingReply) this.scheduleReview();
                }
              } else {
                this.armPlaybackFallback();
              }
            }
          }
          break;
        }
        case 'llm': {
          // 21 种 emotion，立绘表情直接由它驱动，不用等 LLM 调工具
          lastRealtimeActivityAt = Date.now();
          if (this.reviewing || this.aborted) break;
          cancelScheduledReview();
          const e = (m as { emotion?: Emotion }).emotion;
          if (e) {
            this.setEmotion(e);
            // 上一段 tts:stop 后收到新的 emotion（如音乐引导语后的 ReassertMusicEmotion），
            // 说明已进入新一轮情绪/媒体阶段：清掉上一段的 stoppedTts 与播放兜底，
            // 避免 intro 播完触发 onPlaybackEnd 或兜底定时器把刚下发的 sing 误清成 neutral。
            if (stoppedTts) resetPlaybackFallback();
          }
          break;
        }
        case 'stt': {
          // 文本轮次不回显 STT，但语音轮次（尤其 realtime 通话）服务端每轮都会下发 STT 转写
          cancelScheduledReview();
          const text = (m as { text?: string }).text;
          if (this.realtimeCall && this.recording) {
            if (this.messages.at(-1)?.pending || this.speaking) farewell.cancel();
            else farewell.user(text ?? '');
          }
          if (text) this.reconcileUserEcho(text);
          break;
        }
        case 'error': {
          const err = m as ServerError;
          if (captureMode === 'manual') void this.cancelRecording();
          this.setReviewing(false);
          this.setAwaitingReply(false);
          this.finishAssistant();
          if (err.code === 'session_ended' || err.action === 'restart_listen') {
            this.stopPlayback();
            // 实时通话中遇到服务端会话结束通知（如上游超时重建），自动补发 listen:start 续接监听
            if (this.realtimeCall && this.recording && this.isConnected) {
              lastRealtimeActivityAt = Date.now();
              wsManager.send(listenStartFrame('realtime'));
              break;
            }
            // 空闲关闭（idle_closed）是正常回收：下一页输入会自动重建会话，
            // 不该把「omni session ended: idle_closed」当成红条错误挂在舞台上。
            if (/idle_closed|IdleClosed/i.test(err.message || '')) break;
          }
          if (err.code === 'session_auth_failed') {
            // 上游鉴权失败：自动重连只会重复 401。停下来提示去改配置，
            // 等 Provider 切换（onBackendChanged → releaseAuthBlock）再恢复。
            this.authBlocked = true;
            wsManager.disconnect();
            this.error = 'API Key 未通过鉴权（401），请到「连接与模型」检查或更换密钥';
            break;
          }
          if (isQuotaErrorFrame(err.code, err.message, err.text)) {
            suppressAudioForTurn = 'discard';
            this.stopPlayback();
          }
          const detail =
            (typeof err.message === 'string' && err.message.trim()) ||
            (typeof err.text === 'string' && err.text.trim()) ||
            (err.code ? `语音会话异常（${err.code}）` : '语音会话发生错误');
          this.error = personify(detail);
          break;
        }
        case 'goodbye': {
          if (captureMode === 'manual') void this.cancelRecording();
          else if (captureMode || realtimeStarting) void this.interruptVoice();
          this.stopPlayback();
          this.setReviewing(false);
          this.setAwaitingReply(false);
          this.finishAssistant();
          break;
        }
        case 'server': {
          // 服务端控制响应（配置校验失败、重启通知等）。status=error 必须上屏，
          // 否则「密钥验证失败」这类问题用户永远看不到
          const s = m as { status?: string; code?: string; message?: string; text?: string };
          const quotaError = isQuotaErrorFrame(s.code, s.message, s.text);
          if (quotaError) {
            suppressAudioForTurn = 'discard';
            this.stopPlayback();
            this.setAwaitingReply(false);
            this.finishAssistant();
          }
          const detail =
            (typeof s.message === 'string' && s.message.trim()) ||
            (typeof s.text === 'string' && s.text.trim()) ||
            (quotaError && s.code ? `当前额度或订阅不足（${s.code}）` : '');
          if (s.status === 'error' && detail) {
            this.error = detail;
            // 这轮已经失败，错误条接管反馈，「等回复」指示退场
            this.setAwaitingReply(false);
          } else if (quotaError && detail) {
            this.error = detail;
          }
          break;
        }
      }
    },

    /** 正常由 onPlaybackEnd 收尾；自动播放受限、无有效帧或 ended 丢失才走兜底。 */
    armPlaybackFallback() {
      clearPlaybackTimer();
      if (!this.speaking || stoppedTts?.pendingFrames) return;
      const remaining = player?.playbackRemainingMs ?? 0;
      playbackTimer = setTimeout(() => {
        playbackTimer = null;
        // stop 到达时末帧可能还没排进播放器。长队列也只要时钟还在走就继续等。
        const current = player?.playbackRemainingMs ?? 0;
        if (current > 0 && current !== remaining) {
          this.armPlaybackFallback();
          return;
        }
        // 一并撤掉挂起的音源，避免用户下次交互时突然补播上一轮。
        const shouldReview = stoppedTts !== null;
        this.stopPlayback();
        if (shouldReview) this.scheduleReview();
      }, Math.min(remaining + PLAYBACK_GRACE_MS, MAX_PLAYBACK_WAIT_MS));
    },

    stopPlayback() {
      farewell.cancel();
      replaying = false;
      resetPlaybackFallback();
      player?.stop();
      this.speaking = false;
      this.level = 0;
      this.finishSinging();
    },

    /** 更新立绘情绪；同值 sing 重申时递增 emotionSeq，触发组件重新 apply；空闲时尝试播情绪过渡片段 */
    setEmotion(e: Emotion) {
      if (this.activeRetone) this.clearRetoneState();
      if (isSingingEmotion(e)) player?.clearReplayCache?.();
      if (isSingingEmotion(this.emotion)) endMusic();
      if (this.emotion === e && isSingingEmotion(e)) this.emotionSeq += 1;
      this.emotion = e;
      if (!this.speaking && !this.recording && !isSingingEmotion(e)) {
        const eng = stageBus.engine as
          | { tryPlayEmotionClip?: (emotion: Emotion) => unknown }
          | null;
        if (eng && typeof eng.tryPlayEmotionClip === 'function') {
          void Promise.resolve(eng.tryPlayEmotionClip(e)).catch(() => {});
        }
      }
    },

    /** 唱歌只属于当前轮次；不覆盖新表情，也不在思考结束后恢复旧歌。 */
    finishSinging() {
      endMusic();
      if (isSingingEmotion(this.emotion)) this.emotion = 'neutral';
      if (isSingingEmotion(emotionBeforeThinking)) emotionBeforeThinking = 'neutral';
    },

    // ---------------------------------------------------------------- 消息拼装

    /** 统一入队：超上限裁掉最旧的，长会话不能让内存无界膨胀 */
    pushMessage(msg: ChatMessage) {
      explicitEmptySessionId = '';
      if (this.sessionId && this.sessionId === this.clearedSessionId) {
        this.clearedSessionId = '';
        setStorageJson(LAST_SESSION_KEY, { agentId: this.chatAgentId, sessionId: this.sessionId });
      }
      this.messages.push(msg);
      if (this.messages.length > MAX_MESSAGES) {
        this.messages.splice(0, this.messages.length - MAX_MESSAGES);
      }
      if (!msg.screenLook && msg.text.trim()) this.persist();
    },

    /**
     * 清空在场消息（RINE 页「清空记录」配套）。只清列表与本机缓存 ——
     * 连接、播放、录音状态都不动；她正在说的话会在下一句
     * sentence_start 时由 appendAssistant 自建新气泡接上。
     */
    clearMessages() {
      clearQuotes();
      this.clearLocalPresentation();
      const id = this.resolveAgentId();
      const lastAt = this.messages.reduce((max, m) => Math.max(max, m.at || 0), 0);
      cloudSyncSeq += 1;
      explicitEmptySessionId = '';
      this.clearedSessionId = this.sessionId;
      this.messages = [];
      if (id) {
        removeStorage(chatStorageKey(id));
        void setStorage(chatClearedKey(id), String(Math.max(Date.now(), lastAt)));
        this.historySyncedAgentId = id;
      }
    },

    pushAssistant(text: string, pending = false) {
      const last = this.messages[this.messages.length - 1];
      if (last?.role === 'assistant' && last.pending) return;
      this.pushMessage({
        id: nextId('a'),
        role: 'assistant',
        text,
        at: this.nextTimestamp(),
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
        pending,
        ...(last?.screenLook ? { screenLook: true } : {}),
        ...(pending && this.realtimeCall ? { callDraft: true } : {}),
      });
    },

    appendAssistant(sentence: string) {
      const last = this.messages[this.messages.length - 1];
      if (last?.role === 'assistant' && last.pending) {
        if (!last.text) {
          const prev = this.messages[this.messages.length - 2];
          if (prev?.role === 'assistant' && !prev.pending && prev.text === sentence) {
            this.messages.pop();
            return;
          }
        }
        last.text += sentence;
        if (!last.screenLook && !last.callDraft && last.text.trim()) this.persist();
      } else if (last?.role === 'assistant' && !last.pending && last.text === sentence) {
        return;
      } else {
        this.pushAssistant(sentence, true);
      }
    },

    finishAssistant() {
      if (suppressAudioForTurn === 'text-only') clearPlaybackTimer();
      const last = this.messages[this.messages.length - 1];
      if (last?.role !== 'assistant' || !last.pending) return;
      if (last.callDraft) {
        last.text = maskSensitive(last.text).text;
        delete last.callDraft;
      }
      last.pending = false;
      if (last.screenLook) return;
      // 她的完整回复进本地缓存与会话库（hermes 第二层），供冷启动恢复与 search_sessions 查原文
      if (last.text.trim()) {
        this.persist();
        logSessionMessage({ at: last.at, role: 'assistant', text: last.text, sessionId: this.sessionId });
        this.rememberTurn('assistant', last.text, last.at);
        commitRecallForAssistant(`${last.at}|assistant`);
      }
    },

    clearLocalPresentation() {
      innerOsBus.dismiss();
      farewell.cancel();
      clearRecallSources();
      this.clearRetoneState();
      if (replaying) this.stopPlayback();
      replayMessageId = '';
      previousTone = null;
      player?.clearReplayCache?.();
    },

    clearRetoneState() {
      if (retoneClearTimer !== null) {
        clearTimeout(retoneClearTimer);
        retoneClearTimer = null;
      }
      const active = this.activeRetone;
      if (active && this.emotion === active.emotion) this.emotion = active.restoreEmotion;
      this.activeRetone = null;
    },

    hasReplayAudio(): boolean {
      return Boolean(player?.hasReplayCache);
    },

    /**
     * 同一句换语气重说（A7-part1，纯本地、不请求模型、不修改聊天记录）。
     * - 正在说话或录音时直接拒绝，绝不抢话；
     * - 优先复用本机末轮音频内存缓存并微调语速重播，不可用时自动 fallbackVisual=true；
     * - 仅切换立绘表情/动作并更新瞬时 activeRetone 视图态，绝不改写 messages 或写盘。
     */
    retoneMessage(input: {
      key: string;
      role: string;
      text: string;
      targetTone?: RetoneTone;
      isLatestAssistant?: boolean;
    }): RetonePlan {
      const currentTone = previousTone?.key === input.key ? previousTone.tone : null;
      const last = this.lastAssistant;
      const sameReply = last && !last.pending && !last.hydrated && last.id === replayMessageId &&
        input.key === String(last.at) + '|assistant' && input.text === last.text;
      const plan = planRetone({
        role: input.role,
        text: input.text,
        currentTone,
        targetTone: input.targetTone,
        speaking: this.speaking || this.awaitingReply || this.reviewing ||
          isSingingEmotion(this.emotion) || Boolean(this.messages.at(-1)?.pending || last?.pending || player?.isPlaying),
        recording: this.recording || this.capturePending || this.realtimeCall || quote.value?.kind === 'call',
        hasAudioCache: Boolean(sameReply && this.hasReplayAudio()),
        muted: this.muted,
        isLatestAssistant: input.isLatestAssistant,
      });
      if (!plan.ok) return plan;
      if (this.activeRetone && Date.now() >= this.activeRetone.at && Date.now() - this.activeRetone.at < 400) {
        return { ok: false, reason: '请稍等一下再换语气', fallbackText: input.text };
      }
      previousTone = { key: input.key, tone: plan.tone };

      let fallbackVisual = plan.fallbackVisual;
      if (!fallbackVisual) {
        if (activeEasterEggSfx) {
          stopSfx('egg');
          activeEasterEggSfx = false;
        }
        const replayed = player?.replayLast?.(plan.playbackRate) ?? false;
        if (replayed) {
          replaying = true;
          this.speaking = true;
          this.armPlaybackFallback();
        } else {
          fallbackVisual = true;
        }
      }

      this.clearRetoneState();
      const now = Date.now();
      this.activeRetone = {
        key: input.key,
        tone: plan.tone,
        label: plan.label,
        prefix: plan.prefix,
        emotion: plan.emotion,
        restoreEmotion: this.emotion,
        fallbackVisual,
        at: now,
      };
      const active = this.activeRetone;
      retoneClearTimer = setTimeout(() => {
        if (this.activeRetone === active) this.clearRetoneState();
      }, RETONE_DISPLAY_MS);

      // 切换立绘表情并尝试播放对应现有 clip（缺失则按 fallbackClips -> playMotion 回退）
      this.emotion = plan.emotion;
      const eng = stageBus.engine;
      if (eng && !globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
        const showTone = async () => {
          for (const clip of new Set([plan.clip, ...plan.fallbackClips])) {
            if (this.activeRetone !== active || stageBus.engine !== eng) return;
            try {
              if (eng.playClip && (!eng.hasClip || eng.hasClip(clip)) && await eng.playClip(clip) !== false) return;
            } catch { /* 缺失的片段尝试下一项 */ }
          }
          if (stageBus.engine === eng && this.activeRetone === active) await eng.playMotion(plan.motion);
        };
        void showTone().catch(() => {});
      }

      return { ...plan, fallbackVisual };
    },

    // ---------------------------------------------------------------- 自我审查

    canStartReview(): boolean {
      if (!getPrefs().selfReview || this.messages.at(-1)?.screenLook) return false;
      if (this.userTurnsSinceReview < REVIEW_TURNS) return false;
      if (Date.now() - this.lastReviewAt < REVIEW_COOLDOWN_MS) return false;
      if (
        !this.isConnected ||
        this.recording ||
        this.speaking ||
        this.awaitingReply ||
        this.aborted ||
        this.reviewing ||
        stoppedTts !== null ||
        isSingingEmotion(this.emotion)
      ) {
        return false;
      }
      return true;
    },

    /** 等播放彻底安静一小段再触发自审，防止在引导语→媒体流间隙发静默文本打断后端播放。 */
    scheduleReview() {
      cancelScheduledReview();
      if (!this.canStartReview()) return;
      reviewDelayTimer = setTimeout(() => {
        reviewDelayTimer = null;
        this.maybeStartReview();
      }, REVIEW_IDLE_DELAY_MS);
    },

    /**
     * 阈值到了就让她安静审一遍对话（hermes 的 background self-improvement
     * review）。回复被 reviewing 标记整个吞掉：不上屏、不出声、不驱表情。
     * 用户在审查期间说话会立刻清掉标记 —— 宁可让审查的「嗯」漏出来，
     * 也不能吞掉她对用户的正经回复。
     */
    maybeStartReview() {
      cancelScheduledReview();
      if (!this.canStartReview()) return;
      this.userTurnsSinceReview = 0;
      this.lastReviewAt = Date.now();
      this.setReviewing(true);
      this.sendSilentText(REVIEW_PROMPT);
    },

    /**
     * reviewing 的唯一开关。带 30s 保险丝：服务端这轮出错不回 tts:stop 时，
     * 没有它 reviewing 会永久为 true —— 之后所有回复被吞、音频被丢，
     * App 看起来「已连接却成了哑巴」。宁可漏出审查的「嗯」。
     */
    setReviewing(v: boolean) {
      cancelScheduledReview();
      this.reviewing = v;
      if (reviewTimer) clearTimeout(reviewTimer);
      reviewTimer = v
        ? setTimeout(() => {
            reviewTimer = null;
            this.reviewing = false;
          }, REVIEW_TIMEOUT_MS)
        : null;
    },

    /**
     * awaitingReply 的唯一开关。带 30s 保险丝：服务端这轮彻底无响应时
     * 自动解除，指示气泡不能永远闪下去。清除时机是「第一个可见反馈」——
     * 首句文本（sentence_start）或语音播完（onPlaybackEnd），
     * 以及 abort / 掉线 / 服务端报错这些明确不会再有回复的时刻。
     */
    setAwaitingReply(v: boolean) {
      this.awaitingReply = v;

      if (v) {
        // 她在想 —— 立绘跟着进入思考态（sided_thinking + 手托下巴）。
        // 连发两条时不要把「思考」本身记成待还原的表情
        if (this.emotion !== 'thinking') emotionBeforeThinking = this.emotion;
        this.emotion = 'thinking';
      } else {
        // 还是 thinking = 服务端这轮没下发任何 emotion，自己还原回去；
        // 服务端给了新表情就说明她已经有了新情绪，不要覆盖它
        if (this.emotion === 'thinking' && emotionBeforeThinking) {
          this.emotion = emotionBeforeThinking;
        }
        emotionBeforeThinking = null;
      }

      if (awaitTimer) clearTimeout(awaitTimer);
      awaitTimer = v
        ? setTimeout(() => {
            awaitTimer = null;
            // 走完整路径而不是直接改标记：超时同样要把思考表情收回去
            this.setAwaitingReply(false);
          }, AWAIT_REPLY_TIMEOUT_MS)
        : null;
    },

    /**
     * 处理服务端下发的语音转写（STT）：
     * 1. 按住说话（manual）预先插入了空文本用户占位气泡时，回填该气泡并落库；
     * 2. 实时通话（realtime）持续多轮对话无预置空占位时，按轮次插入真实用户气泡并落库；
     *    若 Omni 异步转写晚于本轮 tts:start 到达，插在 pending 助手气泡之前避免拆裂流式回复。
     */
    reconcileUserEcho(rawText: string) {
      const text = this.realtimeCall ? maskSensitive(rawText).text : rawText.trim();
      if (!text) return;
      lastRealtimeActivityAt = Date.now();

      const lastUser = [...this.messages].reverse().find((m) => m.role === 'user');
      // 无提示词的图片也没有正文，不能把迟到的语音回显写进图片消息。
      if (lastUser && !lastUser.text && !lastUser.image) {
        lastUser.text = text;
        lastUser.pending = false;
        this.persist();
        if (voiceLogTimer) clearTimeout(voiceLogTimer);
        voiceLogTimer = null;
        logSessionMessage({ at: lastUser.at, role: 'user', text, sessionId: this.sessionId });
        markUserPlaceholderReplaced(lastUser.at);
        this.rememberTurn('user', text, lastUser.at);
        return;
      }

      // 同一轮尚未产生完结的助手回复前，相同用户文本只记一次
      const tail = this.messages[this.messages.length - 1];
      const pendingAssistantTail = tail?.role === 'assistant' && Boolean(tail.pending);
      const turnCandidate = pendingAssistantTail ? this.messages[this.messages.length - 2] : tail;
      if (turnCandidate?.role === 'user' && !turnCandidate.image && turnCandidate.text === text) {
        return;
      }

      // 上一轮已收到 tts:stop 仍在排空尾音时，新一轮语音已识别完成，立即收掉旧尾音
      if (stoppedTts) {
        this.stopPlayback();
      }

      const at = this.nextTimestamp();
      const userMsg: ChatMessage = {
        id: nextId('u'),
        role: 'user',
        text,
        at,
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
      };
      if (!pendingAssistantTail) beginRecallTurn();
      if (pendingAssistantTail) {
        explicitEmptySessionId = '';
        if (this.sessionId && this.sessionId === this.clearedSessionId) {
          this.clearedSessionId = '';
          setStorageJson(LAST_SESSION_KEY, { agentId: this.chatAgentId, sessionId: this.sessionId });
        }
        this.messages.splice(this.messages.length - 1, 0, userMsg);
        if (this.messages.length > MAX_MESSAGES) {
          this.messages.splice(0, this.messages.length - MAX_MESSAGES);
        }
        this.persist();
      } else {
        this.pushMessage(userMsg);
      }

      this.userTurnsSinceReview += 1;
      logSessionMessage({ at, role: 'user', text, sessionId: this.sessionId });
      this.rememberTurn('user', text, at);
      this.resetIdleTimer();

      // 挂断后迟到的转写仍可落库，但不会再等这轮已取消的回复。
      if (!this.aborted && !this.speaking && !pendingAssistantTail) {
        this.setAwaitingReply(true);
      }
    },

    /** 在用户手势内解锁 WebAudio 播放上下文（冷启动尚未 connect 时也同步建好播放器实例） */
    unlockAudio() {
      this.ensurePlayer().unlock?.();
    },

    // ---------------------------------------------------------------- 发送

    /** 历史与舞台共用连接，只对本次用户消息指定回复方式。 */
    sendUserTurn(payload: ClientText | ClientImage, options?: SendOptions) {
      resetPlaybackFallback();
      if (options?.suppressTts) {
        payload.suppress_tts = true;
        suppressAudioForTurn = 'text-only';
        resetTtsDedup(); // 纯文字轮没有 tts:start 来重置句子去重
      } else {
        suppressAudioForTurn = false;
        this.unlockAudio();
      }
      wsManager.send(payload);
      this.setAwaitingReply(true);
      this.resetIdleTimer();
    },

    /** 图片与文字共用一轮对话的等待和记忆计数，原图仅在内存和网络中传递。 */
    sendImage(dataUrl: string, prompt: string, options?: SendOptions): void {
      if (!this.isConnected) return;
      const payload = buildImagePayload(dataUrl, prompt);
      if (options?.screenLook) {
        this.setReviewing(false);
        this.setAborted(false);
        this.stopLoner();
        cancelScheduledReview();
        this.clearLocalPresentation();
        // 不把帧、附言和摘要放进消息数组。占位标志只用于隔离本轮流式回复。
        this.messages = this.messages.filter(m => !m.screenLook);
        this.pushMessage({ id: nextId('look'), role: 'user', text: '看看这条', at: this.nextTimestamp(), screenLook: true });
        const frame = { ...payload, screen_look: true };
        this.sendUserTurn(frame, options);
        return;
      }
      const text = prompt.trim();
      const at = this.nextTimestamp();
      this.setReviewing(false);
      this.setAborted(false);
      this.stopLoner();
      beginRecallTurn();
      this.userTurnsSinceReview += 1;
      logSessionMessage({ at, role: 'user', text: text || '[图片]', sessionId: this.sessionId });
      this.pushMessage({
        id: nextId('u'),
        role: 'user',
        text,
        image: dataUrl,
        at,
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
      });
      this.sendUserTurn(payload, options);
    },

    sendText(text: string, options?: SendOptions) {
      const trimmed = text.trim();
      if (!trimmed) return;

      // nullpo 彩蛋：纯本地应答（不走 LLM、零费用、断网也能玩），
      // 所以放在连接检查之前；音频播放同样遵守静音/免打扰/prefs.easterEggAudio（C13）
      if (isNullpo(trimmed)) {
        this.clearLocalPresentation();
        this.pushMessage({
          id: nextId('u'),
          role: 'user',
          text: trimmed,
          at: this.nextTimestamp(),
          ...(this.sessionId ? { sessionId: this.sessionId } : {}),
        });
        const allowNullpoAudio = shouldPlayEasterEggAudio({
          muted: this.muted,
          inCall: this.realtimeCall,
          suppressTts: options?.suppressTts,
          speaking: this.speaking,
          recording: this.recording,
          enabled: getPrefs().easterEggAudio,
        });
        const line = triggerNullpo(allowNullpoAudio);
        this.pushMessage({
          id: nextId('a-egg'),
          role: 'assistant',
          text: line.clue ? `${line.text}\n线索：${line.clue}` : line.text,
          at: this.nextTimestamp(),
          ...(this.sessionId ? { sessionId: this.sessionId } : {}),
        });
        this.setEmotion(line.emotion);
        this.resetIdleTimer();
        return;
      }

      // S;G 经典短句彩蛋：仅在短句/精确匹配命中时解锁图鉴并播本地原声，
      // 绝不拦截或改写下方正常 LLM 对话主流程
      const eggHit = triggerChatEasterEgg(trimmed, {
        muted: this.muted,
        inCall: this.realtimeCall,
        suppressTts: options?.suppressTts,
        speaking: this.speaking,
        recording: this.recording,
        enabled: getPrefs().easterEggAudio,
      });
      if (eggHit?.audioPlayed) {
        activeEasterEggSfx = true;
      }
      if (eggHit?.newlyUnlocked) {
        toast(`解锁 S;G 彩蛋：${eggHit.entry.title}`, 'success', 3200);
      }

      // A typed turn may wait for the same timeline. Do not snapshot
      // profile data or inject session history into an offline queue.
      if (this.connection === 'reconnecting' && this.sessionId) {
        const accepted = wsManager.send({ type: 'text', text: trimmed, suppress_tts: options?.suppressTts }, sent => {
          if (sent) {
            this.commitUserText(trimmed);
            suppressAudioForTurn = options?.suppressTts ? 'text-only' : false;
            this.setAwaitingReply(true);
          } else {
            this.recoveredDraft = [this.recoveredDraft, trimmed].filter(Boolean).join('\n');
            this.error = '消息未发送，已退回草稿';
          }
        });
        if (!accepted) throw new Error('消息未能排队，请重试');
      } else {
        if (!this.isConnected) return;
        this.commitUserText(trimmed);
        this.sendUserTurn(buildTextTurn(trimmed, this.chatAgentId, this.sessionId, takeSessionContext()), options);
      }
    },

    commitUserText(trimmed: string) {
      // 用户开口 = 审查让位：宁可漏出审查的「嗯」，不能吞正经回复
      this.setReviewing(false);
      // 新一轮开始，上一轮的打断静默窗到此为止，别把新回复也吞掉
      this.setAborted(false);
      // 用户开口也意味着独处结束了——她不该在你说话时还自顾自嘟囔
      this.stopLoner();
      beginRecallTurn();
      this.userTurnsSinceReview += 1;
      // 同一时间戳复用给会话库、本地历史与 store，避免跨毫秒导致 RINE 去重失败
      const at = this.nextTimestamp();
      logSessionMessage({ at, role: 'user', text: trimmed, sessionId: this.sessionId });
      // 本地立即上屏：服务端不会回显 STT
      this.pushMessage({
        id: nextId('u'),
        role: 'user',
        text: trimmed,
        at,
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
      });
      this.rememberTurn('user', trimmed, at);
    },

    /** 重新生成最后一条回答：提问已上屏并落库，只重发文本，避免重复用户气泡。 */
    regenerateLast(options?: SendOptions): boolean {
      if (!this.isConnected) {
        this.error = '连接已断开';
        return false;
      }
      if (this.awaitingReply || this.speaking) {
        this.error = '她还在回复中，稍后再试';
        return false;
      }
      if (this.messages.at(-1)?.screenLook) return false;
      const plan = planRegenerate(this.messages);
      if (!plan.ok) {
        this.error = plan.reason ?? '无法重新生成';
        return false;
      }

      this.messages.splice(plan.assistantIndex, 1);
      this.persist();
      // 旧回答已不在界面上，本机上下文里也一并撤掉，否则重发时会带上被废弃的版本
      dropLastAssistant(useAmAuthStore().userId, this.chatAgentId, this.sessionId);
      this.setReviewing(false);
      this.setAborted(false);
      this.stopLoner();
      beginRecallTurn();
      this.userTurnsSinceReview += 1;
      this.sendUserTurn(buildTextTurn(plan.userText, this.chatAgentId, this.sessionId), options);
      this.error = '';
      return true;
    },

    /** 本机历史（喂上下文用）：只存文本，图片 dataURL 不落盘 */
    rememberTurn(role: 'user' | 'assistant', text: string, at: number) {
      const body = text.trim();
      if (!body) return;
      appendHistory(useAmAuthStore().userId, this.chatAgentId, {
        role,
        text: body,
        at,
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
      });
    },

    /** 清掉历史镜像、待注入的会话上下文和刷新恢复点，不打断当前连接。 */
    clearLocalHistory() {
      cloudSyncSeq += 1;
      clearQuotes();
      this.clearLocalPresentation();
      clearHistory(useAmAuthStore().userId, this.chatAgentId);
      pendingSessionContext = '';
      // 语音占位延迟落库，清空后不能再写回旧日志。
      if (voiceLogTimer) clearTimeout(voiceLogTimer);
      voiceLogTimer = null;
      this.clearedSessionId = this.sessionId;
      removeStorage(LAST_SESSION_KEY);
    },

    /**
     * 静默文本：走 LLM 与 TTS 但不落用户历史（协议里的 silent:true）。
     * 空闲搭话等系统触发的提示走这里，不该在对话记录里留下一条「系统提示」。
     */
    sendSilentText(text: string) {
      if (!text.trim() || !this.isConnected) return;
      wsManager.send({ type: 'text', text: text.trim(), silent: true });
    },

    /**
     * 摄像头成功打开且首帧已发后触发：发 silent 文本让她主动打招呼。
     * 同一通话只发一次；她正在说话/等回复/静默审查/刚被打断/唱歌时跳过，避免抢话或打断。
     */
    greetOnCameraOpen(): boolean {
      if (!this.isConnected || !this.realtimeCall) return false;
      if (this.cameraGreeted) return false;
      if (this.speaking || this.awaitingReply || this.reviewing || this.aborted || isSingingEmotion(this.emotion)) return false;
      this.cameraGreeted = true;
      this.sendSilentText(CAMERA_GREET_PROMPT);
      this.setAwaitingReply(true);
      return true;
    },

    // ---------------------------------------------------------------- 空闲搭话

    /**
     * 空闲计时。任何用户互动（发消息、录音）都会重置；到点且满足条件时
     * 由她主动搭一句话。开关与免打扰时段在触发那一刻检查，
     * 所以设置页改完立即生效，不需要重启计时器。
     */
    resetIdleTimer() {
      if (idleTimer) clearTimeout(idleTimer);
      // A connection may become ready before the main WebView binds.
      // Keep its initial idle check, but only an opted-in owner can rearm it.
      if (projectionSubject() && (!contactEnabled() || !contactPolicy().greeting)) {
        idleTimer = null;
        return;
      }
      idleTimer = setTimeout(() => {
        idleTimer = null;
        const prefs = getPrefs();
        if (
          prefs.idleGreeting &&
          !isInDndPeriod(prefs) &&
          this.isConnected &&
          !this.speaking &&
          !this.awaitingReply &&
          !this.recording &&
          !isSingingEmotion(this.emotion)
        ) {
          if (!this.realtimeCall && typeof document !== 'undefined' && !document.hidden) void requestGreeting();
        }
        // 新周期使用新的发生号，不补发刚刚跳过的邀约。
        if (projectionSubject() && contactEnabled(prefs)) this.resetIdleTimer();
      }, IDLE_MS);
    },

    stopIdleTimer() {
      if (idleTimer) clearTimeout(idleTimer);
      idleTimer = null;
    },

    // ---------------------------------------------------------------- 独处模式

    /**
     * 长按立绘进出。她每隔 45-90 秒自己说一句（走 silent 通道，不落历史），
     * 阀门：每次进入最多 10 句、断网/免打扰/她正在说话时跳过本拍。
     */
    toggleLoner() {
      if (this.loner) this.stopLoner();
      else this.startLoner();
    },

    startLoner() {
      if (this.loner || !this.isConnected || !getPrefs().selfTalk) return;
      this.loner = true;
      lonerLines = 0;
      // 进入即说第一句：长按之后 45 秒的沉默会让人以为手势没生效
      this.lonerTick(true);
    },

    lonerTick(immediate = false) {
      if (lonerTimer) clearTimeout(lonerTimer);
      lonerTimer = setTimeout(
        () => {
          lonerTimer = null;
          if (!this.loner) return;
          if (lonerLines >= LONER_MAX_LINES) {
            // 额度用完自动退出，而不是无限烧积分
            this.stopLoner();
            return;
          }
          if (
            this.isConnected &&
            !this.speaking &&
            !this.awaitingReply &&
            !this.recording &&
            !isSingingEmotion(this.emotion) &&
            !isInDndPeriod(getPrefs())
          ) {
            lonerLines += 1;
            this.sendSilentText(LONER_PROMPT);
          }
          this.lonerTick();
        },
        immediate ? 600 : LONER_MIN_MS + Math.random() * LONER_SPAN_MS,
      );
    },

    stopLoner() {
      if (!this.loner && !lonerTimer) return;
      this.loner = false;
      if (lonerTimer) clearTimeout(lonerTimer);
      lonerTimer = null;
    },

    // ---------------------------------------------------------------- 手势

    /** 随句手势：按当前情绪从池里挑一个轻量 layered pose 动作，无姿态时更积极摆姿（100% 口型同步） */
    maybeGesture() {
      if (this.loner || isSingingEmotion(this.emotion)) return;
      const pool = GESTURE_POOL[this.emotion];
      if (!pool?.length) return;
      const now = Date.now();
      const unposed = stageBus.engine?.currentPose === null;
      const cooldown = unposed ? GESTURE_UNPOSED_COOLDOWN_MS : GESTURE_COOLDOWN_MS;
      const chance = unposed ? GESTURE_UNPOSED_CHANCE : GESTURE_CHANCE;
      if (now - lastGestureAt < cooldown) return;
      if (Math.random() > chance) return;
      const action = pool[Math.floor(Math.random() * pool.length)];
      lastGestureAt = now;
      void stageBus.engine?.playMotion(action);
    },

    /** failed 终态下用户手动重连 */
    reconnect() {
      if (wsManager.readOnly) {
        void wsManager.takeOver(() => requestLocalConfirmation({
          title: '接管当前会话？',
          message: '接管后，另一窗口将变为只读。',
        })).then(ok => {
          if (ok === false) this.error = '无法接管，请在原窗口关闭会话后重新打开。';
        }).catch(() => { this.error = '会话已变化，请重新打开确认。'; });
        return;
      }
      this.unlockAudio();
      this.error = '';
      wsManager.reconnectNow();
    },

    /**
     * aborted 的唯一开关。带保险丝：服务端不回 tts:stop 时自动解除，
     * 否则这条会话之后收不到任何声音与文字 —— 与 setReviewing 同一个道理。
     */
    setAborted(v: boolean) {
      this.aborted = v;
      if (abortTimer) clearTimeout(abortTimer);
      abortTimer = v
        ? setTimeout(() => {
            abortTimer = null;
            this.aborted = false;
          }, ABORT_GUARD_MS)
        : null;
    },

    stopScreenLook() {
      const last = this.messages.at(-1);
      if (last?.screenLook) {
        if (this.isConnected && (this.awaitingReply || last.pending)) this.abort();
        else {
          // 已收到 TTS stop 时只清本地播放尾音，避免吞掉下一轮的首句。
          this.stopPlayback();
          if (this.isConnected) wsManager.send({ type: 'abort', reason: 'screen_look_end' });
        }
        player?.clearReplayCache?.();
      }
      if (this.messages.some(m => m.screenLook)) this.messages = this.messages.filter(m => !m.screenLook);
    },

    abort() {
      // 停止本地回放不能给服务端发送 abort，也不能设置下一轮的静默窗。
      if (replaying) {
        this.stopPlayback();
        return;
      }
      // Interrupting a reply during realtime must not hang up the call.
      if (captureMode === 'manual') void this.cancelRecording(false);
      if (!this.isConnected) return;
      this.interruptReply();
      wsManager.send({ type: 'abort' });
    },

    interruptReply() {
      farewell.cancel();
      clearRecallSources();
      player?.clearReplayCache?.();
      discardReplyAudio = true;
      this.stopPlayback();
      cancelScheduledReview();
      suppressAudioForTurn = false;
      resetTtsDedup();
      this.setAwaitingReply(false);
      // 服务端要过一会儿才停：这段时间的残余帧与句子一律丢弃
      this.setAborted(true);

      // 一个字都没吐就被打断：空气泡不该留在历史里
      const last = this.messages[this.messages.length - 1];
      if (last?.role === 'assistant' && last.pending && !last.text) this.messages.pop();
      else this.finishAssistant();
    },

    // ---------------------------------------------------------------- 录音与实时通话

    // Seal input before waiting on either the socket or the host. Keep
    // the call screen resumable, including when the microphone was muted.
    async interruptVoice() {
      const realtime = this.realtimeCall;
      const active = captureMode === 'realtime' || realtimeStarting;
      realtimeCallToken++;
      realtimeStarting = false;
      const released = captureMode === 'manual' ? this.cancelRecording() : this.stopActiveRecorder();
      if (realtime) this.voiceInterrupted = true;
      if (active && this.isConnected) wsManager.send({ type: 'listen', state: 'stop', mode: 'realtime' });
      if (this.isConnected && (this.speaking || this.awaitingReply || active)) this.abort();
      else this.stopPlayback();
      await released;
    },

    // Invalidate pending permission/handshake continuations synchronously.
    // stop() emits its tail frames synchronously, destroy() discards them.
    stopActiveRecorder(flush = false): Promise<void> {
      captureVersion++;
      captureMode = null;
      this.capturePending = false;
      this.recording = false;
      this.level = 0;
      lastMicLevel = 0;
      const current = recorder;
      if (!current) return releasing ?? Promise.resolve();
      if (!flush) recorder = null;
      const release = async () => {
        if (!flush) return current.destroy();
        try {
          await current.stop();
        } catch (err) {
          await current.destroy();
          throw err;
        }
      };
      const pending = release().catch((err) => {
        this.error = personify(err instanceof Error ? err.message : '麦克风释放失败');
      });
      recorder = null;
      releasing = pending;
      return pending.finally(() => { if (releasing === pending) releasing = null; });
    },

    async onKeepAliveChanged() {
      if (captureMode === 'manual') return this.cancelRecording();
      if (!this.realtimeCall || !captureMode) return;
      // Switch only the recorder. Do not hang up, unmute or reset the WS.
      const token = ++realtimeCallToken;
      realtimeStarting = false;
      await this.stopActiveRecorder();
      if (this.realtimeCall && token === realtimeCallToken && this.isConnected) {
        await this.startRealtimeCall();
      }
    },

    /**
     * 启动本地麦克风采集器（WebView AudioRecorder 或原生前台服务 NativeAudioRecorder）。
     * 上行固定按 hello 协商的 16kHz / 60ms 裸 Opus 帧编码，绝不混用服务端下行 TTS 的 frame_duration。
     */
    async openRecorderCapture(current: () => boolean = () => true): Promise<boolean> {
      if (captureMode || !this.isConnected) return false;
      const version = ++captureVersion;
      captureMode = this.realtimeCall ? 'realtime' : 'manual';
      this.capturePending = true;
      lastMicLevel = 0;
      const create = (Recorder: typeof AudioRecorder | typeof NativeAudioRecorder) => {
        const instance = new Recorder({
          sampleRate: DEFAULT_AUDIO_PARAMS.sample_rate,
          frameDuration: DEFAULT_AUDIO_PARAMS.frame_duration,
          onFrame: (frame: Uint8Array) => {
            if (recorder !== instance || !this.isConnected || (captureMode && !this.recording)) return;
            if (
              this.realtimeCall &&
              this.recording &&
              !this.muted &&
              this.isConnected &&
              lastMicLevel >= REALTIME_SPEECH_LEVEL &&
              Date.now() - lastRealtimeActivityAt >= REALTIME_IDLE_REVIVE_MS
            ) {
              // 服务端 30s 音频空闲看门狗会静默回收 ChatSession 且不断 WS；
              // 长静默后用户再次开口时先补发幂等的 realtime listen:start 确保会话存活。
              lastRealtimeActivityAt = Date.now();
              wsManager.send(listenStartFrame('realtime'));
            }
            wsManager.sendAudio(frame);
          },
          onLevel: (v: number) => {
            if (recorder !== instance) return;
            lastMicLevel = v;
            if (this.realtimeCall && this.recording && farewell.sample(v)) {
              // 等当前录音回调退出再释放采集器，重核会话和末帧，避免同步重入。
              const end = onFarewellSilence.value;
              queueMicrotask(() => {
                if (recorder === instance && end && onFarewellSilence.value === end &&
                    this.recording && this.realtimeCall && !player?.isPlaying && lastMicLevel < 0.03) end();
              });
            }
            // 她正在说话时由 AudioPlayer 的 TTS 包络驱动立绘口型与波形，避免被静默麦克风归零
            if (this.recording && !this.speaking) this.level = v;
          },
          onError: (e: Error) => {
            if (recorder !== instance) return;
            this.error = personify(e.message);
            if (captureMode === 'manual') void this.cancelRecording();
            else void this.interruptVoice();
          },
        });
        return instance;
      };

      // 仅在原生服务不可用且已完成释放时回落。拒绝或释放未确认直接结束。
      const useNative = getPlatformCapabilities().hasAndroidHost && getPrefs().keepAlive;
      try {
        if (releasing) await releasing;
        if (captureVersion !== version) return false;
        if (!current() || globalThis.document?.hidden) throw new Error('接听已失效，请重新开麦');
        if (!this.isConnected) throw new Error('会话已断开');
        if (useNative) {
          const native = create(NativeAudioRecorder);
          recorder = native;
          try {
            await native.start();
          } catch (error) {
            if (recorder !== native) return false;
            // A rejected activation may still have reached the service.
            await native.destroy();
            if (recorder !== native) return false;
            recorder = null;
            if ((error as { code?: string } | null)?.code === 'cancelled' ||
                /拒绝|权限未确认|音频输入已切换或中断|缺少麦克风权限|等待释放|代次|已取消|denied|NotAllowedError/i.test(String(error))) throw error;
          }
        }
        if (captureVersion !== version) return false;
        if (!recorder) {
          if (!current()) throw new Error('接听已失效，请重新开麦');
          const web = create(AudioRecorder);
          recorder = web;
          await web.start();
        }
        if (captureVersion !== version) return false;
        if (!this.isConnected) throw new Error('会话已断开');
        if (!current() || globalThis.document?.hidden) throw new Error('接听已失效，请重新开麦');
        recorder.setMuted(this.muted);
        this.capturePending = false;
        return true;
      } catch (e) {
        if (captureVersion !== version) return false;
        this.error = personify(e instanceof Error ? e.message : '无法访问麦克风');
        await this.stopActiveRecorder();
        return false;
      }
    },

    /**
     * 进入全屏实时通话（#/voice，TogetherView）：
     * - 完整等待 WS hello 握手就绪（解决冷启动/来电接听/握手中切屏不实际开麦的问题）
     * - 发送 mode='realtime' 的 listen:start，启用服务端持续 VAD 判轮与打断
     */
    async startRealtimeCall(current: () => boolean = () => true): Promise<void> {
      if (!current() || globalThis.document?.hidden || wsManager.readOnly || this.authBlocked) return;
      this.unlockAudio();
      if (realtimeStarting) return;
      const wasRealtime = this.realtimeCall;
      if (wasRealtime && ['connecting', 'handshaking', 'reconnecting'].includes(this.connection)) {
        this.voiceInterrupted = true;
        this.error = '请在连接恢复后点按开麦';
        return;
      }
      // 已发出的 manual hello 无法靠 setListenMode 改写；尚未 open 的连接则可直接复用。
      const needsRealtimeHello = wsManager.currentListenMode !== 'realtime' &&
        (wsManager.currentState === 'handshaking' || wsManager.currentState === 'connected');
      this.error = '';
      if (!wasRealtime) this.muted = false;
      this.voiceInterrupted = false;
      if (!wasRealtime) this.clearLocalPresentation();
      this.realtimeCall = true;
      if (!wasRealtime) this.cameraGreeted = false;
      wsManager.setListenMode('realtime');

      if (wasRealtime && this.recording && this.isConnected) {
        return;
      }

      const token = ++realtimeCallToken;
      realtimeStarting = true;
      this.setReviewing(false);
      this.setAborted(false);
      this.stopLoner();

      try {
        // 先在原连接撤销舞台屏的 manual 录音；等待收麦期间也可能已经挂断。
        if (captureMode === 'manual') {
          await this.cancelRecording();
          if (token !== realtimeCallToken || !this.realtimeCall) return;
        }
        if (needsRealtimeHello || wsManager.currentState === 'failed') wsManager.reconnectNow();
        await this.ensureSession();
        if (token !== realtimeCallToken || !this.realtimeCall) return;

        if (wsManager.currentState === 'reconnecting') {
          wsManager.reconnectNow();
        }
        if (!this.isConnected) {
          await waitForSession();
        }
        if (token !== realtimeCallToken || !this.realtimeCall) return;

        const started = await this.openRecorderCapture(current);
        if (!started || token !== realtimeCallToken || !this.realtimeCall || captureMode !== 'realtime') return;

        if (!this.isConnected || !wsManager.send(listenStartFrame('realtime'))) {
          throw new Error('会话已断开，请重试');
        }
        this.recording = true;
        this.resetIdleTimer();
        lastRealtimeActivityAt = Date.now();
      } catch (e) {
        if (token === realtimeCallToken && this.realtimeCall) {
          await this.stopActiveRecorder();
          if (token === realtimeCallToken) this.error = personify(e instanceof Error ? e.message : '无法建立实时通话');
        }
      } finally {
        if (token === realtimeCallToken) {
          this.voiceInterrupted = this.realtimeCall && !this.recording;
          realtimeStarting = false;
        }
      }
    },

    /**
     * 退出全屏实时通话（挂断或离开 TogetherView）：
     * 立即停麦并发送 listen:stop，不补 900ms 尾静音、不误置 awaitingReply 等待光标。
     */
    async stopRealtimeCall(opts: { abort?: boolean } = {}): Promise<void> {
      realtimeCallToken += 1;
      realtimeStarting = false;
      const wasRecording = this.recording;
      const wasRealtime = this.realtimeCall;
      farewell.cancel();
      this.realtimeCall = false;
      this.voiceInterrupted = false;
      this.cameraGreeted = false;
      this.recording = false;
      this.muted = false;
      this.level = 0;
      lastMicLevel = 0;
      this.error = '';
      wsManager.setListenMode('manual');

      const released = this.stopActiveRecorder();

      if ((wasRealtime || wasRecording) && this.isConnected) {
        wsManager.send({ type: 'listen', state: 'stop', mode: 'realtime' });
      }
      if ((opts.abort ?? wasRealtime) && this.isConnected) {
        this.abort();
      } else if (wasRealtime) {
        this.stopPlayback();
        this.setAwaitingReply(false);
      }
      await released;
    },

    async startRecording() {
      if (this.realtimeCall || captureMode || this.recording || !this.isConnected) return;
      this.unlockAudio();
      resetPlaybackFallback();
      // 她正在说话时按下麦克风 = 打断
      if (this.speaking) this.abort();
      suppressAudioForTurn = false;
      this.setReviewing(false);
      // 打断后立刻开麦：静默窗撑到她的新回复就适得其反了
      this.setAborted(false);
      this.stopLoner();
      beginRecallTurn();
      this.userTurnsSinceReview += 1;

      const started = await this.openRecorderCapture();
      if (!started || this.realtimeCall || !this.isConnected || captureMode !== 'manual') return;

      this.recording = true;
      this.resetIdleTimer();
      this.pushMessage({
        id: nextId('u'),
        role: 'user',
        text: '',
        at: this.nextTimestamp(),
        ...(this.sessionId ? { sessionId: this.sessionId } : {}),
        pending: true,
      });
      wsManager.send(listenStartFrame('manual'));
    },

    /** 通话静音：帧照送但内容是静音（recorder.setMuted），比停采集恢复快 */
    setMuted(m: boolean) {
      this.unlockAudio();
      if (m && replaying) this.stopPlayback();
      this.muted = m;
      recorder?.setMuted(m);
      if (m && !this.speaking) this.level = 0;
    },

    /**
     * 取消录音（按住说话上滑取消）：与 stopRecording 的区别是
     * 丢弃这次输入——停采集、撤掉气泡、abort 掉服务端可能已开始的识别。
     */
    async cancelRecording(sendAbort = true) {
      if (captureMode !== 'manual') return;
      const wasRecording = this.recording;
      const released = this.stopActiveRecorder();
      if (wasRecording) {
        if (this.isConnected) {
          wsManager.send({ type: 'listen', state: 'stop' });
          if (sendAbort) wsManager.send({ type: 'abort' });
        }
        const last = this.messages[this.messages.length - 1];
        if (last?.role === 'user' && last.pending) this.messages.pop();
      }
      await released;
    },

    async stopRecording() {
      if (captureMode !== 'manual') return;
      if (!this.recording) return this.cancelRecording();
      this.unlockAudio();
      this.muted = false;
      const released = this.stopActiveRecorder(true);
      // Tail frames have been sent. Close this turn before a fast restart
      // can change the mode, while hardware teardown continues.
      if (!this.isConnected) return released;
      wsManager.send({ type: 'listen', state: 'stop' });
      // 语音输入同样要等 ASR + LLM + TTS 一整条链，同样需要等待反馈
      this.setAwaitingReply(true);
      const last = this.messages[this.messages.length - 1];
      if (last?.role === 'user' && last.pending) {
        last.pending = false;
        // 语音输入的落库：等 3 秒给服务端可能的 STT 回显让路（reconcileUserEcho
        // 会记真实文本）；等不到就以占位记一笔 —— 否则全语音用户的会话库里
        // 只有她的话，search_sessions 少一半语料
        const msg = last;
        // 延迟落库期间可能已经换了会话，语音仍属于录制时的会话。
        const sessionId = this.sessionId;
        if (voiceLogTimer) clearTimeout(voiceLogTimer);
        voiceLogTimer = setTimeout(() => {
          voiceLogTimer = null;
          if (!msg.text) {
            logSessionMessage({ at: msg.at, role: 'user', text: '[语音输入]', sessionId });
          }
        }, 3000);
      }
      await released;
    },

    // ---------------------------------------------------------------- 收尾

    teardownListeners() {
      for (const off of detach) off();
      detach = [];
    },

    async disconnect(preserveCache = false) {
      const prevAgentId = preserveCache ? '' : this.resolveAgentId();
      if (prevAgentId) {
        removeStorage(chatStorageKey(prevAgentId));
        removeStorage(chatClearedKey(prevAgentId));
      }
      suppressAudioForTurn = false;
      resetTtsDedup();
      resetPlaybackFallback();
      this.clearLocalPresentation();
      discardReplyAudio = false;
      disconnectVersion += 1;
      realtimeCallToken += 1;
      realtimeStarting = false;
      lastRealtimeActivityAt = 0;
      lastMicLevel = 0;
      sessionInFlight = null;
      cloudSyncSeq += 1;
      cloudSyncInFlight = null;
      localLogSyncInFlight = null;
      explicitEmptySessionId = '';
      removeStorage(LAST_SESSION_KEY);
      pendingSessionContext = '';
      this.stopIdleTimer();
      this.stopLoner();
      stopSfx();
      this.teardownListeners();
      wsManager.setListenMode('manual');
      wsManager.disconnect();
      const released = this.stopActiveRecorder();
      this.realtimeCall = false;
      // 彻底释放而不是 stop：AudioContext/WASM 解码器不该在断开后继续挂着
      const disposed = player?.destroy().catch(() => {});
      player = null;
      if (voiceLogTimer) clearTimeout(voiceLogTimer);
      voiceLogTimer = null;
      this.setReviewing(false);
      this.setAwaitingReply(false);
      this.setAborted(false);
      this.speaking = false;
      this.finishSinging();
      this.recording = false;
      this.realtimeCall = false;
      this.voiceInterrupted = false;
      this.cameraGreeted = false;
      this.muted = false;
      this.level = 0;
      this.userTurnsSinceReview = 0;
      this.lastReviewAt = 0;
      this.sessionId = '';
      this.recoveredDraft = '';
      this.clearedSessionId = '';
      this.agentId = '';
      this.historySyncedAgentId = '';
      this.connection = 'closed';
      this.authBlocked = false;
      await Promise.all([released, disposed]);
    },

    /**
     * 清掉当前连接上的错误条。切 Provider / 重新测试连接成功后调用：
     * 旧密钥留下的 401 不能挂在新配置头上（R-02 的残留红条）。
     */
    clearTransientError() {
      this.error = '';
    },

    /** Provider 切换后解除鉴权阻断，允许再次建连。 */
    releaseAuthBlock() {
      this.authBlocked = false;
      this.error = '';
    },
  },
});

function historyAccount(): string {
  const auth = useAmAuthStore();
  if (auth.isLoggedIn === false || !auth.token) return '';
  return auth.userId || auth.token;
}

// 普通同步与缺口补拉共用一次会话请求。补拉不走缓存、日志或其他会话的兜底路径。
function pullCloudHistory(chat: ReturnType<typeof useAmChatStore>, id: string, gap: boolean): Promise<void> {
  const sessionId = chat.sessionId;
  const active = cloudSyncInFlight;
  if (active && active.agentId === id && (!gap || active.sessionId === sessionId) && active.current()) {
    active.gap ||= gap;
    return active.promise;
  }

  const account = historyAccount();
  const token = useAmAuthStore().token;
  const seq = ++cloudSyncSeq;
  const current = (): boolean => {
    if (seq !== cloudSyncSeq || account !== historyAccount() || token !== useAmAuthStore().token) return false;
    if ((chat.agentId && chat.agentId !== id) || (sessionId && sessionId !== chat.sessionId)) return false;
    return !request.gap || (chat.isConnected && !chat.authBlocked && chat.sessionId !== chat.clearedSessionId);
  };
  const request = { agentId: id, sessionId, gap, current, promise: Promise.resolve() };
  cloudSyncInFlight = request;
  request.promise = (async () => {
    if (!gap && !chat.hasVisibleAssistant) {
      await chat.hydrateLocalSessionLog(id);
    }
    if (!current()) return;

    const activeSessionId = (chat.sessionId || restoreSessionId(id)).trim();
    let allOk = true;
    const fetchSession = async (sid: string): Promise<ChatMessage[]> => {
      try {
        const items = await agentApi.history(id, sid);
        if (!current() || !Array.isArray(items)) return [];
        return items
          .map((item, idx) => {
            if (request.gap && /^(audio|image|video)$/i.test(item.contentType ?? '')) return null;
            return toChatMessageFromHistory(item, sid, idx);
          })
          .filter((m): m is ChatMessage => m !== null);
      } catch {
        allOk = false;
        return [];
      }
    };

    request.sessionId = activeSessionId;
    let merged = activeSessionId && !activeSessionId.startsWith('legacy-')
      ? await fetchSession(activeSessionId) : [];
    if (!current()) return;

    if (!request.gap && !merged.length && !chat.hasVisibleAssistant) {
      // 已进入跨会话兜底。此时若收到缺口，要让新的当前会话请求取代本次同步。
      request.sessionId = '';
      const page = await agentApi.sessions(id, 1, 20).catch(() => {
        allOk = false;
        return null;
      });
      if (!page || !current()) return;

      const sessions = unwrapPaged(page);
      const nonEmpty = sessions.filter((s) => Boolean(s?.sessionId) && (s.chatCount ?? 1) > 0);
      const recentSessions = (
        nonEmpty.length ? nonEmpty : sessions.filter((s) => Boolean(s?.sessionId))
      ).slice(0, CLOUD_SYNC_SESSIONS);

      if (recentSessions.length) {
        const groups = await Promise.all(recentSessions.map(s => fetchSession(s.sessionId)));
        // sessions 按最近会话倒序返回，反转为从旧到新后合并排序
        merged = groups.reverse().flat();
      }
    }

    if (!current()) return;
    if (request.gap) {
      // 补拉只取文字。流式气泡由实时帧继续拼接，不能再插一份已落库的同一回复。
      merged = merged.filter(m => m.text && !m.image && m.sessionId === chat.sessionId);
      const pending = chat.messages.find(m => m.pending && m.role === 'assistant' && m.text);
      if (pending) {
        const index = findMatchingTimelineEntry(merged, pending);
        if (index >= 0) {
          const matchedId = merged[index].id;
          merged = merged.filter(m => m.id !== matchedId);
        }
      }
    }
    if (merged.length) {
      chat.mergeHistory(merged, id);
    }
    if (allOk && !request.gap) chat.historySyncedAgentId = id;
  })().finally(() => {
    if (cloudSyncInFlight === request) cloudSyncInFlight = null;
  });
  return request.promise;
}
