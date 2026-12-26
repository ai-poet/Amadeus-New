import { isDesktopHost, isIOS } from './native';
import { isNsgoHost, nsgoCall, onNsgoEvent } from './nsgo';
import type { NativeVersion } from './ota';

/**
 * 客户端更新的 JS 桥。
 *
 * 下载与 MD5 校验在 NSGo 原生侧流式完成（避免大包走 base64 桥），
 * JS 只负责编排：查权限 → 引导授权 → 下载（转发进度）→ 调起安装器或商店链接。
 */

export interface DownloadProgress {
  percent: number;
  bytes: number;
  total: number;
}

/**
 * 从 downloadUrl 反解 MD5（URL 文件名段为 `<32-hex>.apk` 时提取校验和）。
 */
export function md5FromUrl(url: string): string {
  const m = /\/([0-9a-f]{32})\.apk(?:\?|$)/i.exec(url);
  return m?.[1]?.toLowerCase() ?? '';
}

export type UpdateStage = 'permission' | 'downloading' | 'installing';

/**
 * 完整更新流程。返回 false 表示停在了授权引导（用户去系统设置了，
 * 回来后需要重新点一次更新）。
 */
export async function downloadAndInstall(
  ver: NativeVersion,
  onProgress: (stage: UpdateStage, progress?: DownloadProgress) => void,
): Promise<boolean> {
  if (isIOS()) {
    const url = ver.downloadUrl || '';
    if (/^itms-apps:|apps\.apple\.com/.test(url)) {
      if (isNsgoHost()) await nsgoCall('openUrl', { url });
      else window.open(url, '_blank', 'noopener,noreferrer');
      return true;
    }
    throw new Error('iOS 版本请前往 App Store 更新');
  }

  if (isNsgoHost()) {
    if (isDesktopHost()) {
      const url = ver.downloadUrl || '';
      if (/^https?:\/\//i.test(url)) {
        await nsgoCall('openUrl', { url });
        return true;
      }
      throw new Error('请前往发布页下载最新桌面安装包');
    }
    // Android NSGo 壳：通过 Go 侧流式下载 + MD5 校验 + mobile.InstallPackage 安装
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

  throw new Error('网页版无法安装客户端更新，请在客户端内操作');
}
