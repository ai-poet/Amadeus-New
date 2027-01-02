import { projectionSubject, quoteEnabled, subjectGeneration } from './quoteProjection';
import { bridgeGeneration } from './bridgeV2';
import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgoCore';
import type {
  NsgoMobileLookAck,
  NsgoMobileLookLastResult,
  NsgoMobileScreenStatus,
  NsgoOverlayPermissionResult,
  NsgoPendingLookFrame,
  NsgoPipStatus,
  NsgoSensitiveBlacklist,
  NsgoVideoWatchStatus,
  NsgoVideoWatchThresholdEvent,
  NsgoWidgetPinResult,
  NsgoWidgetRefreshResult,
  NsgoWidgetStatus,
} from './nsgoTypes';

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

interface TodayWidgetInput {
  quoteAllowed: boolean;
  hasDiary?: boolean;
  todoCount?: number;
}

// Never pass free-form diary lines, reminders or messages across the bridge.
export function buildTodayWidgetSummary(input: TodayWidgetInput) {
  const count = input.todoCount ?? 0;
  const todoCount = input.quoteAllowed && Number.isFinite(count)
    ? Math.max(0, Math.min(999, Math.trunc(count))) : 0;
  const dailySummary = input.quoteAllowed && input.hasDiary ? '今天有一篇本机日记。' : '';
  const preview = dailySummary || (todoCount ? `今日小本本还有 ${todoCount} 件待办。` : '使用当前状态或时段问候');
  return { dailySummary, todoCount, preview };
}

export async function syncWidgetTodaySummary(input: TodayWidgetInput, summaryDay: string) {
  const stateSubject = projectionSubject();
  const owner = subjectGeneration.value;
  const current = () => owner === subjectGeneration.value && stateSubject === projectionSubject();
  if (!stateSubject || !isNsgoHost()) return false;
  const { dailySummary, todoCount } = buildTodayWidgetSummary({
    ...input, quoteAllowed: input.quoteAllowed && quoteEnabled.value,
  });
  try {
    const ack = await nsgoCall<{ ok: boolean }>('stage.syncState', {
      stateSubject, summaryDay, dailySummary, todoCount,
    });
    if (!current() || !ack?.ok) return false;
    const res = await refreshAppWidget();
    return current() && !!res?.ok && !!res.updated;
  } catch {
    return false;
  }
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
  previousLooks?: string[];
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
  const generation = bridgeGeneration();
  const result = await nsgoCall<NsgoMobileLookLastResult>('screen.lookOnce', (req ?? {}) as Record<string, unknown>);
  if (generation !== bridgeGeneration()) throw Error('截屏请求已失效');
  return result;
}

// Invalidate pending WebView sends immediately, including when the host has
// not yet acknowledged release of MediaProjection.
let stopGeneration = 0;
export const mobileLookStopGeneration = () => stopGeneration;

/** Stops any active Android MediaProjection short session and destroys its foreground service. */
export async function stopMobileScreenSession(): Promise<NsgoMobileScreenStatus> {
  stopGeneration++;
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
  const generation = bridgeGeneration();
  const frame = await nsgoCall<NsgoPendingLookFrame>('screen.consumePendingLook', {});
  return generation === bridgeGeneration() ? frame : { pending: false };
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
