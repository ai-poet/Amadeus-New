export const MEDIA_UNAVAILABLE = '当前页面无法使用麦克风或摄像头，请用 HTTPS 或 localhost 打开，或更换浏览器。';

export function getMediaDevices(): MediaDevices | undefined {
  if (globalThis.isSecureContext === false) return undefined;
  const devices = globalThis.navigator?.mediaDevices;
  return typeof devices?.getUserMedia === 'function' ? devices : undefined;
}

export function mediaInputsAvailable(): boolean {
  return !!getMediaDevices();
}

export function mediaEntryDisabled(connected: boolean): boolean {
  return !connected || !mediaInputsAvailable();
}

/** HTTP 上 permissions.query 可能直接返回 denied，并不代表用户拒绝过。 */
export async function microphonePermission(): Promise<'granted' | 'denied' | 'unknown'> {
  if (!getMediaDevices()) return 'unknown';
  try {
    const permission = await navigator.permissions?.query?.({ name: 'microphone' as PermissionName });
    if (permission?.state === 'granted' || permission?.state === 'denied') return permission.state;
  } catch {
    // 部分浏览器不支持查询 microphone，仍允许点击授权。
  }
  return 'unknown';
}

export async function openMicrophone(audio: MediaTrackConstraints | true = true): Promise<MediaStream> {
  const devices = getMediaDevices();
  if (!devices) throw new Error(MEDIA_UNAVAILABLE);
  try {
    return await devices.getUserMedia({ audio });
  } catch (cause) {
    const name = (cause as { name?: string } | null)?.name;
    if (name === 'NotAllowedError' || name === 'PermissionDeniedError') {
      throw new Error('麦克风权限被拒绝，请在浏览器或系统设置中允许使用麦克风。', { cause });
    }
    throw new Error('麦克风启动失败，请检查设备是否连接或被占用后重试。', { cause });
  }
}
