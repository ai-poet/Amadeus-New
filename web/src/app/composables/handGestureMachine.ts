/**
 * Pure geometry, hand-feature extraction, and gesture state machine for E2 Hand-to-Pet
 * and 摄像头手势 2.0（挥手 / 比心 / 手掌停下 / 指向看屏）。
 *
 * 隐私边界：本模块纯几何计算，仅消费内存中的归一化关键点坐标，
 * 不读写磁盘、不触碰网络、不做人脸身份识别或情绪推断。
 */

export type CoreTouchGesture = 'pet' | 'poke' | 'stroke';
export type ExpressiveHandGesture = 'wave' | 'heart' | 'palm_stop' | 'look_point';
export type HandGesture = CoreTouchGesture | ExpressiveHandGesture;
export type HandTrackingStatus = 'off' | 'starting' | 'active' | 'idle' | 'denied' | 'unavailable' | 'error';
export type HandTrackingSurface = 'off' | 'stage' | 'pet' | 'probe' | 'paused' | 'idle';

export type StageTouchMotion = 'cheer' | 'surprise' | 'wave' | 'shy' | 'shake' | 'think';
export type StageTouchEmotion = 'happy' | 'angry' | 'embarrassed' | 'silly' | 'thinking';

export interface NormalizedPoint {
  x: number;
  y: number;
}

export interface NormalizedRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface HandLandmark {
  x: number;
  y: number;
  z?: number;
}

export interface ExtractedHandFeatures {
  /** 用于光点显示的归一化坐标（食指指尖优先，缺失时回落掌心） */
  x: number;
  y: number;
  /** 掌心坐标（landmark 0/5/9/13/17 平均，不足时回落 landmark 9） */
  palm: NormalizedPoint;
  /** 食指指尖坐标（landmark 8，缺失时回落掌心） */
  indexTip: NormalizedPoint;
  /** 拇指指尖(#4) 与食指指尖(#8) 的归一化欧氏距离；不可计算时为 Infinity */
  pinchDistance: number;
  /** 是否达到捏合阈值 */
  pinching: boolean;
}

export interface HandFrameInput {
  expressiveEnabled?: boolean;
  /** 21 个归一化手部关键点（提供时优先于直接 x/y） */
  landmarks?: readonly HandLandmark[] | null;
  /** 第二只手的 21 个归一化关键点（用于双手对称比心，单手或未检出时省略） */
  secondaryLandmarks?: readonly HandLandmark[] | null;
  /** 直接提供的原始坐标（单测或帧差兜底使用） */
  x?: number;
  y?: number;
  /** 直接提供的捏合状态（未提供 landmarks 时生效） */
  pinching?: boolean;
  /** 置信度 [0, 1]，默认 1 */
  confidence?: number;
  /** 单调毫秒时间戳 */
  ts: number;
}

export interface AnalyzedHandPose {
  palm: NormalizedPoint;
  wrist: NormalizedPoint;
  indexTip: NormalizedPoint;
  thumbTip: NormalizedPoint;
  palmScale: number;
  pinchDistance: number;
  thumbExtended: boolean;
  indexExtended: boolean;
  middleExtended: boolean;
  ringExtended: boolean;
  pinkyExtended: boolean;
  /** 伸展手指数（0..5） */
  extendedCount: number;
  /** 张开手掌（至少 4 指伸展，其中至少 3 根非拇指伸展） */
  openPalm: boolean;
  /** 朝向镜头的直立张开手掌（用于「手掌向前=停下」palm_stop） */
  uprightOpenPalm: boolean;
  /** 仅食指伸展、其余三指收拢的指向手势（用于「看这个」look_point） */
  pointingIndex: boolean;
  /** 单手比心（拇指-食指捏合成圈、其余三指收拢、位于画面中上部/脸部附近） */
  singleHandHeart: boolean;
}

export interface HandTrackingSample {
  /** 镜像后的归一化横坐标 [0, 1]（0=左，1=右） */
  x: number;
  /** 归一化纵坐标 [0, 1]（0=上，1=下） */
  y: number;
  /** 本帧触发的手势；未触发时为 null */
  gesture: HandGesture | null;
  /** 掌心或指尖是否落在目标立绘包围盒内 */
  inside: boolean;
  /** 识别置信度 [0, 1] */
  confidence: number;
  /** 本帧是否检测到手 */
  visible: boolean;
  /** 本帧是否处于捏合状态 */
  pinching: boolean;
  /** 帧时间戳 ms */
  ts: number;
}

export interface HandCursorState {
  x: number;
  y: number;
  visible: boolean;
  inside: boolean;
  pinching: boolean;
  confidence: number;
}

export interface HandTrailPoint {
  id: number;
  x: number;
  y: number;
}

export interface HandGestureStateMachineOptions {
  /** 目标立绘归一化包围盒，默认 STAGE_SPRITE_BBOX */
  bbox?: NormalizedRect;
  /** 是否左右镜像（x = 1 - x），默认 true */
  mirror?: boolean;
  /** 停留多久判定为「摸摸她」，默认 350ms */
  dwellMs?: number;
  /** 离开立绘或手消失多久复位，默认 400ms */
  leaveResetMs?: number;
  /** 核心手势冷却时长，默认 1600ms */
  cooldownMs?: number;
  /** 在立绘内连续滑动的换句间隔，默认 2000ms */
  strokeIntervalMs?: number;
  /** 触发一次「连摸」所需累计滑动距离（归一化），默认 0.12 */
  strokeDistance?: number;
  /** 快速进入立绘判定为「戳一下」的速度阈值（归一化距离/秒），默认 1.2 */
  fastEntrySpeed?: number;
  /** 拇指-食指捏合距离阈值（归一化），默认 0.045 */
  pinchThreshold?: number;
  /** 低于该置信度的帧视为未检测到手，默认 0.4 */
  minConfidence?: number;
  /** 挥手检测时间窗（ms），默认 900ms */
  waveWindowMs?: number;
  /** 挥手单段横向摆动最小幅度（归一化），默认 0.07 */
  waveMinAmplitude?: number;
  /** 挥手触发所需方向反转次数，默认 2 */
  waveMinReversals?: number;
  /** 挥手冷却时长（ms），默认 2000ms */
  waveCooldownMs?: number;
  /** 单手比心静止保持时长（ms），默认 350ms */
  heartHoldMs?: number;
  /** 双手比心保持时长（ms），默认 220ms */
  twoHandHeartHoldMs?: number;
  /** 比心允许抖动半径（归一化），默认 0.05 */
  heartMaxDrift?: number;
  /** 单手比心拇指-食指捏合距离阈值，默认 0.055 */
  heartPinchThreshold?: number;
  /** 比心冷却时长（ms），默认 2000ms */
  heartCooldownMs?: number;
  /** 手掌向前停下静止保持时长（ms），默认 700ms */
  palmStopHoldMs?: number;
  /** 手掌停下允许抖动半径（归一化），默认 0.045 */
  palmStopMaxDrift?: number;
  /** 手掌停下冷却时长（ms），默认 2000ms */
  palmStopCooldownMs?: number;
  /** 食指指向「看这个」保持时长（ms），默认 600ms */
  lookPointHoldMs?: number;
  /** 食指指向允许抖动半径（归一化），默认 0.055 */
  lookPointMaxDrift?: number;
  /** 食指指向冷却时长（ms，≥3s），默认 3200ms */
  lookPointCooldownMs?: number;
}

export const HAND_MODEL_WASM_ROOT = '/models/hand';
export const HAND_MODEL_ASSET_PATH = '/models/hand/hand_landmarker.task';
export const HAND_MODEL_UNAVAILABLE_REASON =
  '当前安装包未内置离线手势模型，摄像头摸立绘不可用（可直接在舞台轻点立绘摸头/戳一下）';

/**
 * 探测同源离线手势模型是否存在（移动端 AAR/APK 已剥离 21MB models/hand 目录，
 * 找不到模型时优雅降级为 unavailable 提示而不是报错）。
 */
export async function checkHandModelAvailable(
  fetchFn: typeof fetch | undefined = typeof fetch === 'function' ? fetch : undefined,
): Promise<boolean> {
  if (typeof fetchFn !== 'function') return true;
  try {
    const res = await fetchFn(HAND_MODEL_ASSET_PATH, { method: 'HEAD' });
    if (!res.ok) return false;
    const ct = res.headers?.get?.('content-type') ?? '';
    if (/text\/html/i.test(ct)) return false;
    return true;
  } catch {
    return false;
  }
}

/** 主窗舞台立绘归一化包围盒：宽 45%、高 60%、水平居中且底部对齐 */
export const STAGE_SPRITE_BBOX: Readonly<NormalizedRect> = Object.freeze({
  x: 0.275,
  y: 0.4,
  width: 0.45,
  height: 0.6,
});

/** 桌宠手机屏幕开窗内的立绘归一化包围盒（底部立绘区） */
export const PET_SPRITE_BBOX: Readonly<NormalizedRect> = Object.freeze({
  x: 0.05,
  y: 0.36,
  width: 0.9,
  height: 0.64,
});

export const HAND_TRACKING_DEFAULTS = Object.freeze({
  mirror: true,
  dwellMs: 350,
  leaveResetMs: 400,
  cooldownMs: 1600,
  strokeIntervalMs: 2000,
  strokeDistance: 0.12,
  fastEntrySpeed: 1.2,
  pinchThreshold: 0.045,
  minConfidence: 0.4,
  waveWindowMs: 900,
  waveMinAmplitude: 0.07,
  waveMinReversals: 2,
  waveCooldownMs: 2000,
  heartHoldMs: 350,
  twoHandHeartHoldMs: 220,
  heartMaxDrift: 0.05,
  heartPinchThreshold: 0.055,
  heartCooldownMs: 2000,
  palmStopHoldMs: 700,
  palmStopMaxDrift: 0.045,
  palmStopCooldownMs: 2000,
  lookPointHoldMs: 600,
  lookPointMaxDrift: 0.055,
  lookPointCooldownMs: 3200,
});

/** 主窗舞台命中后播放的动作（复用 StageEngine 22 动作表） */
export const STAGE_PET_TOUCH_MOTION: Readonly<Record<HandGesture, StageTouchMotion>> = Object.freeze({
  pet: 'cheer',
  stroke: 'cheer',
  poke: 'surprise',
  wave: 'wave',
  heart: 'shy',
  palm_stop: 'shake',
  look_point: 'think',
});

/** 主窗舞台命中后切换的表情（复用 chat.setEmotion，全映射现有 manifest emotionMap） */
export const STAGE_PET_TOUCH_EMOTION: Readonly<Record<HandGesture, StageTouchEmotion>> = Object.freeze({
  pet: 'happy',
  stroke: 'happy',
  poke: 'angry',
  wave: 'happy',
  heart: 'embarrassed',
  palm_stop: 'silly',
  look_point: 'thinking',
});

/** 主窗舞台可选轻音效（复用现有 assets/audio/*.ogg，不新增音频文件） */
export const STAGE_PET_TOUCH_SFX: Readonly<Record<HandGesture, string>> = Object.freeze({
  pet: 'heheh.ogg',
  stroke: 'nice.ogg',
  poke: 'what-is-it.ogg',
  wave: 'hello.ogg',
  heart: 'heheh.ogg',
  palm_stop: 'ok.ogg',
  look_point: '',
});

/** 舞台手势触发台词：红莉栖口吻，每个动作 4–5 句，随机不重复 */
export const STAGE_PET_TOUCH_QUOTES: Readonly<Record<HandGesture, readonly string[]>> = Object.freeze({
  pet: [
    '喂、喂…隔着屏幕别随便摸头啊，发型会乱的。',
    '哼…这次就破例让你摸一下，下不为例。',
    '…真是的，又不是小动物。才、才没有觉得舒服！',
    '嗯？手倒是挺轻的…咳，我什么都没说。',
    '突然摸过来干嘛啦，害我刚才想好的公式都断了。',
  ],
  poke: [
    '喂！戳哪里呢，吓我一跳！',
    '别、别老戳我啊！再戳我可要生气了。',
    '啊——你这个人，好歹先打声招呼再动手吧！',
    '戳一下就想让我理你？…真拿你没办法。',
    '唔！不要像按实验按钮一样戳我啦！',
  ],
  stroke: [
    '还在摸啊…你的手都不酸的吗？',
    '慢、慢一点啦，再这样下去我真的要脸红了…',
    '哼，看在你这么认真的份上，就多陪你待一会儿好了。',
    '真是拿你没辙…刚才的实验报告都快被你摸忘了。',
    '喂，差不多该停了吧…算了，随便你啦。',
  ],
  wave: [
    '哟，回来啦？实验可还没等你呢。',
    '嗯？挥什么手啦，我一直都在这里啊。',
    '哟，精神看起来不错嘛，助手。',
    '嗨——打完招呼就快点说正事吧。',
  ],
  heart: [
    '喂、喂！突然比什么心啊…真是拿你没办法。',
    '突、突然来这一套太犯规了吧！',
    '笨蛋…才、才没有因为这个脸红呢！',
    '好啦好啦，收到了…别一直对着镜头比着啊。',
  ],
  palm_stop: [
    '好，我安静会儿。',
    '明白，我先停下来，不打扰你了。',
    '行行行，我安静待着就是了。',
    '好吧，那我先歇一会儿，有事再叫我。',
  ],
  look_point: [
    '嗯？让我看看你指的这个？',
    '好，我瞄一眼你屏幕这边。',
    '看这里对吧？我瞅瞅。',
    '让我看看你现在在看什么呢。',
  ],
});

/** 随机挑一句台词并避开上一次刚说过的那句。 */
export function pickPetTouchQuote(
  gesture: HandGesture,
  lastText = '',
  randomFn: () => number = Math.random,
): string {
  const pool = STAGE_PET_TOUCH_QUOTES[gesture];
  if (!pool || pool.length === 0) return '';
  if (pool.length === 1) return pool[0];
  const candidates = pool.filter((line) => line !== lastText);
  const list = candidates.length > 0 ? candidates : pool;
  const raw = randomFn();
  const clamped = Number.isFinite(raw) ? Math.min(Math.max(raw, 0), 0.999999) : 0;
  return list[Math.floor(clamped * list.length)] ?? list[0];
}

export function clamp01(value: number): number {
  if (!Number.isFinite(value)) return 0;
  if (value < 0) return 0;
  if (value > 1) return 1;
  return value;
}

export function isPointInRect(pt: NormalizedPoint, rect: NormalizedRect): boolean {
  return (
    pt.x >= rect.x &&
    pt.x <= rect.x + rect.width &&
    pt.y >= rect.y &&
    pt.y <= rect.y + rect.height
  );
}

const PALM_LANDMARK_INDICES = [0, 5, 9, 13, 17] as const;

/**
 * 从 MediaPipe HandLandmarker 的 21 点中提取掌心、食指指尖与捏合状态。
 * 摄像头画面默认做水平镜像（x = 1 - x），让画面中手移动方向与屏幕一致。
 */
export function extractHandFeatures(
  landmarks: readonly HandLandmark[] | null | undefined,
  options: { mirror?: boolean; pinchThreshold?: number } = {},
): ExtractedHandFeatures | null {
  if (!landmarks || landmarks.length === 0) return null;
  const mirror = options.mirror ?? HAND_TRACKING_DEFAULTS.mirror;
  const pinchThreshold = options.pinchThreshold ?? HAND_TRACKING_DEFAULTS.pinchThreshold;

  const project = (lm: HandLandmark): NormalizedPoint => ({
    x: clamp01(mirror ? 1 - lm.x : lm.x),
    y: clamp01(lm.y),
  });

  // 掌心：取 0/5/9/13/17 平均；若关键点不全则退回 landmark 9 或第 0 点
  let palmSumX = 0;
  let palmSumY = 0;
  let palmCount = 0;
  for (const idx of PALM_LANDMARK_INDICES) {
    const lm = landmarks[idx];
    if (lm && Number.isFinite(lm.x) && Number.isFinite(lm.y)) {
      const p = project(lm);
      palmSumX += p.x;
      palmSumY += p.y;
      palmCount += 1;
    }
  }
  let palm: NormalizedPoint;
  if (palmCount > 0) {
    palm = { x: palmSumX / palmCount, y: palmSumY / palmCount };
  } else if (landmarks[9]) {
    palm = project(landmarks[9]);
  } else {
    palm = project(landmarks[0]);
  }

  const tipRaw = landmarks[8];
  const indexTip = tipRaw && Number.isFinite(tipRaw.x) && Number.isFinite(tipRaw.y)
    ? project(tipRaw)
    : palm;

  const thumbRaw = landmarks[4];
  let pinchDistance = Infinity;
  if (
    tipRaw &&
    thumbRaw &&
    Number.isFinite(tipRaw.x) &&
    Number.isFinite(tipRaw.y) &&
    Number.isFinite(thumbRaw.x) &&
    Number.isFinite(thumbRaw.y)
  ) {
    const thumb = project(thumbRaw);
    pinchDistance = Math.hypot(thumb.x - indexTip.x, thumb.y - indexTip.y);
  }

  return {
    x: indexTip.x,
    y: indexTip.y,
    palm,
    indexTip,
    pinchDistance,
    pinching: pinchDistance < pinchThreshold,
  };
}

function pointDist(a: NormalizedPoint, b: NormalizedPoint): number {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

/**
 * 纯几何手势姿态分析（基于 MediaPipe 21 点）：
 * - 判断各手指伸展/收拢、张开手掌、朝向镜头直立手掌、单指指向与画面中上部单手比心；
 * - 若关键点不足 21 点或指节退化（如仅填了掌心/指尖的旧合成点），返回 null，
 *   确保旧有 pet/poke/stroke 输入绝不会被误判为新手势。
 */
export function analyzeHandPose(
  landmarks: readonly HandLandmark[] | null | undefined,
  options: { mirror?: boolean; pinchThreshold?: number; heartPinchThreshold?: number } = {},
): AnalyzedHandPose | null {
  if (!landmarks || landmarks.length < 21) return null;
  const mirror = options.mirror ?? HAND_TRACKING_DEFAULTS.mirror;
  const pinchThreshold = options.pinchThreshold ?? HAND_TRACKING_DEFAULTS.pinchThreshold;
  const heartPinchThreshold =
    options.heartPinchThreshold ?? HAND_TRACKING_DEFAULTS.heartPinchThreshold;

  const pts: NormalizedPoint[] = new Array(21);
  for (let i = 0; i < 21; i++) {
    const lm = landmarks[i];
    if (!lm || !Number.isFinite(lm.x) || !Number.isFinite(lm.y)) return null;
    pts[i] = {
      x: clamp01(mirror ? 1 - lm.x : lm.x),
      y: clamp01(lm.y),
    };
  }

  const wrist = pts[0];
  const palm: NormalizedPoint = {
    x: (pts[0].x + pts[5].x + pts[9].x + pts[13].x + pts[17].x) / 5,
    y: (pts[0].y + pts[5].y + pts[9].y + pts[13].y + pts[17].y) / 5,
  };
  const palmScale = pointDist(wrist, pts[9]);
  if (palmScale < 0.025) return null;

  // 关节区分校验：真实手部远节指骨（PIP→TIP）有明显长度，退化合成点（PIP===TIP）返回 null
  const distalSpan =
    pointDist(pts[8], pts[6]) +
    pointDist(pts[12], pts[10]) +
    pointDist(pts[16], pts[14]) +
    pointDist(pts[20], pts[18]);
  if (distalSpan < palmScale * 0.25) return null;

  const evalFinger = (pipIdx: number, tipIdx: number) => {
    const pip = pts[pipIdx];
    const tip = pts[tipIdx];
    const tipWrist = pointDist(tip, wrist);
    const pipWrist = pointDist(pip, wrist);
    const tipPalm = pointDist(tip, palm);
    const tipPip = pointDist(tip, pip);
    const extended =
      tipPip > palmScale * 0.16 &&
      tipWrist > pipWrist * 1.12 &&
      tipPalm > palmScale * 1.05;
    const curled =
      !extended && (tipWrist < pipWrist * 1.08 || tipPalm < palmScale * 1.02);
    return { extended, curled };
  };

  const index = evalFinger(6, 8);
  const middle = evalFinger(10, 12);
  const ring = evalFinger(14, 16);
  const pinky = evalFinger(18, 20);

  const thumbTip = pts[4];
  const thumbIp = pts[3];
  const thumbExtended =
    pointDist(thumbTip, thumbIp) > palmScale * 0.12 &&
    pointDist(thumbTip, pts[17]) > pointDist(thumbIp, pts[17]) * 1.06 &&
    pointDist(thumbTip, palm) > palmScale * 0.85;

  const extendedFourCount =
    (index.extended ? 1 : 0) +
    (middle.extended ? 1 : 0) +
    (ring.extended ? 1 : 0) +
    (pinky.extended ? 1 : 0);
  const extendedCount = extendedFourCount + (thumbExtended ? 1 : 0);

  const openPalm = extendedCount >= 4 && extendedFourCount >= 3;
  const avgFourTipY = (pts[8].y + pts[12].y + pts[16].y + pts[20].y) / 4;
  const uprightOpenPalm =
    openPalm &&
    extendedFourCount === 4 &&
    palmScale >= 0.075 &&
    avgFourTipY < palm.y - palmScale * 0.45;

  const indexTip = pts[8];
  const pinchDistance = pointDist(thumbTip, indexTip);

  const pointingIndex =
    index.extended &&
    middle.curled &&
    ring.curled &&
    pinky.curled &&
    pinchDistance >= pinchThreshold * 1.25;

  // 单手比心：拇指-食指捏合成圈、其余三指收拢，且位于脸部/画面中上部区域（y <= 0.42，避开立绘内戳击热区）
  const inUpperFaceZone =
    indexTip.x >= 0.2 && indexTip.x <= 0.8 && indexTip.y >= 0.05 && indexTip.y <= 0.42;
  const singleHandHeart =
    inUpperFaceZone &&
    pinchDistance < heartPinchThreshold &&
    !middle.extended &&
    !ring.extended &&
    !pinky.extended;

  return {
    palm,
    wrist,
    indexTip,
    thumbTip,
    palmScale,
    pinchDistance,
    thumbExtended,
    indexExtended: index.extended,
    middleExtended: middle.extended,
    ringExtended: ring.extended,
    pinkyExtended: pinky.extended,
    extendedCount,
    openPalm,
    uprightOpenPalm,
    pointingIndex,
    singleHandHeart,
  };
}

/**
 * 双手对称比心判定：两只手水平对称（纵坐标接近、掌心间距适中），
 * 双食指指尖靠拢且位于双拇指指尖上方或近似平齐。
 */
export function isTwoHandSymmetricHeart(
  a: AnalyzedHandPose | null,
  b: AnalyzedHandPose | null,
): boolean {
  if (!a || !b) return false;
  const palmDx = Math.abs(a.palm.x - b.palm.x);
  const palmDy = Math.abs(a.palm.y - b.palm.y);
  if (palmDx < 0.06 || palmDx > 0.58 || palmDy > 0.16) return false;
  const indexGap = pointDist(a.indexTip, b.indexTip);
  const thumbGap = pointDist(a.thumbTip, b.thumbTip);
  if (indexGap > 0.16 || thumbGap > 0.18) return false;
  const avgIndexY = (a.indexTip.y + b.indexTip.y) / 2;
  const avgThumbY = (a.thumbTip.y + b.thumbTip.y) / 2;
  return avgIndexY <= avgThumbY + 0.05;
}

/** 计算给定窗口内横向摆动的方向反转次数（幅度不足 minAmplitude 的抖动忽略）。 */
function countHorizontalReversals(
  samples: readonly { x: number; ts: number }[],
  minAmplitude: number,
): number {
  if (samples.length < 3) return 0;
  let dir = 0; // 1 = 向右，-1 = 向左
  let anchorX = samples[0].x;
  let extremeX = samples[0].x;
  let reversals = 0;

  for (let i = 1; i < samples.length; i++) {
    const x = samples[i].x;
    if (dir === 0) {
      if (x - anchorX >= minAmplitude) {
        dir = 1;
        extremeX = x;
      } else if (anchorX - x >= minAmplitude) {
        dir = -1;
        extremeX = x;
      }
    } else if (dir === 1) {
      if (x > extremeX) {
        extremeX = x;
      } else if (extremeX - x >= minAmplitude) {
        reversals += 1;
        dir = -1;
        extremeX = x;
      }
    } else {
      if (x < extremeX) {
        extremeX = x;
      } else if (x - extremeX >= minAmplitude) {
        reversals += 1;
        dir = 1;
        extremeX = x;
      }
    }
  }
  return reversals;
}

/**
 * 轻量帧差质心（64×48 灰度差兜底算法，可单测）。
 * 返回运动质心与覆盖比例；运动不足时返回 null。
 */
export function computeMotionCentroid(
  prevGray: Uint8Array,
  currGray: Uint8Array,
  width: number,
  height: number,
  options: { pixelThreshold?: number; minActivePixels?: number; mirror?: boolean } = {},
): { x: number; y: number; confidence: number } | null {
  const total = width * height;
  if (total <= 0 || prevGray.length < total || currGray.length < total) return null;
  const pixelThreshold = options.pixelThreshold ?? 22;
  const minActivePixels = options.minActivePixels ?? Math.max(12, Math.floor(total * 0.01));
  const mirror = options.mirror ?? true;

  let weightSum = 0;
  let sumX = 0;
  let sumY = 0;
  let active = 0;
  for (let y = 0; y < height; y++) {
    const rowOffset = y * width;
    for (let x = 0; x < width; x++) {
      const diff = Math.abs(currGray[rowOffset + x] - prevGray[rowOffset + x]);
      if (diff >= pixelThreshold) {
        active += 1;
        weightSum += diff;
        sumX += x * diff;
        sumY += y * diff;
      }
    }
  }
  if (active < minActivePixels || weightSum <= 0) return null;
  const rawX = sumX / weightSum / Math.max(1, width - 1);
  const rawY = sumY / weightSum / Math.max(1, height - 1);
  return {
    x: clamp01(mirror ? 1 - rawX : rawX),
    y: clamp01(rawY),
    confidence: Math.min(1, active / (minActivePixels * 4)),
  };
}

export interface HandGestureStateMachine {
  update(frame: HandFrameInput): HandTrackingSample;
  setBbox(rect: NormalizedRect): void;
  getBbox(): NormalizedRect;
  reset(): void;
}

/**
 * 纯逻辑手势状态机（不依赖 DOM / 摄像头 / MediaPipe，可直接单测）：
 * 原有 3 种触摸手势（立绘包围盒内）：
 * - 停留 ≥350ms → 'pet'（摸摸她）
 * - 快速进入或拇指-食指捏合 → 'poke'（戳一下）
 * - 在立绘内持续滑动 → 'stroke'（连摸，每 ~2s 触发一次）
 * 新增 4 种摄像头手势 2.0（纯几何规则，需完整 21 点关节）：
 * - 张开手掌 ~0.9s 内左右摆动 ≥2 次反转 → 'wave'（冷却 2s）
 * - 画面中上部单手比心或双手对称比心 → 'heart'（冷却 2s）
 * - 张开手掌直立朝向镜头静止 ~700ms → 'palm_stop'（冷却 2s）
 * - 仅食指伸展指向屏幕保持 ~600ms → 'look_point'（冷却 ≥3s）
 * - 离开或丢失 ≥400ms 复位
 */
export function createHandGestureStateMachine(
  options: HandGestureStateMachineOptions = {},
): HandGestureStateMachine {
  let bbox: NormalizedRect = { ...(options.bbox ?? STAGE_SPRITE_BBOX) };
  const mirror = options.mirror ?? HAND_TRACKING_DEFAULTS.mirror;
  const dwellMs = options.dwellMs ?? HAND_TRACKING_DEFAULTS.dwellMs;
  const leaveResetMs = options.leaveResetMs ?? HAND_TRACKING_DEFAULTS.leaveResetMs;
  const cooldownMs = options.cooldownMs ?? HAND_TRACKING_DEFAULTS.cooldownMs;
  const strokeIntervalMs = options.strokeIntervalMs ?? HAND_TRACKING_DEFAULTS.strokeIntervalMs;
  const strokeDistance = options.strokeDistance ?? HAND_TRACKING_DEFAULTS.strokeDistance;
  const fastEntrySpeed = options.fastEntrySpeed ?? HAND_TRACKING_DEFAULTS.fastEntrySpeed;
  const pinchThreshold = options.pinchThreshold ?? HAND_TRACKING_DEFAULTS.pinchThreshold;
  const minConfidence = options.minConfidence ?? HAND_TRACKING_DEFAULTS.minConfidence;

  const waveWindowMs = options.waveWindowMs ?? HAND_TRACKING_DEFAULTS.waveWindowMs;
  const waveMinAmplitude = options.waveMinAmplitude ?? HAND_TRACKING_DEFAULTS.waveMinAmplitude;
  const waveMinReversals = options.waveMinReversals ?? HAND_TRACKING_DEFAULTS.waveMinReversals;
  const waveCooldownMs = options.waveCooldownMs ?? HAND_TRACKING_DEFAULTS.waveCooldownMs;
  const heartHoldMs = options.heartHoldMs ?? HAND_TRACKING_DEFAULTS.heartHoldMs;
  const twoHandHeartHoldMs =
    options.twoHandHeartHoldMs ?? HAND_TRACKING_DEFAULTS.twoHandHeartHoldMs;
  const heartMaxDrift = options.heartMaxDrift ?? HAND_TRACKING_DEFAULTS.heartMaxDrift;
  const heartPinchThreshold =
    options.heartPinchThreshold ?? HAND_TRACKING_DEFAULTS.heartPinchThreshold;
  const heartCooldownMs = options.heartCooldownMs ?? HAND_TRACKING_DEFAULTS.heartCooldownMs;
  const palmStopHoldMs = options.palmStopHoldMs ?? HAND_TRACKING_DEFAULTS.palmStopHoldMs;
  const palmStopMaxDrift = options.palmStopMaxDrift ?? HAND_TRACKING_DEFAULTS.palmStopMaxDrift;
  const palmStopCooldownMs =
    options.palmStopCooldownMs ?? HAND_TRACKING_DEFAULTS.palmStopCooldownMs;
  const lookPointHoldMs = options.lookPointHoldMs ?? HAND_TRACKING_DEFAULTS.lookPointHoldMs;
  const lookPointMaxDrift = options.lookPointMaxDrift ?? HAND_TRACKING_DEFAULTS.lookPointMaxDrift;
  const lookPointCooldownMs = Math.max(
    3000,
    options.lookPointCooldownMs ?? HAND_TRACKING_DEFAULTS.lookPointCooldownMs,
  );

  let wasInside = false;
  let sessionActive = false;
  let enteredAt: number | null = null;
  let leftAt: number | null = null;
  let visitTriggered = false;
  let allowStrokeInVisit = false;
  let lastTriggerAt = -Infinity;
  let lastStrokeAt = -Infinity;
  let strokeAccumDist = 0;
  let prevPoint: NormalizedPoint | null = null;
  let prevTs: number | null = null;
  let wasPinching = false;
  let lastX = 0.5;
  let lastY = 0.5;

  // 摄像头手势 2.0 追踪状态
  let waveSamples: Array<{ x: number; ts: number }> = [];
  let lastWaveAt = -Infinity;
  let heartHoldStart: number | null = null;
  let heartAnchor: NormalizedPoint | null = null;
  let heartFiredInHold = false;
  let lastHeartAt = -Infinity;
  let palmStopHoldStart: number | null = null;
  let palmStopAnchor: NormalizedPoint | null = null;
  let palmStopFiredInHold = false;
  let lastPalmStopAt = -Infinity;
  let lookPointHoldStart: number | null = null;
  let lookPointAnchor: NormalizedPoint | null = null;
  let lookPointFiredInHold = false;
  let lastLookPointAt = -Infinity;

  function resetExpressiveHolds(): void {
    waveSamples = [];
    heartHoldStart = null;
    heartAnchor = null;
    heartFiredInHold = false;
    palmStopHoldStart = null;
    palmStopAnchor = null;
    palmStopFiredInHold = false;
    lookPointHoldStart = null;
    lookPointAnchor = null;
    lookPointFiredInHold = false;
  }

  function resetVisit(): void {
    sessionActive = false;
    enteredAt = null;
    leftAt = null;
    visitTriggered = false;
    allowStrokeInVisit = false;
    strokeAccumDist = 0;
  }

  function reset(): void {
    wasInside = false;
    resetVisit();
    resetExpressiveHolds();
    lastTriggerAt = -Infinity;
    lastStrokeAt = -Infinity;
    lastWaveAt = -Infinity;
    lastHeartAt = -Infinity;
    lastPalmStopAt = -Infinity;
    lastLookPointAt = -Infinity;
    prevPoint = null;
    prevTs = null;
    wasPinching = false;
  }

  function updateExpressiveGestures(
    pose: AnalyzedHandPose | null,
    secondaryPose: AnalyzedHandPose | null,
    ts: number,
  ): { gesture: ExpressiveHandGesture | null; holding: boolean } {
    if (!pose) {
      resetExpressiveHolds();
      return { gesture: null, holding: false };
    }

    let fired: ExpressiveHandGesture | null = null;

    // 1. 挥手 wave：张开手掌在 ~0.9s 窗口内横向摆动 >=2 次反转
    if (pose.openPalm) {
      const lastWaveSample = waveSamples[waveSamples.length - 1];
      if (lastWaveSample && ts - lastWaveSample.ts > 350) {
        waveSamples = [];
      }
      waveSamples.push({ x: pose.palm.x, ts });
      const cutoff = ts - waveWindowMs;
      while (waveSamples.length > 0 && waveSamples[0].ts < cutoff) {
        waveSamples.shift();
      }
      if (
        ts - lastWaveAt >= waveCooldownMs &&
        countHorizontalReversals(waveSamples, waveMinAmplitude) >= waveMinReversals
      ) {
        fired = 'wave';
        lastWaveAt = ts;
        waveSamples = [];
        palmStopHoldStart = null;
        palmStopAnchor = null;
        palmStopFiredInHold = false;
      }
    } else {
      waveSamples = [];
    }

    // 2. 比心 heart：双手对称比心 或 画面中上部单手比心保持
    const twoHand = isTwoHandSymmetricHeart(pose, secondaryPose);
    const heartActive = twoHand || pose.singleHandHeart;
    if (heartActive) {
      const anchorPt = twoHand && secondaryPose
        ? { x: (pose.indexTip.x + secondaryPose.indexTip.x) / 2, y: (pose.indexTip.y + secondaryPose.indexTip.y) / 2 }
        : pose.indexTip;
      const requiredHold = twoHand ? twoHandHeartHoldMs : heartHoldMs;
      if (heartHoldStart === null || !heartAnchor || pointDist(anchorPt, heartAnchor) > heartMaxDrift) {
        heartHoldStart = ts;
        heartAnchor = anchorPt;
        heartFiredInHold = false;
      } else if (
        !fired &&
        !heartFiredInHold &&
        ts - heartHoldStart >= requiredHold &&
        ts - lastHeartAt >= heartCooldownMs
      ) {
        fired = 'heart';
        heartFiredInHold = true;
        lastHeartAt = ts;
      }
    } else {
      heartHoldStart = null;
      heartAnchor = null;
      heartFiredInHold = false;
    }

    // 3. 手掌向前=停下 palm_stop：直立张开手掌朝镜头静止保持 ~700ms
    if (pose.uprightOpenPalm && fired !== 'wave') {
      if (
        palmStopHoldStart === null ||
        !palmStopAnchor ||
        pointDist(pose.palm, palmStopAnchor) > palmStopMaxDrift
      ) {
        palmStopHoldStart = ts;
        palmStopAnchor = pose.palm;
        palmStopFiredInHold = false;
      } else if (
        !fired &&
        !palmStopFiredInHold &&
        ts - palmStopHoldStart >= palmStopHoldMs &&
        ts - lastPalmStopAt >= palmStopCooldownMs
      ) {
        fired = 'palm_stop';
        palmStopFiredInHold = true;
        lastPalmStopAt = ts;
      }
    } else {
      palmStopHoldStart = null;
      palmStopAnchor = null;
      palmStopFiredInHold = false;
    }

    // 4. 指向「看这个」look_point：仅食指伸展稳定指向保持 ~600ms（冷却 >=3s）
    if (pose.pointingIndex) {
      if (
        lookPointHoldStart === null ||
        !lookPointAnchor ||
        pointDist(pose.indexTip, lookPointAnchor) > lookPointMaxDrift
      ) {
        lookPointHoldStart = ts;
        lookPointAnchor = pose.indexTip;
        lookPointFiredInHold = false;
      } else if (
        !fired &&
        !lookPointFiredInHold &&
        ts - lookPointHoldStart >= lookPointHoldMs &&
        ts - lastLookPointAt >= lookPointCooldownMs
      ) {
        fired = 'look_point';
        lookPointFiredInHold = true;
        lastLookPointAt = ts;
      }
    } else {
      lookPointHoldStart = null;
      lookPointAnchor = null;
      lookPointFiredInHold = false;
    }

    const holding =
      heartHoldStart !== null ||
      palmStopHoldStart !== null ||
      lookPointHoldStart !== null;

    return { gesture: fired, holding };
  }

  function update(frame: HandFrameInput): HandTrackingSample {
    const ts = frame.ts;
    if (prevTs !== null && ts < prevTs) resetExpressiveHolds();
    const confidence = clamp01(frame.confidence ?? 1);

    let pt: NormalizedPoint | null = null;
    let palm: NormalizedPoint | null = null;
    let pinching = false;
    let pose: AnalyzedHandPose | null = null;
    let secondaryPose: AnalyzedHandPose | null = null;

    if (frame.landmarks && frame.landmarks.length > 0) {
      const feat = extractHandFeatures(frame.landmarks, { mirror, pinchThreshold });
      if (feat) {
        pt = feat.indexTip;
        palm = feat.palm;
        pinching = feat.pinching;
      }
      pose = analyzeHandPose(frame.landmarks, {
        mirror,
        pinchThreshold,
        heartPinchThreshold,
      });
      if (frame.secondaryLandmarks && frame.secondaryLandmarks.length > 0) {
        secondaryPose = analyzeHandPose(frame.secondaryLandmarks, {
          mirror,
          pinchThreshold,
          heartPinchThreshold,
        });
      }
    } else if (typeof frame.x === 'number' && typeof frame.y === 'number' && Number.isFinite(frame.x) && Number.isFinite(frame.y)) {
      pt = {
        x: clamp01(mirror ? 1 - frame.x : frame.x),
        y: clamp01(frame.y),
      };
      pinching = Boolean(frame.pinching);
    }

    // 没检测到手或置信度过低：按离开计时，超过 leaveResetMs 复位
    if (!pt || confidence < minConfidence) {
      if (sessionActive) {
        if (leftAt === null) leftAt = ts;
        if (ts - leftAt >= leaveResetMs) {
          resetVisit();
          resetExpressiveHolds();
          prevPoint = null;
          prevTs = null;
        }
      } else if (prevTs !== null && ts - prevTs >= leaveResetMs) {
        resetExpressiveHolds();
        prevPoint = null;
        prevTs = null;
      } else {
        resetExpressiveHolds();
      }
      wasInside = false;
      wasPinching = false;
      return {
        x: lastX,
        y: lastY,
        gesture: null,
        inside: false,
        confidence: pt ? confidence : 0,
        visible: false,
        pinching: false,
        ts,
      };
    }

    lastX = pt.x;
    lastY = pt.y;

    const inside = palm ? (isPointInRect(pt, bbox) || isPointInRect(palm, bbox)) : isPointInRect(pt, bbox);
    const expressive = updateExpressiveGestures(frame.expressiveEnabled === false ? null : pose, secondaryPose, ts);

    let dist = 0;
    let speed = 0;
    if (prevPoint !== null && prevTs !== null && ts > prevTs) {
      dist = Math.hypot(pt.x - prevPoint.x, pt.y - prevPoint.y);
      speed = dist / ((ts - prevTs) / 1000);
    }

    if (!inside) {
      if (sessionActive) {
        if (leftAt === null) leftAt = ts;
        if (ts - leftAt >= leaveResetMs) {
          resetVisit();
        }
      }
      wasInside = false;
      wasPinching = pinching;
      prevPoint = pt;
      prevTs = ts;
      return {
        x: pt.x,
        y: pt.y,
        gesture: expressive.gesture,
        inside: false,
        confidence,
        visible: true,
        pinching,
        ts,
      };
    }

    // 落在立绘包围盒内
    const justEntered = !wasInside;
    if (!sessionActive) {
      sessionActive = true;
      enteredAt = ts;
      leftAt = null;
      visitTriggered = false;
      allowStrokeInVisit = false;
      strokeAccumDist = 0;
      lastStrokeAt = ts;
    } else {
      leftAt = null;
    }

    if (wasInside && dist > 0 && allowStrokeInVisit && !expressive.holding) {
      strokeAccumDist += dist;
    }

    let gesture: HandGesture | null = expressive.gesture;
    const cooldownReady = ts - lastTriggerAt >= cooldownMs;

    if (gesture) {
      lastTriggerAt = ts;
      lastStrokeAt = ts;
      visitTriggered = true;
      allowStrokeInVisit = false;
      strokeAccumDist = 0;
    } else if (!expressive.holding) {
      // 1. 快速进入立绘 → 戳一下
      if (justEntered && speed >= fastEntrySpeed && cooldownReady) {
        gesture = 'poke';
        lastTriggerAt = ts;
        lastStrokeAt = ts;
        visitTriggered = true;
        allowStrokeInVisit = true;
        strokeAccumDist = 0;
      }
      // 2. 在立绘内捏合（上升沿或进入即捏合）→ 戳一下
      else if (pinching && (!wasPinching || justEntered) && cooldownReady) {
        gesture = 'poke';
        lastTriggerAt = ts;
        lastStrokeAt = ts;
        visitTriggered = true;
        allowStrokeInVisit = true;
        strokeAccumDist = 0;
      }
      // 3. 在立绘内停留 ≥350ms → 摸摸她
      else if (!visitTriggered && enteredAt !== null && ts - enteredAt >= dwellMs && cooldownReady) {
        gesture = 'pet';
        lastTriggerAt = ts;
        lastStrokeAt = ts;
        visitTriggered = true;
        allowStrokeInVisit = true;
        strokeAccumDist = 0;
      }
      // 4. 触发过之后继续在立绘内滑动 → 连摸（每 ~2s 一次）
      else if (
        visitTriggered &&
        allowStrokeInVisit &&
        strokeAccumDist >= strokeDistance &&
        ts - lastStrokeAt >= strokeIntervalMs &&
        cooldownReady
      ) {
        gesture = 'stroke';
        lastStrokeAt = ts;
        lastTriggerAt = ts;
        strokeAccumDist = 0;
      }
    }

    wasInside = true;
    wasPinching = pinching;
    prevPoint = pt;
    prevTs = ts;

    return {
      x: pt.x,
      y: pt.y,
      gesture,
      inside: true,
      confidence,
      visible: true,
      pinching,
      ts,
    };
  }

  return {
    update,
    setBbox(rect: NormalizedRect) {
      bbox = { ...rect };
    },
    getBbox(): NormalizedRect {
      return { ...bbox };
    },
    reset,
  };
}

