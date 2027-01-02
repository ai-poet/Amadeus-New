import { contactProfile } from './quoteProjection';
import { getStorageJson, setStorageJson } from './storage';

/**
 * 应用偏好的唯一读写口。
 *
 * 设置页曾经把开关直接写进 localStorage 就完事 —— 全项目没有任何消费方，
 * 「后台保活」「常驻通知」「空闲搭话」三个开关全是死的。现在所有消费方
 * （录音链路、常驻服务、空闲搭话计时器）都从这里读并订阅变更，
 * 开关拨下去必须有真实行为跟着变。
 */

export type ContactMode = 'quiet' | 'normal' | 'active';
export type ContactTopic = 'time' | 'break' | 'quiz' | 'calendar' | 'birthday' | 'weather';
export interface AppPrefs {
  contactMode: ContactMode;
  invitations: boolean;
  contactStart: string;
  contactEnd: string;
  quietUntil: number;
  pauseCalls: boolean;
  pauseBubbles: boolean;
  pauseGreetings: boolean;
  meeting: boolean;
  contactTopics: ContactTopic[];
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
  /** 内心 OS 小气泡开关（纯本地、不朗读、不进历史；默认开） */
  innerOs: boolean;
  /** 聊天回复下方「她想起了…」记忆来源提示开关（默认开） */
  memorySources: boolean;
  /** 摄像头手势互动开关（挥手/比心/手掌停下/指向看屏；受 fun.petTouch.enabled 总开关约束，默认开） */
  cameraGestures: boolean;
  /** 旧偏好会整份落盘。只有用户实际操作过开关才能启用这两个新增入口。 */
  cameraGesturesConfigured?: boolean;
  voiceCapsuleConfigured?: boolean;
  /** A3「她的今天」本机轻日记开关（默认开；关闭后不生成新日记并隐藏日记入口） */
  diary: boolean;
  /** C3「我们的小日报」纯文字摘要卡开关（默认开；关闭后隐藏） */
  dailyGazette: boolean;
  /** B3「她的信 / 留言条」本机留言开关（默认开；关闭后不生成新小纸条） */
  letters: boolean;
  /** B4「纪念日与共同回忆」轻提醒开关（默认开；关闭后不提醒） */
  anniversaryReminders: boolean;
  /** A8 桌面/舞台底部语音胶囊开关（默认开，可关闭零残留） */
  voiceCapsule: boolean;
  /** B1「一起听一会儿」陪听功能总开关（默认开启，但仅用户主动点「陪我听」才启动，绝不自动播歌或自动启动） */
  listenAlong: boolean;
  /** 本机历史回顾入口，关闭后不再选取或展示。 */
  memoryCallback: boolean;
  /** 每日三件小事与轻事件入口开关（默认开启；关闭后隐藏入口且不记录，无惩罚） */
  smallThings: boolean;
  /** 好感与信任数值展示开关（默认开启；关闭仅隐藏展示，不影响现有功能与正常互动） */
  relationship: boolean;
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
  contactMode: 'normal',
  invitations: false,
  contactStart: '08:00',
  contactEnd: '22:00',
  quietUntil: 0,
  pauseCalls: false,
  pauseBubbles: false,
  pauseGreetings: false,
  meeting: false,
  contactTopics: ['time'],
  idleGreeting: false,
  keepAlive: true,
  persistentNotification: true,
  dndStart: '22:00',
  dndEnd: '08:00',
  vibration: true,
  showSubtitles: true,
  innerOs: true,
  memorySources: true,
  cameraGestures: true,
  diary: true,
  dailyGazette: true,
  letters: true,
  anniversaryReminders: true,
  voiceCapsule: true,
  listenAlong: true,
  memoryCallback: true,
  smallThings: true,
  relationship: true,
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
  const stored = getStorageJson<Partial<AppPrefs> & { invitationOwner?: string }>(KEY, {});
  const { invitationOwner, ...prefs } = stored ?? {};
  // Only the profile that explicitly opted in may initiate on this device.
  return { ...DEFAULTS, ...prefs,
    diary: prefs.diary === undefined || prefs.diary === true,
    dailyGazette: prefs.dailyGazette === undefined || prefs.dailyGazette === true,
    letters: prefs.letters === undefined || prefs.letters === true,
    anniversaryReminders: prefs.anniversaryReminders === undefined || prefs.anniversaryReminders === true,
    cameraGestures: prefs.cameraGestures === undefined || prefs.cameraGestures === true,
    voiceCapsule: prefs.voiceCapsule === undefined || prefs.voiceCapsule === true,
    listenAlong: prefs.listenAlong === undefined || prefs.listenAlong === true,
    memoryCallback: prefs.memoryCallback === undefined || prefs.memoryCallback === true,
    smallThings: prefs.smallThings === undefined || prefs.smallThings === true,
    relationship: prefs.relationship === undefined || prefs.relationship === true,
    invitations: !!invitationOwner && invitationOwner === contactProfile() };
}

export function gesturesEnabled(p = getPrefs()) {
  return p.cameraGesturesConfigured === true && p.cameraGestures === true;
}

export function capsuleEnabled(p = getPrefs()) {
  return p.voiceCapsuleConfigured === true && p.voiceCapsule === true;
}

export async function stopTransferDelivery() {
  const next = { ...getPrefs(), invitations: false, invitationOwner: '' };
  await setStorageJson(KEY, next, true);
  for (const fn of listeners) fn(next);
  return !getPrefs().invitations;
}

export function setPrefs(patch: Partial<AppPrefs>): AppPrefs {
  const stored = getStorageJson<{ invitationOwner?: string }>(KEY, {});
  const invitationOwner = patch.invitations === undefined ? stored?.invitationOwner :
    patch.invitations ? contactProfile() : '';
  const next = { ...getPrefs(), ...patch, invitations: !!invitationOwner && invitationOwner === contactProfile() };
  if (typeof patch.cameraGestures === 'boolean') next.cameraGesturesConfigured = true;
  if (typeof patch.voiceCapsule === 'boolean') next.voiceCapsuleConfigured = true;
  setStorageJson(KEY, { ...next, invitationOwner });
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

export function contactPolicy(p = getPrefs()) {
  return {
    mode: p.contactMode, enabled: p.invitations,
    start: toMinutes(p.contactStart) ?? -1, end: toMinutes(p.contactEnd) ?? -1,
    quiet: p.dndStart + '-' + p.dndEnd, until: p.quietUntil, meeting: p.meeting,
    calls: !p.pauseCalls, bubbles: !p.pauseBubbles, greeting: p.idleGreeting && !p.pauseGreetings && (p.contactMode !== 'active' || p.contactTopics.length > 0),
  };
}
