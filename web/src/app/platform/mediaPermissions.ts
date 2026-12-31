import { browserMediaPermission, getMediaDevices, MEDIA_UNAVAILABLE } from './media';
import { MicrophoneSession } from './microphone';
import { nsgoCall } from './nsgo';
import type { PlatformCapabilities } from './platformCapabilities';

export type RequiredMedia = 'mic' | 'camera';
export type MediaGrant = 'granted' | 'denied' | 'unavailable' | 'unknown';
type MediaPlatform = Pick<PlatformCapabilities, 'inNsgo' | 'isMobile'>;

export function isRequiredMedia(key: string): key is RequiredMedia {
  return key === 'mic' || key === 'camera';
}

export function requiredMediaGranted(mic: MediaGrant, camera: MediaGrant): boolean {
  // A device without the hardware (desktop without a camera, VM, remote
  // desktop, disabled mic) can never reach "granted"; treat unavailable as
  // "cannot be granted here" so first-run onboarding never locks the user out.
  // denied/unknown still block until the user grants or opens settings.
  const satisfied = (state: MediaGrant) => state === 'granted' || state === 'unavailable';
  return satisfied(mic) && satisfied(camera);
}

function permissionName(key: RequiredMedia) {
  return key === 'mic' ? 'microphone' : 'camera';
}

async function nativeGrant(key: RequiredMedia, request: boolean): Promise<MediaGrant> {
  const result = await nsgoCall<{ status: string }>(
    request ? 'permission.request' : 'permission.status', { name: permissionName(key) },
  ).catch(() => null);
  // "not-gated" means no OS prompt (e.g. Linux), not a WebView grant.
  switch (result?.status) {
    case 'granted': case 'denied': case 'unavailable': return result.status;
    default: return 'unknown';
  }
}

export async function probeMediaGrant(
  key: RequiredMedia, caps: MediaPlatform, previous: MediaGrant = 'unknown',
): Promise<MediaGrant> {
  const native = caps.inNsgo ? await nativeGrant(key, false) : 'unknown';
  if (caps.isMobile || native === 'denied') return native;
  const devices = getMediaDevices();
  if (!devices) return 'unavailable';
  const status = await browserMediaPermission(permissionName(key));
  if (status === 'denied') return status;
  if (status === 'prompt') return previous === 'granted' ? 'unknown' : previous;
  // WebKit may support getUserMedia but not Permissions.query. Keep a
  // successful live request on this page, never persist a synthetic grant.
  const granted = status === 'granted' || native === 'granted' || previous === 'granted';
  if (!granted) return previous;
  if (devices.enumerateDevices && !globalThis.document?.hidden) {
    const list = await devices.enumerateDevices().catch(() => null);
    const kind = key === 'mic' ? 'audioinput' : 'videoinput';
    if (list && !list.some(device => device.kind === kind)) return 'unavailable';
  }
  return 'granted';
}

// A browser may leave an ignored prompt unresolved. Release the UI on
// timeout/leave, and close the stream even if the grant arrives afterwards.
async function requestCamera(devices: MediaDevices, signal: AbortSignal): Promise<MediaGrant> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let cancel!: () => void;
  const cancelled = new Promise<MediaGrant>((resolve, reject) => {
    cancel = () => resolve('unknown');
    signal.addEventListener('abort', cancel, { once: true });
    timer = setTimeout(() => reject(new Error('摄像头授权超时，请重试')), 30_000);
  });
  try {
    const grant = devices.getUserMedia({ video: true, audio: false }).then((stream): MediaGrant => {
      try {
        return stream.getVideoTracks().length ? 'granted' : 'unavailable';
      } finally {
        for (const track of stream.getTracks()) track.stop();
      }
    });
    return await Promise.race([grant, cancelled]);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener('abort', cancel);
  }
}

export async function requestMediaGrant(
  key: RequiredMedia, caps: MediaPlatform, signal: AbortSignal,
): Promise<MediaGrant> {
  if (signal.aborted) return 'unknown';
  if (caps.inNsgo) {
    const state = await nativeGrant(key, true);
    if (signal.aborted) return 'unknown';
    if (caps.isMobile || state === 'denied') return state;
  }
  const devices = getMediaDevices();
  if (!devices) throw new Error(MEDIA_UNAVAILABLE);
  try {
    if (key === 'camera') return await requestCamera(devices, signal);
    const session = new MicrophoneSession();
    const cancel = () => { void session.close(); };
    signal.addEventListener('abort', cancel, { once: true });
    try {
      await session.start(async () => {
        const stream = await session.openStream();
        if (!stream.getAudioTracks().length) throw new Error('未检测到麦克风');
      });
    } finally {
      signal.removeEventListener('abort', cancel);
      await session.close();
    }
    return signal.aborted ? 'unknown' : 'granted';
  } catch (error) {
    const cause = error instanceof Error ? error.cause ?? error : error;
    const name = (cause as { name?: string })?.name;
    if (name === 'NotAllowedError' || name === 'PermissionDeniedError') return 'denied';
    if (name === 'NotReadableError' || name === 'TrackStartError') return 'unknown';
    if (name === 'NotFoundError' || name === 'DevicesNotFoundError') {
      return 'unavailable';
    }
    throw error;
  }
}

export function openMediaSettings(key: RequiredMedia): Promise<boolean> {
  return nsgoCall<{ opened: boolean }>('permission.openSettings', { name: permissionName(key) })
    .then(result => result.opened, () => false);
}
