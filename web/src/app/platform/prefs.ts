import { getStorageJson, setStorageJson } from './storage';

/**
 * 应用偏好的唯一读写口。
 *
 * 设置页曾经把开关直接写进 localStorage 就完事 —— 全项目没有任何消费方，
 * 「后台保活」「常驻通知」「空闲搭话」三个开关全是死的。现在所有消费方
 * （录音链路、常驻服务、空闲搭话计时器）都从这里读并订阅变更，
 * 开关拨下去必须有真实行为跟着变。
 */

export interface AppPrefs {
  /** 空闲超时后由她主动搭话 */
  idleGreeting: boolean;
  /** 锁屏后继续听：录音走原生前台服务采集，而不是 WebView getUserMedia */
  keepAlive: boolean;
  /** 状态栏常驻 Amadeus 图标（standby 前台服务）；关闭则只在录音期间出现 */
  persistentNotification: boolean;
  /** 免打扰时段起止，HH:MM。区间内不做空闲搭话 */
  dndStart: string;
  dndEnd: string;
  /** 触觉反馈总开关（feedback.ts 消费） */
  vibration: boolean;
  /** 舞台字幕条显隐（StageView 消费） */
  showSubtitles: boolean;
  /** 12 小时制显示（闹钟列表/编辑消费；默认 24 小时制） */
  hour12: boolean;
  /** 闹钟铃声 id（sfx.ts 的 RINGTONES；来电屏 source=alarm 时播放） */
  alarmRingtone: string;
  /** 聊得久时她安静地把值得记的存进本地记忆（每次是一次 LLM 调用，花积分） */
  selfReview: boolean;
  /** 长按立绘进入「独处模式」：她每隔一阵自己说一句（每句花积分，可关） */
  selfTalk: boolean;
  /** S;G 彩蛋命中时播放本地红莉栖原声（静音/免打扰时段自动跳过） */
  easterEggAudio: boolean;
  /** Android 实时通话切后台时自动进入系统画中画（PiP）小窗 */
  callPip: boolean;
  /** 仅兼容旧版舞台引导的存档，当前界面不再使用 */
  listenHintSeen: boolean;
  /**
   * 历史上下文的 token 预算；0 = 自动（min(128k 的一半, 65536)）。
   * 前端只做估算，真正的窗口压缩由服务端负责，这里只决定「带多少条旧对话」。
   */
  historyContextTokens: number;
}

const KEY = 'appPrefs';

const DEFAULTS: AppPrefs = {
  idleGreeting: true,
  keepAlive: true,
  persistentNotification: true,
  dndStart: '00:30',
  dndEnd: '07:00',
  vibration: true,
  showSubtitles: true,
  hour12: false,
  alarmRingtone: 'gate-of-steiner',
  selfReview: true,
  selfTalk: true,
  easterEggAudio: true,
  callPip: true,
  listenHintSeen: false,
  historyContextTokens: 0,
};

const listeners = new Set<(p: AppPrefs) => void>();

export function getPrefs(): AppPrefs {
  // 与默认值合并：老版本存的 JSON 缺新字段时回落默认，而不是 undefined
  return { ...DEFAULTS, ...getStorageJson<Partial<AppPrefs>>(KEY, {}) };
}

export function setPrefs(patch: Partial<AppPrefs>): AppPrefs {
  const next = { ...getPrefs(), ...patch };
  setStorageJson(KEY, next);
  for (const fn of listeners) fn(next);
  return next;
}

export function onPrefsChange(fn: (p: AppPrefs) => void): () => void {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

/** 点行时翻转当前值；开关已算好新值，直接采用，不能再翻转。 */
export function nextSwitchValue(current: boolean, switchValue?: boolean): boolean {
  return switchValue ?? !current;
}

/** 按 12/24 小时制格式化钟点。12 小时制带上午/下午前缀（老版的 24-hour_format 开关） */
export function formatClock(hour: number, minute: number, hour12: boolean): string {
  const mm = String(minute).padStart(2, '0');
  if (!hour12) return `${String(hour).padStart(2, '0')}:${mm}`;
  const period = hour < 12 ? '上午' : '下午';
  const h = hour % 12 === 0 ? 12 : hour % 12;
  return `${period} ${h}:${mm}`;
}

function toMinutes(s: string): number | null {
  const m = /^(\d{1,2}):(\d{2})$/.exec(s.trim());
  if (!m) return null;
  const h = Number(m[1]);
  const mm = Number(m[2]);
  if (h > 23 || mm > 59) return null;
  return h * 60 + mm;
}

/** 免打扰判断。支持跨午夜区间（00:30–07:00、23:00–06:00 都是常态） */
export function isInDndPeriod(p: AppPrefs = getPrefs(), at: Date = new Date()): boolean {
  const start = toMinutes(p.dndStart);
  const end = toMinutes(p.dndEnd);
  // 起止相同视为未设置，脏值也一律当作不打扰用户的正常时段
  if (start === null || end === null || start === end) return false;
  const now = at.getHours() * 60 + at.getMinutes();
  return start < end ? now >= start && now < end : now >= start || now < end;
}
