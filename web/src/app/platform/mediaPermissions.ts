import { WebMediaLease } from './mediaLease';
import { browserMediaPermission, getMediaDevices, MEDIA_UNAVAILABLE } from './media';
import { MicrophoneSession, microphoneInUse } from './microphone';
import { nsgoCall } from './nsgo';
import type { PlatformCapabilities } from './platformCapabilities';

export type RequiredMedia = 'mic' | 'camera';
export type MediaGrant = 'granted' | 'denied' | 'unavailable' | 'unknown';
type MediaPlatform = Pick<PlatformCapabilities, 'inNsgo' | 'isMobile'> & { hasAndroidHost?: boolean };

export const mediaReasonText = {
  granted: '已允许访问。',
  'user-denied': '已拒绝访问。请重新申请，或在设置中允许访问。',
  'no-hardware': '没有检测到这项设备，已自动跳过。连接设备后可重新检查。',
  'api-unavailable': '这里无法访问设备，请换用支持语音和视频的浏览器。',
  'insecure-context': MEDIA_UNAVAILABLE,
  'native-unsupported': '系统未能确认权限，请重试或到系统设置中检查。',
  'query-unavailable': '浏览器无法确认权限，请点击申请授权。',
  'enumerate-failed': '读取设备列表失败，请检查连接后重试。',
  'enumerate-restricted': '浏览器没有显示设备列表，请允许访问后重试。',
  prompt: '还没获得允许，请点击申请授权。',
  busy: '设备可能正被占用，请先结束录音或通话再重试。',
  timeout: '等待超时，请重试。',
  aborted: '操作已取消，可以重新申请。',
  'request-failed': '无法启动设备，请检查连接和访问设置后重试。',
} as const;

export type MediaProbeReason = keyof typeof mediaReasonText;
export interface MediaEvidence {
  key: RequiredMedia;
  state: MediaGrant;
  reason: MediaProbeReason;
  revision: number;
  probeId: string;
}
export interface MediaCheck {
  revision: number;
  probeId: string;
  signal?: AbortSignal;
  timeoutMs?: number;
}

let sequence = 0;
export function newMediaCheck(revision = 0, signal?: AbortSignal): MediaCheck {
  return { revision, probeId: String(++sequence), signal };
}

function evidence(key: RequiredMedia, reason: MediaProbeReason, { revision, probeId }: MediaCheck): MediaEvidence {
  const state = reason === 'granted' ? 'granted' : reason === 'no-hardware' ? 'unavailable'
    : reason === 'user-denied' ? 'denied' : 'unknown';
  return { key, state, reason, revision, probeId };
}

export function isRequiredMedia(key: string): key is RequiredMedia {
  return key === 'mic' || key === 'camera';
}

export function requiredMediaGranted(mic: MediaGrant, camera: MediaGrant): boolean {
  const satisfied = (state: MediaGrant) => state === 'granted' || state === 'unavailable';
  return satisfied(mic) && satisfied(camera);
}

function permissionName(key: RequiredMedia) {
  return key === 'mic' ? 'microphone' : 'camera';
}

// A missing kind is evidence only after a grant and a successful, non-empty
// enumeration. Empty or malformed lists may simply be redacted by the browser.
export function classifyMediaDevices(
  key: RequiredMedia, granted: boolean, list: readonly Pick<MediaDeviceInfo, 'kind'>[] | null,
): MediaProbeReason {
  if (!granted) return 'prompt';
  if (!Array.isArray(list)) return 'enumerate-failed';
  const kind = key === 'mic' ? 'audioinput' : 'videoinput';
  if (list.some(device => device?.kind === kind)) return 'granted';
  if (!list.length || !Array.from(list).every(device => ['audioinput', 'videoinput', 'audiooutput'].includes(device?.kind))) {
    return 'enumerate-restricted';
  }
  return 'no-hardware';
}

// No browser operation may outlive its UI deadline and then launch another
// prompt. A late getUserMedia stream is still owned by the cleanup below.
export async function withPermissionTimeout<T>(
  signal: AbortSignal | undefined, ms: number, run: (signal: AbortSignal) => Promise<T>,
): Promise<T> {
  if (signal?.aborted) throw new DOMException('操作已取消', 'AbortError');
  const controller = new AbortController();
  const abort = () => controller.abort(new DOMException('操作已取消', 'AbortError'));
  signal?.addEventListener('abort', abort, { once: true });
  const timer = setTimeout(() => controller.abort(new DOMException('授权超时，请重试', 'TimeoutError')), ms);
  const cancelled = new Promise<never>((_, reject) => {
    controller.signal.addEventListener('abort', () => reject(controller.signal.reason), { once: true });
  });
  try {
    return await Promise.race([run(controller.signal), cancelled]);
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener('abort', abort);
  }
}

function failureReason(error: unknown): MediaProbeReason {
  const cause = error instanceof Error ? error.cause ?? error : error;
  switch ((cause as { name?: string } | null)?.name) {
    case 'TimeoutError': return 'timeout';
    case 'AbortError': return 'aborted';
    case 'NotAllowedError': case 'PermissionDeniedError': return 'user-denied';
    case 'NotReadableError': case 'TrackStartError': return 'busy';
    case 'NotFoundError': case 'DevicesNotFoundError': return 'no-hardware';
    default: return 'request-failed';
  }
}

async function nativeGrant(key: RequiredMedia, caps: MediaPlatform, request: boolean): Promise<MediaProbeReason | 'browser'> {
  try {
    const result = await nsgoCall<{ status: string; reason?: string }>(
      request ? 'permission.request' : 'permission.status', { name: permissionName(key) },
    );
    switch (result?.status) {
      case 'granted': return caps.isMobile ? 'granted' : 'browser';
      case 'denied': case 'blocked': return 'user-denied';
      case 'not-gated': return caps.isMobile ? 'native-unsupported' : 'browser';
      case 'not-asked': case 'prompt': return 'prompt';
      case 'unavailable':
        // Android PermissionProbe checks FEATURE_MICROPHONE / FEATURE_CAMERA_ANY.
        // Other hosts may mean only that the permission API is unsupported.
        if (result.reason === 'no-hardware' || (caps.hasAndroidHost && !result.reason)) return 'no-hardware';
        return 'native-unsupported';
      default: return 'native-unsupported';
    }
  } catch (error) {
    return failureReason(error) === 'timeout' ? 'timeout' : 'native-unsupported';
  }
}

function missingApi(): MediaProbeReason {
  return globalThis.isSecureContext === false ? 'insecure-context' : 'api-unavailable';
}

export async function probeMediaEvidence(
  key: RequiredMedia, caps: MediaPlatform, check: MediaCheck = newMediaCheck(),
): Promise<MediaEvidence> {
  const reason = await withPermissionTimeout<MediaProbeReason>(check.signal, check.timeoutMs ?? 5000, async signal => {
    if (caps.inNsgo) {
      const native = await nativeGrant(key, caps, false);
      if (native !== 'browser') return native;
    }
    if (signal.aborted) return 'aborted';
    const devices = getMediaDevices();
    if (!devices) return missingApi();
    const status = await browserMediaPermission(permissionName(key));
    if (signal.aborted) return 'aborted';
    if (status === 'denied') return 'user-denied';
    if (status !== 'granted') return status === 'prompt' ? 'prompt' : 'query-unavailable';
    if (globalThis.document?.hidden) return 'enumerate-restricted';
    try {
      return classifyMediaDevices(key, true, await devices.enumerateDevices());
    } catch {
      return 'enumerate-failed';
    }
  }).catch((error): MediaProbeReason => {
    if (check.signal?.aborted) return 'aborted';
    return failureReason(error) === 'timeout' ? 'timeout' : 'api-unavailable';
  });
  return evidence(key, reason, check);
}

export async function probeMediaGrant(
  key: RequiredMedia, caps: MediaPlatform, _previous: MediaGrant = 'unknown',
): Promise<MediaGrant> {
  // A previous result cannot certify a new probe after revocation or hotplug.
  return (await probeMediaEvidence(key, caps)).state;
}

async function requestBrowser(key: RequiredMedia, devices: MediaDevices, signal: AbortSignal): Promise<MediaProbeReason> {
  if (key === 'camera') {
    const lease = new WebMediaLease('camera', () => { void lease.close(); });
    const close = () => { void lease.close(); };
    signal.addEventListener('abort', close, { once: true });
    try {
      const stream = await lease.open(() => devices.getUserMedia({ video: true, audio: false }));
      return stream.getVideoTracks().length ? 'granted' : 'request-failed';
    } finally {
      signal.removeEventListener('abort', close);
      await lease.close();
    }
  }
  const session = new MicrophoneSession();
  const cancel = () => { void session.close(); };
  signal.addEventListener('abort', cancel, { once: true });
  try {
    await session.start(async () => {
      const stream = await session.openStream();
      if (!stream.getAudioTracks().length) throw new Error('未检测到麦克风');
    });
    return 'granted';
  } finally {
    signal.removeEventListener('abort', cancel);
    await session.close();
  }
}

// Keep the original three-argument API and its actionable errors for callers
// outside onboarding. The page requests the full normalized evidence.
export function requestMediaGrant(key: RequiredMedia, caps: MediaPlatform, signal: AbortSignal): Promise<MediaGrant>;
export function requestMediaGrant(
  key: RequiredMedia, caps: MediaPlatform, signal: AbortSignal, check: MediaCheck,
): Promise<MediaEvidence>;
export async function requestMediaGrant(
  key: RequiredMedia, caps: MediaPlatform, signal: AbortSignal, check?: MediaCheck,
): Promise<MediaGrant | MediaEvidence> {
  const reason = await withPermissionTimeout<MediaProbeReason>(signal, check?.timeoutMs ?? 30_000, async active => {
    if (caps.inNsgo) {
      const native = await nativeGrant(key, caps, true);
      if (native !== 'browser') return native;
    }
    if (active.aborted) return 'aborted';
    let devices: MediaDevices | undefined;
    try {
      devices = getMediaDevices();
    } catch {
      return 'api-unavailable';
    }
    if (!devices) {
      if (!check) throw new Error(MEDIA_UNAVAILABLE);
      return missingApi();
    }
    return requestBrowser(key, devices, active);
  }).catch((error): MediaProbeReason => {
    const result = failureReason(error);
    if (!check && (result === 'timeout' || result === 'request-failed')) throw error;
    if (result === 'request-failed' && key === 'mic' && microphoneInUse()) return 'busy';
    return result;
  });
  const result = evidence(key, reason, check ?? newMediaCheck());
  return check ? result : result.state;
}

export async function openMediaSettings(key: RequiredMedia, signal?: AbortSignal): Promise<boolean> {
  try {
    return await withPermissionTimeout(signal, 5000, async () => {
      const result = await nsgoCall<{ opened: boolean }>('permission.openSettings', { name: permissionName(key) });
      return result?.opened === true;
    });
  } catch {
    return false;
  }
}
