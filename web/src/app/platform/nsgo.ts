export * from './nsgoTypes';
export * from './nsgoCore';
export * from './nsgoMobileBridge';

import { isNsgoHost, nsgoCall, nsgoNative, nsgoSystemFetch } from './nsgoCore';
import type {
  NsgoDeviceStatus,
  NsgoForegroundStatus,
  NsgoPetHandRequest,
  NsgoPetHandResult,
  NsgoStageSyncPayload,
  ReminderRepeat,
  SystemCapabilitiesSnapshot,
  SystemReminder,
  SystemScreenCaptureResult,
  SystemScreenStatus,
} from './nsgoTypes';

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
  /** Android 悬浮窗样式：唯一 'phone'（经典红手机框） */
  style?: 'phone' | string;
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
  style?: 'phone';
  muted?: boolean;
  skin?: string;
  scale?: number;
  chatOpen?: boolean;
  text?: string;
  emotion?: string;
  durationMs?: number;
}



/**
 * True inside the desktop pet's expanded chat WebView (the #/pet-chat page):
 * a second, small NSGo WebView that only carries the pet.control bridge.
 */
export function isNsgoPetWindow(): boolean {
  return Boolean((nsgoNative()?.info as { petWindow?: boolean } | undefined)?.petWindow);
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
  if (!Array.isArray(res?.items)) throw new Error('未能核对系统提醒。');
  return res.items;
}

export async function createReminder(input: {
  client_request_id?: string;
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
  const result = await nsgoSystemFetch<{ ok: boolean }>(
    'DELETE',
    `/api/system/reminders/${encodeURIComponent(id)}`,
  );
  if (result?.ok !== true) throw new Error('未能确认系统提醒已删除。');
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

/** 仅由用户点击读取，返回本次宿主状态，无画面、无轮询。 */
export async function readScreenAwareContextOnce(): Promise<NsgoForegroundStatus | null> {
  if (!isNsgoHost()) return null;
  return (await nsgoCall<NsgoDeviceStatus>('device.status', { screenOnce: true }))?.screen ?? null;
}

