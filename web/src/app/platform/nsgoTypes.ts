/**
 * Shared DTO & bridge type definitions for the NSGo native host.
 */

export interface NsgoHostInfo {
  platform: string;
  os?: string;
  version?: string;
  build?: string;
  deviceId?: string;
  backendMode?: 'cloud' | 'local' | string;
  profileId?: string;
  profileName?: string;
  providerKind?: string;
  supportsVoiceInput?: boolean;
  supportsTts?: boolean;
  ttsMode?: string;
}

export interface NsgoCaps {
  mediaLease?: boolean;
  quoteProjection?: boolean;
  notify?: boolean;
  clipboard?: boolean;
  camera?: boolean;
  filePicker?: string;
  fileDrop?: boolean;
  desktopPet?: boolean;
  mobileOverlay?: boolean;
  appWidgets?: boolean;
  callPip?: boolean;
  videoWatch?: boolean;
  screenCapture?: boolean;
  inputControl?: boolean;
  reminders?: boolean;
  location?: boolean;
  haptics?: boolean;
  statusBar?: boolean;
  backButton?: boolean;
  keyboard?: boolean;
  apkUpdate?: boolean;
  nativeUpdater?: boolean;
  androidHost?: boolean;
}

export interface NsgoStageSyncPayload {
  cue?: import('@/app/stage/stageOwner').PlayCue;
  history?: import('@/app/stage/idlePolicy').IdleHistory;
  ownerEpoch?: number;
  mainVisible?: boolean;
  idleEnabled?: boolean;
  stageBusy?: boolean;
  pull?: boolean;
  skin?: string;
  expression?: string;
  pose?: string;
  clip?: string;
  speaking?: boolean;
  recording?: boolean;
  inCall?: boolean;
  focus?: boolean;
  focusMinutes?: number;
  focusSessions?: number;
  focusPhase?: 'idle' | 'focus' | 'break' | 'paused' | string;
  mouthLevel?: number;
  subtitle?: string;
  connection?: string;
  backendName?: string;
  scenePlace?: string;
  sceneTime?: string;
  stateSubject?: string;
  chatActivity?: boolean;
  summaryDay?: string;
  dailySummary?: string;
  todoCount?: number;
}


export interface NsgoOverlayPermissionResult {
  status: 'granted' | 'denied' | 'unavailable' | string;
  supported: boolean;
  opened?: boolean;
}

export interface NsgoWidgetStatus {
  available: boolean;
  canPin: boolean;
  kind: string;
  lastUpdatedAt?: string;
  reason?: string;
}

export interface NsgoWidgetRefreshResult {
  ok: boolean;
  updated: boolean;
  kind?: string;
  reason?: string;
}

export interface NsgoWidgetPinResult {
  supported: boolean;
  requested: boolean;
  kind?: string;
  reason?: string;
}

export interface NsgoPipStatus {
  ok?: boolean;
  supported: boolean;
  enabled: boolean;
  inCall: boolean;
  active: boolean;
}

export interface NsgoPetHandRequest {
  x: number;
  y: number;
  gesture: 'pet' | 'poke' | 'stroke' | 'wave' | 'heart' | 'palm_stop' | 'look_point' | '';
  inside?: boolean;
  /** 手部是否仍在摄像头视野内（false 用于立刻复位桌宠视线与光点） */
  visible?: boolean;
  confidence?: number;
  ts?: number;
}

export interface NsgoPetHandResult {
  accepted: boolean;
  reason?: string;
}

export interface NsgoHotKeyCap {
  id: string;
  label: string;
  combination: string;
  enabled: boolean;
  state: 'registered' | 'taken' | 'pending' | 'unsupported' | 'disabled' | string;
  /** Platform fires the combination but another app registered it first (still works, shared). */
  sharedCombination?: boolean;
}

export interface NsgoPickedFile {
  id: string;
  name: string;
  mime: string;
  size: number;
  url: string;
}

/** 2-2 看屏轻量版读数：前台应用名 + 是否全屏 + 空闲秒数（不截屏、不读窗口标题）。 */
export interface NsgoForegroundStatus {
  available: boolean;
  reason?: string;
  appName?: string;
  fullScreen?: boolean;
  idleSeconds?: number;
  readAt?: string;
}

export interface NsgoDeviceStatus {
  platform: string;
  model?: string;
  deviceName?: string;
  osVersion?: string;
  battery: number | null;
  charging: boolean | null;
  connected: boolean;
  network: string;
  foreground: boolean;
  metered?: boolean;
  /** 仅当 fun.screenAware.enabled 且 -screen-aware 启动时由 Go 侧填上，否则缺省。 */
  screen?: NsgoForegroundStatus;
}

export interface NsgoNative {
  postV2?(frame: string): void;
  version: number;
  host: 'nsgo' | string;
  platform: string;
  token?: string;
  info?: NsgoHostInfo;
  capabilities?: NsgoCaps;
  call?<T = unknown>(op: string, args?: Record<string, unknown>): Promise<T>;
}

export interface NsgoSystemEnvelope<T> {
  code: number;
  msg: string;
  data: T;
}

export type ReminderRepeat = 'once' | 'daily' | 'weekly';

export interface SystemReminder {
  lastClientReqId?: string;
  id: string;
  title: string;
  body: string;
  at: string;
  repeat: ReminderRepeat;
  weekday?: number;
  enabled: boolean;
  createdAt: string;
  lastFiredAt?: string;
  nextAt?: string;
  deliveryStatus?: 'delivered' | 'failed' | string;
  deliveryError?: string;
}

export interface NsgoFunCap {
  petBubbles: {
    enabled: boolean;
    quietHours: string;
    maxPerDay: number;
    intervalMinMinutes: number;
    intervalMaxMinutes: number;
    nextAt?: string;
    lastFired?: Record<string, string>;
    firedToday?: number;
  };
  notifyVoice: {
    enabled: boolean;
  };
  /** 2-3 桌宠手势（右键「摸摸她」/「戳一下」），默认开 */
  petGestures?: {
    enabled: boolean;
  };
  /** 2-1 她主动来电（默认关；可打扰时段内每天随机时刻打来一次） */
  callMe?: {
    enabled: boolean;
    wakingHours: string;
    maxPerDay: number;
    minGapHours: number;
    nextAt?: string;
    lastFired?: string;
    firedToday?: number;
  };
  /** 2-2 看屏轻量版（默认关；还需 -screen-aware 启动开关） */
  screenAware?: {
    enabled: boolean;
    launchEnabled?: boolean;
  };
  /** E2 摄像头摸立绘（默认关；画面只在本机识别手势，不保存、不上传） */
  petTouch?: {
    enabled: boolean;
  };
  /** M2 L0 刷短视频时长感知（默认开，授权 UsageStats 后生效；只读包名与时长） */
  videoWatch?: NsgoVideoWatchCap;
}

export interface NsgoVideoWatchTrackedApp {
  packageName: string;
  displayName: string;
}

export interface NsgoVideoWatchCap {
  enabled: boolean;
  supported?: boolean;
  permission?: 'granted' | 'denied' | 'unavailable' | string;
  running?: boolean;
  thresholds?: number[];
  packages?: string[];
  currentPackage?: string;
  currentAppName?: string;
  isVideoApp?: boolean;
  continuousSeconds?: number;
  todayVideoSeconds?: number;
  todayPerApp?: Record<string, number>;
  lastAlertText?: string;
  lastAlertAt?: string;
}

export interface NsgoVideoWatchStatus {
  supported: boolean;
  enabled: boolean;
  permission: 'granted' | 'denied' | 'unavailable' | string;
  running: boolean;
  currentPackage?: string;
  currentAppName?: string;
  isVideoApp: boolean;
  continuousSeconds: number;
  todayVideoSeconds: number;
  todayPerApp?: Record<string, number>;
  thresholds?: number[];
  trackedApps?: NsgoVideoWatchTrackedApp[];
  lastAlertText?: string;
  lastAlertApp?: string;
  lastAlertMinutes?: number;
  lastAlertAt?: string;
  blacklistCount?: number;
  reason?: string;
}

export interface NsgoVideoWatchThresholdEvent {
  packageName?: string;
  appName?: string;
  thresholdMinutes?: number;
  continuousMinutes?: number;
  text?: string;
  emotion?: string;
  clipId?: string;
  deliveredOverlay?: boolean;
  at?: string;
}

export interface NsgoSensitiveAppEntry {
  packageName: string;
  category: string;
  label: string;
}

export interface NsgoSensitiveBlacklist {
  message: string;
  total: number;
  entries: NsgoSensitiveAppEntry[];
}

export interface NsgoMobileLookLastResult {
  status?: string;
  code?: string;
  message?: string;
  commentary?: string;
  emotion?: string;
  appName?: string;
  packageName?: string;
  capturedAt?: string;
  mode?: string;
  ttsPlayed?: boolean;
}

export interface NsgoMobileScreenStatus {
  stopping?: boolean;
  releaseUnconfirmed?: boolean;
  stopReason?: string;
  released?: boolean;
  epoch?: number;
  supported: boolean;
  enabled: boolean;
  busy: boolean;
  sessionActive: boolean;
  sessionExpiresAt?: string;
  keepSession: boolean;
  sessionTtlSec: number;
  hasPendingFrame: boolean;
  lastResult?: NsgoMobileLookLastResult;
  reason?: string;
}

export interface NsgoPendingLookFrame {
  pending: boolean;
  requestId?: string;
  imageBase64?: string;
  mime?: string;
  width?: number;
  height?: number;
  bytes?: number;
  prompt?: string;
  foregroundPackage?: string;
  foregroundAppName?: string;
  capturedAt?: string;
}

export interface NsgoMobileLookAck {
  requestId: string;
  status: 'accepted' | 'sending' | 'reply' | 'error';
  text?: string;
  emotion?: string;
  message?: string;
}

export interface SystemCapabilitiesSnapshot {
  version: number;
  platform: string;
  capabilities: {
    screenCapture: {
      supported: boolean;
      enabled: boolean;
      permission: string;
      modes: string[];
      fps: number;
      maxWidth: number;
      jpegQuality: number;
      autoIncludeInVision?: boolean;
      mode?: string;
      reason?: string;
    };
    inputControl: {
      supported: boolean;
      enabled: boolean;
      permission: string;
      hotkey: string;
      hotkeyState: string;
      reason?: string;
      maxActionsPerMinute: number;
      scope: string;
      confirmDangerous: boolean;
    };
    reminders: {
      supported: boolean;
      enabled: boolean;
      sound: boolean;
      count: number;
      nextAt?: string;
      permission: string;
      trayVisible?: boolean;
    };
    notification: {
      permission: string;
    };
    mcp: {
      enabled: boolean;
      initialized: boolean;
      tools: number;
      serverName: string;
      serverVersion: string;
      protocolVersion: string;
      lastError?: string;
    };
    bridge?: {
      version: number;
      ops: string[];
      v2Ops?: string[];
      epoch?: string;
      windowId?: string;
      runtimeId?: string;
      receiptScope?: string;
      trayVisible?: boolean;
    };
    pet?: {
      supported: boolean;
      visible: boolean;
      alwaysOnTop: boolean;
      allWorkspaces: boolean;
      clickThroughLocked: boolean;
      mode?: 'desktop' | 'overlay' | string;
      style?: 'phone' | string;
      muted?: boolean;
      permission?: string;
      reason?: string;
    };
    widget?: NsgoWidgetStatus;
    pip?: NsgoPipStatus;
    hotkeys?: NsgoHotKeyCap[];
    fun?: NsgoFunCap;
  };
  permissions?: Record<string, string>;
}

export interface NsgoSystemError extends Error {
  status?: number;
  code?: number;
}


export interface SystemScreenStatus {
  supported: boolean;
  enabled: boolean;
  permission?: string;
  modes?: string[];
  mode?: string;
  reason?: string;
  platform: string;
}

export interface SystemScreenCaptureResult {
  ok: boolean;
  imageBase64: string;
  mime: string;
  width: number;
  height: number;
  bytes: number;
  capturedAt: string;
  display?: string;
}

