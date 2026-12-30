import { readonly, ref, type Ref } from 'vue';
import { getMediaDevices } from '@/app/platform/media';
import {
  controlDesktopPet,
  fetchSystemCapabilities,
  isNsgoPetWindow,
  onNsgoEvent,
  sendDesktopPetHand,
} from '@/app/platform/nsgo';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';

/**
 * E2 摄像头摸立绘（Hand-to-Pet）手势识别与状态机。
 *
 * 隐私边界：摄像头帧仅留在本机内存做离线推理（同源 `/models/hand/` 的
 * MediaPipe HandLandmarker），不保存、不上传、不写日志。
 *
 * 单摄像头调度：主 WebView 同一时刻最多打开一路摄像头：
 *   - 舞台路由（chat）且主窗可见 → 驱动 StageView 指尖光点与舞台动作
 *   - 非舞台路由或主窗隐藏，且桌宠可见且未展开对话态 → 通过桥 `pet.hand` 转发给桌宠
 *   - 设置页（system）开启开关时做可用性探测，立即呈现「摄像头已开 / 不可用原因」
 *   - 视频/通话路由（vision/voice/call）与桌宠对话小窗自动避让，不争抢设备
 */

export type HandGesture = 'pet' | 'poke' | 'stroke';
export type HandTrackingStatus = 'off' | 'starting' | 'active' | 'idle' | 'denied' | 'unavailable' | 'error';
export type HandTrackingSurface = 'off' | 'stage' | 'pet' | 'probe' | 'paused' | 'idle';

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
  /** 21 个归一化手部关键点（提供时优先于直接 x/y） */
  landmarks?: readonly HandLandmark[] | null;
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
});

/** 主窗舞台命中后播放的动作（复用 StageEngine 22 动作表） */
export const STAGE_PET_TOUCH_MOTION: Readonly<Record<HandGesture, 'cheer' | 'surprise'>> = Object.freeze({
  pet: 'cheer',
  stroke: 'cheer',
  poke: 'surprise',
});

/** 主窗舞台命中后切换的表情（复用 chat.setEmotion） */
export const STAGE_PET_TOUCH_EMOTION: Readonly<Record<HandGesture, 'happy' | 'angry'>> = Object.freeze({
  pet: 'happy',
  stroke: 'happy',
  poke: 'angry',
});

/** 主窗舞台可选轻音效（复用现有 assets/audio/*.ogg，不新增音频文件） */
export const STAGE_PET_TOUCH_SFX: Readonly<Record<HandGesture, string>> = Object.freeze({
  pet: 'heheh.ogg',
  stroke: 'nice.ogg',
  poke: 'what-is-it.ogg',
});

/** 舞台手势触发台词：红莉栖口吻，每个动作 5 句（4–6 句），随机不重复 */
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
 * - 停留 ≥350ms → 'pet'（摸摸她）
 * - 快速进入或拇指-食指捏合 → 'poke'（戳一下）
 * - 在立绘内持续滑动 → 'stroke'（连摸，每 ~2s 触发一次）
 * - 离开或丢失 ≥400ms 复位
 * - 触发冷却 1.6s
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

  let wasInside = false;
  let sessionActive = false;
  let enteredAt: number | null = null;
  let leftAt: number | null = null;
  let visitTriggered = false;
  let lastTriggerAt = -Infinity;
  let lastStrokeAt = -Infinity;
  let strokeAccumDist = 0;
  let prevPoint: NormalizedPoint | null = null;
  let prevTs: number | null = null;
  let wasPinching = false;
  let lastX = 0.5;
  let lastY = 0.5;

  function resetVisit(): void {
    sessionActive = false;
    enteredAt = null;
    leftAt = null;
    visitTriggered = false;
    strokeAccumDist = 0;
  }

  function reset(): void {
    wasInside = false;
    resetVisit();
    lastTriggerAt = -Infinity;
    lastStrokeAt = -Infinity;
    prevPoint = null;
    prevTs = null;
    wasPinching = false;
  }

  function update(frame: HandFrameInput): HandTrackingSample {
    const ts = frame.ts;
    const confidence = clamp01(frame.confidence ?? 1);

    let pt: NormalizedPoint | null = null;
    let palm: NormalizedPoint | null = null;
    let pinching = false;

    if (frame.landmarks && frame.landmarks.length > 0) {
      const feat = extractHandFeatures(frame.landmarks, { mirror, pinchThreshold });
      if (feat) {
        pt = feat.indexTip;
        palm = feat.palm;
        pinching = feat.pinching;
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
          prevPoint = null;
          prevTs = null;
        }
      } else if (prevTs !== null && ts - prevTs >= leaveResetMs) {
        prevPoint = null;
        prevTs = null;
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
        gesture: null,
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
      strokeAccumDist = 0;
      lastStrokeAt = ts;
    } else {
      leftAt = null;
    }

    if (wasInside && dist > 0) {
      strokeAccumDist += dist;
    }

    let gesture: HandGesture | null = null;
    const cooldownReady = ts - lastTriggerAt >= cooldownMs;

    // 1. 快速进入立绘 → 戳一下
    if (justEntered && speed >= fastEntrySpeed && cooldownReady) {
      gesture = 'poke';
      lastTriggerAt = ts;
      lastStrokeAt = ts;
      visitTriggered = true;
      strokeAccumDist = 0;
    }
    // 2. 在立绘内捏合（上升沿或进入即捏合）→ 戳一下
    else if (pinching && (!wasPinching || justEntered) && cooldownReady) {
      gesture = 'poke';
      lastTriggerAt = ts;
      lastStrokeAt = ts;
      visitTriggered = true;
      strokeAccumDist = 0;
    }
    // 3. 在立绘内停留 ≥350ms → 摸摸她
    else if (!visitTriggered && enteredAt !== null && ts - enteredAt >= dwellMs && cooldownReady) {
      gesture = 'pet';
      lastTriggerAt = ts;
      lastStrokeAt = ts;
      visitTriggered = true;
      strokeAccumDist = 0;
    }
    // 4. 触发过之后继续在立绘内滑动 → 连摸（每 ~2s 一次）
    else if (
      visitTriggered &&
      strokeAccumDist >= strokeDistance &&
      ts - lastStrokeAt >= strokeIntervalMs &&
      cooldownReady
    ) {
      gesture = 'stroke';
      lastStrokeAt = ts;
      lastTriggerAt = ts;
      strokeAccumDist = 0;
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

// ------------------------------------------------------------------ 运行时单摄像头协调器

const CAMERA_CONFLICT_ROUTES = new Set(['vision', 'voice', 'call', 'pet-chat']);
const FRAME_INTERVAL_MS = 75; // ~13 fps，平衡流畅与 CPU 占用
const PET_CURSOR_THROTTLE_MS = 120;
const PET_STATUS_POLL_MS = 3000;
const TRAIL_MAX_POINTS = 4;

interface HandLandmarkerLike {
  detectForVideo(video: HTMLVideoElement, timestampMs: number): {
    landmarks?: HandLandmark[][];
    handednesses?: Array<Array<{ score?: number }>>;
  };
  close?: () => void;
}

const enabledRef = ref(false);
const statusRef = ref<HandTrackingStatus>('off');
const reasonRef = ref('');
const surfaceRef = ref<HandTrackingSurface>('off');
const cursorRef = ref<HandCursorState>({
  x: 0.5,
  y: 0.5,
  visible: false,
  inside: false,
  pinching: false,
  confidence: 0,
});
const trailRef = ref<HandTrailPoint[]>([]);
const lastGestureRef = ref<{ gesture: HandGesture; x: number; y: number; ts: number } | null>(null);

const stageGestureListeners = new Set<(sample: HandTrackingSample) => void>();

let trailSeq = 0;
let runtimeStartSeq = 0;
let mediaStream: MediaStream | null = null;
let videoEl: HTMLVideoElement | null = null;
let landmarker: HandLandmarkerLike | null = null;
let frameTimer: ReturnType<typeof setTimeout> | null = null;
let petPollTimer: ReturnType<typeof setInterval> | null = null;
let lastVideoTime = -1;
let lastSentPetCursorAt = 0;
let currentRouteName = '';
let documentHidden = typeof document !== 'undefined' ? document.hidden : false;
let petReadyForHand = false;

const stateMachine = createHandGestureStateMachine({ bbox: STAGE_SPRITE_BBOX });

function describeCameraError(err: unknown): { status: HandTrackingStatus; reason: string } {
  const name = err && typeof err === 'object' && 'name' in err ? String((err as { name?: unknown }).name || '') : '';
  const msg = err instanceof Error ? err.message : String(err || '');
  if (name === 'NotAllowedError' || name === 'PermissionDeniedError' || /denied|permission/i.test(msg)) {
    return { status: 'denied', reason: '摄像头权限被拒绝，请在系统权限设置中允许访问摄像头' };
  }
  if (name === 'NotFoundError' || name === 'DevicesNotFoundError' || /not\s*found|no\s*camera/i.test(msg)) {
    return { status: 'unavailable', reason: '未检测到可用摄像头设备' };
  }
  if (name === 'NotReadableError' || name === 'TrackStartError') {
    return { status: 'unavailable', reason: '摄像头正被其他应用占用或无法读取' };
  }
  if (name === 'OverconstrainedError') {
    return { status: 'unavailable', reason: '摄像头不支持所请求的分辨率配置' };
  }
  return { status: 'error', reason: msg ? `摄像头不可用：${msg}` : '摄像头启动失败' };
}

async function loadHandLandmarker(): Promise<HandLandmarkerLike> {
  if (landmarker) return landmarker;
  const { FilesetResolver, HandLandmarker } = await import('@mediapipe/tasks-vision');
  const vision = await FilesetResolver.forVisionTasks(HAND_MODEL_WASM_ROOT);
  const opts = {
    runningMode: 'VIDEO' as const,
    numHands: 1,
    minHandDetectionConfidence: 0.45,
    minHandPresenceConfidence: 0.45,
    minTrackingConfidence: 0.45,
  };
  try {
    landmarker = (await HandLandmarker.createFromOptions(vision, {
      baseOptions: { modelAssetPath: HAND_MODEL_ASSET_PATH, delegate: 'GPU' },
      ...opts,
    })) as unknown as HandLandmarkerLike;
  } catch {
    landmarker = (await HandLandmarker.createFromOptions(vision, {
      baseOptions: { modelAssetPath: HAND_MODEL_ASSET_PATH, delegate: 'CPU' },
      ...opts,
    })) as unknown as HandLandmarkerLike;
  }
  return landmarker;
}

function clearCursor(): void {
  cursorRef.value = {
    x: cursorRef.value.x,
    y: cursorRef.value.y,
    visible: false,
    inside: false,
    pinching: false,
    confidence: 0,
  };
  trailRef.value = [];
}

function stopCameraStream(nextStatus: HandTrackingStatus, nextReason = ''): void {
  runtimeStartSeq += 1;
  if (frameTimer !== null) {
    clearTimeout(frameTimer);
    frameTimer = null;
  }
  if (mediaStream) {
    for (const track of mediaStream.getTracks()) {
      try {
        track.stop();
      } catch {
        // ignore stop errors
      }
    }
    mediaStream = null;
  }
  if (videoEl) {
    try {
      videoEl.pause();
      videoEl.srcObject = null;
    } catch {
      // ignore video teardown errors
    }
    videoEl = null;
  }
  lastVideoTime = -1;
  stateMachine.reset();
  clearCursor();
  statusRef.value = nextStatus;
  reasonRef.value = nextReason;
}

function computeDesiredSurface(): HandTrackingSurface {
  if (!enabledRef.value) return 'off';
  const caps = getPlatformCapabilities();
  if (isNsgoPetWindow() || !caps.cameraHandTracking) return 'off';
  if (CAMERA_CONFLICT_ROUTES.has(currentRouteName)) return 'paused';
  if (currentRouteName === 'chat' && !documentHidden) return 'stage';
  if (petReadyForHand) return 'pet';
  if (currentRouteName === 'system' && !documentHidden) return 'probe';
  return 'idle';
}

function pushTrail(x: number, y: number): void {
  const prev = trailRef.value;
  const last = prev[0];
  if (last && Math.hypot(last.x - x, last.y - y) < 0.008) return;
  const next = [{ id: ++trailSeq, x, y }, ...prev];
  if (next.length > TRAIL_MAX_POINTS) next.length = TRAIL_MAX_POINTS;
  trailRef.value = next;
}

function handleSample(sample: HandTrackingSample): void {
  if (sample.visible) {
    cursorRef.value = {
      x: sample.x,
      y: sample.y,
      visible: true,
      inside: sample.inside,
      pinching: sample.pinching,
      confidence: sample.confidence,
    };
    if (surfaceRef.value === 'stage') {
      pushTrail(sample.x, sample.y);
    }
  } else {
    clearCursor();
  }

  if (sample.gesture) {
    lastGestureRef.value = {
      gesture: sample.gesture,
      x: sample.x,
      y: sample.y,
      ts: sample.ts,
    };
  }

  if (surfaceRef.value === 'stage') {
    if (sample.gesture) {
      for (const listener of stageGestureListeners) {
        try {
          listener(sample);
        } catch {
          // ignore listener errors
        }
      }
    }
    return;
  }

  if (surfaceRef.value === 'pet') {
    if (sample.gesture) {
      lastSentPetCursorAt = sample.ts;
      void sendDesktopPetHand({
        x: sample.x,
        y: sample.y,
        gesture: sample.gesture,
        inside: sample.inside,
        confidence: sample.confidence,
        ts: Math.round(sample.ts),
      }).catch(() => {});
    } else if (sample.visible && sample.inside && sample.ts - lastSentPetCursorAt >= PET_CURSOR_THROTTLE_MS) {
      lastSentPetCursorAt = sample.ts;
      void sendDesktopPetHand({
        x: sample.x,
        y: sample.y,
        gesture: '',
        inside: true,
        confidence: sample.confidence,
        ts: Math.round(sample.ts),
      }).catch(() => {});
    }
  }
}

function scheduleNextFrame(seq: number): void {
  if (seq !== runtimeStartSeq) return;
  frameTimer = setTimeout(() => {
    frameTimer = null;
    if (seq !== runtimeStartSeq) return;
    runFrame(seq);
    scheduleNextFrame(seq);
  }, FRAME_INTERVAL_MS);
}

function runFrame(seq: number): void {
  if (seq !== runtimeStartSeq || !videoEl || !landmarker) return;
  if (videoEl.readyState < 2 || videoEl.videoWidth <= 0 || videoEl.videoHeight <= 0) return;

  const now = typeof performance !== 'undefined' ? performance.now() : Date.now();
  const vt = videoEl.currentTime;
  if (vt === lastVideoTime && lastVideoTime >= 0) return;
  lastVideoTime = vt;

  try {
    const res = landmarker.detectForVideo(videoEl, now);
    const firstHand = res?.landmarks?.[0] ?? null;
    const score = res?.handednesses?.[0]?.[0]?.score ?? (firstHand ? 0.9 : 0);
    const sample = stateMachine.update({
      landmarks: firstHand,
      confidence: score,
      ts: now,
    });
    handleSample(sample);
  } catch {
    // 单帧推理偶发失败不崩主流程，下一帧继续
  }
}

async function ensureCameraStarted(forceRetry = false): Promise<void> {
  if (!enabledRef.value) return;
  if (mediaStream && statusRef.value === 'active' && !forceRetry) return;
  if (statusRef.value === 'starting' && !forceRetry) return;

  const md = getMediaDevices();
  if (!md || typeof md.getUserMedia !== 'function') {
    stopCameraStream('unavailable', '当前环境不支持摄像头访问（需要支持 getUserMedia 的桌面端或 HTTPS 环境）');
    return;
  }

  stopCameraStream('starting', '');
  const seq = ++runtimeStartSeq;

  const modelAvailable = await checkHandModelAvailable();
  if (seq !== runtimeStartSeq) return;
  if (!modelAvailable) {
    stopCameraStream('unavailable', HAND_MODEL_UNAVAILABLE_REASON);
    return;
  }

  let stream: MediaStream;
  try {
    stream = await md.getUserMedia({
      video: { width: { ideal: 320 }, height: { ideal: 240 }, facingMode: 'user' },
      audio: false,
    });
  } catch (err) {
    if (seq !== runtimeStartSeq) return;
    const info = describeCameraError(err);
    stopCameraStream(info.status, info.reason);
    return;
  }

  if (seq !== runtimeStartSeq) {
    stream.getTracks().forEach((t) => t.stop());
    return;
  }

  let detector: HandLandmarkerLike;
  try {
    detector = await loadHandLandmarker();
  } catch (err) {
    stream.getTracks().forEach((t) => t.stop());
    if (seq !== runtimeStartSeq) return;
    const msg = err instanceof Error ? err.message : '';
    if (/404|not\s*found|failed\s*to\s*fetch|webassembly|wasm/i.test(msg)) {
      stopCameraStream('unavailable', HAND_MODEL_UNAVAILABLE_REASON);
      return;
    }
    const detail = msg ? `（${msg}）` : '';
    stopCameraStream('error', `本地手势识别模型加载失败${detail}`);
    return;
  }

  if (seq !== runtimeStartSeq) {
    stream.getTracks().forEach((t) => t.stop());
    return;
  }

  if (typeof document === 'undefined') {
    stream.getTracks().forEach((t) => t.stop());
    stopCameraStream('unavailable', '当前运行环境无视频渲染容器');
    return;
  }

  const video = document.createElement('video');
  video.muted = true;
  video.playsInline = true;
  video.autoplay = true;
  video.width = 320;
  video.height = 240;
  video.srcObject = stream;
  try {
    await video.play();
  } catch {
    // 某些 WebView 无需显式 play 或会自动播放，继续尝试读帧
  }

  if (seq !== runtimeStartSeq) {
    stream.getTracks().forEach((t) => t.stop());
    return;
  }

  mediaStream = stream;
  videoEl = video;
  landmarker = detector;
  lastVideoTime = -1;
  stateMachine.reset();
  statusRef.value = 'active';
  reasonRef.value = '';
  scheduleNextFrame(seq);
}

function reconcileRuntime(forceRetry = false): void {
  const nextSurface = computeDesiredSurface();
  const prevSurface = surfaceRef.value;
  surfaceRef.value = nextSurface;

  if (nextSurface === 'stage') {
    stateMachine.setBbox(STAGE_SPRITE_BBOX);
    if (prevSurface !== 'stage') stateMachine.reset();
    void ensureCameraStarted(forceRetry);
  } else if (nextSurface === 'pet') {
    stateMachine.setBbox(PET_SPRITE_BBOX);
    if (prevSurface !== 'pet') stateMachine.reset();
    void ensureCameraStarted(forceRetry);
  } else if (nextSurface === 'probe') {
    stateMachine.setBbox(STAGE_SPRITE_BBOX);
    void ensureCameraStarted(forceRetry);
  } else if (nextSurface === 'off') {
    stopCameraStream('off', '');
  } else if (nextSurface === 'paused') {
    stopCameraStream('idle', '');
  } else {
    stopCameraStream('idle', '');
  }
}

async function refreshDesktopPetAvailability(): Promise<void> {
  if (!enabledRef.value || !getPlatformCapabilities().desktopPetWindow || isNsgoPetWindow()) {
    petReadyForHand = false;
    return;
  }
  try {
    const st = await controlDesktopPet({ action: 'status' });
    petReadyForHand = Boolean(st?.supported && st?.visible && !st?.chatOpen);
  } catch {
    petReadyForHand = false;
  }
  reconcileRuntime();
}

function syncPetPolling(): void {
  const needPoll =
    enabledRef.value &&
    getPlatformCapabilities().desktopPetWindow &&
    !isNsgoPetWindow() &&
    (currentRouteName !== 'chat' || documentHidden) &&
    !CAMERA_CONFLICT_ROUTES.has(currentRouteName);

  if (needPoll) {
    void refreshDesktopPetAvailability();
    if (petPollTimer === null) {
      petPollTimer = setInterval(() => {
        void refreshDesktopPetAvailability();
      }, PET_STATUS_POLL_MS);
    }
  } else {
    if (petPollTimer !== null) {
      clearInterval(petPollTimer);
      petPollTimer = null;
    }
    petReadyForHand = false;
  }
}

export function setPetTouchEnabled(enabled: boolean): void {
  const next = Boolean(enabled);
  const changed = enabledRef.value !== next;
  enabledRef.value = next;
  syncPetPolling();
  reconcileRuntime(changed && next);
}

export function setHandTrackingRoute(routeName: string): void {
  currentRouteName = routeName || '';
  syncPetPolling();
  reconcileRuntime();
}

export function retryHandTrackingCamera(): void {
  if (!enabledRef.value) return;
  syncPetPolling();
  reconcileRuntime(true);
}

export function updateStageSpriteBbox(rect: NormalizedRect): void {
  if (surfaceRef.value === 'stage') {
    stateMachine.setBbox(rect);
  }
}

export function onStageHandGesture(listener: (sample: HandTrackingSample) => void): () => void {
  stageGestureListeners.add(listener);
  return () => {
    stageGestureListeners.delete(listener);
  };
}

/**
 * 在 AppShell 挂载一次：同步 `fun.petTouch.enabled` 开关、监听路由/可见性变化，
 * 并在非舞台路由且桌宠可见时经桥 `pet.hand` 转发手势。
 */
export function attachHandTrackingCoordinator(initialRouteName = ''): () => void {
  if (isNsgoPetWindow()) return () => {};
  currentRouteName = initialRouteName;
  documentHidden = typeof document !== 'undefined' ? document.hidden : false;

  let disposed = false;
  const pullEnabled = async () => {
    if (!getPlatformCapabilities().cameraHandTracking || disposed) return;
    try {
      const snap = await fetchSystemCapabilities();
      if (disposed) return;
      setPetTouchEnabled(Boolean(snap?.capabilities?.fun?.petTouch?.enabled));
    } catch {
      // ignore startup capability fetch errors
    }
  };

  void pullEnabled();

  const offCaps = getPlatformCapabilities().cameraHandTracking
    ? onNsgoEvent('system.capabilities', () => {
        void pullEnabled();
      })
    : () => {};

  const onVisibility = () => {
    documentHidden = typeof document !== 'undefined' ? document.hidden : false;
    syncPetPolling();
    reconcileRuntime();
  };

  const onAppState = (e: Event) => {
    const active = (e as CustomEvent<{ active?: boolean }>).detail?.active;
    if (typeof active === 'boolean') {
      documentHidden = !active;
      syncPetPolling();
      reconcileRuntime();
    }
  };

  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibility);
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('amadeus:appstate', onAppState);
  }

  return () => {
    disposed = true;
    offCaps();
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibility);
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('amadeus:appstate', onAppState);
    }
    if (petPollTimer !== null) {
      clearInterval(petPollTimer);
      petPollTimer = null;
    }
    stopCameraStream('off', '');
  };
}

export interface UseHandTrackingReturn {
  enabled: Readonly<Ref<boolean>>;
  status: Readonly<Ref<HandTrackingStatus>>;
  reason: Readonly<Ref<string>>;
  surface: Readonly<Ref<HandTrackingSurface>>;
  cursor: Readonly<Ref<Readonly<HandCursorState>>>;
  trail: Readonly<Ref<readonly Readonly<HandTrailPoint>[]>>;
  lastGesture: Readonly<Ref<Readonly<{ gesture: HandGesture; x: number; y: number; ts: number }> | null>>;
  setEnabled: typeof setPetTouchEnabled;
  retry: typeof retryHandTrackingCamera;
  onStageGesture: typeof onStageHandGesture;
  setStageBbox: typeof updateStageSpriteBbox;
}

export function useHandTracking(): UseHandTrackingReturn {
  return {
    enabled: readonly(enabledRef),
    status: readonly(statusRef),
    reason: readonly(reasonRef),
    surface: readonly(surfaceRef),
    cursor: readonly(cursorRef),
    trail: readonly(trailRef),
    lastGesture: readonly(lastGestureRef),
    setEnabled: setPetTouchEnabled,
    retry: retryHandTrackingCamera,
    onStageGesture: onStageHandGesture,
    setStageBbox: updateStageSpriteBbox,
  };
}
