import { effectiveDpr, layerScale, textureCost, TierSelector, type VerifiedPack } from './assetTier';
import { Application, Container, Sprite, Texture } from 'pixi8';
import type { Emotion } from '@/app/services/websocket/types';
import {
  clipWindow,
  DEFAULT_CLIP_EXIT_FADE_MS,
  DEFAULT_CLIP_SUPPRESS,
  EMOTION_CLIP_MIN_INTERVAL_MS,
  EMOTION_CLIP_SETTLE_GUARD_MS,
  EMOTION_TRANSITION_CLIPS,
  type ActiveClipState,
  type ClipEndReason,
  type PlayClipOptions,
  type TryEmotionClipOptions,
} from './clipTypes';
import {
  closedEyesEnabled,
  effectiveSupportsBlink,
  isClosedEyesExpression,
  resolveExpressionName,
} from './closedEyes';
import { FadeLayer } from './FadeLayer';
import {
  normalizeClipsMap,
  normalizeGazeConfig,
  normalizeWindowTransitions,
  toExpressionList,
} from './manifest';
import { mouthOffsetFor } from './mouthOffsets';
import { prefersReducedMotion } from './singingFx';
import {
  computeStageTopInset,
  DEFAULT_STAGE_TOP_INSET_PX,
  FACE_CLEARANCE_PX,
  FACE_PIVOT_Y_RATIO,
  HEIGHT_FILL_LANDSCAPE,
  HEIGHT_FILL_PORTRAIT,
  MAX_TOP_CROP_RATIO,
  MAX_WIDTH_FILL_LANDSCAPE,
  MAX_WIDTH_FILL_PORTRAIT,
  sanitizeInset,
  TOP_SAFE_CLEARANCE_PX,
  type StageTopInsetMeasureInput,
} from './stageLayout';
import {
  EMOTION_POSE_POOL,
  ENTRY_EXPRESSIONS,
  getLastEntryLook,
  mouthKey,
  mulberry32,
  posePoolFor,
  resetEntryMemory,
  setLastEntryLook,
} from './stagePoses';
import { decodeClipTexture, releaseTexture, retainTextureForSet } from './textureCache';
import {
  isMotionAction,
  type ClipEntry,
  type ClipSuppressLayer,
  type ExpressionEntry,
  type EyeState,
  type GazeConfig,
  type GazeDirection,
  type MotionAction,
  type MouthState,
  type ScenePlace,
  type SceneTime,
  type SpriteManifest,
  type WindowTransitionEntry,
} from './types';

export { closedEyesEnabled } from './closedEyes';
export {
  EMOTION_CLIP_MIN_INTERVAL_MS,
  EMOTION_CLIP_SETTLE_GUARD_MS,
  EMOTION_TRANSITION_CLIPS,
  type ClipEndReason,
  type PlayClipOptions,
  type TryEmotionClipOptions,
};
export {
  computeStageTopInset,
  DEFAULT_STAGE_TOP_INSET_PX,
  TOP_SAFE_CLEARANCE_PX,
  type StageTopInsetMeasureInput,
};
export { EMOTION_POSE_POOL, ENTRY_EXPRESSIONS, posePoolFor, resetEntryMemory };

/**
 * 立绘引擎。
 *
 * 分层契约来自素材源里的 sprite-demo.html：
 *   underlay → body → head → mouth
 * 四层各自是独立 Sprite，但共享同一个 1360×2048 逻辑容器统一缩放 ——
 * **不能各自居中**，那样会破坏分件之间的对齐。
 *
 * 两条驱动路径：
 *   被动 服务端下发的 llm.emotion（21 种）→ 表情。零成本，不需要 LLM 调工具
 *   主动 MCP self.stage.play_motion（22 个 action）→ 姿势 + 表情
 */

export interface StageOptions {
  variants?: VerifiedPack;
  skin?: string;
  /** 素材包根路径，manifest.json 与图都在这下面 */
  baseUrl: string;
  manifest: SpriteManifest;
  /** 默认皮肤回退清单（圣诞等皮肤包缺失某情绪/姿势/背景时回退到此包） */
  defaultManifest?: SpriteManifest;
  /** 默认皮肤根路径（回退到 defaultManifest 时必须用此路径加载贴图，不能拼皮肤包路径） */
  defaultBaseUrl?: string;
  /** 口型三态的切换阈值 */
  mouthThresholds?: { small: number; open: number };
  /** 脸部保护线：底部字幕条和输入区的覆盖高度 */
  bottomInset?: number;
  /** 顶部安全区：顶部 HUD 高度与余量，人物包围盒顶边不得高于此线 */
  topInset?: number;
  /**
   * 随机源，用于开场形态与多表情候选挑选。
   *
   * 测试注入定值把挂载确定化 —— 贴图引用计数那组用例靠「两台引擎加载同一批图」
   * 把计数顶到 2，开场一随机它们就会 load 不同的图，那条会以很难看懂的方式挂掉。
   */
  random?: () => number;
  /** 是否开启 chat.setEmotion → 预制情绪过渡片段（默认开启，可运行期开关） */
  emotionClipsEnabled?: boolean;
}

const DEFAULT_THRESHOLDS = { small: 0.08, open: 0.30 };

/**
 * 换帧的最小间隔（张口方向）。
 *
 * 人说话约 4~7 音节/秒，嘴每个音节开合一次 ≈ 一拍 150~250ms。
 * 电平是 20Hz 采样的，没有这道闸时 small↔open 会跟着每 50ms 抖一次 ——
 * 那不是「在说话」，那是贴图在闪。闭合方向不受它约束，由下面的滞回单独管，
 * 否则收尾那一下可能被吞掉，嘴永远张着。
 */
const MOUTH_MIN_INTERVAL_MS = 110;

/** 口型闭合滞回：低于阈值要持续这么久才闭嘴，避免元音间隙一低就抿嘴 */
const MOUTH_CLOSE_HOLD_MS = 150;

/**
 * 唱歌时的口型闭合滞回。
 *
 * 唱歌与说话共用同一条 TTS 音量包络，区别全在时间常数：
 * 说话是短促断续，口型跟着音节开合；唱歌是长元音持续，
 * 同样的包络若用说话参数，嘴会在元音中间抖着闭合。
 */
const SINGING_MOUTH_HOLD_MS = 400;

/** 唱歌表情的目录名，与 build-sprites.mjs 的 EMOTION_MAP.sing 对应 */
const SINGING_EXPRESSION = 'singing';

const BLINK_MIN_MS = 2600;
const BLINK_MAX_MS = 6200;
const BLINK_CLOSED_MS = 110;

/**
 * 交叉淡入时长。
 *
 * 表情取 150ms：再短看不出来，再长她对情绪的反应就开始显得迟钝。
 * 姿势整帧的剪影变化比换张脸大得多（胳膊会跑到另一个位置），需要更长。
 * 口型**不淡**：说话时嘴每 110ms 就换一帧，跟着淡只会糊成一团；
 * 眨眼也不淡，闭眼只有 110ms，一淡就被抹平了。
 */
const FADE_EXPRESSION_MS = 150;
const FADE_POSE_MS = 220;

/**
 * 姿态池的取用理由。
 *   emotion-change 情绪变了 → 回代表姿态（池首），游标重置
 *   rotate         站久了   → 池内往后轮一格，游标推进
 *   entry          刚进场   → 按 pickEntryLook 已经挑好的游标取，既不重置也不推进
 */
type PoseReason = 'emotion-change' | 'rotate' | 'entry';

/**
 * 同一情绪持续多久之后换个站姿。
 *
 * 定得远比 POSE_MIN_INTERVAL_MS 大：那个挡的是「服务端逐句下发 emotion 导致
 * 姿势跟着句子抖」，这个是「她保持同一个情绪站了快一分钟」。两者不冲突。
 */
const POSE_ROTATE_MS = 50_000;

/**
 * 动作的最短存活期。
 *
 * 服务端**每条 llm 消息都下发 emotion**，而 applyEmotion 会清掉当前姿势。
 * 不加保护的话，LLM 让她挥个手，下一句话一到姿势就没了 ——
 * 动作能活多久完全取决于服务端下一条消息什么时候来，不可控。
 *
 * 这段时间内，相同表情的 emotion 直接忽略；换了表情的仍然打断，
 * 因为那说明她的情绪真的变了，比一个动作重要。
 */
const MOTION_HOLD_MS = 2500;

/**
 * 姿势换帧的最小间隔。
 *
 * 服务端**每句**都下发 emotion，而每次换姿势都要先把身体打回 rig 再叠上新的
 * 整帧贴图 —— 跟着句子换就是一直在换，看着像抽搐，还每次都要解码一张大图。
 * 姿势是「她此刻的状态」，不是逐句的标点。
 */
const POSE_MIN_INTERVAL_MS = 9_000;

/** 说话时不摆新姿势，等这么久之后再看看她说完没有 */
const POSE_RETRY_MS = 1_200;

/** 说话摇摆的角速与幅度：是「活着」不是「摇头」，幅度刻意小 */
const SWAY_PERIOD_MS = 520;
const SWAY_MAX_RAD = 0.008;
const SWAY_MAX_X = 2;
/** 嘴闭合后摇摆的阻尼归零时长 */
const SWAY_DECAY_MS = 300;

export class StageEngine {
  private app: Application | null = null;
  private root = new Container();

  private underlay = new FadeLayer();
  private body = new FadeLayer();
  private face = new Container();
  private head = new FadeLayer();
  private mouth = new FadeLayer();
  /** 视线整图叠层（位于 face 之上、clip 之下；无 gaze 配置时始终隐藏） */
  private gazeContainer = new Container();
  private gazeSprite = new Sprite();
  /** AI 预制动画帧播放层（位于最顶层；无 clips 播放时始终隐藏） */
  private clipContainer = new Container();
  private clipSprite = new Sprite();

  private manifest: SpriteManifest;
  private baseUrl: string;
  private defaultManifest: SpriteManifest;
  private defaultBaseUrl: string;
  private thresholds: { small: number; open: number };
  private bottomInset = 0;
  private topInset = 0;
  private clipsMap: Record<string, ClipEntry>;
  private gazeConfig: GazeConfig | null;
  private windowTransitionsMap: Record<string, WindowTransitionEntry>;
  private activeClip: ActiveClipState | null = null;
  private heldClipFrame: {
    clipId: string;
    url: string;
    texture: Texture;
    packWidth: number;
  } | null = null;
  private pendingClip: { seq: number; clipId: string; toExpression: string | null; emotion: string | null } | null = null;
  private clipCooldownUntil = new Map<string, number>();
  private clipSeq = 0;
  private clipListeners = new Set<(clipId: string | null, reason: 'start' | ClipEndReason) => void>();
  private emotionClipsEnabled = true;
  private lastClipEndedAt = -Infinity;
  private lastClipSettled: {
    clipId: string;
    toExpression: string | null;
    forEmotion: string | null;
    endedAt: number;
  } | null = null;
  private gazeDirection: GazeDirection | null = null;
  private gazeVersion = 0;

  /**
   * 画布空间 → 贴图像素空间的换算比（canvas.width / packWidth，当前 1024/1024）。
   *
   * 贴图是按 packWidth 打包的，而引擎里所有的数都在画布空间。以前没有这一层，
   * 于是 pivot 写着 1024 却作用在 768 的贴图上 —— 锚点落到图外 1.33 倍高处，
   * 呼吸的纵向缩放把身体底边往上顶了 4.6px（实测 763.4 而不是 768）。
   * layout() 里同样的两处错误恰好互相抵消才没穿帮，那是巧合不是设计。
   *
   * 约定：**pivot 用贴图空间（除以 unit），position 用父级的画布空间**。
   */
  private unit = 1;
  private variants?: VerifiedPack;
  private readonly skin?: string;
  private selectors = { rig: new TierSelector(), gaze: new TierSelector(), clips: new TierSelector() };
  private rigGroup?: SpriteManifest;
  // 眼口刷新只读取已整组换上的档位，不能读仍在解码的目标。
  private displayedRig?: SpriteManifest;
  private clipGroup?: SpriteManifest;
  private gazeGroup?: SpriteManifest;
  private cssWidth = 0;
  private lastTierCheck = -Infinity;
  private lowPower = false;
  private idleOwner = true;

  private expression = resolveExpressionName('eyes_closed');
  private pose: string | null = null;
  private eye: EyeState = 'open';
  private mouthState: MouthState = 'closed';

  private breathing = true;
  private autoBlink = true;
  private blinkTimer: ReturnType<typeof setTimeout> | null = null;
  private mouthHoldUntil = 0;
  /** 换帧节流的下一个允许时刻，见 MOUTH_MIN_INTERVAL_MS */
  private mouthNextChangeAt = 0;
  private elapsed = 0;

  /** 动作的保护期截止时间，见 MOTION_HOLD_MS */
  private motionHoldUntil = 0;
  /** 姿势换帧节流的下一个允许时刻，见 POSE_MIN_INTERVAL_MS */
  private poseNextChangeAt = 0;
  /** 闲置自动姿态的定时器 */
  private idlePoseTimer: ReturnType<typeof setTimeout> | null = null;
  /** 每个表情在自己姿态池里的游标。环形推进，保证三个都会被用到且不连续重复 */
  private poseCursor = new Map<string, number>();
  /** 每个情绪上次抽中的候选表情（候选 ≥2 时不放回） */
  private lastEmotionPick = new Map<string, string>();
  /** dev 调试钩子指定的强制表情 */
  private forcedExpression: string | null = null;
  /** 初始随机源（debug setSeed(null) 时恢复） */
  private defaultRandom: () => number = Math.random;
  /** 随机源，见 StageOptions.random */
  private random: () => number = Math.random;

  /**
   * 正在进行的交叉淡入。
   *
   * 是**组**不是层：setExpression 一次写四层，四层必须跑同一个 p，
   * 各淡各的会出现「新头配旧身」的中间帧。
   */
  private fade: { p: number; dur: number; layers: FadeLayer[] } | null = null;
  /** 当前嘴部容器偏移（贴图空间），供交叉淡入时把旧嘴留在旧偏移 */
  private mouthOffset = { x: 0, y: 0 };
  /** 嘴部参与交叉淡入时旧帧的基准偏移；无嘴部淡入时为 null */
  private mouthFadeBack: { x: number; y: number } | null = null;

  /** layout 定下的横向基准位；说话摇摆在它上面加偏移，别越摆越歪 */
  private baseX = 0;
  /** 说话摇摆能量 0~1：开口即满、闭口阻尼衰减 */
  private swayEnergy = 0;

  /**
   * 形态版本号：expression / pose 变更时自增。
   *
   * 贴图加载是异步的，谁后返回谁覆盖，慢网下会出现「贴图跳回旧状态」。
   * 异步加载完成后比对，过期的结果直接丢弃。
   *
   * 口型和眼态**不推进**这个号，各用自己的计数器（mouthVersion /
   * eyeVersion）——曾经四路共用一个号，说话期间 driveMouth 每 50ms
   * 就作废一次 setExpression 的整组写入，反过来表情切换又把 refreshMouth
   * 的结果作废掉，而 driveMouth 的同态早退让嘴卡在旧贴图上不再纠正。
   */
  private version = 0;
  /** 口型自身的并发守卫：只挡口型加载互相覆盖，不作废形态切换 */
  private mouthVersion = 0;
  /** 眼态（眨眼）自身的并发守卫 */
  private eyeVersion = 0;
  /** 已加载过的纹理路径，destroy 时统一卸载 */
  private loaded = new Set<string>();
  private destroyed = false;
  private hasRenderedRig = false;

  constructor(opts: StageOptions) {
    this.manifest = opts.manifest;
    this.skin = opts.skin;
    if (opts.variants) this.mountVerified(opts.variants);
    this.bottomInset = sanitizeInset(opts.bottomInset);
    this.topInset = sanitizeInset(opts.topInset);
    this.baseUrl = opts.baseUrl.replace(/\/+$/, '');
    this.defaultManifest = opts.defaultManifest ?? opts.manifest;
    this.defaultBaseUrl = (opts.defaultBaseUrl ?? opts.baseUrl).replace(/\/+$/, '');
    this.thresholds = opts.mouthThresholds ?? DEFAULT_THRESHOLDS;
    this.defaultRandom = opts.random ?? Math.random;
    this.random = this.defaultRandom;
    this.emotionClipsEnabled = opts.emotionClipsEnabled ?? true;
    this.clipsMap = normalizeClipsMap(opts.manifest.clips, opts.manifest.transitions);
    this.gazeConfig = normalizeGazeConfig(opts.manifest.gaze) ?? null;
    this.windowTransitionsMap = normalizeWindowTransitions(opts.manifest.windowTransitions) ?? {};
    this.gazeContainer.visible = false;
    this.gazeContainer.addChild(this.gazeSprite);
    this.clipContainer.visible = false;
    this.clipContainer.addChild(this.clipSprite);
  }

  get currentSkin() { return this.skin; }
  get isLowPower() { return this.lowPower; }
  get loadingClip() { return this.pendingClip?.clipId ?? null; }

  hasStaticFrame(candidate: string): boolean {
    const [name, pose] = candidate.split('/');
    const entry = this.expressionSource(name)?.entry;
    return !!entry && (!pose || !!entry.poses?.[pose]?.files.full);
  }

  // 手动回执只取指定整图。playMotion 会再次尝试片段，不能拿来做静态回退。
  async showStaticFrame(name: string, pose?: string) {
    if (this.destroyed || this.isSinging() || !this.hasStaticFrame(pose ? `${name}/${pose}` : name)) return;
    this.stopClip();
    void this.setGaze(null);
    if (pose) await this.applyPose(name, pose);
    else await this.setExpression(name, null, false);
  }

  canStartReceiptClip(id: string): boolean {
    const from = this.getClipEntry(id)?.from;
    return this.hasClip(id) && !this.lowPower && !this.isSinging() &&
      this.mouthState === 'closed' && (!from?.expression || from.expression === this.expression) &&
      (from?.pose ?? null) === this.pose;
  }

  get currentExpression(): string {
    return this.expression;
  }

  get currentPose(): string | null {
    return this.pose;
  }

  get currentClip(): string | null {
    return this.activeClip?.id ?? null;
  }

  get currentGaze(): GazeDirection | null {
    return this.gazeDirection;
  }

  isPlayingClip(): boolean {
    return this.activeClip !== null;
  }

  getClips(): Record<string, ClipEntry> {
    return { ...this.clipsMap };
  }

  getClipEntry(id: string): ClipEntry | null {
    const key = id.trim();
    return key ? (this.clipsMap[key] ?? null) : null;
  }

  hasClip(id: string): boolean {
    const key = id.trim();
    const entry = key ? this.clipsMap[key] : undefined;
    return Boolean(entry && entry.frames.length > 0);
  }

  isClipOnCooldown(id: string, nowMs = Date.now()): boolean {
    const key = id.trim();
    if (!key) return false;
    const readyAt = this.clipCooldownUntil.get(key) ?? 0;
    return nowMs < readyAt;
  }

  hasGaze(): boolean {
    return this.gazeConfig !== null;
  }

  getGazeConfig(): GazeConfig | null {
    return this.gazeConfig ? { ...this.gazeConfig } : null;
  }

  getWindowTransitions(): Record<string, WindowTransitionEntry> {
    return { ...this.windowTransitionsMap };
  }

  getWindowTransition(id: string): WindowTransitionEntry | null {
    const key = id.trim();
    return key ? (this.windowTransitionsMap[key] ?? null) : null;
  }

  isEmotionClipsEnabled(): boolean {
    return this.emotionClipsEnabled;
  }

  setEmotionClipsEnabled(enabled: boolean): void {
    this.emotionClipsEnabled = Boolean(enabled);
  }

  onClipChange(
    listener: (clipId: string | null, reason: 'start' | ClipEndReason) => void,
  ): () => void {
    this.clipListeners.add(listener);
    return () => {
      this.clipListeners.delete(listener);
    };
  }

  /** dev 调试钩子：导出当前生效的 emotionMap（当前皮肤覆盖默认皮肤） */
  getEmotionMap(): Record<string, string[]> {
    const merged: Record<string, string[]> = {};
    for (const [emo, val] of Object.entries(this.defaultManifest.emotionMap ?? {})) {
      const list = toExpressionList(val);
      if (list.length) merged[emo] = list;
    }
    if (this.manifest !== this.defaultManifest) {
      for (const [emo, val] of Object.entries(this.manifest.emotionMap ?? {})) {
        const list = toExpressionList(val);
        if (list.length) merged[emo] = list;
      }
    }
    return merged;
  }

  /** dev 调试钩子：固定随机种子（传 null 恢复默认随机源） */
  setRandomSeed(seed: number | null): void {
    if (seed === null) {
      this.random = this.defaultRandom;
      return;
    }
    this.random = mulberry32(seed);
  }

  /** dev 调试钩子：强制锁定表情（传 null 取消） */
  setForcedExpression(expression: string | null): void {
    this.forcedExpression = expression ? expression.trim() || null : null;
  }

  async mount(canvas: HTMLCanvasElement): Promise<void> {
    const app = new Application();
    await app.init({
      canvas,
      backgroundAlpha: 0,
      antialias: true,
      // Render at up to DPR 3 (flagship phones report 3–3.5): capping at 2
      // left the whole stage visibly soft on mobile.
      resolution: effectiveDpr(),
      autoDensity: true,
      resizeTo: canvas.parentElement ?? undefined,
    });
    if (this.destroyed) {
      // 同上：不要摘 canvas（这个 canvas 可能马上被下一次 mountEngine 复用）
      app.destroy(false);
      return;
    }
    this.app = app;
    this.unit = layerScale(this.manifest.canvas.width, this.manifest.packWidth);
    // 基准缩放：贴图是 packWidth 见方，套上它之后每一层的局部空间就等于画布空间
    for (const node of [this.underlay, this.body, this.face]) node.scale.set(this.unit);

    // 层序固定，加入顺序即绘制顺序
    // face 容器把 head + mouth 包在一起，呼吸时整体轻微摇摆
    this.face.addChild(this.head, this.mouth);
    this.root.addChild(this.underlay, this.body, this.face, this.gazeContainer, this.clipContainer);
    app.stage.addChild(this.root);

    app.ticker.add((ticker) => this.onTick(ticker.deltaMS, performance.now()));

    // 开场形态每次不同，且不与上次相同。真实情绪来了照常覆盖它
    // 开场形态每次不同，且不与上次相同。真实情绪来了照常覆盖它
    const entry = this.pickEntryLook();
    await this.setExpression(entry.expression, entry.pose);
    if (this.skin && !this.hasRenderedRig) throw new Error('衣装首帧加载失败');
    this.layout();
    if (!this.destroyed) app.render?.();
    this.scheduleBlink();
    this.scheduleIdlePose(800, 'entry');
  }

  /**
   * 逻辑画布等比缩放，人物**底边贴屏幕底**。
   *
   * 用 renderer.screen 而不是 renderer.width/height —— 后者在 PixiJS v8 里
   * 已经是 CSS 像素，再除一次 resolution 会让整个画面缩到一半。
   *
   * 所有比值都来自 manifest.content（打包时实测），不是手抄的常量。
   * 这也让「素材做到一半」能自动适配：躯干还没补完时 bottomYRatio 会小于 1，
   * 人物底边照样贴屏底，画布下方那段空白被推到画外。
   */
  private layout(): void {
    const app = this.app;
    if (!app) return;
    const { width: cw, height: ch } = this.manifest.canvas;
    const c = this.manifest.content;
    const { width: vw, height: vh } = app.renderer.screen;
    if (vw <= 0 || vh <= 0) return;
    const landscape = vw >= vh;

    // 顶部安全区：有 topInset 时把可用高度收紧到 vh - topSafe，保证底边贴底的同时
    // 人物包围盒顶边（root.y + ch * scale * topYRatio）始终 >= topSafe；
    // topInset = 0 时退化回整视口比例填充，保持预览/无 HUD 场景既有观感。
    const topSafe = Math.min(this.topInset, Math.max(0, vh - 1));
    const availableHeight = Math.max(1, vh - topSafe);
    const spanHeightRatio = c.bottomYRatio - c.topYRatio;
    const effectiveHeightRatio = spanHeightRatio > 0
      ? Math.max(c.heightRatio, spanHeightRatio)
      : c.heightRatio;
    const targetHeight = Math.min(
      vh * (landscape ? HEIGHT_FILL_LANDSCAPE : HEIGHT_FILL_PORTRAIT),
      availableHeight,
    );

    const heightScale = targetHeight / (ch * effectiveHeightRatio);
    const widthScale = (vw * (landscape ? MAX_WIDTH_FILL_LANDSCAPE : MAX_WIDTH_FILL_PORTRAIT))
      / (cw * c.widthRatio);
    let scale = Math.min(heightScale, widthScale);
    let y = vh - ch * scale * c.bottomYRatio;

    /**
     * 脸部护栏。
     *
     * 底边钉死之后，scale 越小人物整体越靠下、脸越可能沉进字幕区 ——
     * 所以护栏是 scale 的**下界**而不是上界。放大会裁掉头顶，因此有个上限；
     * 上限都救不回来时（极矮视口 + 极大 inset）宁可露出底边硬切，
     * 也不能把她的脸埋进 UI 里。
     */
    const mouthSpanRatio = c.bottomYRatio - c.mouthYRatio > 0
      ? c.bottomYRatio - c.mouthYRatio
      : 1 - c.mouthYRatio;
    const minScale = (this.bottomInset + FACE_CLEARANCE_PX) / (ch * mouthSpanRatio);
    if (scale < minScale) {
      const grown = Math.min(minScale, scale + (MAX_TOP_CROP_RATIO * vh) / ch);
      scale = grown;
      y = grown >= minScale
        ? vh - ch * scale * c.bottomYRatio
        : vh - this.bottomInset - FACE_CLEARANCE_PX - ch * scale * c.mouthYRatio;
    }

    this.cssWidth = cw * scale;
    this.root.scale.set(scale);
    // 居中按人物包围盒中心补偿：她在画布里并不居中，按画布中心算会明显偏一侧
    this.root.x = vw / 2 - cw * scale * c.centerXRatio;
    this.baseX = this.root.x;
    this.root.y = y;
  }

  /**
   * 顶部安全区高度：人物包围盒顶边（`root.y + ch * scale * topYRatio`）不得高于此线
   * （极矮视口触发脸部护栏时优先保脸）。无 HUD 预览或隐藏 HUD 时传 0 或最小余量。
   */
  setTopInset(px: number): void {
    this.topInset = sanitizeInset(px);
    this.layout();
  }

  /**
   * 脸部保护线：张嘴下沿不得低于 `视口高 - 这个值 - 24`。
   *
   * 语义变了 —— 以前是「脚底站在这条线上」。现在人物底边贴屏幕底，
   * 底部 UI 直接盖在她的躯干上（老 amadeus 与一众 VN 就是这个观感），
   * 这个值只用来保证脸不会被盖住。沉浸模式传 0。
   */
  setBottomInset(px: number): void {
    this.bottomInset = sanitizeInset(px);
    this.layout();
  }

  resize(): void {
    if (this.app) this.app.renderer.resolution = effectiveDpr();
    this.app?.renderer.resize(
      this.app.canvas.parentElement?.clientWidth ?? this.app.renderer.screen.width,
      this.app.canvas.parentElement?.clientHeight ?? this.app.renderer.screen.height,
    );
    this.layout();
  }

  // ---------------------------------------------------------------- 资源

  mountVerified(pack: VerifiedPack) {
    if (this.destroyed || (this.skin && pack.skin !== this.skin) ||
        pack.index.logicalWidth !== this.manifest.canvas.width ||
        pack.index.logicalWidth !== this.manifest.canvas.height) return;
    const tiers = pack.index.tiers.filter(t => t.skin === pack.skin && pack.groups.has(t.manifest) &&
      (!this.skin || !this.manifest.assetRevision || this.manifest.assetRevision === t.assetRevision));
    this.variants = { ...pack, index: { ...pack.index, tiers }, groups: new Map(pack.groups) };
  }

  setIdleOwner(value: boolean) {
    if (value && !this.idleOwner && !this.destroyed && !this.idlePoseTimer) {
      this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
    }
    this.idleOwner = value;
  }

  setLowPower(value: boolean) {
    this.lowPower = value;
    if (value) {
      this.stopClip();
      void this.setGaze(null);
      this.lastTierCheck = -Infinity;
      this.checkTiers(performance.now());
    }
  }

  private baseClipsPackWidth(): number {
    let maxWidth = 0;
    for (const map of [this.manifest.clips, this.manifest.transitions]) {
      if (!map) continue;
      for (const clip of Object.values(map)) {
        const w = typeof clip?.packWidth === 'number' && Number.isFinite(clip.packWidth) && clip.packWidth > 0
          ? clip.packWidth
          : this.manifest.packWidth;
        if (w > maxWidth) maxWidth = w;
      }
    }
    return maxWidth || this.manifest.packWidth || 960;
  }

  private checkTiers(now: number) {
    const pack = this.variants;
    if (!pack || (!this.lowPower && !this.cssWidth) || now - this.lastTierCheck < 250) return;
    this.lastTierCheck = now;
    const groups = ['rig', 'clips', 'gaze'] as const;
    const widths = {
      rig: this.manifest.packWidth,
      clips: this.baseClipsPackWidth(),
      gaze: this.manifest.gaze?.packWidth ?? 0,
    };
    const live = {
      rig: this.rigGroup?.packWidth ?? widths.rig,
      clips: this.clipGroup?.packWidth ?? widths.clips,
      gaze: this.gazeGroup?.packWidth ?? widths.gaze,
    };
    for (const group of groups) {
      const reserved = groups.reduce((sum, g) => g === group ? sum :
        sum + textureCost({ group: g, packWidth: live[g] }), 0);
      const tier = this.selectors[group].select(pack.index, {
        skin: pack.skin, group, now, cssWidth: this.cssWidth, dpr: effectiveDpr(),
        baseWidth: widths[group] || widths.rig, mobile: pack.budget <= 64 * 1024 ** 2,
        ...(group === 'clips' ? { allowMobileHd: true, clarityFirst: true } : {}),
        playing: Boolean(this.activeClip || this.pendingClip || this.heldClipFrame || this.gazeDirection),
        budget: pack.budget - reserved, pressure: this.lowPower,
      });
      live[group] = tier?.packWidth ?? widths[group];
      const selected = tier && pack.groups.get(tier.manifest);
      if (group === 'rig' && this.rigGroup !== selected) {
        this.rigGroup = selected;
        const preserveFullFrame = Boolean(this.heldClipFrame || this.activeClip?.fullFrame);
        if (this.pose && this.expressionSource(this.expression)?.entry.poses[this.pose]) {
          void this.applyPose(this.expression, this.pose, preserveFullFrame);
        } else void this.setExpression(this.expression, undefined, true, preserveFullFrame);
      } else if (group === 'clips' && this.clipGroup !== selected) {
        this.clipGroup = selected;
        this.clipsMap = normalizeClipsMap(this.manifest.clips, this.manifest.transitions);
        for (const [id, clip] of Object.entries(selected?.clips ?? {})) {
          this.clipsMap[id] = { ...clip, frames: clip.frames.map(f => selected!.baseUrl + '/' + f) };
        }
      } else if (group === 'gaze' && this.gazeGroup !== selected) {
        ++this.gazeVersion;
        this.releaseGroup(this.gazeGroup);
        this.gazeGroup = selected;
        this.gazeConfig = normalizeGazeConfig(selected?.gaze ?? this.manifest.gaze) ?? null;
        if (selected && this.gazeConfig) {
          for (const dir of ['left','right','center','up','down'] as const) {
            const file = this.gazeConfig[dir];
            if (file) this.gazeConfig[dir] = selected.baseUrl + '/' + file;
          }
        }
      }
    }
  }

  private releaseGroup(group?: SpriteManifest, keepPrefix?: string) {
    if (!group?.baseUrl) return;
    for (const path of this.loaded) {
      if (path.startsWith(group.baseUrl + '/') && (!keepPrefix || !path.startsWith(keepPrefix))) {
        this.loaded.delete(path);
        void releaseTexture(path);
      }
    }
  }

  private expressionSource(
    name: string, displayed = false,
  ): { manifest: SpriteManifest; baseUrl: string; entry: ExpressionEntry } | null {
    const target = resolveExpressionName(name);
    const group = displayed ? this.displayedRig : this.rigGroup;
    if (group?.expressions[target] && group.baseUrl) {
      return { manifest: group, baseUrl: group.baseUrl, entry: group.expressions[target] };
    }
    const primary = this.manifest.expressions?.[target];
    if (primary) return { manifest: this.manifest, baseUrl: this.baseUrl, entry: primary };
    if (!this.skin && this.defaultManifest !== this.manifest) {
      const fallback = this.defaultManifest.expressions?.[target];
      if (fallback) return { manifest: this.defaultManifest, baseUrl: this.defaultBaseUrl, entry: fallback };
    }
    return null;
  }

  private fallbackExpression(preferDefault = false): string | null {
    const candidates = preferDefault
      ? [this.defaultManifest.fallback?.expression, this.manifest.fallback?.expression]
      : [this.manifest.fallback?.expression, this.defaultManifest.fallback?.expression];
    for (const raw of candidates) {
      if (!raw) continue;
      const target = resolveExpressionName(raw);
      if (this.expressionSource(target)) return target;
    }
    return null;
  }

  private url(expression: string, file: string, baseUrl?: string): string {
    const base = baseUrl ?? this.expressionSource(expression)?.baseUrl ?? this.baseUrl;
    return `${base}/sprites/${expression}/${file}`;
  }

  // ---------------------------------------------------------------- 交叉淡入

  /**
   * 换一组贴图，整组一起淡入。
   *
   * **淡入不得跨越 version 递增**：调用方必须在 ++version 之后、写图之时走这里，
   * 而这里先把上一组收敛掉。否则 back 会残留两代之前的贴图，快速连切时叠出三层。
   */
  private swapGroup(writes: Array<[FadeLayer, Texture]>, durMs: number): void {
    this.commitFade();
    const faded: FadeLayer[] = [];
    for (const [layer, tex] of writes) {
      if (durMs > 0 && layer.fadeTo(tex)) faded.push(layer);
      else layer.setTextureNow(tex);
    }
    if (!faded.length) return;
    this.fade = { p: 0, dur: durMs, layers: faded };
    for (const l of faded) l.applyFade(0);
  }

  /** 跳到终态。被打断或被 destroy 时都走这里 */
  private commitFade(): void {
    if (!this.fade) return;
    for (const l of this.fade.layers) l.commit();
    this.fade = null;
    this.mouthFadeBack = null;
  }

  private tickFade(deltaMs: number): void {
    const f = this.fade;
    if (!f) return;
    f.p = Math.min(1, f.p + deltaMs / f.dur);
    if (f.p >= 1) {
      this.commitFade();
      return;
    }
    for (const l of f.layers) l.applyFade(f.p);
  }

  // ---------------------------------------------------------------- 资源

  private texture(path: string): Promise<Texture> {
    return retainTextureForSet(this.loaded, path);
  }

  // 眼、嘴与姿势整帧缺失时保留已显示的静态层，不让计时器产生未处理的拒绝。
  private optionalTexture(path: string) {
    return retainTextureForSet(this.loaded, path, true);
  }

  // ---------------------------------------------------------------- 表情与姿势

  /**
   * 按双 manifest 规则解析某情绪的候选表情列表：
   * 1. 当前皮肤 manifest 存在该 emotion 且至少有一个在当前皮肤 expressions 里可加载的候选 → 用它
   * 2. 否则回退 defaultManifest 的该 emotion（加载纹理时走 defaultBaseUrl）
   * 3. 仍无有效候选 → 兼容闭眼表情入参，否则回退 fallback 表情
   */
  private resolveEmotionCandidates(emotion: Emotion): string[] {
    const filterIn = (raw: unknown, expressions: Record<string, ExpressionEntry> | undefined): string[] => {
      const resolved = toExpressionList(raw)
        .map((name) => resolveExpressionName(name))
        .filter((name) => Boolean(expressions?.[name]));
      return [...new Set(resolved)];
    };

    const primary = filterIn(this.manifest.emotionMap?.[emotion], this.manifest.expressions);
    if (primary.length) return primary;

    if (!this.skin && this.defaultManifest !== this.manifest) {
      const fallbackMapped = filterIn(this.defaultManifest.emotionMap?.[emotion], this.defaultManifest.expressions);
      if (fallbackMapped.length) return fallbackMapped;
    }

    if (isClosedEyesExpression(emotion)) {
      const resolved = resolveExpressionName(emotion);
      if (this.expressionSource(resolved)) return [resolved];
    }

    const fb = this.fallbackExpression();
    return fb ? [fb] : [];
  }

  private pickEmotionCandidate(emotion: Emotion, candidates: readonly string[]): string {
    if (candidates.length === 1) {
      this.lastEmotionPick.set(emotion, candidates[0]);
      return candidates[0];
    }
    const avoid = new Set<string>([this.expression]);
    const last = this.lastEmotionPick.get(emotion);
    if (last) avoid.add(last);
    let pool = candidates.filter((c) => !avoid.has(c));
    if (!pool.length) {
      pool = candidates.filter((c) => c !== this.expression);
    }
    if (!pool.length) pool = [...candidates];
    const idx = Math.min(pool.length - 1, Math.floor(this.random() * pool.length));
    const picked = pool[idx];
    this.lastEmotionPick.set(emotion, picked);
    return picked;
  }

  /** 服务端 emotion → 表情候选组随机挑选。21 种映射到多候选目录，非满射 */
  async applyEmotion(emotion: Emotion): Promise<void> {
    let candidates: string[];
    if (this.forcedExpression && this.expressionSource(this.forcedExpression)) {
      candidates = [resolveExpressionName(this.forcedExpression)];
    } else {
      candidates = this.resolveEmotionCandidates(emotion);
    }
    if (!candidates.length) return;

    // 正在播放（或首帧加载中）的预制片段终点表情本身就是该情绪，
    // 或该片段正是为本次情绪过渡启动（或属于同情绪族 clip，如 angry_react → annoyed 对应 angry），
    // 不应被紧随其后的同目标 chat.setEmotion 立即打断。
    const emotionKey = String(emotion ?? '').trim().toLowerCase();
    const emotionClipId = EMOTION_TRANSITION_CLIPS[emotionKey];
    const activeToExpr = this.activeClip?.entry.to?.expression
      ? resolveExpressionName(this.activeClip.entry.to.expression)
      : null;
    const pendingToExpr = this.pendingClip?.toExpression ?? null;
    if (
      this.activeClip?.forEmotion === emotion ||
      this.pendingClip?.emotion === emotion ||
      (emotionClipId && (this.activeClip?.id === emotionClipId || this.pendingClip?.clipId === emotionClipId)) ||
      (emotionKey === 'angry' && (this.activeClip?.id === 'poke_react' || this.pendingClip?.clipId === 'poke_react')) ||
      (activeToExpr && candidates.includes(activeToExpr)) ||
      (pendingToExpr && candidates.includes(pendingToExpr))
    ) {
      return;
    }

    // D5: 刚结束的片段落定了同情绪族表情（如 angry_react / poke_react 落定 annoyed，
    // 而 emotionMap.angry 仍保持 ["blush"] 兼容旧映射）时，保护窗内保留该落定表情不被洗回 blush。
    if (
      this.lastClipSettled &&
      this.lastClipSettled.toExpression &&
      this.expression === this.lastClipSettled.toExpression &&
      Date.now() - this.lastClipSettled.endedAt < EMOTION_CLIP_SETTLE_GUARD_MS
    ) {
      const sameEmotionFamily =
        this.lastClipSettled.forEmotion === emotion ||
        (emotionClipId && this.lastClipSettled.clipId === emotionClipId) ||
        (emotionKey === 'angry' && this.lastClipSettled.clipId === 'poke_react');
      if (sameEmotionFamily) {
        return;
      }
    }

    let target: string;
    // 当前表情已在候选组内：保持当前（不重掷），沿用原有短路与动作保护期逻辑
    if (candidates.includes(this.expression)) {
      if (!this.pose && !this.heldClipFrame) return;
      if (!this.heldClipFrame && performance.now() < this.motionHoldUntil) return;
      target = this.expression;
    } else {
      target = this.pickEmotionCandidate(emotion, candidates);
    }

    // 说话中途的表情切换：只换脸，姿势留着。
    // 服务端每句都带 emotion，跟着换姿势就是一直在换姿势 —— 而每次换姿势
    // 都要先把身体打回 rig 再叠新整帧，看着就是「她在抽搐」
    if (this.pose && performance.now() < this.poseNextChangeAt) {
      await this.setExpressionKeepingPose(target);
      return;
    }

    await this.setExpression(target);
    // 情绪变了，摆出该情绪的固定姿态
    this.scheduleIdlePose();
  }

  /**
   * 换表情但保住当前姿势。
   *
   * 姿势整帧是「这个表情 + 这个姿势」烘焙在一起的，换表情就必须换整帧；
   * 目标表情没有同名姿势时只好回落到纯换脸。
   */
  private async setExpressionKeepingPose(name: string): Promise<void> {
    const target = resolveExpressionName(name);
    const keep = this.pose;
    const src = this.expressionSource(target);
    if (keep && src?.entry.poses[keep]) {
      await this.applyPose(target, keep);
      return;
    }
    await this.setExpression(target);
    this.scheduleIdlePose();
  }

  /**
   * @param prefetchPose 预取哪个姿势整帧。默认池首（代表姿态，换情绪后马上要用的
   *   就是它）；开场姿态未必是池首，mount 会显式传 —— 不传的话会既预取了用不上的
   *   那张、又没预取真正要用的那张，800ms 后摆姿势当场解码掉帧。
   */
  async setExpression(name: string, prefetchPose?: string | null, allowFallback = true, preserveFullFrame = false): Promise<void> {
    const target = resolveExpressionName(name);
    const src = this.expressionSource(target);
    if (!src) {
      if (allowFallback) {
        const fb = this.fallbackExpression();
        if (fb && fb !== target) await this.setExpression(fb, null, false, preserveFullFrame);
      }
      return;
    }
    const { entry, baseUrl } = src;
    const coverDuringLoad = Boolean(this.heldClipFrame) || Boolean(this.activeClip?.fullFrame);
    if (this.activeClip) {
      this.cancelActiveClip('cancelled', { restoreMouth: false, restoreBlink: true, holdFullFrame: true });
    }
    const token = ++this.version;

    // 记下发起加载时的口型/眼态，用它们取贴图；加载期间保持旧 expression/pose，
    // 让 refreshMouth 自洽地操作当前仍在显示的旧立绘
    const eye = closedEyesEnabled ? this.eye : 'open';
    const mouthState = this.mouthState;
    const supportsBlink = effectiveSupportsBlink(entry.supportsBlink);

    let underlay: Texture;
    let body: Texture;
    let head: Texture;
    let mouth: Texture;
    try {
      [underlay, body, head, mouth] = await Promise.all([
        entry.underlay ? this.texture(this.url(target, entry.underlay, baseUrl)) : Promise.resolve(Texture.EMPTY),
        this.texture(this.url(target, entry.rig.body, baseUrl)),
        this.texture(this.url(target, entry.rig[eye === 'closed' && supportsBlink ? 'headClosed' : 'headOpen'], baseUrl)),
        this.texture(this.url(target, entry.rig[mouthKey(mouthState)], baseUrl)),
      ]);
    } catch {
      if (this.destroyed || token !== this.version) return;
      if (allowFallback) {
        if (src.manifest === this.rigGroup) {
          this.rigGroup = undefined;
          this.variants?.groups.forEach((m, id) => {
            if (m === src.manifest) this.variants?.groups.delete(id);
          });
          return this.setExpression(target, prefetchPose, false, preserveFullFrame);
        }
        const preferDefault = src.manifest === this.manifest && this.defaultManifest !== this.manifest;
        const fb = this.fallbackExpression(preferDefault);
        if (fb && fb !== target) await this.setExpression(fb, null, false, preserveFullFrame);
      }
      return;
    }
    if (this.destroyed || token !== this.version) return;

    this.displayedRig = src.manifest === this.rigGroup ? this.rigGroup : undefined;
    this.expression = target;
    this.hasRenderedRig = true;
    this.pose = null;
    if (this.lastClipSettled && this.lastClipSettled.toExpression !== target) {
      this.lastClipSettled = null;
    }
    if (!closedEyesEnabled) this.eye = 'open';
    // 作废加载期间按旧形态发起的在途口型/眼态刷新，避免旧贴图迟到覆盖新形态
    ++this.mouthVersion;
    ++this.eyeVersion;

    // 加载期间 driveMouth 可能已把口型改走：refreshMouth 当时操作的是旧表情，
    // 这里不把捕获时的旧口型塞进淡入，而是先藏起旧表情嘴贴图再按新表情补刷新
    const mouthDrifted = this.mouthState !== mouthState;
    const prevMouthOffset = { ...this.mouthOffset };
    const writes: Array<[FadeLayer, Texture]> = [
      [this.underlay, underlay],
      [this.body, body],
      [this.head, head],
    ];
    if (!mouthDrifted) writes.push([this.mouth, mouth]);
    const changedWidth = this.unit !== layerScale(this.manifest.canvas.width, src.manifest.packWidth);
    this.swapGroup(writes, coverDuringLoad || changedWidth || this.displayedRig ? 0 : FADE_EXPRESSION_MS);
    this.mouthFadeBack = this.fade?.layers.includes(this.mouth) ? prevMouthOffset : null;
    if (!preserveFullFrame) this.clearHeldClipFrame({ restoreBase: true });
    this.head.visible = true;
    this.mouth.visible = !mouthDrifted;
    this.scaleParts();
    if (this.gazeDirection !== null) this.syncGazeVisibility();
    if (mouthDrifted) void this.refreshMouth();
    if (this.eye !== eye && supportsBlink) {
      const eyeToken = this.eyeVersion;
      const headFile = entry.rig[this.eye === 'closed' ? 'headClosed' : 'headOpen'];
      void this.texture(this.url(target, headFile, baseUrl)).then((tex) => {
        if (this.destroyed || eyeToken !== this.eyeVersion || token !== this.version) return;
        this.head.setTextureNow(tex);
      }).catch(() => {});
    }
    // 这个表情的代表姿势多半马上就要用：趁现在把整帧取回来。
    // 姿势整帧是全身大图，等到切的那一刻才解码会当场掉一帧
    void this.prefetchIdlePose(target, prefetchPose);
  }

  /**
   * 后台取回接下来要摆的那个姿势整帧。失败无所谓 —— 真要用时会重新取，
   * 这里只是想让那一下是缓存命中。
   */
  private async prefetchIdlePose(expression: string, poseHint?: string | null): Promise<void> {
    const target = resolveExpressionName(expression);
    // 换表情后马上要摆的是池首（代表姿态）；开场是个例外，由调用方指名
    const poseId = poseHint ?? this.posePool(target)[0];
    if (!poseId) return;
    const src = this.expressionSource(target);
    const pose = src?.entry.poses[poseId];
    if (!src || !pose) return;
    try {
      await this.texture(this.url(target, pose.files.full, src.baseUrl));
    } catch {
      // 预取失败不影响任何事
    }
  }

  /**
   * 播一个动作。优先选 layered 姿势（能边做动作边说话），
   * 没有就退到 static 整帧，再没有就只切表情。
   */
  async playMotion(action: MotionAction | string, _repeat = 1): Promise<string> {
    if (this.isSinging()) return '唱歌中，保持 singing 立绘';
    if (!isMotionAction(action)) return `未知动作: ${action}`;

    const spec = this.manifest.motionMap?.[action] ?? (!this.skin && this.defaultManifest.motionMap?.[action]);
    if (!spec) return `动作 ${action} 未配置`;

    const clipId = spec.clip ?? spec.transition;
    if (clipId && this.clipsMap[clipId] && this.mouthState === 'closed') {
      const clipEntry = this.clipsMap[clipId];
      const started = await this.playClip(clipId, {
        interruptOnSpeech: clipEntry.interruptOnSpeech ?? true,
      });
      if (started) return `已执行 ${action}：播放片段 ${clipId}`;
    }

    const expression = resolveExpressionName(spec.expression);
    await this.setExpression(expression);
    if (!spec.pose) return `已切换到 ${expression}`;

    const src = this.expressionSource(expression);
    const pose = src?.entry.poses[spec.pose];
    if (!pose) return `已切换到 ${expression}（该表情下没有 ${spec.pose} 姿势）`;

    await this.applyPose(expression, spec.pose);
    return `已执行 ${action}：${expression} + ${spec.pose}，可同步口型`;
  }

  private async applyPose(expression: string, poseId: string, preserveFullFrame = false): Promise<void> {
    const target = resolveExpressionName(expression);
    const src = this.expressionSource(target);
    const pose = src?.entry.poses[poseId];
    if (!src || !pose) return;
    const coverDuringLoad = Boolean(this.heldClipFrame) || Boolean(this.activeClip?.fullFrame);
    if (this.activeClip) {
      this.cancelActiveClip('cancelled', { restoreMouth: false, restoreBlink: true, holdFullFrame: true });
    }
    const token = ++this.version;

    const full = await this.optionalTexture(this.url(target, pose.files.full, src.baseUrl));
    if (!full || this.destroyed || token !== this.version) return;

    this.displayedRig = src.manifest === this.rigGroup ? this.rigGroup : undefined;
    this.expression = target;
    this.pose = poseId;
    if (!closedEyesEnabled) this.eye = 'open';
    // 动作起效即进入保护期，挡住紧跟而来的同表情 emotion
    this.motionHoldUntil = performance.now() + MOTION_HOLD_MS;
    // 换帧节流也从这里起算：之后一段时间内的 emotion 只换脸不换姿势
    this.poseNextChangeAt = performance.now() + POSE_MIN_INTERVAL_MS;
    // 作废加载期间按旧形态发起的在途口型/眼态刷新，避免旧叠层迟到覆盖新姿势
    ++this.mouthVersion;
    ++this.eyeVersion;

    // 姿势整帧自带身体与头，rig 的 body/head 让位。
    // underlay 淡向 EMPTY 而不是当场消失 —— 从 rig 切到姿势时它本来就在画面里
    this.swapGroup([[this.body, full], [this.underlay, Texture.EMPTY]], coverDuringLoad ? 0 : FADE_POSE_MS);
    if (!preserveFullFrame) this.clearHeldClipFrame({ restoreBase: true });

    // 新姿势整帧已开始淡入：先藏起旧形态的眼/嘴叠层，待新姿势对应贴图就绪后再显示
    this.head.visible = false;
    this.mouth.visible = false;
    this.scaleParts();
    if (this.gazeDirection !== null) this.syncGazeVisibility();

    if (poseId !== 'pose-sit' && closedEyesEnabled && this.eye === 'closed' && pose.files.eyesClosed) {
      const eyeToken = this.eyeVersion;
      const eyes = await this.optionalTexture(this.url(target, pose.files.eyesClosed, src.baseUrl));
      if (this.destroyed || token !== this.version) return;
      // 闭眼叠层不淡：眨眼只有 110ms，淡一下就被抹平了
      if (eyes && eyeToken === this.eyeVersion && this.eye === 'closed') {
        this.head.setTextureNow(eyes);
        this.head.visible = true;
      }
    }
    await this.syncPoseMouth(token);
  }

  private async syncPoseMouth(formToken = this.version): Promise<void> {
    if (!this.pose) return;
    if (this.pose === 'pose-sit') {
      ++this.mouthVersion;
      this.mouth.visible = false;
      return;
    }
    const src = this.expressionSource(this.expression, true);
    const pose = src?.entry.poses[this.pose];
    if (!src || !pose) return;

    const file =
      this.mouthState === 'open' ? pose.files.mouthOpen
        : this.mouthState === 'small' ? pose.files.mouthSmall
          : null;

    // 闭嘴不加载贴图，但也要让在途的张嘴叠层失效。
    const token = ++this.mouthVersion;
    if (!file) {
      this.mouth.visible = false;
      this.positionMouth();
      return;
    }
    const texture = await this.optionalTexture(this.url(this.expression, file, src.baseUrl));
    // 双守卫：期间口型又变（mouthVersion）或形态整个换掉（version）都丢弃
    if (!texture || this.destroyed || token !== this.mouthVersion || formToken !== this.version) return;
    this.mouth.setTextureNow(texture);
    this.mouth.visible = true;
    this.positionMouth();
  }

  private positionMouth(): void {
    const src = this.expressionSource(this.expression, true);
    const off = src && src.manifest !== this.manifest
      ? (this.pose
        ? mouthOffsetFor(src.manifest, this.expression, this.mouthState, this.pose)
        : mouthOffsetFor(src.manifest, this.expression, this.mouthState))
      : (this.pose
        ? mouthOffsetFor(this.manifest, this.expression, this.mouthState, this.pose)
        : mouthOffsetFor(this.manifest, this.expression, this.mouthState));
    this.mouth.position.set(off.x, off.y);
    if (this.fade?.layers.includes(this.mouth) && this.mouthFadeBack) {
      this.mouth.back.position.set(this.mouthFadeBack.x - off.x, this.mouthFadeBack.y - off.y);
    } else {
      this.mouth.back.position.set(0, 0);
      this.mouthFadeBack = null;
    }
    this.mouthOffset = { x: off.x, y: off.y };
  }

  /**
   * 分件共用同一逻辑画布，嘴部另按表情和口型补偿贴图偏移。
   *
   * 变换写在 FadeLayer（容器）上而不是里面的两个 Sprite 上，新旧帧因此
   * 必然同步 —— 淡出中的旧帧若不跟着呼吸，会和新帧错开一两像素，
   * 边缘看着像重影。锚点不用管：两个 Sprite 都是默认的 (0,0)。
   */
  private scaleParts(): void {
    const source = this.expressionSource(this.expression, true)?.manifest ?? this.manifest;
    if (!this.fade) {
      for (const group of this.variants?.groups.values() ?? []) {
        if (group === this.manifest || !Object.keys(group.expressions).length) continue;
        this.releaseGroup(group, source === group ? this.url(this.expression, '', group.baseUrl) : undefined);
      }
    }
    this.unit = layerScale(this.manifest.canvas.width, source.packWidth);
    for (const layer of [this.face, this.body, this.underlay]) layer.scale.set(this.unit);
    const posed = Boolean(this.pose);
    const { width: cw, height: ch } = this.manifest.canvas;
    const bottomPx = ch * this.manifest.content.bottomYRatio;

    // 姿势模式下整帧自带脸，叠加的眼/嘴是贴在那张脸上的 —— 两层必须共用
    // 同一个锚点。各用各的（整帧左上角、叠加层脚底）时，呼吸的纵向缩放
    // 会把两层往不同方向推：身子在起伏，嘴却钉在原地，看着就是嘴滑下来了。
    // 锚点取**人物底边**而不是画布底边：躯干没补完时两者不是一回事
    const anchorX = posed ? cw / 2 : 0;
    const anchorY = posed ? bottomPx : 0;
    for (const s of [this.underlay, this.body]) {
      s.pivot.set(anchorX / this.unit, anchorY / this.unit);
      s.position.set(anchorX, anchorY);
    }
    // rig 模式：pivot 在面心，头绕它相对身体轻微点动
    const faceY = posed ? bottomPx : ch * FACE_PIVOT_Y_RATIO;
    this.face.pivot.set(cw / 2 / this.unit, faceY / this.unit);
    this.face.position.set(cw / 2, faceY);
    this.head.position.set(0, 0);
    this.positionMouth();
  }

  // ---------------------------------------------------------------- 口型 / 眨眼 / 呼吸

  /**
   * 当前是不是唱歌表情。
   *
   * 按表情名判断而不是另设开关：情绪由服务端 llm.emotion 下发，
   * 切到 singing 就是在唱，多一个需要同步的状态位只会多一处出错的地方。
   */
  private isSinging(): boolean {
    return this.expression === SINGING_EXPRESSION;
  }

  /** TTS 音量包络驱动。0~1 */
  driveMouth(level: number): void {
    if (level >= this.thresholds.small) {
      if (this.pose === 'pose-sit' && this.mouthState === 'closed') {
        void this.setExpression(this.expression);
      }
      if (this.pendingClip) {
        ++this.clipSeq;
        this.pendingClip = null;
      }
      // D2: loop 片段或显式声明 interruptOnSpeech 的片段在开口说话时立即让位，恢复实时口型同步，杜绝哑剧
      if (
        this.activeClip &&
        (this.activeClip.loop || this.activeClip.interruptOnSpeech) &&
        this.activeClip.suppress.has('mouth')
      ) {
        this.cancelActiveClip('cancelled', { restoreMouth: false, restoreBlink: true, holdFullFrame: false });
      }
      if (!this.activeClip && this.heldClipFrame) {
        this.clearHeldClipFrame({ restoreBase: true });
      }
    }
    if (this.isLayerSuppressed('mouth')) return;
    const next: MouthState =
      level >= this.thresholds.open ? 'open'
        : level >= this.thresholds.small ? 'small'
          : 'closed';

    const now = performance.now();
    if (next === this.mouthState) return;

    if (next === 'closed') {
      // 闭合等滞回：元音间隙的短暂低谷不该让她抿嘴
      if (now < this.mouthHoldUntil) return;
    } else {
      // 张口方向隔一拍再换：贴图口型不是连续参数，跟着 20Hz 采样换只会发抖
      if (now < this.mouthNextChangeAt) return;
      this.mouthHoldUntil = now + (this.isSinging() ? SINGING_MOUTH_HOLD_MS : MOUTH_CLOSE_HOLD_MS);
    }

    this.mouthState = next;
    this.mouthNextChangeAt = now + MOUTH_MIN_INTERVAL_MS;
    if (this.gazeDirection !== null) this.syncGazeVisibility();
    void this.refreshMouth();
  }

  /**
   * 收口：立刻闭嘴，不受滞回与换帧间隔约束。
   *
   * 播放结束/打断/关掉口型同步都走这里。不能指望 driveMouth(0) ——
   * 收尾只会调用一次，落在滞回窗口里就被吞掉，嘴会一直张着。
   */
  closeMouth(): void {
    this.mouthHoldUntil = 0;
    this.mouthNextChangeAt = 0;
    if (this.mouthState === 'closed') return;
    this.mouthState = 'closed';
    if (this.gazeDirection !== null) this.syncGazeVisibility();
    if (this.isLayerSuppressed('mouth')) return;
    void this.refreshMouth();
  }

  private async refreshMouth(): Promise<void> {
    if (this.isLayerSuppressed('mouth')) return;
    if (this.pose) {
      await this.syncPoseMouth();
      return;
    }
    const src = this.expressionSource(this.expression, true);
    if (!src) return;
    const formToken = this.version;
    const token = ++this.mouthVersion;
    const texture = await this.optionalTexture(this.url(this.expression, src.entry.rig[mouthKey(this.mouthState)], src.baseUrl));
    if (!texture || this.destroyed || token !== this.mouthVersion || formToken !== this.version) return;
    if (this.isLayerSuppressed('mouth')) return;
    this.mouth.setTextureNow(texture);
    this.mouth.visible = true;
    this.positionMouth();
  }

  setAutoBlink(on: boolean): void {
    this.autoBlink = on;
    if (!on || !closedEyesEnabled) {
      if (this.blinkTimer) clearTimeout(this.blinkTimer);
      this.blinkTimer = null;
      void this.setEye('open');
    } else {
      this.scheduleBlink();
    }
  }

  setBreathing(on: boolean): void {
    this.breathing = on;
    if (!on) {
      // 缩放归位到基准（不是 1：基准里含着画布/贴图的换算比），旋转清零，
      // 位置交给 scaleParts —— 两种形态的锚点不同，在这里手写坐标必然漏掉一种
      for (const node of [this.underlay, this.body, this.face]) {
        node.scale.set(this.unit);
        node.rotation = 0;
      }
      this.body.y = 0;
      this.scaleParts();
    }
  }

  private scheduleBlink(): void {
    if (!closedEyesEnabled || !this.autoBlink) return;
    if (this.activeClip?.suppress.has('blink') || this.heldClipFrame) return;
    if (this.blinkTimer) clearTimeout(this.blinkTimer);
    const delay = BLINK_MIN_MS + Math.random() * (BLINK_MAX_MS - BLINK_MIN_MS);
    this.blinkTimer = setTimeout(() => {
      this.blinkTimer = null;
      if (this.destroyed || this.isLayerSuppressed('blink') || this.heldClipFrame) return;
      void this.blinkOnce();
    }, delay);
  }

  /**
   * 当前形态能不能眨眼。
   *
   * 判据必须按姿势算，不能只看表情级的 supportsBlink：做动作时头由姿势的
   * eyesClosed 叠层负责，表情支持而姿势没有这张图时，setEye 会把 head 藏起来 ——
   * 表现是脑袋凭空消失 110ms。
   */
  private canBlink(): boolean {
    if (!closedEyesEnabled) return false;
    if (this.isLayerSuppressed('blink')) return false;
    const src = this.expressionSource(this.expression, true);
    if (this.pose) {
      const pose = src?.entry.poses[this.pose];
      return this.pose !== 'pose-sit' && Boolean(pose?.files.eyesClosed);
    }
    // happy / eyes_closed 这类本来就闭眼，没有第二个眼态可切
    return Boolean(src?.entry.supportsBlink);
  }

  private async blinkOnce(): Promise<void> {
    if (!closedEyesEnabled) return;
    if (this.isLayerSuppressed('blink')) return;
    if (!this.canBlink()) {
      this.scheduleBlink();
      return;
    }
    await this.setEye('closed');
    setTimeout(() => {
      // 闭眼这 110ms 里可能换了表情或起了动作，新形态未必能睁 ——
      // 此时直接把状态归位即可，setEye 内部会按当前形态处理
      void this.setEye('open').then(() => {
        if (!this.destroyed) this.scheduleBlink();
      });
    }, BLINK_CLOSED_MS);
  }

  private async setEye(state: EyeState): Promise<void> {
    if (!closedEyesEnabled && state === 'closed') return;
    if (state === 'closed' && this.isLayerSuppressed('blink')) return;
    if (this.eye === state || this.destroyed) return;
    this.eye = state;
    const formToken = this.version;
    const token = ++this.eyeVersion;

    const src = this.expressionSource(this.expression, true);
    if (this.pose) {
      const pose = src?.entry.poses[this.pose];
      if (this.pose !== 'pose-sit' && src && pose?.files.eyesClosed) {
        if (state !== 'closed') {
          this.head.visible = false;
          return;
        }
        const texture = await this.optionalTexture(this.url(this.expression, pose.files.eyesClosed, src.baseUrl));
        if (!texture || this.destroyed || token !== this.eyeVersion || formToken !== this.version) return;
        this.head.setTextureNow(texture);
        this.head.visible = true;
      }
      return;
    }

    if (!src) return;
    const texture = await this.optionalTexture(
      this.url(this.expression, src.entry.rig[state === 'closed' ? 'headClosed' : 'headOpen'], src.baseUrl),
    );
    if (!texture || this.destroyed || token !== this.eyeVersion || formToken !== this.version) return;
    this.head.setTextureNow(texture);
  }

  private onTick(deltaMs: number, now?: number): void {
    // 淡入先跑：它不属于「呼吸」，关掉呼吸时表情切换仍然要正常淡完，
    // 否则 back 会永远停在半透明状态，画面上叠着两个她
    this.tickFade(deltaMs);
    if (this.variants) this.checkTiers(performance.now());
    if (this.activeClip) {
      this.tickClip(deltaMs, now);
    }
    if (this.lowPower || !this.breathing || this.isLayerSuppressed('breath') || this.heldClipFrame) return;
    this.elapsed += deltaMs;
    const seconds = this.elapsed / 1000;

    // ---- 呼吸：只保留呼吸缩放 + 缓慢横摆，不做周期性点头 ----
    // 之前叠加的 nod 双正弦会让头部按固定节拍上下点，像机器人一样机械；
    // 现在纵向位移完全跟随 4.1s 的呼吸曲线，横向与旋转只由低频 sway 驱动。
    // inhale: 呼吸主周期 ~4.1s，驱动身体缩放
    const inhale = (Math.sin(seconds * 1.52 - Math.PI / 2) + 1) * 0.5;
    // sway: 横向摇摆，两个不同频率的 sin 叠加，避免机械感
    const sway = Math.sin(seconds * 0.48 + 0.35) * 0.72 + Math.sin(seconds * 0.91 + 1.6) * 0.28;

    const scaleX = 1 + inhale * 0.006;
    const scaleY = 1 + inhale * 0.018;

    const { width: cw, height: ch } = this.manifest.canvas;
    const motionUnit = cw / 1024 * (this.cssWidth && this.cssWidth < 300 ? 0.5 : 1);
    const bottomPx = ch * this.manifest.content.bottomYRatio;
    const u = this.unit;

    if (this.pose) {
      // 姿势模式：整帧自带脸，叠加的眼/嘴贴在那张脸上 —— 两层必须跑同一套
      // 变换，差一点点嘴就会从脸上滑开。呼吸只靠缩放（锚点已在人物底边），
      // 灵动感交给横摆与微旋转，不做纵向位移
      const x = cw / 2 + sway * 3 * motionUnit;
      const rotation = sway * 0.004;
      for (const node of [this.underlay, this.body, this.face]) {
        node.scale.set(u * scaleX, u * scaleY);
        node.position.set(x, bottomPx);
        node.rotation = rotation;
      }
    } else {
      // rig 模式：身体与头是两个独立部件，头部只随呼吸缩放做极轻微的起伏，
      // 不再额外叠加周期性点头。body 的 pivot 在左上角，所以纵向缩放要用位移
      // 把**人物底边**钉回原处 —— 用画布高算的话底边会随呼吸上下飘（这正是加 unit 之前的老 bug）
      this.body.scale.set(u * scaleX, u * scaleY);
      this.body.y = bottomPx * (1 - scaleY);
      this.face.scale.set(u * (1 + inhale * 0.0015));
      this.face.position.set(cw / 2 + sway * 4.5 * motionUnit, ch * FACE_PIVOT_Y_RATIO - inhale * 4 * motionUnit);
      this.face.rotation = sway * 0.0055;
    }

    // ---- 说话摇摆：口型开着时整体轻微摆动 ----
    if (this.mouthState !== 'closed') {
      this.swayEnergy = 1;
    } else if (this.swayEnergy > 0) {
      this.swayEnergy = Math.max(0, this.swayEnergy - deltaMs / SWAY_DECAY_MS);
    }
    const wave = Math.sin(this.elapsed / SWAY_PERIOD_MS) * this.swayEnergy;
    this.root.rotation = wave * SWAY_MAX_RAD;
    this.root.x = this.baseX + wave * SWAY_MAX_X;
  }

  // ---------------------------------------------------------------- 闲置自动姿态

  /**
   * 某个表情当前可用的姿态池。
   *
   * 必须按 manifest 过滤：姿势整帧是逐张打包的，某张 outpaint/打包失败时
   * 它会从 manifest 里整个消失（scanPoses 缺 full 就丢弃）。不过滤的话
   * 游标会停在一个不存在的姿势上，轮换从此哑掉且不报错。
   */
  private posePool(expression: string): readonly string[] {
    const target = resolveExpressionName(expression);
    const src = this.expressionSource(target);
    if (!src) return [];
    return posePoolFor(target).filter((id) => Boolean(src.entry.poses[id]));
  }

  /**
   * 取下一个姿势。
   *
   * 情绪变了一律回代表姿态（池首），所以外部看到的仍然是「这个情绪 =
   * 这个样子」；只有 rotate 才往后走。环形推进而不是随机：三个都会被用到、
   * 绝不连续重复，而且可测 —— 随机的话测试只能测统计性质。
   */
  private pickPose(expression: string, reason: PoseReason): string | null {
    const pool = this.posePool(expression);
    if (!pool.length) return null;
    if (reason === 'emotion-change') {
      this.poseCursor.set(expression, 0);
      return pool[0];
    }
    // 开场：pickEntryLook 已经把游标定好了，照它取，别动它
    if (reason === 'entry') return pool[(this.poseCursor.get(expression) ?? 0) % pool.length];
    const next = ((this.poseCursor.get(expression) ?? 0) + 1) % pool.length;
    this.poseCursor.set(expression, next);
    return pool[next];
  }

  /**
   * 当前 manifest 里可作开场的表情：ENTRY_EXPRESSIONS 本身 + 皮肤包里对应的
   * 前缀名（christmas 的 xmas_normal 等）——按「去掉皮肤前缀后落在 ENTRY_EXPRESSIONS」
   * 判定，只保留 manifest 里确实存在的。
   */
  private entryExpressions(): string[] {
    const out: string[] = [];
    const names = Object.keys(this.manifest.expressions);
    for (const bare of ENTRY_EXPRESSIONS) {
      if (this.manifest.expressions[bare]) out.push(bare);
      for (const name of names) {
        if (name.length > bare.length && name.endsWith(`_${bare}`) && !out.includes(name)) out.push(name);
      }
    }
    return out;
  }

  /**
   * 挑一个开场形态：表情 + 姿态。
   *
   * 以前开场是写死的 —— mount 用 fallback 表情（eyes_closed），800ms 后
   * pickPose('emotion-change') 又把游标重置为 0，于是永远是闭眼微笑 + 合手。
   *
   * 现在从 ENTRY_EXPRESSIONS × 各自姿态池的全部组合里挑，并**剔掉上次那个**：
   * 用户要的是「不要每次进去都一样」，纯随机在 18 选 1 里还有 1/18 会重复。
   *
   * 只定表情与游标，真正摆姿态仍走 tryIdlePose('entry')，那里有说话/动作保护期
   * 的让路逻辑，不该在开场绕过。
   */
  private pickEntryLook(): { expression: string; pose: string | null } {
    const combos: Array<{ expression: string; index: number }> = [];
    for (const expr of this.entryExpressions()) {
      if (isClosedEyesExpression(expr)) continue;
      if (!this.manifest.expressions[expr]) continue;
      const pool = this.posePool(expr);
      // 没有姿态池的表情也能当开场（只是不摆姿势），别因此把它排除掉
      if (!pool.length) combos.push({ expression: expr, index: 0 });
      else for (let i = 0; i < pool.length; i++) combos.push({ expression: expr, index: i });
    }
    // 素材缺到一个开场表情都不剩时的安全网：回落到 fallback，别让开场崩掉
    if (!combos.length) {
      return { expression: resolveExpressionName(this.manifest.fallback.expression), pose: null };
    }

    const fresh = combos.filter((c) => `${c.expression}#${c.index}` !== getLastEntryLook());
    const from = fresh.length ? fresh : combos;
    // random() 理论上可以返回 1，夹一下别越界
    const pick = from[Math.min(from.length - 1, Math.floor(this.random() * from.length))];

    setLastEntryLook(`${pick.expression}#${pick.index}`);
    this.poseCursor.set(pick.expression, pick.index);
    return { expression: pick.expression, pose: this.posePool(pick.expression)[pick.index] ?? null };
  }

  /**
   * 排一次自动姿态。
   *
   * 情绪切换时摆出该情绪的代表姿态；之后每隔 POSE_ROTATE_MS 在池内往后轮一个。
   * 她忙（说话/录音/动作保护期）时不打扰，但会重排而不是放弃。
   */
  private scheduleIdlePose(delay = 800, reason: PoseReason = 'emotion-change'): void {
    if (this.idlePoseTimer) clearTimeout(this.idlePoseTimer);
    // 延迟一点再摆姿势，让表情切换先完成。reason 跟着闭包走，不另存字段 ——
    // 存了就有两份真相，重排时很容易只更新其中一份
    this.idlePoseTimer = setTimeout(() => {
      this.idlePoseTimer = null;
      void this.tryIdlePose(reason);
    }, delay);
  }

  private async tryIdlePose(reason: PoseReason = 'emotion-change'): Promise<void> {
    if (this.destroyed || this.lowPower || !this.idleOwner || prefersReducedMotion() ||
        this.heldClipFrame ||
        (reason === 'rotate' && this.expression.startsWith('xmas_') && !Object.keys(this.clipsMap).length)) return;

    // 说话中途换姿势会打断口型的连贯（身体整帧要重叠一次），
    // 所以等她说完 —— 但必须重排而不是放弃：直接 return 的话姿势会一直
    // 空着，要等到下一次「表情变化且恰好没在说话」才补上。
    // 重排时保留原 reason，否则一次说话就会把轮换降级成「回代表姿态」
    if (this.mouthState !== 'closed' || this.activeClip) {
      this.scheduleIdlePose(POSE_RETRY_MS, reason);
      return;
    }
    if (performance.now() < this.motionHoldUntil) {
      this.scheduleIdlePose(POSE_RETRY_MS, reason);
      return;
    }

    const next = this.pickPose(this.expression, reason);
    // 没有姿态池（singing）就一直保持无姿势，也不必再排轮换
    if (!next) return;
    if (this.pose === next) {
      // 池里只有一个可用姿势时轮换算出来还是它，别重贴一遍，但轮换要接着排
      if (reason === 'rotate') this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
      return;
    }

    await this.applyPose(this.expression, next);
    this.motionHoldUntil = performance.now() + MOTION_HOLD_MS;
    // 站定之后开始计时下一次换站姿；顺手把下一个整帧取回来，
    // 免得 50s 后换的那一下当场解码一张大图掉帧
    this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
    void this.prefetchNextPose();
  }

  /** 把姿态池里的下一个整帧提前取回来。失败无所谓，真要用时会重新取 */
  private async prefetchNextPose(): Promise<void> {
    const pool = this.posePool(this.expression);
    if (pool.length < 2) return;
    const next = pool[(((this.poseCursor.get(this.expression) ?? 0) + 1) % pool.length)];
    const src = this.expressionSource(this.expression, true);
    const pose = src?.entry.poses[next];
    if (!src || !pose) return;
    try {
      await this.texture(this.url(this.expression, pose.files.full, src.baseUrl));
    } catch {
      // 预取失败不影响任何事
    }
  }

  /** D3: 外部交互（说话/录音/手动动作）时推迟闲置自动姿态轮换，别在她忙或刚互动完就换姿势 */
  resetIdleTimer(): void {
    if (this.destroyed) return;
    if (this.idlePoseTimer) {
      this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
    } else if (this.idleOwner && !this.heldClipFrame && !this.lowPower) {
      this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
    }
  }

  // ---------------------------------------------------------------- 帧片段播放（AI 预制动画）与视线切换

  private clipAssetUrl(relPath: string): string {
    const trimmed = relPath.trim();
    if (/^(https?:\/\/|data:|\/)/i.test(trimmed)) return trimmed;
    return `${this.baseUrl}/${trimmed.replace(/^\/+/, '')}`;
  }

  private isLayerSuppressed(layer: ClipSuppressLayer): boolean {
    return Boolean(this.activeClip?.suppress.has(layer));
  }

  private setBaseLayersVisible(visible: boolean): void {
    this.underlay.visible = visible;
    this.body.visible = visible;
    this.face.visible = visible;
  }

  private emitClipChange(clipId: string | null, reason: 'start' | ClipEndReason): void {
    for (const listener of this.clipListeners) {
      try {
        listener(clipId, reason);
      } catch {
        // 单个监听器出错不影响播放器状态机
      }
    }
  }

  private releaseClipTexture(url: string): Promise<void> {
    return releaseTexture(url);
  }

  private releaseAllClipFrames(c: ActiveClipState): void {
    const urls = [...c.loadedFrames.values()].map((item) => item.url);
    c.loadedFrames.clear();
    c.inFlightFrames.clear();
    for (const url of urls) {
      void this.releaseClipTexture(url);
    }
  }

  private holdFullFrameFromClip(c: ActiveClipState): boolean {
    const heldIdx = c.loadedFrames.has(0) ? 0 : c.currentFrameIdx;
    const frame = c.loadedFrames.get(heldIdx);
    if (!frame) return false;
    c.loadedFrames.delete(heldIdx);
    const prev = this.heldClipFrame;
    this.heldClipFrame = null;
    if (prev) {
      void this.releaseClipTexture(prev.url);
    }
    const packWidth = c.entry.packWidth && c.entry.packWidth > 0 ? c.entry.packWidth : this.manifest.packWidth;
    this.heldClipFrame = {
      clipId: c.id,
      url: frame.url,
      texture: frame.texture,
      packWidth,
    };
    this.clipContainer.scale.set(layerScale(this.manifest.canvas.width, packWidth));
    this.clipContainer.pivot.set(0, 0);
    this.clipContainer.position.set(0, 0);
    this.clipContainer.visible = true;
    this.clipSprite.texture = frame.texture;
    this.clipSprite.alpha = 1;
    this.gazeContainer.visible = false;
    this.setBaseLayersVisible(false);
    return true;
  }

  private clearHeldClipFrame(opts?: { restoreBase?: boolean }): void {
    const held = this.heldClipFrame;
    if (!held) return;
    this.heldClipFrame = null;
    if (!this.activeClip) {
      this.clipContainer.visible = false;
      this.clipSprite.texture = Texture.EMPTY;
      this.clipSprite.alpha = 1;
    }
    void this.releaseClipTexture(held.url);
    if (opts?.restoreBase && !this.activeClip) {
      this.setBaseLayersVisible(true);
      if (this.gazeDirection !== null) this.syncGazeVisibility();
      if (this.autoBlink && closedEyesEnabled && !this.blinkTimer) {
        this.scheduleBlink();
      }
      if (!this.destroyed && !this.lowPower && this.idleOwner && !this.idlePoseTimer) {
        this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
      }
    }
  }

  /**
   * 播放一条在 manifest.clips（或兼容 manifest.transitions）声明的帧片段。
   * - 无配置 / 帧为空 / 唱歌中 / reduced-motion/ 冷却中 / 首帧加载失败：返回 false，不改变现有静态立绘
   * - 懒加载帧纹理（首帧就绪后立即边播边预取后继帧），按 fps 切帧，支持 loop / pingpong
   * - 按 suppress 屏蔽 mouth / blink / breath，播完按 to.expression 落定并用 exitFadeMs 淡回静态立绘
   */
  async playClip(id: string, opts?: PlayClipOptions): Promise<boolean> {
    return this.playClipInternal(id, opts, null);
  }

  /**
   * 可选开关式情绪 → 预制动画过渡（chat.setEmotion 触发）：
   * - happy → happy_react、surprised → surprised_react、blush/embarrassed/loving → shy_react
   * - 无对应 clip、开关关闭、正在播/加载 clip、说话/唱歌中、prefers-reduced-motion 或冷却中一律静默返回 false
   * - 防循环规则：
   *   1) 任意 clip 刚结束未满最小间隔（默认 3s）不触发；
   *   2) 刚播完的 clip 落定表情与本次情绪目标一致（如 pet_react 落定 happy → 紧随 happy）且仍处该表情或保护窗内，不触发。
   */
  async tryPlayEmotionClip(
    emotion: Emotion | string,
    opts?: TryEmotionClipOptions,
  ): Promise<boolean> {
    if (this.destroyed || !this.emotionClipsEnabled) return false;
    const key = String(emotion ?? '').trim().toLowerCase();
    const clipId = EMOTION_TRANSITION_CLIPS[key];
    if (!clipId) return false;

    const entry = this.clipsMap[clipId];
    if (!entry || !entry.frames.length) return false;
    if (this.activeClip || this.pendingClip) return false;
    if (this.mouthState !== 'closed' || this.isSinging()) return false;
    if (prefersReducedMotion()) return false;

    const now = Date.now();
    const minIntervalMs = Math.max(0, opts?.minIntervalMs ?? EMOTION_CLIP_MIN_INTERVAL_MS);
    if (now - this.lastClipEndedAt < minIntervalMs) return false;

    if (this.lastClipSettled?.toExpression) {
      const settledExpr = this.lastClipSettled.toExpression;
      const settleGuardMs = Math.max(0, opts?.settleGuardMs ?? EMOTION_CLIP_SETTLE_GUARD_MS);
      const targets = new Set<string>([resolveExpressionName(key)]);
      for (const raw of [
        this.manifest.emotionMap?.[key as Emotion],
        this.defaultManifest !== this.manifest
          ? this.defaultManifest.emotionMap?.[key as Emotion]
          : undefined,
      ]) {
        for (const expr of toExpressionList(raw)) {
          targets.add(resolveExpressionName(expr));
        }
      }
      if (entry.to?.expression) {
        targets.add(resolveExpressionName(entry.to.expression));
      }
      if (
        targets.has(settledExpr) &&
        (this.expression === settledExpr || now - this.lastClipSettled.endedAt < settleGuardMs)
      ) {
        return false;
      }
    }

    return this.playClipInternal(clipId, { interruptOnSpeech: true }, key);
  }

  private async playClipInternal(
    id: string,
    opts: PlayClipOptions | undefined,
    forEmotion: string | null,
  ): Promise<boolean> {
    if (this.destroyed) return false;
    const key = id.trim();
    const entry = key ? this.clipsMap[key] : undefined;
    if (!entry || !entry.frames.length || (this.skin && (entry.skin ?? 'default') !== this.skin)) return false;
    if (this.isSinging()) return false;

    const loop = opts?.loop ?? Boolean(entry.loop);
    const interruptOnSpeech =
      opts?.interruptOnSpeech !== undefined
        ? Boolean(opts.interruptOnSpeech)
        : entry.interruptOnSpeech !== undefined
          ? Boolean(entry.interruptOnSpeech)
          : loop;
    if (this.lowPower || (!opts?.ignoreReducedMotion && prefersReducedMotion())) {
      return false;
    }

    const cooldownMs = Math.max(0, entry.cooldownMs ?? 0);
    if (!opts?.ignoreCooldown && cooldownMs > 0) {
      const readyAt = this.clipCooldownUntil.get(key) ?? 0;
      if (Date.now() < readyAt) return false;
    }

    // 中断正在播放的前一条片段（若有）；若前一条为 fullFrame，加载期间保持其首帧覆盖
    if (this.activeClip) {
      this.cancelActiveClip('cancelled', { restoreMouth: false, restoreBlink: false, holdFullFrame: true });
    }

    const n = entry.frames.length;
    const pingpong = Boolean(opts?.pingpong ?? entry.pingpong);
    const sequence: number[] = [];
    for (let i = 0; i < n; i++) sequence.push(i);
    if (loop && pingpong && n > 2) {
      for (let i = n - 2; i >= 1; i--) sequence.push(i);
    }

    const token = ++this.version;
    const seq = ++this.clipSeq;
    const elapsedMs = Math.max(0, opts?.elapsedMs ?? 0);
    const receivedAt = performance.now();
    const step = Math.floor(elapsedMs * (entry.fps || 12) / 1000);
    if (!loop && step >= sequence.length) { this.pendingClip = null; return false; }
    const start = step % sequence.length;
    const firstFrameIdx = sequence[start];
    const firstUrl = this.clipAssetUrl(entry.frames[firstFrameIdx]);
    this.pendingClip = {
      seq,
      clipId: key,
      toExpression: entry.to?.expression ? resolveExpressionName(entry.to.expression) : null,
      emotion: forEmotion,
    };

    const fullFrame = Boolean(entry.fullFrame);
    const frame0Url = fullFrame && firstFrameIdx !== 0
      ? this.clipAssetUrl(entry.frames[0])
      : null;
    const validFirst = () => !this.destroyed && seq === this.clipSeq && token === this.version;
    const firstResult = await Promise.allSettled([
      decodeClipTexture(firstUrl, validFirst),
      frame0Url ? decodeClipTexture(frame0Url, validFirst) : Promise.resolve(null),
    ]);
    const firstOk = firstResult[0].status === 'fulfilled' ? firstResult[0].value : null;
    const frame0Ok = firstResult[1].status === 'fulfilled' ? firstResult[1].value : null;
    if (!firstOk || (frame0Url && !frame0Ok)) {
      if (this.pendingClip?.seq === seq) this.pendingClip = null;
      if (firstOk) void this.releaseClipTexture(firstUrl);
      if (frame0Url && frame0Ok) void this.releaseClipTexture(frame0Url);
      if (!this.destroyed && seq === this.clipSeq && token === this.version && this.clipGroup?.clips?.[key]) {
        // A missing HD frame invalidates this whole group. Never splice base frames into it.
        this.variants?.groups.forEach((m, id) => {
          if (m === this.clipGroup) this.variants?.groups.delete(id);
        });
        this.clipGroup = undefined;
        this.clipsMap = normalizeClipsMap(this.manifest.clips, this.manifest.transitions);
        return this.playClipInternal(id, opts, forEmotion);
      }
      return false;
    }
    const firstTexture = firstOk;

    if (this.pendingClip?.seq === seq) this.pendingClip = null;
    if (this.destroyed || token !== this.version || seq !== this.clipSeq) {
      void this.releaseClipTexture(firstUrl);
      if (frame0Url && frame0Ok) void this.releaseClipTexture(frame0Url);
      return false;
    }
    const loadedFrames = new Map<number, { url: string; texture: Texture }>([
      [firstFrameIdx, { url: firstUrl, texture: firstTexture }],
    ]);
    if (frame0Url && frame0Ok) loadedFrames.set(0, { url: frame0Url, texture: frame0Ok });

    if (cooldownMs > 0 && !opts?.managedCooldown) {
      this.clipCooldownUntil.set(key, Date.now() + cooldownMs);
    }

    const suppressList = entry.suppress !== undefined ? entry.suppress : DEFAULT_CLIP_SUPPRESS;
    const suppress = new Set<ClipSuppressLayer>(suppressList);
    const hidesBaseLayers = fullFrame || suppress.size > 0;
    const enterFadeMs = elapsedMs > 0 ? 0 : Math.max(0, opts?.enterFadeMs ?? entry.enterFadeMs ?? 0);
    const exitFadeMs = Math.max(0, opts?.exitFadeMs ?? entry.exitFadeMs ?? DEFAULT_CLIP_EXIT_FADE_MS);

    if (suppress.has('blink') && this.blinkTimer) {
      clearTimeout(this.blinkTimer);
      this.blinkTimer = null;
    }

    const hideBaseImmediately = fullFrame || (enterFadeMs === 0 && hidesBaseLayers);
    this.clearHeldClipFrame({ restoreBase: !hideBaseImmediately });

    const clipPackWidth = entry.packWidth && entry.packWidth > 0 ? entry.packWidth : this.manifest.packWidth;
    const clipUnit = layerScale(this.manifest.canvas.width, clipPackWidth);
    this.clipContainer.scale.set(clipUnit);
    this.clipContainer.pivot.set(0, 0);
    this.clipContainer.position.set(0, 0);
    this.clipContainer.visible = true;
    this.clipSprite.texture = firstTexture;
    this.clipSprite.alpha = enterFadeMs > 0 ? 0 : 1;

    // 播放期间隐藏视线叠层；fullFrame（含 enterFade）或无进场淡入时直接隐藏静态底层避免错位旧立绘/重影
    this.gazeContainer.visible = false;
    if (hideBaseImmediately) {
      this.setBaseLayersVisible(false);
    }

    const active: ActiveClipState = {
      id: key,
      entry,
      token,
      seq,
      phase: enterFadeMs > 0 ? 'entering' : 'playing',
      sequence,
      currentSeqPos: start,
      currentFrameIdx: firstFrameIdx,
      elapsedMs,
      originMs: (opts?.elapsedMs === undefined ? performance.now() : receivedAt) - elapsedMs,
      missed: 0,
      pressure: false,
      enterElapsedMs: 0,
      enterFadeMs,
      exitElapsedMs: 0,
      exitFadeMs,
      fps: entry.fps > 0 ? entry.fps : 12,
      loop,
      interruptOnSpeech,
      fullFrame,
      suppress,
      hidesBaseLayers,
      loadedFrames,
      inFlightFrames: new Set(),
      settled: false,
      forEmotion,
      onComplete: opts?.onComplete,
    };
    this.activeClip = active;
    this.emitClipChange(key, 'start');

    // 边播边预取后继帧；若声明了 to.expression，顺手预热目标表情贴图
    this.updateClipWindow(active);
    if (!loop && entry.to?.expression) {
      this.prefetchClipTarget(entry.to.expression, entry.to.pose ?? null);
    }
    return true;
  }

  /** 立即停止当前播放中的帧片段并恢复静态立绘与被屏蔽的口型/眨眼/呼吸（fullFrame 片段保持首帧静图覆盖） */
  stopClip(): void {
    ++this.clipSeq;
    this.pendingClip = null;
    if (!this.activeClip) return;
    this.cancelActiveClip('stopped', { restoreMouth: true, restoreBlink: true, holdFullFrame: true });
  }

  private clipKeepWindow(c: ActiveClipState): Set<number> {
    if (!c.fullFrame) return clipWindow(c.sequence, c.currentSeqPos, c.loop, c.pressure);
    const keep = new Set<number>([0]);
    const n = c.sequence.length;
    if (!n) return keep;
    keep.add(c.sequence[c.currentSeqPos]);
    const nextPos = c.currentSeqPos + 1;
    if (c.loop || nextPos < n) keep.add(c.sequence[nextPos % n]);
    return keep;
  }

  private updateClipWindow(c: ActiveClipState): void {
    const keep = this.clipKeepWindow(c);
    for (const [idx, item] of c.loadedFrames) {
      if (keep.has(idx)) continue;
      if (this.clipSprite.texture === item.texture) {
        if (c.fullFrame) {
          const f0 = c.loadedFrames.get(0);
          this.clipSprite.texture = f0 ? f0.texture : Texture.EMPTY;
        } else {
          // 缺帧时先露出静态层，不能继续显示已卸载的贴图。
          this.setBaseLayersVisible(true);
          this.clipSprite.texture = Texture.EMPTY;
        }
      }
      c.loadedFrames.delete(idx);
      void this.releaseClipTexture(item.url);
    }
    for (const idx of keep) {
      if (c.loadedFrames.has(idx) || c.inFlightFrames.has(idx)) continue;
      const url = this.clipAssetUrl(c.entry.frames[idx]);
      const valid = () => !this.destroyed && this.activeClip === c && c.seq === this.clipSeq &&
        this.clipKeepWindow(c).has(idx);
      c.inFlightFrames.add(idx);
      void decodeClipTexture(url, valid).then(texture => {
        c.inFlightFrames.delete(idx);
        if (!valid()) {
          void this.releaseClipTexture(url);
          return;
        }
        c.loadedFrames.set(idx, { url, texture });
        // 预取开始后可能已经进入这一帧。
        if (c.currentFrameIdx === idx && c.phase !== 'exiting') {
          this.clipSprite.texture = texture;
          if ((c.fullFrame || c.phase === 'playing') && c.hidesBaseLayers) this.setBaseLayersVisible(false);
        }
      }, () => c.inFlightFrames.delete(idx));
    }
  }

  private prefetchClipTarget(exprName: string, poseId: string | null): void {
    const target = resolveExpressionName(exprName);
    const src = this.expressionSource(target);
    if (!src) return;
    if (poseId && src.entry.poses[poseId]) {
      void this.texture(this.url(target, src.entry.poses[poseId].files.full, src.baseUrl)).catch(() => {});
      return;
    }
    const urls = [
      src.entry.underlay ? this.url(target, src.entry.underlay, src.baseUrl) : null,
      this.url(target, src.entry.rig.body, src.baseUrl),
      this.url(target, src.entry.rig.headOpen, src.baseUrl),
      this.url(target, src.entry.rig[mouthKey(this.mouthState)], src.baseUrl),
    ].filter((u): u is string => Boolean(u));
    for (const u of urls) {
      void this.texture(u).catch(() => {});
    }
  }

  private tickClip(deltaMs: number, now?: number): void {
    const c = this.activeClip;
    if (!c) return;
    const dt = Number.isFinite(deltaMs) && deltaMs > 0 ? deltaMs : 0;

    if (c.phase === 'entering') {
      c.enterElapsedMs += dt;
      const p = c.enterFadeMs > 0 ? Math.min(1, c.enterElapsedMs / c.enterFadeMs) : 1;
      this.clipSprite.alpha = p;
      if (p >= 1) {
        c.phase = 'playing';
        this.clipSprite.alpha = 1;
        if (c.hidesBaseLayers) this.setBaseLayersVisible(false);
      }
      return;
    }

    if (c.phase === 'playing') {
      // Pixi 会截断长帧 deltaMS。挂载后使用本进程单调时间；手动 tick 保留虚拟时钟。
      c.elapsedMs = now === undefined ? c.elapsedMs + dt : Math.max(0, now - c.originMs);
      // 长时间循环播放（如专注陪读 focus_write_loop）按单周期取模，防止累计毫秒浮点漂移
      if (c.loop && c.sequence.length > 0 && c.fps > 0) {
        const cycleMs = (c.sequence.length * 1000) / c.fps;
        if (cycleMs > 0 && c.elapsedMs >= cycleMs) {
          c.elapsedMs = c.elapsedMs % cycleMs;
        }
      }
      const step = Math.floor((c.elapsedMs / 1000) * c.fps);
      if (!c.loop && step >= c.sequence.length) {
        this.beginClipExit(c);
        return;
      }
      const seqPos = c.loop ? (step % c.sequence.length) : step;
      const frameIdx = c.sequence[seqPos];
      if (frameIdx !== c.currentFrameIdx || seqPos !== c.currentSeqPos) {
        c.currentSeqPos = seqPos;
        c.currentFrameIdx = frameIdx;
        const cached = c.loadedFrames.get(frameIdx);
        if (cached) {
          c.missed = 0;
          this.clipSprite.texture = cached.texture;
          if (c.hidesBaseLayers) this.setBaseLayersVisible(false);
        } else if (++c.missed >= 3) {
          if (c.pressure) {
            this.cancelActiveClip('error', { restoreMouth: true, restoreBlink: true, holdFullFrame: true });
            return;
          }
          c.pressure = true;
          c.missed = 0;
        }
        this.updateClipWindow(c);
      }
      return;
    }

    if (c.phase === 'exiting') {
      if (!c.settled) return;
      c.exitElapsedMs += dt;
      const p = c.exitFadeMs > 0 ? Math.min(1, c.exitElapsedMs / c.exitFadeMs) : 1;
      this.clipSprite.alpha = 1 - p;
      if (p >= 1) {
        this.finishClip(c, 'finished');
      }
    }
  }

  private beginClipExit(c: ActiveClipState): void {
    if (c.fullFrame) {
      this.finishClip(c, 'finished');
      return;
    }
    c.phase = 'exiting';
    c.exitElapsedMs = 0;
    const targetExpr = c.entry.to?.expression;
    const targetPose = c.entry.to?.pose ?? null;
    if (targetExpr) {
      c.settled = false;
      void this.settleClipTarget(c, targetExpr, targetPose);
      return;
    }
    this.setBaseLayersVisible(true);
    c.settled = true;
    if (c.exitFadeMs <= 0) {
      this.finishClip(c, 'finished');
    }
  }

  private async settleClipTarget(
    c: ActiveClipState,
    exprName: string,
    poseId: string | null,
  ): Promise<void> {
    let target = resolveExpressionName(exprName);
    let src = this.expressionSource(target);
    if (!src) {
      const mapped = this.resolveEmotionCandidates(exprName as Emotion)[0];
      if (mapped) {
        target = mapped;
        src = this.expressionSource(target);
      }
    }
    if (src) {
      const { entry, baseUrl } = src;
      const pose = poseId ? entry.poses[poseId] : undefined;
      try {
        if (pose && poseId) {
          const full = await this.texture(this.url(target, pose.files.full, baseUrl));
          if (this.destroyed || this.activeClip !== c) return;
          this.displayedRig = src.manifest === this.rigGroup ? this.rigGroup : undefined;
          this.expression = target;
          this.pose = poseId;
          if (!closedEyesEnabled) this.eye = 'open';
          ++this.mouthVersion;
          ++this.eyeVersion;
          this.swapGroup([[this.body, full], [this.underlay, Texture.EMPTY]], 0);
          this.head.visible = false;
          this.mouth.visible = false;
          this.scaleParts();
        } else {
          const eye = closedEyesEnabled ? this.eye : 'open';
          const supportsBlink = effectiveSupportsBlink(entry.supportsBlink);
          const [underlay, body, head, mouth] = await Promise.all([
            entry.underlay ? this.texture(this.url(target, entry.underlay, baseUrl)) : Promise.resolve(Texture.EMPTY),
            this.texture(this.url(target, entry.rig.body, baseUrl)),
            this.texture(this.url(target, entry.rig[eye === 'closed' && supportsBlink ? 'headClosed' : 'headOpen'], baseUrl)),
            this.texture(this.url(target, entry.rig[mouthKey(this.mouthState)], baseUrl)),
          ]);
          if (this.destroyed || this.activeClip !== c) return;
          this.displayedRig = src.manifest === this.rigGroup ? this.rigGroup : undefined;
          this.expression = target;
          this.pose = null;
          if (!closedEyesEnabled) this.eye = 'open';
          ++this.mouthVersion;
          ++this.eyeVersion;
          this.swapGroup([
            [this.underlay, underlay],
            [this.body, body],
            [this.head, head],
            [this.mouth, mouth],
          ], 0);
          this.head.visible = true;
          this.mouth.visible = true;
          this.scaleParts();
        }
      } catch {
        // 目标表情贴图加载失败时保持原有静态立绘，避免卡住退出流程
      }
    }
    if (this.destroyed || this.activeClip !== c) return;
    this.setBaseLayersVisible(true);
    c.settled = true;
    if (c.exitFadeMs <= 0) {
      this.finishClip(c, 'finished');
    }
  }

  private finishClip(c: ActiveClipState, reason: ClipEndReason): void {
    if (this.activeClip !== c) return;
    this.activeClip = null;
    const held = c.fullFrame && this.holdFullFrameFromClip(c);
    if (!held) {
      this.clipContainer.visible = false;
      this.clipSprite.texture = Texture.EMPTY;
      this.clipSprite.alpha = 1;
    }
    this.releaseAllClipFrames(c);

    const endedAt = Date.now();
    this.lastClipEndedAt = endedAt;
    if (reason === 'finished') {
      this.lastClipSettled = {
        clipId: c.id,
        toExpression: c.entry.to?.expression ? resolveExpressionName(c.entry.to.expression) : this.expression,
        forEmotion: c.forEmotion,
        endedAt,
      };
      // D3: 片段正常结束后推迟挂起的姿态轮换至冷静期，避免 1.2s 内立刻闪切回旧 pose
      if (this.idlePoseTimer) {
        this.scheduleIdlePose(POSE_ROTATE_MS, 'rotate');
      }
    }

    if (!held) {
      this.setBaseLayersVisible(true);
      if (this.gazeDirection !== null) this.syncGazeVisibility();
      if (c.suppress.has('mouth')) {
        void this.refreshMouth();
      }
      if (c.suppress.has('blink') && this.autoBlink && closedEyesEnabled) {
        this.scheduleBlink();
      }
    }

    this.emitClipChange(null, reason);
    c.onComplete?.(reason);
  }

  private cancelActiveClip(
    reason: ClipEndReason,
    restore: { restoreMouth: boolean; restoreBlink: boolean; holdFullFrame?: boolean },
  ): void {
    const c = this.activeClip;
    if (!c) return;
    this.activeClip = null;
    const held = Boolean(restore.holdFullFrame && c.fullFrame && this.holdFullFrameFromClip(c));
    if (!held) {
      this.clipContainer.visible = false;
      this.clipSprite.texture = Texture.EMPTY;
      this.clipSprite.alpha = 1;
    }
    this.releaseAllClipFrames(c);
    this.lastClipEndedAt = Date.now();

    if (!held) {
      if (this.heldClipFrame) {
        this.clearHeldClipFrame({ restoreBase: false });
      }
      this.setBaseLayersVisible(true);
      if (this.gazeDirection !== null) this.syncGazeVisibility();
      if (restore.restoreMouth && c.suppress.has('mouth')) {
        void this.refreshMouth();
      }
      if (restore.restoreBlink && c.suppress.has('blink') && this.autoBlink && closedEyesEnabled) {
        this.scheduleBlink();
      }
    }

    this.emitClipChange(null, reason);
    c.onComplete?.(reason);
  }

  /**
   * 切换视线整图（不拆层）。无 gaze 配置时静默返回 false，不改变任何渲染层。
   * 传 null 清除视线叠层并恢复静态立绘。
   */
  async setGaze(direction: GazeDirection | null): Promise<boolean> {
    if (this.destroyed || !this.gazeConfig || (direction && this.lowPower)) return false;
    const token = ++this.gazeVersion;

    if (direction === null) {
      this.gazeDirection = null;
      this.gazeContainer.visible = false;
      this.gazeSprite.texture = Texture.EMPTY;
      this.releaseGroup(this.gazeGroup);
      if (!this.activeClip && !this.heldClipFrame) this.setBaseLayersVisible(true);
      return true;
    }

    const rel = this.gazeConfig[direction];
    if (!rel) {
      if (direction === 'center') {
        this.gazeDirection = 'center';
        this.gazeContainer.visible = false;
        this.gazeSprite.texture = Texture.EMPTY;
        if (!this.activeClip && !this.heldClipFrame) this.setBaseLayersVisible(true);
        return true;
      }
      return false;
    }

    let tex: Texture;
    try {
      tex = await this.texture(this.clipAssetUrl(rel));
    } catch {
      // A missing/corrupt HD gaze file drops that immutable group and retries
      // the base gaze sheet; never leave gaze stuck on a dead URL.
      if (this.gazeGroup && !this.destroyed && token === this.gazeVersion) {
        const failed = this.gazeGroup;
        this.gazeGroup = undefined;
        this.variants?.groups.forEach((m, id) => {
          if (m === failed) this.variants?.groups.delete(id);
        });
        this.gazeConfig = normalizeGazeConfig(this.manifest.gaze) ?? null;
        if (this.gazeConfig && !this.destroyed && token === this.gazeVersion) {
          return this.setGaze(direction);
        }
      }
      return false;
    }
    if (this.destroyed || token !== this.gazeVersion) return false;

    this.gazeDirection = direction;
    const gazePackWidth =
      this.gazeConfig.packWidth && this.gazeConfig.packWidth > 0
        ? this.gazeConfig.packWidth
        : this.manifest.packWidth;
    this.gazeContainer.scale.set(layerScale(this.manifest.canvas.width, gazePackWidth));
    this.gazeContainer.pivot.set(0, 0);
    this.gazeContainer.position.set(0, 0);
    this.gazeSprite.texture = tex;
    this.syncGazeVisibility();
    return true;
  }

  private syncGazeVisibility(): void {
    if (this.gazeDirection === null) return;
    const hasTex = Boolean(this.gazeSprite.texture && this.gazeSprite.texture !== Texture.EMPTY);
    const showGaze =
      hasTex &&
      !this.activeClip &&
      !this.heldClipFrame &&
      this.mouthState === 'closed' &&
      !this.isSinging();
    this.gazeContainer.visible = showGaze;
    if (!this.activeClip && !this.heldClipFrame) {
      this.setBaseLayersVisible(!showGaze);
    }
  }

  // ---------------------------------------------------------------- 场景

  setScene(place: ScenePlace, time: SceneTime, target: HTMLImageElement): string {
    if (this.skin === 'christmas') time = 'night';
    const primaryPath = this.manifest.backgrounds?.[place]?.[time];
    if (primaryPath) {
      // 背景走普通 img，不占 PixiJS 显存：它是全屏静态图，没必要进 GPU 纹理池
      target.src = `${this.baseUrl}/${primaryPath}`;
      return `场景已切到 ${place} · ${time}`;
    }
    // 显式绑定皮肤（如 christmas）时禁止跨装借用默认皮肤背景；
    // 圣诞装无午景时优先落本装夜景，无匹配则保留原景返回「场景未变」
    if (this.skin) {
      return '场景未变';
    }
    const fallbackPath = this.defaultManifest.backgrounds?.[place]?.[time];
    if (fallbackPath) {
      target.src = `${this.defaultBaseUrl}/${fallbackPath}`;
      return `场景已切到 ${place} · ${time}`;
    }
    return `没有 ${place}/${time} 这个场景`;
  }

  /** 服务端 self.screen.set_theme 只给 light/dark，映射成昼夜 */
  themeToTime(theme: string): SceneTime {
    return theme === 'light' ? 'noon' : 'night';
  }

  // ---------------------------------------------------------------- 收尾

  async destroy(): Promise<void> {
    this.destroyed = true;
    this.pendingClip = null;
    if (this.activeClip) {
      const c = this.activeClip;
      this.activeClip = null;
      this.clipContainer.visible = false;
      this.clipSprite.texture = Texture.EMPTY;
      this.releaseAllClipFrames(c);
    }
    if (this.heldClipFrame) {
      const held = this.heldClipFrame;
      this.heldClipFrame = null;
      this.clipContainer.visible = false;
      this.clipSprite.texture = Texture.EMPTY;
      await this.releaseClipTexture(held.url);
    }
    this.clipListeners.clear();
    if (this.blinkTimer) clearTimeout(this.blinkTimer);
    this.blinkTimer = null;
    if (this.idlePoseTimer) clearTimeout(this.idlePoseTimer);
    this.idlePoseTimer = null;
    // removeView 必须为 false：pixi8 的 destroy(true) 会把 <canvas> 从 DOM 里摘掉，
    // 换肤重建引擎时会复用到同一个 canvas 元素（StageCanvas 只挂一个 <canvas>），
    // 被摘掉后再 mount 就是在一块游离的 canvas 上渲染 —— 页面上一片空白（点换装立绘消失）。
    this.app?.destroy(false, { children: true });
    this.app = null;
    // 显存不会自己回收，必须显式卸载 —— 但只卸载没人再用的，见 textureCache
    for (const path of this.loaded) {
      await releaseTexture(path);
    }
    this.loaded.clear();
  }
}
