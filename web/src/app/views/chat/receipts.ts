import {
  STAGE_LONER_HOLD_MS,
  STAGE_TAP_MAX_DURATION_MS,
} from './stageTapTouch';

/**
 * Alpha8 P0-A 回执与交互映射纯逻辑模块（R01–R12）。
 *
 * 严格遵循 docs/art/alpha8-p0-a/mapping/HANDOFF.md 与 interaction-map.json：
 * 1. 先判事件：同一指针序列只结算一项；越过拖动阈值永久取消摸/戳候选；取消/失焦不补点。
 * 2. 再取本装：default / christmas 候选严格隔离，christmas 绝不向 default 借用片段、姿态、视线、表情或午景。
 * 3. 先落静态：片段不可用或静态优先时回退本装表情/姿态，仍缺则只留文字回执（ok: true，不报错）。
 * 4. 最后动效：reducedMotion / lowPower / speaking / inCall 时不播片段；speaking / inCall 仅给文字回执，不切走口型。
 * 5. 五枚图标（pet / tap / wave / heart / move）仅固定绑定 R01–R05；R06–R09/R12 永远无图标；
 *    R10/R11 无默认图标（缺图标绝不占位）。
 */

export type ReceiptId =
  | 'R01'
  | 'R02'
  | 'R03'
  | 'R04'
  | 'R05'
  | 'R06'
  | 'R07'
  | 'R08'
  | 'R09'
  | 'R10'
  | 'R11'
  | 'R12';

export type ReceiptIconId = 'pet' | 'tap' | 'wave' | 'heart' | 'move';
export type ReceiptSkin = 'default' | 'christmas';

export const RECEIPT_ICON_WEB_BASE = '/stickers/receipt';

export const RECEIPT_ICON_IDS: readonly ReceiptIconId[] = Object.freeze([
  'pet',
  'tap',
  'wave',
  'heart',
  'move',
]);

export const RECEIPT_IDS: readonly ReceiptId[] = Object.freeze([
  'R01',
  'R02',
  'R03',
  'R04',
  'R05',
  'R06',
  'R07',
  'R08',
  'R09',
  'R10',
  'R11',
  'R12',
]);

export function toReceiptWebIconPath(sourceIconPath: string | null | undefined): string | null {
  if (!sourceIconPath) return null;
  const match = /^icons\/([a-z0-9_-]+\.webp)$/.exec(sourceIconPath.trim());
  if (!match) return null;
  return `${RECEIPT_ICON_WEB_BASE}/${match[1]}`;
}

export interface ReceiptSpec {
  readonly id: ReceiptId;
  readonly title: string;
  readonly trigger: string;
  readonly feedback: string;
  readonly iconId: ReceiptIconId | null;
  /** Web 公开静态路径（如 /stickers/receipt/pet.webp）或 null */
  readonly iconPath: string | null;
  /** 交付包原始相对路径（如 icons/pet.webp）或 null，供测试与 interaction-map.json 对齐 */
  readonly sourceIconPath: string | null;
  readonly iconReuse: string | null;
  readonly reuseFrom: readonly ReceiptId[];
  readonly default: readonly string[];
  readonly christmas: readonly string[];
  readonly clipCooldownMs: Readonly<Record<string, number>>;
  readonly usage: string;
  readonly fallback: string;
  readonly interrupt: string;
  readonly cooldown: string;
  readonly placement: string;
}

export const RECEIPTS: readonly ReceiptSpec[] = Object.freeze([
  Object.freeze({
    id: 'R01',
    title: '桌宠·摸头',
    trigger: '在头部热区按下并轻抚，未越拖动阈值，在区内松开。',
    feedback: '收到轻抚',
    iconId: 'pet',
    iconPath: '/stickers/receipt/pet.webp',
    sourceIconPath: 'icons/pet.webp',
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['pet_react', 'happy']),
    christmas: Object.freeze(['xmas_happy']),
    clipCooldownMs: Object.freeze({ pet_react: 20000 }),
    usage: '一次手势只结算一次。D 可播轻抚后落开心；X 直接开心。',
    fallback: '片不可用就用本装开心静态；仍缺只写「收到」。',
    interrupt: '离区、取消或转拖动撤销候选，不转戳；发声让位。',
    cooldown: '同次抚动不重入；冷却内只更新回执。',
    placement: '放在头部热区外的下角，远离发梢和圣诞帽。',
  }),
  Object.freeze({
    id: 'R02',
    title: '桌宠·戳',
    trigger: '非头部有效区内短点并原区松开，未转长按或拖动。',
    feedback: '轻一点',
    iconId: 'tap',
    iconPath: '/stickers/receipt/tap.webp',
    sourceIconPath: 'icons/tap.webp',
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['poke_react', 'annoyed']),
    christmas: Object.freeze(['xmas_annoyed']),
    clipCooldownMs: Object.freeze({ poke_react: 15000 }),
    usage: 'D 可播短反应，落本装不悦；与摸头分开。',
    fallback: '本装不悦静态；再缺保留「轻一点」。',
    interrupt: '按住移走、失焦、取消、拖动均不结算；发声让位。',
    cooldown: '连点合并到一槽；冷却内不排队。',
    placement: '贴窗侧下栏，不跟随指尖，不挡下次点按。',
  }),
  Object.freeze({
    id: 'R03',
    title: '桌宠·招手',
    trigger: '点击问候按钮或主动挥手入口，收到明确手动事件。',
    feedback: '你好呀',
    iconId: 'wave',
    iconPath: '/stickers/receipt/wave.webp',
    sourceIconPath: 'icons/wave.webp',
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['wave_hello', 'happy/pose-wave']),
    christmas: Object.freeze(['xmas_happy/pose-wave']),
    clipCooldownMs: Object.freeze({ wave_hello: 60000 }),
    usage: '本装挥手整图可单用。D 可先播问候，片尾 happy 后再选姿态；不叠闭眼片。',
    fallback: '本装挥手整图；无图只写「你好呀」。',
    interrupt: '两入口同一事件去重；通话或发声只给回执，不切走口型。',
    cooldown: '新问候在冷却内仍确认，不重播。',
    placement: '放挥手的对侧，留出指尖至框边的空间。',
  }),
  Object.freeze({
    id: 'R04',
    title: '桌宠·比心',
    trigger: '用户明确选择比心，动作已提交。',
    feedback: '收到心意',
    iconId: 'heart',
    iconPath: '/stickers/receipt/heart.webp',
    sourceIconPath: 'icons/heart.webp',
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['shy_react', 'blush/pose-shy-clasp']),
    christmas: Object.freeze(['xmas_blush/pose-shy-clasp']),
    clipCooldownMs: Object.freeze({ shy_react: 20000 }),
    usage: '用本装害羞合手静态。D 可先播害羞，片尾 blush 后再选姿态。只确认收到，不代表角色回比心。',
    fallback: '无合适姿态时只写「收到心意」，不借挥手或虚构手势。',
    interrupt: '发声、通话或新操作打断片段；撤销选择不确认。',
    cooldown: '同一选择一次；冷却内只更新文字与符号。',
    placement: '回执放合手区侧边，心形不贴在手上。',
  }),
  Object.freeze({
    id: 'R05',
    title: '桌宠·拖动',
    trigger: '按下后越过宿主拖动阈值并取得拖动权；松开提交，取消回滚。',
    feedback: '移动中',
    iconId: 'move',
    iconPath: '/stickers/receipt/move.webp',
    sourceIconPath: 'icons/move.webp',
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['normal']),
    christmas: Object.freeze(['xmas_normal']),
    clipCooldownMs: Object.freeze({}),
    usage: '冻结本装静态，只移窗体。释放时限制在可见边界，确认后可写「已移动」；取消写「已取消」并恢复原位。结束恢复当前有效状态。',
    fallback: '无法拖动则固定窗位或提供应用内定位，提示「位置固定」；不能报告移动成功。',
    interrupt: '一旦越阈值就清摸头与戳候选；失焦按取消收尾，松开不补点。',
    cooldown: '无片段冷却；每次拖动一次开始、一次收尾，移动采样不刷回执。',
    placement: '放在与指针相反的窗角，避开指尖、路径与预计落点；空间不够只留远侧文字或松开后再提示。',
  }),
  Object.freeze({
    id: 'R06',
    title: '主动陪伴·休息提醒',
    trigger: '已开启提醒且久坐到时；非通话、非静默、非勿扰，允许提醒。',
    feedback: '休息一下吧',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['yawn_tired', 'stretch', 'eyes_closed']),
    christmas: Object.freeze(['xmas_eyes_closed']),
    clipCooldownMs: Object.freeze({ yawn_tired: 120000, stretch: 60000 }),
    usage: '先出可关闭文字，配本装闭眼。D 可择一播，均从 eyes_closed 到 normal，不连播。',
    fallback: '缺片只留同装静态与可关闭文字；不满足条件则静默。',
    interrupt: '输入、发声、通话、勿扰开始即停；拒绝或关闭后本轮不再提醒。',
    cooldown: '建议主动间隔：哈欠 30–45 分钟、伸展 15–20 分钟；与片段冷却同时满足，非清单值。',
    placement: '次要提示条，不占字幕或主操作位，关闭键独立可点。',
  }),
  Object.freeze({
    id: 'R07',
    title: '小动作与表情',
    trigger: '前台可见、空闲且静默等待结束；无输入、发声、专注或敏感采集。',
    feedback: '陪着你',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze([
      'idle_glance',
      'idle_fidget',
      'gaze.left',
      'gaze.center',
      'gaze.right',
      'normal',
    ]),
    christmas: Object.freeze(['xmas_normal']),
    clipCooldownMs: Object.freeze({ idle_glance: 90000, idle_fidget: 120000 }),
    usage: '默认静默，短句只供已有状态栏。D 二选一轻反应，或兼容静态时单独换左、中、右视线整图；不作眼片。X 仅站姿。',
    fallback: '低电、缺组或无候选就保持本装静态，不造空闲循环。',
    interrupt: '输入、拖动、锁屏、失去可见性、发声或采集即停，重新等待。',
    cooldown: '相邻两次不重复；建议过滤最近两条、20% 空选、半小时大动作至多 10 次，无合格项则留空。',
    placement: '视线与人物同锚等比替换，状态字留边栏，不弹气泡。',
  }),
  Object.freeze({
    id: 'R08',
    title: '专注陪伴',
    trigger: '专注状态确认进入、计时更新、退出；仅前台可见方负责展示。',
    feedback: '专注中',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['focus_enter', 'normal/pose-sit', 'focus_write_loop', 'focus_exit']),
    christmas: Object.freeze(['xmas_normal']),
    clipCooldownMs: Object.freeze({ focus_write_loop: 0 }),
    usage: 'D 进入和退出可选对应转场，计时中坐姿只用 full，禁眼口叠片；可选书写往返。X 仅站姿静态。计时独立，退出确认写「专注结束」。',
    fallback: '转场或循环失败保留静态与计时；坐姿缺失不拼接，保留同装可用站姿或只显计时。',
    interrupt: '退出立即停书写；发声切兼容站姿，后台停画面，不因此清计时。',
    cooldown: '同一会话仅一个循环，进出各一次；零冷却不表示重复启动。',
    placement: '计时放侧栏或上方独立区，不盖桌沿、手、脸和帽顶。',
  }),
  Object.freeze({
    id: 'R09',
    title: '场景与昼夜',
    trigger: '选择书桌、休息区或时段，场景和时段键在当前装有效。',
    feedback: '场景已切换',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze([
      'scene_switch',
      'day_night',
      'backgrounds.desk.noon',
      'backgrounds.desk.night',
      'backgrounds.lounge.noon',
      'backgrounds.lounge.night',
      'bgLoop',
    ]),
    christmas: Object.freeze(['backgrounds.desk.night', 'backgrounds.lounge.night']),
    clipCooldownMs: Object.freeze({}),
    usage: '先备静景，成功后才确认。D 换地点可用 scene_switch，单换时段用 day_night；仅默认书桌夜景可选 bgLoop。X 两处仅夜景，不给午景入口。',
    fallback: '无视频静切；无匹配保留本装原景，显示「场景未变」。',
    interrupt: '连切只提交最后一次，忽略旧加载结果；离开默认书桌夜景先停循环。',
    cooldown: '无片段冷却；同目标去重，切换中不叠转场。',
    placement: '背景铺在角色后，竖图横窗等比裁切；场景名放顶侧安全区。',
  }),
  Object.freeze({
    id: 'R10',
    title: '红手机框',
    trigger: '展开手机视图或接到当前交互的有效回执。',
    feedback: '已展开',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: '仅同步真实 R01–R05 回执时沿用源图标与文字，移动时仍须避落点；展开本身不用。',
    reuseFrom: Object.freeze(['R01', 'R02', 'R03', 'R04', 'R05'] as const),
    default: Object.freeze(['normal', 'happy']),
    christmas: Object.freeze(['xmas_normal']),
    clipCooldownMs: Object.freeze({}),
    usage: '展开确认后显示短句；互动时沿用源事件文字。D 常态或开心，X 常态；红边与文字独立，外部框图见附表。',
    fallback: '外框不可用用纯色窄红边；再窄则无框，保留返回、文字状态和字幕。',
    interrupt: '收起清回执；旋转或字号改变重排，通话时不覆盖人物口型。',
    cooldown: '无片段冷却；同一回执只展示一次，不触发新互动。',
    placement: '返回独占安全区，状态放窗内远离孔沿的一角；避脸和字幕，大字先撤符号。',
  }),
  Object.freeze({
    id: 'R11',
    title: '桌面组件',
    trigger: '添加小或中组件、获准刷新状态、点击可用入口。',
    feedback: '打开应用',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: '仅未锁屏、获准刷新且仍有效的公开问候可借 R03 的 wave；无时效保证时仅文字。',
    reuseFrom: Object.freeze(['R03'] as const),
    default: Object.freeze(['happy/pose-wave', 'normal']),
    christmas: Object.freeze(['xmas_normal']),
    clipCooldownMs: Object.freeze({}),
    usage: '固定本装静态海报；D 常态或问候挥手，X 常态。只显示获准公开的状态，如「专注中」；短句作入口标签。',
    fallback: '无底板用系统底色；不能合图用系统文字组件，跳转不可用则隐藏入口。',
    interrupt: '锁屏去私人内容，撤权或移除即停刷新；旧状态不得覆盖新状态。',
    cooldown: '无片段冷却；按宿主刷新额度合并更新，无常驻动画。',
    placement: '小方图文分行，中横文字旁排；不横拉机身，不裁帽顶和手。',
  }),
  Object.freeze({
    id: 'R12',
    title: '衣装切换',
    trigger: '用户主动选择另一套已获准衣装，目标同档整组就绪才提交。',
    feedback: '衣装已切换',
    iconId: null,
    iconPath: null,
    sourceIconPath: null,
    iconReuse: null,
    reuseFrom: Object.freeze([]),
    default: Object.freeze(['skin_switch', 'normal']),
    christmas: Object.freeze(['xmas_normal', 'xmas_happy/pose-wave']),
    clipCooldownMs: Object.freeze({}),
    usage: '优先直切目标常态；X 问候态可选本装挥手。D 的 skin_switch 仅供明确获准的独立外层遮切，默认关闭，不是 X 资源；切换成功才提示。',
    fallback: '转场不可用则静切；缺授权、缺档或目标组不全保留整套原装，提示「衣装未变」。',
    interrupt: '提交前停旧片、视线与背景循环；角色和背景一起切，丢弃过期结果。X 不发起任何 D 回退请求。',
    cooldown: '无片段冷却；重复选择不重载，连切只认最后目标。',
    placement: '选择器放窗外侧或底栏，不遮角色预览；状态字留在转场层之上。',
  }),
]);

export const RECEIPT_MAP: Readonly<Record<ReceiptId, ReceiptSpec>> = Object.freeze(
  Object.fromEntries(RECEIPTS.map((item) => [item.id, item])) as Record<ReceiptId, ReceiptSpec>,
);

/** D 清单 9 条角色片段冷却时长（ms），与 interaction-map.json 完全一致 */
export const RECEIPT_CLIP_COOLDOWN_MS: Readonly<Record<string, number>> = Object.freeze({
  pet_react: 20000,
  poke_react: 15000,
  wave_hello: 60000,
  shy_react: 20000,
  yawn_tired: 120000,
  stretch: 60000,
  idle_glance: 90000,
  idle_fidget: 120000,
  focus_write_loop: 0,
});

const CHARACTER_CLIP_IDS: ReadonlySet<string> = new Set(Object.keys(RECEIPT_CLIP_COOLDOWN_MS));

const OUTER_VIDEO_IDS: ReadonlySet<string> = new Set([
  'focus_enter',
  'focus_exit',
  'scene_switch',
  'day_night',
  'skin_switch',
  'bgLoop',
]);

/** 仅允许 full 整帧、严格禁止叠眼/叠口的姿态（如 normal/pose-sit，即使 manifest 标 layered 也不可叠层） */
const FULL_ONLY_POSES: ReadonlySet<string> = new Set(['normal/pose-sit', 'pose-sit']);

/** 闭眼叠层为空的姿态（不叠闭眼片） */
const NO_EYE_OVERLAY_POSES: ReadonlySet<string> = new Set([
  'normal/pose-sit',
  'pose-sit',
  'happy/pose-wave',
  'xmas_happy/pose-wave',
  'pose-wave',
]);

/**
 * 判定给定姿态是否属于「仅 full、禁眼口叠片」（HANDOFF R08：normal/pose-sit 只有 full，绝不叠眼口）。
 */
export function isFullOnlyPose(poseOrExprPose: string | null | undefined): boolean {
  const key = (poseOrExprPose ?? '').trim();
  if (!key) return false;
  if (FULL_ONLY_POSES.has(key)) return true;
  const slash = key.indexOf('/');
  if (slash >= 0) {
    const posePart = key.slice(slash + 1).trim();
    return FULL_ONLY_POSES.has(posePart);
  }
  return false;
}

/**
 * 判定给定姿态是否允许叠眼/叠口：
 * - `normal/pose-sit`：眼口全禁（只用 full）
 * - `happy/pose-wave` / `xmas_happy/pose-wave`：闭眼槽为空，不叠闭眼片
 */
export function poseOverlayPolicy(
  poseOrExprPose: string | null | undefined,
  files?: {
    eyesClosed?: string | null;
    mouthSmall?: string | null;
    mouthOpen?: string | null;
  },
): { fullOnly: boolean; allowEyesOverlay: boolean; allowMouthOverlay: boolean } {
  const key = (poseOrExprPose ?? '').trim();
  if (isFullOnlyPose(key)) {
    return { fullOnly: true, allowEyesOverlay: false, allowMouthOverlay: false };
  }
  const allowEyesBySpec = !NO_EYE_OVERLAY_POSES.has(key);
  const allowEyes = files ? allowEyesBySpec && Boolean(files.eyesClosed) : allowEyesBySpec;
  const allowMouth = files ? Boolean(files.mouthSmall || files.mouthOpen) : true;
  return {
    fullOnly: !allowEyes && !allowMouth,
    allowEyesOverlay: allowEyes,
    allowMouthOverlay: allowMouth,
  };
}

function isDotAssetCandidate(candidate: string): boolean {
  return candidate.includes('.');
}

function isCharacterClipCandidate(candidate: string): boolean {
  return CHARACTER_CLIP_IDS.has(candidate);
}

function isOuterVideoCandidate(candidate: string): boolean {
  return OUTER_VIDEO_IDS.has(candidate);
}

function parseExpressionCandidate(
  candidate: string,
): { expression: string; pose?: string } | null {
  if (!candidate || isCharacterClipCandidate(candidate) || isOuterVideoCandidate(candidate) || isDotAssetCandidate(candidate)) {
    return null;
  }
  const slash = candidate.indexOf('/');
  if (slash >= 0) {
    const expression = candidate.slice(0, slash).trim();
    const pose = candidate.slice(slash + 1).trim();
    if (!expression || !pose) return null;
    return { expression, pose };
  }
  return { expression: candidate.trim() };
}

function fallbackTextForMissingAssets(spec: ReceiptSpec): string {
  switch (spec.id) {
    case 'R01':
      return '收到';
    case 'R09':
      return '场景未变';
    case 'R12':
      return '衣装未变';
    default:
      return spec.feedback;
  }
}

export interface ReceiptRuntimeOptions {
  now?: () => number;
  cooldowns?: Readonly<Record<string, number>>;
}

export interface ReceiptRuntime {
  /** 返回 clipId 当前是否允许播放（冷却中或 0 冷却同会话已启动则返回 false） */
  allowClip(clipId: string, at?: number, sessionKey?: string): boolean;
  /** 记录 clipId 刚启动，进入冷却或锁定 0 冷却会话 */
  markClip(clipId: string, at?: number, sessionKey?: string): void;
  /** 结束 0 冷却循环片段（如 focus_write_loop）的当前会话，允许下一次专注重新启动 */
  endClipSession(clipId: string): void;
  /** 查询距离冷却结束的剩余毫秒数（0 表示未在冷却中） */
  remainingCooldownMs(clipId: string, at?: number): number;
  /** 同事件去重（如 R03 按钮+手势双入口短窗去重），返回 true 表示首次放行、false 表示重复拦截 */
  dedupeEvent(eventKey: string, at?: number, windowMs?: number): boolean;
  /** 清空全部冷却、活跃会话与去重记录 */
  reset(): void;
}

const DEFAULT_SESSION_KEY = '__default_session__';
const DEFAULT_EVENT_DEDUPE_WINDOW_MS = 350;

/**
 * 回执与片段冷却运行时（纯逻辑、可注入时钟）：
 * - 按 interaction-map.json 的 clipCooldownMs 控制冷却（冷却内不重播不排队）
 * - 0 冷却片段（focus_write_loop）同一会话内绝不重复启动，需 endClipSession 或换 sessionKey 才可重启
 * - 时钟回拨（at < lastAt）自动放行，避免卡死
 */
export function createReceiptRuntime(opts: ReceiptRuntimeOptions = {}): ReceiptRuntime {
  const nowFn = opts.now ?? (() => Date.now());
  const cooldowns: Record<string, number> = {
    ...RECEIPT_CLIP_COOLDOWN_MS,
    ...(opts.cooldowns ?? {}),
  };

  const lastPlayedAt = new Map<string, number>();
  const activeZeroCooldownSessions = new Map<string, string>();
  const recentEvents = new Map<string, number>();

  function getCooldownMs(clipId: string): number {
    const raw = cooldowns[clipId];
    return typeof raw === 'number' && Number.isFinite(raw) && raw >= 0 ? raw : 0;
  }

  function allowClip(clipId: string, at?: number, sessionKey = DEFAULT_SESSION_KEY): boolean {
    const key = clipId.trim();
    if (!key) return false;
    const cooldownMs = getCooldownMs(key);
    if (cooldownMs === 0) {
      const active = activeZeroCooldownSessions.get(key);
      return active === undefined || active !== sessionKey;
    }
    const prev = lastPlayedAt.get(key);
    if (prev === undefined) return true;
    const ts = at ?? nowFn();
    if (ts < prev) return true;
    return ts - prev >= cooldownMs;
  }

  function markClip(clipId: string, at?: number, sessionKey = DEFAULT_SESSION_KEY): void {
    const key = clipId.trim();
    if (!key) return;
    const ts = at ?? nowFn();
    lastPlayedAt.set(key, ts);
    if (getCooldownMs(key) === 0) {
      activeZeroCooldownSessions.set(key, sessionKey);
    }
  }

  function endClipSession(clipId: string): void {
    const key = clipId.trim();
    if (!key) return;
    activeZeroCooldownSessions.delete(key);
  }

  function remainingCooldownMs(clipId: string, at?: number): number {
    const key = clipId.trim();
    if (!key) return 0;
    const cooldownMs = getCooldownMs(key);
    if (cooldownMs <= 0) return 0;
    const prev = lastPlayedAt.get(key);
    if (prev === undefined) return 0;
    const ts = at ?? nowFn();
    if (ts < prev) return 0;
    return Math.max(0, cooldownMs - (ts - prev));
  }

  function dedupeEvent(
    eventKey: string,
    at?: number,
    windowMs = DEFAULT_EVENT_DEDUPE_WINDOW_MS,
  ): boolean {
    const key = eventKey.trim();
    if (!key) return false;
    const ts = at ?? nowFn();
    const prev = recentEvents.get(key);
    if (prev !== undefined && ts >= prev && ts - prev < Math.max(0, windowMs)) {
      return false;
    }
    recentEvents.set(key, ts);
    return true;
  }

  function reset(): void {
    lastPlayedAt.clear();
    activeZeroCooldownSessions.clear();
    recentEvents.clear();
  }

  return {
    allowClip,
    markClip,
    endClipSession,
    remainingCooldownMs,
    dedupeEvent,
    reset,
  };
}

export const defaultReceiptRuntime: ReceiptRuntime = createReceiptRuntime();

export function resetReceiptRuntime(): void {
  defaultReceiptRuntime.reset();
}

export interface ResolveReceiptContext {
  skin: ReceiptSkin;
  reducedMotion?: boolean;
  lowPower?: boolean;
  speaking?: boolean;
  inCall?: boolean;
  runtime?: ReceiptRuntime;
  nowMs?: number;
  sessionKey?: string;
  iconAvailable?: (iconPath: string, iconId: ReceiptIconId) => boolean;
  clipAvailable?: (clipId: string, skin: ReceiptSkin) => boolean;
  expressionAvailable?: (expr: string, skin: ReceiptSkin) => boolean;
  assetAvailable?: (assetId: string, skin: ReceiptSkin) => boolean;
  /** 显式覆盖回执短句（如 R05 已移动/已取消/位置固定、R08 专注结束、R09 场景未变、R12 衣装未变） */
  textOverride?: string;
}

export interface ResolvedReceipt {
  ok: boolean;
  id: ReceiptId;
  skin: ReceiptSkin;
  text: string;
  iconId: ReceiptIconId | null;
  iconPath: string | null;
  clip?: string;
  expression?: string;
  pose?: string;
  /** 为 true 时表示所选姿态（如 normal/pose-sit）仅用 full 整帧、严禁叠眼口 */
  fullOnlyPose?: boolean;
  /** 非角色表情/片段的静态资源键（如 backgrounds.desk.night / gaze.left） */
  asset?: string;
  staticOnly: boolean;
  /** speaking / inCall 或全资源缺失时为 true：仅展示文字/图标回执，不改角色表情或口型 */
  textOnly: boolean;
  reason?: string;
}

/**
 * 按 HANDOFF 规则解析单条 R01–R12 回执：
 * - 同装严格隔离：christmas 只查 christmas 候选，绝不借用 default 片段/视线/姿态/表情/午景；
 * - speaking / inCall：只给文字/图标回执，不播片段不切口型；
 * - reducedMotion / lowPower：staticOnly=true，不播片段，直接落本装静态或纯文字；
 * - 候选回退：本装可用片段（且未在冷却）→ 本装表情/姿态（expr/pose-xxx）→ 本装静态资源 → 纯文字（仍 ok: true）。
 */
export function resolveReceipt(
  id: ReceiptId,
  ctx: ResolveReceiptContext,
): ResolvedReceipt {
  const skin: ReceiptSkin = ctx.skin === 'christmas' ? 'christmas' : 'default';
  const spec = RECEIPT_MAP[id];
  if (!Object.prototype.hasOwnProperty.call(RECEIPT_MAP, id)) {
    return {
      ok: false,
      id,
      skin,
      text: '',
      iconId: null,
      iconPath: null,
      staticOnly: true,
      textOnly: true,
      reason: 'unknown-receipt',
    };
  }

  // R01-R05 固定图标（文件不可用时撤图不占位）；R06-R09/R12 与 R10/R11 无默认图标
  let iconId: ReceiptIconId | null = null;
  let iconPath: string | null = null;
  if (spec.iconId && spec.iconPath) {
    const okIcon = ctx.iconAvailable ? ctx.iconAvailable(spec.iconPath, spec.iconId) : true;
    if (okIcon) {
      iconId = spec.iconId;
      iconPath = spec.iconPath;
    }
  }

  const baseText = ctx.textOverride?.trim() || spec.feedback;
  const voiceActive = Boolean(ctx.speaking || ctx.inCall);
  const reducedOrLowPower = Boolean(ctx.reducedMotion || ctx.lowPower);
  const staticOnly = voiceActive || reducedOrLowPower;

  // 通话或发声优先：只给回执，绝不播片段也不切走实时口型
  if (voiceActive) {
    return {
      ok: true,
      id: spec.id,
      skin,
      text: baseText,
      iconId,
      iconPath,
      staticOnly: true,
      textOnly: true,
      reason: ctx.inCall ? 'in-call' : 'speaking',
    };
  }

  // 同装约束：只取当前皮肤自己的候选列表，绝不回读另一套皮肤
  const candidates = skin === 'christmas' ? spec.christmas : spec.default;

  // 1) 静态表情/姿态候选（本装）
  let pickedExpr: string | undefined;
  let pickedPose: string | undefined;
  let pickedFullOnly = false;
  for (const cand of candidates) {
    const parsed = parseExpressionCandidate(cand);
    if (!parsed) continue;
    // 二次防线：christmas 绝不接受非 xmas_ 表情
    if (skin === 'christmas' && !parsed.expression.startsWith('xmas_')) continue;
    const avail = ctx.expressionAvailable ? ctx.expressionAvailable(cand, skin) : true;
    if (!avail) continue;
    pickedExpr = parsed.expression;
    pickedPose = parsed.pose;
    pickedFullOnly = isFullOnlyPose(cand);
    break;
  }

  // 2) 非表情类静态资源候选（如 backgrounds.* / gaze.*）
  let pickedAsset: string | undefined;
  for (const cand of candidates) {
    if (!isDotAssetCandidate(cand)) continue;
    // 二次防线：christmas 无 gaze 与午景
    if (skin === 'christmas' && (cand.startsWith('gaze.') || cand.endsWith('.noon'))) continue;
    const checker = ctx.assetAvailable ?? ctx.expressionAvailable;
    const avail = checker ? checker(cand, skin) : true;
    if (!avail) continue;
    pickedAsset = cand;
    break;
  }

  // 3) 角色片段候选（仅在 !staticOnly 且 default 皮肤允许；X 无任何片段）
  let pickedClip: string | undefined;
  let skippedByCooldown = false;
  if (!staticOnly && skin === 'default') {
    for (const cand of candidates) {
      if (!isCharacterClipCandidate(cand)) continue;
      const avail = ctx.clipAvailable ? ctx.clipAvailable(cand, skin) : true;
      if (!avail) continue;
      if (ctx.runtime && !ctx.runtime.allowClip(cand, ctx.nowMs, ctx.sessionKey)) {
        skippedByCooldown = true;
        continue;
      }
      pickedClip = cand;
      break;
    }
  }

  if (pickedClip) {
    return {
      ok: true,
      id: spec.id,
      skin,
      text: baseText,
      iconId,
      iconPath,
      clip: pickedClip,
      ...(pickedExpr ? { expression: pickedExpr } : {}),
      ...(pickedPose ? { pose: pickedPose } : {}),
      ...(pickedFullOnly ? { fullOnlyPose: true } : {}),
      staticOnly: false,
      textOnly: false,
    };
  }

  const staticReason = ctx.reducedMotion
    ? 'reduced-motion'
    : ctx.lowPower
      ? 'low-power'
      : skippedByCooldown
        ? 'clip-cooldown'
        : skin === 'christmas'
          ? 'skin-static-only'
          : undefined;

  if (pickedExpr) {
    return {
      ok: true,
      id: spec.id,
      skin,
      text: baseText,
      iconId,
      iconPath,
      expression: pickedExpr,
      ...(pickedPose ? { pose: pickedPose } : {}),
      ...(pickedFullOnly ? { fullOnlyPose: true } : {}),
      staticOnly: true,
      textOnly: false,
      ...(staticReason ? { reason: staticReason } : {}),
    };
  }

  if (pickedAsset) {
    return {
      ok: true,
      id: spec.id,
      skin,
      text: baseText,
      iconId,
      iconPath,
      asset: pickedAsset,
      staticOnly: true,
      textOnly: false,
      ...(staticReason ? { reason: staticReason } : {}),
    };
  }

  // 所有视觉候选均不可用：优雅降级为纯文字回执（仍 ok: true，不报错）
  return {
    ok: true,
    id: spec.id,
    skin,
    text: ctx.textOverride?.trim() || fallbackTextForMissingAssets(spec),
    iconId: null,
    iconPath: null,
    staticOnly: true,
    textOnly: true,
    reason: 'fallback-text-only',
  };
}

/**
 * R10（红手机框）与 R11（桌面组件）的条件复用图标判定：
 * - R10/R11 默认绝不配图标；
 * - 仅在满足各自 HANDOFF 条件且源行位于 reuseFrom 白名单时，才允许借用源图标路径。
 */
export function resolveConditionalReuseIcon(
  targetId: 'R10' | 'R11',
  sourceId: ReceiptId | null | undefined,
  conditions: {
    /** R10: 正在同步真实的 R01-R05 回执，且大字模式未要求撤图 */
    syncingRealReceipt?: boolean;
    largeTextDropIcon?: boolean;
    /** R11: 未锁屏、已获准刷新且当前公开问候仍在有效期内 */
    unlocked?: boolean;
    refreshAuthorized?: boolean;
    greetingValid?: boolean;
  } = {},
): { iconId: ReceiptIconId; iconPath: string } | null {
  if (!sourceId) return null;
  const target = RECEIPT_MAP[targetId];
  if (!target.reuseFrom.includes(sourceId)) return null;
  const source = RECEIPT_MAP[sourceId];
  if (!source?.iconId || !source.iconPath) return null;

  if (targetId === 'R10') {
    if (!conditions.syncingRealReceipt || conditions.largeTextDropIcon) return null;
    return { iconId: source.iconId, iconPath: source.iconPath };
  }
  if (targetId === 'R11') {
    if (!conditions.unlocked || !conditions.refreshAuthorized || !conditions.greetingValid) {
      return null;
    }
    return { iconId: source.iconId, iconPath: source.iconPath };
  }
  return null;
}

export type PointerZone = 'head' | 'body' | 'outside';
export type PointerSequenceOutcome = 'pet' | 'poke' | 'drag' | 'longpress' | 'none';

export interface PointerSequenceInput {
  zone: PointerZone;
  movedBeyondDrag: boolean;
  durationMs: number;
  releasedInZone: boolean;
  cancelled: boolean;
  /** 长按判定阈值（默认对齐 stageTapTouch.ts 的 STAGE_LONER_HOLD_MS = 600ms） */
  longPressMs?: number;
  /** 非头部短点（戳）上限时长（默认对齐 stageTapTouch.ts 的 STAGE_TAP_MAX_DURATION_MS = 250ms） */
  maxTapDurationMs?: number;
}

/**
 * 指针序列单一结算纯函数（HANDOFF 接入顺序 §1）：
 * - 同一指针序列只结算一项（pet / poke / drag / longpress / none）；
 * - 取消或失焦（cancelled=true）绝不补点，返回 'none'；
 * - 一旦越过拖动阈值（movedBeyondDrag=true），永久取消摸/戳/长按候选，返回 'drag'；
 * - 未拖动且按下达到 longPressMs（默认 600ms），结算为 'longpress'；
 * - 离区松开或命中 outside，返回 'none'；
 * - 头部有效区内轻抚并在区内松开（< longPressMs）→ 'pet'；
 * - 非头部有效区内短点并在原区松开（< maxTapDurationMs）→ 'poke'；其余返回 'none'。
 */
export function classifyPointerSequence(input: PointerSequenceInput): PointerSequenceOutcome {
  if (input.cancelled) return 'none';
  if (input.movedBeyondDrag) return 'drag';
  if (!Number.isFinite(input.durationMs) || input.durationMs < 0) return 'none';

  const longPressMs = Math.max(1, input.longPressMs ?? STAGE_LONER_HOLD_MS);
  const maxTapDurationMs = Math.max(1, input.maxTapDurationMs ?? STAGE_TAP_MAX_DURATION_MS);

  if (!input.releasedInZone || input.zone === 'outside') {
    return 'none';
  }
  if (input.durationMs >= longPressMs) return 'longpress';
  if (input.zone === 'head') {
    return 'pet';
  }
  if (input.zone === 'body') {
    return input.durationMs < maxTapDurationMs ? 'poke' : 'none';
  }
  return 'none';
}

export interface ReceiptActionEngineLike {
  readonly currentSkin?: string;
  readonly isLowPower?: boolean;
  readonly loadingClip?: string | null;
  isClipOnCooldown?: (id: string, nowMs?: number) => boolean;
  canStartReceiptClip?: (id: string) => boolean;
  hasStaticFrame?: (candidate: string) => boolean;
  showStaticFrame?: (name: string, pose?: string) => unknown;
  playClip?: (id: string, opts?: { interruptOnSpeech?: boolean }) => unknown;
  playMotion?: (action: string) => unknown;
  setExpression?: (name: string) => unknown;
  hasClip?: (id: string) => boolean;
  isPlayingClip?: () => boolean;
  resetIdleTimer?: () => void;
}

export interface ExecuteStageReceiptActionDeps {
  skin: ReceiptSkin;
  reducedMotion?: boolean;
  lowPower?: boolean;
  speaking?: boolean;
  inCall?: boolean;
  engine?: ReceiptActionEngineLike | null;
  runtime?: ReceiptRuntime;
  nowMs?: number;
  /** 可选同事件去重键与时间窗（用于 R03 按钮/手势双入口去重） */
  eventKey?: string;
  dedupeWindowMs?: number;
  clipAvailable?: (clipId: string, skin: ReceiptSkin) => boolean;
  expressionAvailable?: (expr: string, skin: ReceiptSkin) => boolean;
  iconAvailable?: (iconPath: string, iconId: ReceiptIconId) => boolean;
  isCurrent?: () => boolean;
  onReceipt: (resolved: ResolvedReceipt) => void;
}

/**
 * 执行 R01–R04 舞台动作：
 * - 同事件去重（防按钮与手势并发双发）
 * - 遵守同装约束、通话/发声只给文字不抢口型、冷却内确认文字不重播
 * - R03 默认装 wave_hello → happy/pose-wave，圣诞装 xmas_happy/pose-wave（不跨装）
 * - R04 默认装 shy_react → blush/pose-shy-clasp，圣诞装 xmas_blush/pose-shy-clasp（只确认收到心意，不表示角色回比心）
 */
export function executeStageReceiptAction(
  id: 'R01' | 'R02' | 'R03' | 'R04',
  deps: ExecuteStageReceiptActionDeps,
): { executed: boolean; deduped: boolean; resolved: ResolvedReceipt | null } {
  const runtime = deps.runtime ?? defaultReceiptRuntime;
  const nowMs = deps.nowMs;
  const dedupeKey = deps.eventKey ?? `stage-receipt:${id}`;
  if (!runtime.dedupeEvent(dedupeKey, nowMs, deps.dedupeWindowMs)) {
    return { executed: false, deduped: true, resolved: null };
  }

  const eng = deps.engine?.currentSkin && deps.engine.currentSkin !== deps.skin ? null : deps.engine;
  const clip = deps.skin === 'default' ? RECEIPT_MAP[id].default[0] : undefined;
  const cooling = clip && (!runtime.allowClip(clip, nowMs) || eng?.isClipOnCooldown?.(clip, nowMs) ||
    eng?.loadingClip === clip);
  const resolved = resolveReceipt(id, {
    ...deps,
    lowPower: deps.lowPower || eng?.isLowPower,
    runtime,
    clipAvailable: deps.clipAvailable ?? ((key) => !!eng?.playClip &&
      (eng.canStartReceiptClip?.(key) ?? eng.hasClip?.(key) ?? true)),
    expressionAvailable: deps.expressionAvailable ?? ((candidate) =>
      !!eng && (eng.hasStaticFrame?.(candidate) ?? true)),
  });
  if (cooling && !resolved.textOnly) {
    resolved.reason = 'clip-cooldown';
    resolved.textOnly = resolved.staticOnly = true;
    delete resolved.clip;
    delete resolved.expression;
    delete resolved.pose;
  }
  deps.onReceipt(resolved);
  const result = { executed: true, deduped: false, resolved };
  if (resolved.textOnly || !eng) return result;

  const showStatic = async () => {
    if (!resolved.expression || deps.isCurrent?.() === false) return;
    if (eng.showStaticFrame) await eng.showStaticFrame(resolved.expression, resolved.pose);
    else if (resolved.pose && eng.playMotion) await eng.playMotion(id === 'R03' ? 'wave' : 'shy');
    else await eng.setExpression?.(resolved.expression);
  };
  const play = async () => {
    if (resolved.clip && eng.playClip) {
      // 同步占住冷却窗，避免首帧解码期间再次启动。过期任务不能覆盖新互动或发声。
      runtime.markClip(resolved.clip, nowMs);
      try {
        if (await eng.playClip(resolved.clip, { interruptOnSpeech: true }) !== false) return;
      } catch { /* 解码失败时仍可取本装静态 */ }
    }
    await showStatic();
  };
  void play().catch(() => { /* 回执文字已经可读 */ });
  eng.resetIdleTimer?.();
  return result;
}
