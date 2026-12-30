import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';
import type { NativeVersion } from './ota';

/**
 * 客户端自动更新的 JS 桥。
 *
 * - NSGo 宿主优先走原生 `github.com/nsgo-dev/nsgo/updater` 链路：
 *   macOS / Windows / Linux / Android(direct) 由 Go 侧校验签名清单 `nsgo-update.yaml`
 *   与安装包 SHA-256，流式下载并调用系统安装/重启；iOS 走 App Store 链接。
 * - 旧版宿主或非 NSGo 兼容场景仍保留旧版 APK/下载页回退路径。
 */

export type NativeUpdateManaged =
  | 'unavailable'
  | 'self'
  | 'page'
  | 'development'
  | 'channel'
  | 'store';

export type NativeUpdatePhase = 'idle' | 'downloading' | 'installing' | 'ready';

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
  if (e.code === 'unsupported') return true;
  const msg = (e.message ?? '').toLowerCase();
  return msg.includes('unsupported op:') || msg.includes('bridge unavailable');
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

/** 调用 NSGo 原生 updater.Find 检查新版本。旧宿主/非 NSGo 返回 null 以便回退旧接口；真实网络错误原样抛出。 */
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
  opts?: { onQuit?: boolean; version?: string },
  onProgress?: (progress: DownloadProgress) => void,
): Promise<NativeUpdateInstallResult> {
  const off = onProgress
    ? onNsgoEvent<DownloadProgress>('appUpdate.progress', (p) => onProgress(p))
    : () => {};
  try {
    return await nsgoCall<NativeUpdateInstallResult>('appUpdate.install', {
      onQuit: Boolean(opts?.onQuit),
      version: opts?.version ?? '',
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
 * 从 downloadUrl 反解 MD5（旧版云端 APK 兼容：URL 文件名段为 `<32-hex>.apk` 时提取校验和）。
 */
export function md5FromUrl(url: string): string {
  const m = /\/([0-9a-f]{32})\.apk(?:\?|$)/i.exec(url);
  return m?.[1]?.toLowerCase() ?? '';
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

  // 1. NSGo 原生更新器路径（桌面 macOS/Windows/Linux、Android direct、iOS App Store 链接）
  if (ver.source === 'nsgo' && caps.inNsgo) {
    if (ver.canInstall && !ver.ready && !ver.restart) {
      onProgress('downloading', { percent: 0, bytes: 0, total: ver.sizeBytes ?? 0 });
    }
    const res = await installNativeUpdate(
      { onQuit: Boolean(opts?.onQuit ?? ver.installOnQuit), version: ver.versionName },
      (p) => onProgress('downloading', p),
    );
    if (res.mode === 'permission' || res.needsPermission) {
      onProgress('permission');
      return false;
    }
    if (res.mode === 'onQuit') {
      onProgress('onQuit');
      return true;
    }
    if (res.mode === 'restart') {
      onProgress('restart');
      return true;
    }
    if (res.mode === 'page') {
      onProgress('page');
      return true;
    }
    onProgress('installing');
    return res.ok;
  }

  // 2. iOS 兼容路径（App Store 跳转）
  if (caps.isIOS) {
    const url = ver.pageUrl || ver.downloadUrl || '';
    if (/^(itms-apps:|https:\/\/apps\.apple\.com)/i.test(url)) {
      if (caps.inNsgo) await nsgoCall('openUrl', { url });
      else window.open(url, '_blank', 'noopener,noreferrer');
      onProgress('page');
      return true;
    }
    throw new Error('iOS 版本请前往 App Store 搜索 Amadeus 更新');
  }

  // 3. 旧版云端接口兼容回退（仅当旧 Go 壳没有原生 updater 或老版云端下发下载链接时）
  if (caps.inNsgo) {
    if (caps.isDesktop) {
      const url = ver.pageUrl || ver.downloadUrl || '';
      if (/^https?:\/\//i.test(url)) {
        await nsgoCall('openUrl', { url });
        onProgress('page');
        return true;
      }
      throw new Error('请前往发布页下载最新桌面安装包');
    }
    // Android 旧版云端 APK 回退：Go 侧流式下载 + MD5 校验 + mobile.InstallPackage
    const { allowed } = await nsgoCall<{ allowed: boolean }>('appUpdate.canInstall');
    if (!allowed) {
      onProgress('permission');
      await nsgoCall('appUpdate.openInstallSettings');
      return false;
    }
    const md5 = md5FromUrl(ver.downloadUrl);
    const off = onNsgoEvent<DownloadProgress>('appUpdate.progress', (e) => onProgress('downloading', e));
    try {
      onProgress('downloading', { percent: 0, bytes: 0, total: 0 });
      await nsgoCall('appUpdate.downloadAndInstall', { url: ver.downloadUrl, md5 });
    } finally {
      off();
    }
    onProgress('installing');
    return true;
  }

  throw new Error('网页版会自动保持最新，无需手动安装客户端更新');
}
