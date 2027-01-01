import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';
import type { NativeUpdateManaged, NativeVersion } from './updateTypes';

export type { NativeUpdateManaged };

export const releasePage = 'https://github.com/ai-poet/Amadeus-New/releases';
export const manualUpdate = `当前宿主无法核验更新，请前往 ${releasePage} 手动核验签名和 SHA-256。`;
export function validCandidate(id: unknown): id is string {
  return typeof id === 'string' && /^[0-9a-f]{64}$/.test(id);
}

export type NativeUpdatePhase = 'idle' | 'downloading' | 'installing' | 'ready' | 'downloaded' | 'handedOff' | 'verified' | 'cancelled' | 'unknown';

export interface NativeUpdateRelease {
  version: string;
  build?: string;
  channel?: string;
  published?: string;
  page?: string;
  notes?: string;
  language?: string;
  notesSize?: number;
}

export interface NativeUpdateOrigin {
  kind: 'unknown' | 'appimage' | 'binary' | 'package' | 'portable' | 'bundle' | string;
  manager?: string;
  package?: string;
  direct?: boolean;
  writable?: boolean;
}

export interface NativeUpdateStatus {
  candidateId?: string;
  supported: boolean;
  managed: NativeUpdateManaged;
  store?: string;
  channels: boolean;
  channel?: string;
  automaticChecks: boolean;
  automaticDownloads: boolean;
  phase: NativeUpdatePhase;
  loaded: number;
  total: number;
  percent: number;
  lastCheck?: string;
  currentVersion?: string;
  currentBuild?: string;
  available?: NativeUpdateRelease;
  releases?: NativeUpdateRelease[];
  origin?: NativeUpdateOrigin;
}

export interface NativeUpdateCheckResult {
  candidateId?: string;
  found: boolean;
  app?: string;
  current?: string;
  version?: string;
  build?: string;
  channel?: string;
  published?: string;
  page?: string;
  notes?: string;
  size?: number;
  canInstall: boolean;
  restart?: boolean;
  shown?: boolean;
  managed: NativeUpdateManaged;
  store?: string;
  releases?: NativeUpdateRelease[];
  status: NativeUpdateStatus;
}

export interface NativeUpdateInstallResult {
  state?: NativeUpdatePhase;
  ok: boolean;
  mode: 'install' | 'onQuit' | 'restart' | 'page' | 'permission' | 'noop';
  opened?: boolean;
  page?: string;
  needsPermission?: boolean;
  message?: string;
  status: NativeUpdateStatus;
}

export interface NativeUpdateAutoPatch {
  automaticChecks?: boolean;
  automaticDownloads?: boolean;
}

export interface DownloadProgress {
  percent: number;
  bytes: number;
  total: number;
}

export type UpdateStage = 'permission' | 'downloading' | 'installing' | 'onQuit' | 'restart' | 'page';

/** 将字节数格式化为可读安装包大小（<=0 返回空串）。 */
export function formatUpdateBytes(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return '';
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${Math.round(bytes)} B`;
}

/** 判断桥错误是否属于“旧宿主尚未实现该 op”。 */
export function isBridgeUnsupportedError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false;
  const e = err as { code?: string; message?: string };
  if (e.code?.toLowerCase() === 'unsupported') return true;
  const msg = (e.message ?? '').toLowerCase();
  return msg === 'unsupported' || msg.includes('unsupported op:') || msg.includes('bridge unavailable');
}

/** 读取当前 NSGo 原生更新器状态（不触发网络请求）。旧宿主或非 NSGo 返回 null。 */
export async function getNativeUpdateStatus(): Promise<NativeUpdateStatus | null> {
  if (!isNsgoHost()) return null;
  try {
    return await nsgoCall<NativeUpdateStatus>('appUpdate.status');
  } catch (err) {
    if (isBridgeUnsupportedError(err)) return null;
    throw err;
  }
}

/** 调用 NSGo 原生 updater.Find 检查新版本。旧宿主/非 NSGo 返回 null；真实网络错误原样抛出。 */
export async function checkNativeUpdater(opts?: {
  background?: boolean;
}): Promise<NativeUpdateCheckResult | null> {
  if (!isNsgoHost()) return null;
  try {
    return await nsgoCall<NativeUpdateCheckResult>('appUpdate.check', {
      background: Boolean(opts?.background),
    });
  } catch (err) {
    if (isBridgeUnsupportedError(err)) return null;
    throw err;
  }
}

/** 调用 NSGo 原生 updater 下载并安装（或退出时安装 / 打开更新页 / 重启）。 */
export async function installNativeUpdate(
  opts: { onQuit?: boolean; candidateId: string },
  onProgress?: (progress: DownloadProgress) => void,
): Promise<NativeUpdateInstallResult> {
  if (!validCandidate(opts.candidateId)) throw new Error(manualUpdate);
  const off = onProgress
    ? onNsgoEvent<DownloadProgress>('appUpdate.progress', (p) => onProgress(p))
    : () => {};
  try {
    return await nsgoCall<NativeUpdateInstallResult>('appUpdate.install', {
      onQuit: Boolean(opts?.onQuit),
      candidateId: opts.candidateId,
    });
  } finally {
    off();
  }
}

/** 更新自动检查/后台自动下载偏好。 */
export async function setNativeAutoUpdate(
  patch: NativeUpdateAutoPatch,
): Promise<NativeUpdateStatus | null> {
  if (!isNsgoHost()) return null;
  try {
    return await nsgoCall<NativeUpdateStatus>('appUpdate.setAuto', { ...patch });
  } catch (err) {
    if (isBridgeUnsupportedError(err)) return null;
    throw err;
  }
}

/** 切换更新通道（"" 为默认稳定通道，如 "beta" 为测试通道）。 */
export async function setNativeUpdateChannel(
  channel: string,
): Promise<NativeUpdateStatus | null> {
  if (!isNsgoHost()) return null;
  try {
    return await nsgoCall<NativeUpdateStatus>('appUpdate.setChannel', { channel });
  } catch (err) {
    if (isBridgeUnsupportedError(err)) return null;
    throw err;
  }
}

/** 订阅原生更新器状态变更（含自动检查命中与后台下载完成）。 */
export function onNativeUpdateStatus(cb: (status: NativeUpdateStatus) => void): () => void {
  return onNsgoEvent<NativeUpdateStatus>('appUpdate.status', cb);
}

/** 订阅原生更新包下载进度事件。 */
export function onNativeUpdateProgress(cb: (progress: DownloadProgress) => void): () => void {
  return onNsgoEvent<DownloadProgress>('appUpdate.progress', cb);
}

/**
 * 完整更新流程。
 * 返回 false 表示停在了授权引导（Android 用户去系统设置了，回来后需再点一次更新）。
 */
export async function downloadAndInstall(
  ver: NativeVersion,
  onProgress: (stage: UpdateStage, progress?: DownloadProgress) => void,
  opts?: { onQuit?: boolean },
): Promise<boolean> {
  const caps = getPlatformCapabilities();

  if (!caps.inNsgo) throw new Error('网页版无需安装客户端更新');
  if (ver.source !== 'nsgo' || !validCandidate(ver.candidateId) || !(caps.isDesktop || caps.isAndroid)) {
    throw new Error(manualUpdate);
  }
  if (ver.canInstall && !ver.ready && !ver.restart) {
    onProgress('downloading', { percent: 0, bytes: 0, total: ver.sizeBytes ?? 0 });
  }
  const res = await installNativeUpdate(
    { onQuit: caps.isDesktop && Boolean(opts?.onQuit ?? ver.installOnQuit), candidateId: ver.candidateId },
    (p) => onProgress('downloading', p),
  );
  if (caps.isAndroid && (res.mode === 'permission' || res.needsPermission)) {
    onProgress('permission');
    return false;
  }
  if (!res.ok) throw new Error('更新未交接，请重新检查更新');
  if (res.mode === 'onQuit' || res.mode === 'restart' || res.mode === 'page') onProgress(res.mode);
  else onProgress('installing');
  return true;
}
