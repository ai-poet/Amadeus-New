import { gesturesEnabled, onPrefsChange } from '@/app/platform/prefs';
import { WebMediaLease } from '@/app/platform/mediaLease';
import { readonly, ref, type Ref } from 'vue';
import { getMediaDevices } from '@/app/platform/media';
import {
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
 *   - 仅可见舞台可使用摄像头，桌宠只接收归一化视线坐标
 *   - 视频/通话路由（vision/voice/call）与桌宠对话小窗自动避让，不争抢设备
 */

import {
  checkHandModelAvailable,
  createHandGestureStateMachine,
  HAND_MODEL_ASSET_PATH,
  HAND_MODEL_UNAVAILABLE_REASON,
  HAND_MODEL_WASM_ROOT,
  STAGE_SPRITE_BBOX,
  type HandCursorState,
  type HandGesture,
  type HandLandmark,
  type HandTrackingSample,
  type HandTrackingStatus,
  type HandTrackingSurface,
  type HandTrailPoint,
  type NormalizedRect,
} from './handGestureMachine';

export * from './handGestureMachine';

// ------------------------------------------------------------------ 运行时单摄像头协调器

const CAMERA_CONFLICT_ROUTES = new Set(['vision', 'voice', 'call', 'pet-chat']);
const FRAME_INTERVAL_MS = 75; // ~13 fps，平衡流畅与 CPU 占用
const PET_CURSOR_THROTTLE_MS = 120;

const TRAIL_MAX_POINTS = 4;

/** 当前路由是否与摄像头冲突（视频/语音/通话/桌宠对话小窗自动避让，不抢占设备） */
export function isCameraConflictRoute(routeName: string): boolean {
  return CAMERA_CONFLICT_ROUTES.has(routeName);
}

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
const recognitionRef = ref<'scanning' | 'confirmed' | 'retry'>('scanning');
const lastGestureRef = ref<{ gesture: HandGesture; x: number; y: number; ts: number } | null>(null);

const stageGestureListeners = new Set<(sample: HandTrackingSample) => void>();

let trailSeq = 0;
let runtimeStartSeq = 0;
let mediaStream: MediaStream | null = null;
let videoEl: HTMLVideoElement | null = null;
let landmarker: HandLandmarkerLike | null = null;
let frameTimer: ReturnType<typeof setTimeout> | null = null;
let appInactive = false;
let callBusy = false;
let expressiveEnabled = false;
let capabilityRequest = 0;
let lastVideoTime = -1;
let lastSentPetCursorAt = 0;
let petHandWasVisible = false;
let currentRouteName = '';
let documentHidden = typeof document !== 'undefined' ? document.hidden : false;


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
  // 摄像头手势 2.0：仅跑本机离线模型（/models/hand/），numHands=2 支持双手比心，
  // 低分辨 320×240 + ~13fps 节流保流畅；不做人脸识别/情绪推断，移动端仍保持剥离降级。
  const opts = {
    runningMode: 'VIDEO' as const,
    numHands: 2,
    minHandDetectionConfidence: 0.45,
    minHandPresenceConfidence: 0.45,
    minTrackingConfidence: 0.45,
  };
  let detector: HandLandmarkerLike;
  try {
    detector = (await HandLandmarker.createFromOptions(vision, {
      baseOptions: { modelAssetPath: HAND_MODEL_ASSET_PATH, delegate: 'GPU' },
      ...opts,
    })) as unknown as HandLandmarkerLike;
  } catch {
    detector = (await HandLandmarker.createFromOptions(vision, {
      baseOptions: { modelAssetPath: HAND_MODEL_ASSET_PATH, delegate: 'CPU' },
      ...opts,
    })) as unknown as HandLandmarkerLike;
  }
  return detector;
}

function clearPetCursor() {
  if (!petHandWasVisible) return;
  petHandWasVisible = false;
  lastSentPetCursorAt = 0;
  void sendDesktopPetHand({
    x: 0.5, y: 0.5, inside: false, gesture: '', visible: false,
    confidence: 0, ts: Date.now(),
  }).catch(() => {});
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

let cameraLease: WebMediaLease | undefined;
function stopCameraStream(nextStatus: HandTrackingStatus, nextReason = ''): void {
  runtimeStartSeq += 1;
  if (frameTimer !== null) {
    clearTimeout(frameTimer);
    frameTimer = null;
  }
  void cameraLease?.close();
  cameraLease = undefined;
  mediaStream = null;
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
  clearPetCursor();
  stateMachine.reset();
  lastGestureRef.value = null;
  recognitionRef.value = 'scanning';
  clearCursor();
  statusRef.value = nextStatus;
  reasonRef.value = nextReason;
}

function computeDesiredSurface(): HandTrackingSurface {
  if (!enabledRef.value) return 'off';
  const caps = getPlatformCapabilities();
  if (isNsgoPetWindow() || !caps.cameraHandTracking) return 'off';
  if (callBusy || documentHidden || appInactive || isCameraConflictRoute(currentRouteName)) return 'paused';
  if (currentRouteName === 'chat') return 'stage';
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

  // 只用已在处理的本机样本驱动状态图。无手入镜时不催重试。
  const elapsed = sample.ts - (lastGestureRef.value?.ts ?? -Infinity);
  recognitionRef.value = elapsed >= 0 && elapsed < 1000 ? 'confirmed'
    : !sample.visible && sample.confidence > 0 ? 'retry' : 'scanning';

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
  }

  // 桌宠绝不独立唤起相机，不转发手势以免同一触摸响应两次。
  if (expressiveEnabled && surfaceRef.value === 'stage' && getPlatformCapabilities().desktopPetWindow &&
      (sample.visible ? sample.ts - lastSentPetCursorAt >= PET_CURSOR_THROTTLE_MS : petHandWasVisible)) {
    petHandWasVisible = sample.visible;
    lastSentPetCursorAt = sample.ts;
    void sendDesktopPetHand({
      x: sample.x, y: sample.y, inside: false, gesture: '', visible: sample.visible,
      confidence: sample.confidence, ts: Math.round(sample.ts),
    }).catch(() => {});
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
    const secondHand = res?.landmarks?.[1] ?? null;
    const score = res?.handednesses?.[0]?.[0]?.score ?? (firstHand ? 0.9 : 0);
    const sample = stateMachine.update({
      expressiveEnabled,
      landmarks: firstHand,
      secondaryLandmarks: secondHand,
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
    cameraLease = new WebMediaLease('camera', () => stopCameraStream('idle'), true);
    stream = await cameraLease.open(() => md.getUserMedia({
      video: { width: { ideal: 320 }, height: { ideal: 240 }, facingMode: 'user' },
      audio: false,
    }));
  } catch (err) {
    if (seq !== runtimeStartSeq) return;
    const info = describeCameraError(err);
    stopCameraStream(info.status, info.reason);
    return;
  }

  if (seq !== runtimeStartSeq) {
    return;
  }

  let detector: HandLandmarkerLike;
  try {
    detector = await loadHandLandmarker();
  } catch (err) {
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
    if (landmarker !== detector) detector.close?.();
    return;
  }
  landmarker = detector;

  if (typeof document === 'undefined') {
    stopCameraStream('unavailable', '当前运行环境无视频渲染容器');
    return;
  }

  const video = document.createElement('video');
  video.muted = true;
  video.playsInline = true;
  video.autoplay = true;
  video.width = 320;
  video.height = 240;
  videoEl = video;
  video.srcObject = stream;
  for (const track of stream.getTracks()) {
    track.addEventListener('ended', () => {
      if (seq === runtimeStartSeq) stopCameraStream('unavailable', '摄像头已停止');
    }, { once: true });
  }
  try {
    await video.play();
  } catch {
    if (seq === runtimeStartSeq) stopCameraStream('unavailable', '摄像头没有提供画面');
    return;
  }

  if (seq !== runtimeStartSeq) {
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
  } else if (nextSurface === 'off') {
    stopCameraStream('off', '');
  } else if (nextSurface === 'paused') {
    stopCameraStream('idle', '');
  } else {
    stopCameraStream('idle', '');
  }
}

export function setHandTrackingBusy(busy: boolean) {
  if (busy === callBusy) return;
  callBusy = busy;
  reconcileRuntime();
}

export function setPetTouchEnabled(enabled: boolean): void {
  capabilityRequest++;
  const next = enabled === true;
  const changed = enabledRef.value !== next;
  enabledRef.value = next;
  reconcileRuntime(changed && next);
}

export function setHandTrackingRoute(routeName: string): void {
  currentRouteName = routeName || '';
  reconcileRuntime();
}

export function retryHandTrackingCamera(): void {
  if (!enabledRef.value) return;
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
 * 离开舞台、后台或通话时立即释放。
 */
export function attachHandTrackingCoordinator(initialRouteName = ''): () => void {
  if (isNsgoPetWindow()) return () => {};
  currentRouteName = initialRouteName;
  documentHidden = typeof document !== 'undefined' ? document.hidden : false;

  let disposed = false;
  appInactive = false;
  expressiveEnabled = gesturesEnabled();
  const offPrefs = onPrefsChange(p => {
    if (expressiveEnabled !== gesturesEnabled(p)) stateMachine.reset();
    expressiveEnabled = gesturesEnabled(p);
    if (!expressiveEnabled) clearPetCursor();
  });
  const pullEnabled = async () => {
    if (!getPlatformCapabilities().cameraHandTracking || disposed) return;
    try {
      const request = ++capabilityRequest;
      const snap = await fetchSystemCapabilities();
      if (disposed || request !== capabilityRequest) return;
      setPetTouchEnabled(snap?.capabilities?.fun?.petTouch?.enabled === true);
    } catch {
      // ignore startup capability fetch errors
    }
  };

  void pullEnabled();

  const offCaps = getPlatformCapabilities().cameraHandTracking
    ? onNsgoEvent('system.capabilities', () => {
        setPetTouchEnabled(false);
        void pullEnabled();
      })
    : () => {};

  const onVisibility = () => {
    documentHidden = typeof document !== 'undefined' ? document.hidden : false;
    reconcileRuntime();
  };

  const onAppState = (e: Event) => {
    const active = (e as CustomEvent<{ active?: boolean }>).detail?.active;
    if (typeof active === 'boolean') {
      appInactive = !active;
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
    enabledRef.value = false;
    offPrefs();
    landmarker?.close?.();
    landmarker = null;
    offCaps();
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibility);
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('amadeus:appstate', onAppState);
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
  recognition: Readonly<Ref<'scanning' | 'confirmed' | 'retry'>>;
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
    recognition: readonly(recognitionRef),
    lastGesture: readonly(lastGestureRef),
    setEnabled: setPetTouchEnabled,
    retry: retryHandTrackingCamera,
    onStageGesture: onStageHandGesture,
    setStageBbox: updateStageSpriteBbox,
  };
}
