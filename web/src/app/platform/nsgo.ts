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
}

export interface NsgoPetStatus {
  supported: boolean;
  visible: boolean;
  enabled: boolean;
  alwaysOnTop: boolean;
  allWorkspaces: boolean;
  clickThroughLocked: boolean;
  /** Android 悬浮窗：触摸穿透（Passive） */
  passive?: boolean;
  /** 'desktop' | 'overlay' */
  mode?: 'desktop' | 'overlay' | string;
  /** Android 悬浮窗样式：默认 'frameless'（无框立绘+微胶囊），可选 'phone'（迷你红手机框） */
  style?: 'frameless' | 'phone' | string;
  /** Android 悬浮窗气泡静音 */
  muted?: boolean;
  /** Android 悬浮窗权限状态：'granted' | 'denied' | 'unavailable' */
  permission?: 'granted' | 'denied' | 'unavailable' | string;
  skin: string;
  scale: number;
  /** 透明小窗是否展开在对话态（右侧按钮切换 / 右键「打开对话」）。 */
  chatOpen?: boolean;
  reason?: string;
}

export interface NsgoPetControlRequest {
  action: 'status' | 'show' | 'hide' | 'toggle' | 'update' | 'toggleChat' | 'bubble';
  alwaysOnTop?: boolean;
  allWorkspaces?: boolean;
  clickThroughLocked?: boolean;
  passive?: boolean;
  style?: 'frameless' | 'phone';
  muted?: boolean;
  skin?: string;
  scale?: number;
  chatOpen?: boolean;
  text?: string;
  emotion?: string;
  durationMs?: number;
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
  gesture: 'pet' | 'poke' | 'stroke' | '';
  inside?: boolean;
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
  appId?: string;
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
  status: 'accepted' | 'reply' | 'error';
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
      trayVisible?: boolean;
    };
    pet?: {
      supported: boolean;
      visible: boolean;
      alwaysOnTop: boolean;
      allWorkspaces: boolean;
      clickThroughLocked: boolean;
      mode?: 'desktop' | 'overlay' | string;
      style?: 'frameless' | 'phone' | string;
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

function runtimeHostObject(): Record<string, unknown> | null {
  if (typeof window !== 'undefined' && window) {
    return window as unknown as Record<string, unknown>;
  }
  if (typeof globalThis !== 'undefined' && globalThis) {
    return globalThis as unknown as Record<string, unknown>;
  }
  return null;
}

export function resolveNsgoNative(target: unknown): NsgoNative | null {
  if (!target || typeof target !== 'object') return null;
  const candidate = (target as Record<string, unknown>).__AMADEUS_NATIVE__;
  if (!candidate || typeof candidate !== 'object') return null;
  const obj = candidate as Partial<NsgoNative>;
  if (obj.host !== 'nsgo') return null;
  return obj as NsgoNative;
}

export function nsgoNative(): NsgoNative | null {
  const win = typeof window !== 'undefined' ? resolveNsgoNative(window) : null;
  if (win) return win;
  return resolveNsgoNative(globalThis);
}

export function isNsgoHost(): boolean {
  return nsgoNative() !== null;
}

export function nsgoPlatform(): string {
  return nsgoNative()?.platform ?? '';
}

export function isNsgoMobile(): boolean {
  const p = nsgoPlatform();
  return p === 'ios' || p === 'android';
}

export function isNsgoAndroid(): boolean {
  return nsgoPlatform() === 'android';
}

export function isNsgoDesktop(): boolean {
  const p = nsgoPlatform();
  return p === 'macos' || p === 'windows' || p === 'linux';
}

/**
 * True inside the desktop pet's expanded chat WebView (the #/pet-chat page):
 * a second, small NSGo WebView that only carries the pet.control bridge.
 */
export function isNsgoPetWindow(): boolean {
  return Boolean((nsgoNative()?.info as { petWindow?: boolean } | undefined)?.petWindow);
}

export function hasNsgoAndroidHost(): boolean {
  return isNsgoHost() && Boolean(nsgoCapabilities()?.androidHost);
}

export function nsgoCapabilities(): NsgoCaps | null {
  return nsgoNative()?.capabilities ?? null;
}

export function nsgoToken(): string {
  return nsgoNative()?.token ?? '';
}

export function buildBridgeRequest(
  id: string,
  op: string,
  args?: Record<string, unknown>,
): string {
  return JSON.stringify({ id, op, args: args ?? {} });
}

let fallbackSeq = 0;

export function nsgoCall<T = unknown>(
  op: string,
  args?: Record<string, unknown>,
): Promise<T> {
  const native = nsgoNative();
  if (!native) {
    return Promise.reject(new Error('not running in NSGo host'));
  }
  if (typeof native.call === 'function') {
    return native.call<T>(op, args ?? {});
  }

  // Fallback for environments/tests where window.nsgo.postMessage is stubbed directly.
  const hostObj = runtimeHostObject();
  const bridge = hostObj?.nsgo as { postMessage?: (data: string) => void } | undefined;
  if (!bridge || typeof bridge.postMessage !== 'function') {
    return Promise.reject(new Error('bridge unavailable'));
  }

  const id = `nsgo-fe-${++fallbackSeq}`;
  const addListener = hostObj?.addEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  const removeListener = hostObj?.removeEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;

  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (removeListener) removeListener('message', onMsg);
      fn();
    };
    const onMsg = (ev: { data?: unknown }) => {
      let msg = ev?.data;
      if (typeof msg === 'string') {
        try {
          msg = JSON.parse(msg);
        } catch {
          return;
        }
      }
      if (!msg || typeof msg !== 'object') return;
      const rec = msg as {
        id?: string;
        ok?: boolean;
        result?: T;
        error?: { message?: string };
      };
      if (rec.id !== id) return;
      finish(() => {
        if (rec.ok) resolve(rec.result as T);
        else reject(new Error(rec.error?.message || 'bridge error'));
      });
    };
    const timer = setTimeout(() => {
      finish(() => reject(new Error(`bridge timeout: ${op}`)));
    }, 15_000);

    if (addListener) addListener('message', onMsg);
    try {
      bridge.postMessage!(buildBridgeRequest(id, op, args));
    } catch (err) {
      finish(() => reject(err instanceof Error ? err : new Error(String(err))));
    }
  });
}

/**
 * Subscribes to native events pushed by the shell.
 *
 * Native events arrive through exactly one channel: the window `message`
 * event that NSGo's Ref.PostMessage dispatches, carrying `{event, data}`.
 * (The old injected script also re-dispatched each event as a CustomEvent
 * `amadeus:native`, and listening to both delivered every event twice.)
 * Returns an unsubscribe function.
 */
export function onNsgoEvent<T = unknown>(
  event: string,
  handler: (data: T) => void,
): () => void {
  const target = runtimeHostObject();
  const addListener = target?.addEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  const removeListener = target?.removeEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  if (!addListener || !removeListener) {
    return () => {};
  }

  const onMessage = (e: { data?: unknown }) => {
    let payload = e?.data;
    if (typeof payload === 'string') {
      try {
        payload = JSON.parse(payload);
      } catch {
        return;
      }
    }
    if (!payload || typeof payload !== 'object') return;
    const rec = payload as { event?: string; data?: T };
    if (rec.event === event) {
      handler(rec.data as T);
    }
  };

  addListener('message', onMessage);
  return () => {
    removeListener('message', onMessage);
  };
}

export async function nsgoSystemFetch<T>(
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = {};
  if (method !== 'GET') {
    const token = nsgoToken();
    if (token) {
      headers['X-Amadeus-Token'] = token;
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
  }

  const res = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });

  let env: NsgoSystemEnvelope<T> | null = null;
  try {
    env = (await res.json()) as NsgoSystemEnvelope<T>;
  } catch {
    env = null;
  }

  if (!env || typeof env !== 'object' || typeof env.code !== 'number') {
    const err: NsgoSystemError = new Error(`HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  if (!res.ok || env.code !== 0) {
    const err: NsgoSystemError = new Error(env.msg || `HTTP ${res.status}`);
    err.status = res.status;
    err.code = env.code;
    throw err;
  }
  return env.data;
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

export async function fetchSystemScreenStatus(): Promise<SystemScreenStatus> {
  return nsgoSystemFetch<SystemScreenStatus>('GET', '/api/system/screen/status');
}

export async function captureSystemScreen(opts?: {
  display?: string;
  maxWidth?: number;
  jpegQuality?: number;
  usePicker?: boolean;
}): Promise<SystemScreenCaptureResult> {
  return nsgoSystemFetch<SystemScreenCaptureResult>(
    'POST',
    '/api/system/screen/capture',
    opts ?? {},
  );
}

export async function fetchSystemCapabilities(): Promise<SystemCapabilitiesSnapshot> {
  return nsgoSystemFetch<SystemCapabilitiesSnapshot>('GET', '/api/system/capabilities');
}

export async function updateSystemCapabilities(
  patch: Record<string, unknown>,
): Promise<SystemCapabilitiesSnapshot> {
  return nsgoSystemFetch<SystemCapabilitiesSnapshot>('PUT', '/api/system/capabilities', patch);
}

export async function listReminders(): Promise<SystemReminder[]> {
  const res = await nsgoSystemFetch<{ items?: SystemReminder[]; total?: number }>(
    'GET',
    '/api/system/reminders',
  );
  return Array.isArray(res?.items) ? res.items : [];
}

export async function createReminder(input: {
  title?: string;
  body: string;
  at?: string;
  time?: string;
  in_minutes?: number;
  repeat?: ReminderRepeat;
  weekday?: number;
}): Promise<SystemReminder> {
  return nsgoSystemFetch<SystemReminder>('POST', '/api/system/reminders', input);
}

export async function updateReminder(
  id: string,
  patch: Partial<Pick<SystemReminder, 'title' | 'body' | 'at' | 'repeat' | 'weekday' | 'enabled'>>,
): Promise<SystemReminder> {
  return nsgoSystemFetch<SystemReminder>(
    'PATCH',
    `/api/system/reminders/${encodeURIComponent(id)}`,
    patch,
  );
}

export async function deleteReminder(id: string): Promise<void> {
  await nsgoSystemFetch<{ ok: boolean }>(
    'DELETE',
    `/api/system/reminders/${encodeURIComponent(id)}`,
  );
}

export async function requestSystemPermission(name: string): Promise<string> {
  const res = await nsgoSystemFetch<{ status: string }>(
    'POST',
    '/api/system/permission/request',
    { name },
  );
  return res.status;
}

/** Notifies the NSGo shell that Vue has mounted all event listeners so buffered startup events can replay. */
export async function signalBridgeReady(): Promise<{ ok: boolean; replayed?: number }> {
  if (!isNsgoHost()) return { ok: false };
  try {
    return await nsgoCall<{ ok: boolean; replayed?: number }>('bridge.ready', {});
  } catch {
    return { ok: false };
  }
}

/** Pushes live stage animation/subtitle state to the host's StageStateHub (for the desktop pet). */
export function syncStageState(payload: NsgoStageSyncPayload): void {
  if (!isNsgoHost()) return;
  void nsgoCall('stage.syncState', payload as Record<string, unknown>).catch(() => {});
}

/** Queries or controls the native desktop transparent pet window. */
export async function controlDesktopPet(req: NsgoPetControlRequest): Promise<NsgoPetStatus> {
  if (!isNsgoHost()) {
    return {
      supported: false,
      visible: false,
      enabled: false,
      alwaysOnTop: true,
      allWorkspaces: true,
      clickThroughLocked: false,
      skin: 'default',
      scale: 1,
      reason: '仅桌面端支持透明桌宠',
    };
  }
  return nsgoCall<NsgoPetStatus>('pet.control', req as unknown as Record<string, unknown>);
}

/** Displays a transient Kurisu bubble above the native desktop pet window. */
export async function showDesktopPetBubble(
  text: string,
  opts?: { emotion?: string; durationMs?: number },
): Promise<NsgoPetStatus> {
  const trimmed = text.trim();
  if (!trimmed) {
    return controlDesktopPet({ action: 'status' });
  }
  return controlDesktopPet({
    action: 'bubble',
    text: trimmed,
    emotion: opts?.emotion,
    durationMs: opts?.durationMs,
  });
}

/** Forwards a camera hand-to-pet hit to the native desktop pet controller. */
export async function sendDesktopPetHand(req: NsgoPetHandRequest): Promise<NsgoPetHandResult> {
  if (!isNsgoHost()) {
    return { accepted: false, reason: '仅桌面端支持透明桌宠' };
  }
  return nsgoCall<NsgoPetHandResult>('pet.hand', req as unknown as Record<string, unknown>);
}

/** Queries Android SYSTEM_ALERT_WINDOW floating overlay permission state. */
export async function getOverlayPermission(): Promise<NsgoOverlayPermissionResult> {
  if (!isNsgoHost()) {
    return { status: 'unavailable', supported: false };
  }
  return nsgoCall<NsgoOverlayPermissionResult>('overlay.permission', {});
}

/** Requests Android floating overlay permission (opens OEM / system overlay settings). */
export async function requestOverlayPermission(): Promise<NsgoOverlayPermissionResult> {
  if (!isNsgoHost()) {
    return { status: 'unavailable', supported: false };
  }
  return nsgoCall<NsgoOverlayPermissionResult>('overlay.requestPermission', {});
}

/** Opens the Android floating overlay permission settings page (prefers OEM float-window page). */
export async function openOverlaySettings(preferSystem = true): Promise<{ opened: boolean }> {
  if (!isNsgoHost()) {
    return { opened: false };
  }
  return nsgoCall<{ opened: boolean }>('overlay.openSettings', { preferSystem });
}

/** Queries Home Screen App Widget availability & launcher pin support. */
export async function getWidgetStatus(): Promise<NsgoWidgetStatus> {
  if (!isNsgoHost()) {
    return { available: false, canPin: false, kind: 'companion' };
  }
  return nsgoCall<NsgoWidgetStatus>('widget.status', {});
}

/** Forces an immediate App Widget timeline refresh from current stage/focus state. */
export async function refreshAppWidget(): Promise<NsgoWidgetRefreshResult> {
  if (!isNsgoHost()) {
    return { ok: false, updated: false, kind: 'companion', reason: '非原生客户端环境' };
  }
  return nsgoCall<NsgoWidgetRefreshResult>('widget.refresh', {});
}

/** Requests Android launcher to pin the Amadeus Home Screen App Widget. */
export async function pinAppWidget(kind = 'companion'): Promise<NsgoWidgetPinResult> {
  if (!isNsgoHost()) {
    return { supported: false, requested: false, kind, reason: '非原生客户端环境' };
  }
  return nsgoCall<NsgoWidgetPinResult>('widget.pin', { kind });
}

/** Queries Android realtime-call Picture-in-Picture capability and state. */
export async function getPipStatus(): Promise<NsgoPipStatus> {
  if (!isNsgoHost()) {
    return { ok: false, supported: false, enabled: false, inCall: false, active: false };
  }
  return nsgoCall<NsgoPipStatus>('pip.status', {});
}

/** Notifies Android MainActivity of realtime call state & PiP auto-enter preference. */
export async function setCallPipState(req: {
  inCall?: boolean;
  enabled?: boolean;
  enter?: boolean;
}): Promise<NsgoPipStatus> {
  if (!isNsgoHost()) {
    return { ok: false, supported: false, enabled: false, inCall: false, active: false };
  }
  return nsgoCall<NsgoPipStatus>('pip.setState', req as Record<string, unknown>);
}

/** Subscribes to Android Picture-in-Picture mode changes emitted by MainActivity. */
export function onPipModeChanged(handler: (active: boolean) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<{ active?: boolean }>('pip.modeChanged', (ev) => {
    handler(Boolean(ev?.active));
  });
}

/** Queries Android L0 UsageStats short-video watching status & today's statistics. */
export async function getVideoWatchStatus(): Promise<NsgoVideoWatchStatus> {
  if (!isNsgoHost()) {
    return {
      supported: false,
      enabled: false,
      permission: 'unavailable',
      running: false,
      isVideoApp: false,
      continuousSeconds: 0,
      todayVideoSeconds: 0,
      reason: '仅 Android 客户端支持刷视频时长感知',
    };
  }
  return nsgoCall<NsgoVideoWatchStatus>('videoWatch.status', {});
}

/** Opens Android Usage Access system settings (PACKAGE_USAGE_STATS). */
export async function openUsageStatsSettings(): Promise<{ opened: boolean }> {
  if (!isNsgoHost()) {
    return { opened: false };
  }
  return nsgoCall<{ opened: boolean }>('videoWatch.openUsageSettings', {});
}

/** Reads the hardcoded sensitive-app blacklist for inspection in Settings UI. */
export async function getSensitiveBlacklist(): Promise<NsgoSensitiveBlacklist> {
  if (!isNsgoHost()) {
    return { message: '这个页面不方便看哦', total: 0, entries: [] };
  }
  return nsgoCall<NsgoSensitiveBlacklist>('videoWatch.blacklist', {});
}

/** Queries Android L1 MediaProjection status, session state, and latest commentary result. */
export async function getMobileScreenStatus(): Promise<NsgoMobileScreenStatus> {
  if (!isNsgoHost()) {
    return {
      supported: false,
      enabled: false,
      busy: false,
      sessionActive: false,
      keepSession: false,
      sessionTtlSec: 180,
      hasPendingFrame: false,
      reason: '仅 Android 客户端支持「看看这条」按需单帧截屏点评',
    };
  }
  return nsgoCall<NsgoMobileScreenStatus>('screen.mobileStatus', {});
}

/** Triggers Android L1 on-demand single-frame capture & Kurisu commentary. */
export async function triggerMobileLookOnce(req?: {
  source?: 'overlay' | 'system' | 'stage';
  keepSession?: boolean;
  sessionTtlSec?: number;
}): Promise<NsgoMobileLookLastResult> {
  if (!isNsgoHost()) {
    return {
      status: 'error',
      code: 'unsupported',
      message: '仅 Android 客户端支持「看看这条」按需单帧截屏点评',
    };
  }
  return nsgoCall<NsgoMobileLookLastResult>('screen.lookOnce', (req ?? {}) as Record<string, unknown>);
}

/** Stops any active Android MediaProjection short session and destroys its foreground service. */
export async function stopMobileScreenSession(): Promise<NsgoMobileScreenStatus> {
  if (!isNsgoHost()) {
    return {
      supported: false,
      enabled: false,
      busy: false,
      sessionActive: false,
      keepSession: false,
      sessionTtlSec: 180,
      hasPendingFrame: false,
    };
  }
  return nsgoCall<NsgoMobileScreenStatus>('screen.stopSession', {});
}

/** Updates Android L1 single-shot vs short-session MediaProjection preference. */
export async function setMobileScreenSessionPrefs(req: {
  keepSession: boolean;
  sessionTtlSec?: number;
}): Promise<NsgoMobileScreenStatus> {
  if (!isNsgoHost()) {
    return {
      supported: false,
      enabled: false,
      busy: false,
      sessionActive: false,
      keepSession: req.keepSession,
      sessionTtlSec: req.sessionTtlSec ?? 180,
      hasPendingFrame: false,
    };
  }
  return nsgoCall<NsgoMobileScreenStatus>('screen.setSessionPrefs', req as Record<string, unknown>);
}

/** Sends WebView acknowledgement or final reply back to Go's mobileScreenCommentaryController. */
export async function ackMobileScreenLook(ack: NsgoMobileLookAck): Promise<{ ok: boolean }> {
  if (!isNsgoHost()) return { ok: false };
  return nsgoCall<{ ok: boolean }>('screen.lookAck', ack as unknown as Record<string, unknown>);
}

/** Consumes a RAM-only captured frame held while WebView was backgrounded in cloud mode. */
export async function consumePendingLookFrame(): Promise<NsgoPendingLookFrame> {
  if (!isNsgoHost()) return { pending: false };
  return nsgoCall<NsgoPendingLookFrame>('screen.consumePendingLook', {});
}

export function onVideoWatchUpdate(handler: (st: NsgoVideoWatchStatus) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<NsgoVideoWatchStatus>('videoWatch.update', (ev) => {
    if (ev && typeof ev === 'object') handler(ev);
  });
}

export function onVideoWatchThreshold(handler: (ev: NsgoVideoWatchThresholdEvent) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<NsgoVideoWatchThresholdEvent>('videoWatch.threshold', (ev) => {
    if (ev && typeof ev === 'object') handler(ev);
  });
}

export function onMobileLookFrame(handler: (frame: NsgoPendingLookFrame) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<NsgoPendingLookFrame>('screen.lookFrame', (ev) => {
    if (ev && typeof ev === 'object') handler(ev);
  });
}

export function onMobileLookResult(handler: (res: NsgoMobileLookLastResult) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<NsgoMobileLookLastResult>('screen.lookResult', (ev) => {
    if (ev && typeof ev === 'object') handler(ev);
  });
}

export function onMobileScreenSessionEnded(handler: (reason: string) => void): () => void {
  if (!isNsgoHost()) return () => {};
  return onNsgoEvent<{ reason?: string }>('screen.sessionEnded', (ev) => {
    handler(ev?.reason || '');
  });
}
