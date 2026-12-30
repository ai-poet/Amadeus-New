import {
  checkNativeUpdater,
  formatUpdateBytes,
  getNativeUpdateStatus,
  type NativeUpdateCheckResult,
  type NativeUpdateManaged,
  type NativeUpdateStatus,
} from './appUpdate';
import { http } from './http';
import { appProfile } from './native';
import { getPlatformCapabilities } from './platformCapabilities';
import { getStorage, setStorage } from './storage';

/**
 * 版本检查与更新编排。
 *
 * - NSGo 混合壳优先走原生 `updater`（校验签名清单 `nsgo-update.yaml`，覆盖
 *   macOS / Windows / Linux / Android direct 及 iOS App Store 检查）。
 * - 非 NSGo 或旧版无原生 updater 桥的壳保留旧云端 `/public/app-version/latest` 兼容回退。
 */

const PRODUCT = 'amadeus';
const BUNDLE_VERSION_KEY = 'ota.bundleVersion';
const NOTIFIED_NATIVE_KEY = 'ota.notifiedVersionCode';

export function storedBundleVersion(): string {
  return getStorage(BUNDLE_VERSION_KEY) ?? '';
}

export interface WebBundleUpdate {
  updateAvailable: boolean;
  bundleVersion?: string;
  minNativeVersion?: string | null;
  url?: string;
  sha256?: string;
  signature?: string;
  size?: number;
  mandatory?: boolean;
  releaseNotes?: string | null;
  publishedAt?: string | null;
}

export interface NativeVersion {
  id: string;
  versionCode: number;
  versionName: string;
  downloadUrl: string;
  fileSize: string;
  description: string;
  changelog: string;
  // NSGo 原生 updater 扩展字段（旧云端版本省略）
  source?: 'nsgo' | 'cloud';
  canInstall?: boolean;
  restart?: boolean;
  ready?: boolean;
  managed?: NativeUpdateManaged;
  store?: string;
  pageUrl?: string;
  sizeBytes?: number;
  installOnQuit?: boolean;
}

export type AppUpdateCheckKind =
  | 'available'
  | 'ready'
  | 'up-to-date'
  | 'store-managed'
  | 'development'
  | 'disabled'
  | 'unsupported'
  | 'error';

export interface AppUpdateCheckOutcome {
  kind: AppUpdateCheckKind;
  update?: NativeVersion;
  managed?: NativeUpdateManaged;
  store?: string;
  pageUrl?: string;
  message: string;
  status?: NativeUpdateStatus;
}

export interface ApplyResult {
  applied: boolean;
  immediate: boolean;
  version?: string;
  error?: string;
}

export async function currentBundleVersion(): Promise<string> {
  return getStorage(BUNDLE_VERSION_KEY) ?? '';
}

export async function notifyAppReady(): Promise<void> {}

export async function checkWebBundle(_deviceId?: string): Promise<WebBundleUpdate> {
  return { updateAvailable: false };
}

export async function applyWebBundle(_update: WebBundleUpdate): Promise<ApplyResult> {
  return { applied: false, immediate: false };
}

function parseBuildNumber(raw?: string): number {
  const n = Number.parseInt(String(raw ?? '').trim(), 10);
  return Number.isFinite(n) && n > 0 ? n : 0;
}

/** 将 NSGo updater.Find 结果映射为统一的 NativeVersion 对象。 */
export function nativeVersionFromNsgoCheck(res: NativeUpdateCheckResult): NativeVersion {
  const versionName = res.version || res.status?.available?.version || '';
  const buildNum = parseBuildNumber(res.build || res.status?.available?.build);
  const notes = (res.notes || res.status?.available?.notes || '').trim();
  const pageUrl = (res.page || res.status?.available?.page || '').trim();
  const sizeBytes = res.size && res.size > 0 ? res.size : 0;
  const ready = res.status?.phase === 'ready';

  return {
    id: `nsgo:${versionName || buildNum || 'restart'}`,
    versionCode: buildNum,
    versionName: versionName || (res.restart ? '新版本' : ''),
    downloadUrl: pageUrl,
    pageUrl,
    fileSize: formatUpdateBytes(sizeBytes),
    sizeBytes,
    description: notes || (res.restart ? '新版本已就绪，重启后生效。' : '包含功能改进与问题修复。'),
    changelog: notes,
    source: 'nsgo',
    canInstall: Boolean(res.canInstall || ready || res.restart),
    restart: Boolean(res.restart),
    ready,
    managed: res.managed,
    store: res.store,
  };
}

/** 若原生更新器已后台下载好新版本（phase === 'ready'），构造可直接安装的 NativeVersion。 */
export function nativeVersionFromStatus(st: NativeUpdateStatus | null | undefined): NativeVersion | null {
  if (!st || st.phase !== 'ready' || !st.available?.version) return null;
  const avail = st.available;
  const sizeBytes = st.total > 0 ? st.total : 0;
  const notes = (avail.notes ?? '').trim();
  const pageUrl = (avail.page ?? '').trim();
  return {
    id: `nsgo:${avail.version}`,
    versionCode: parseBuildNumber(avail.build),
    versionName: avail.version,
    downloadUrl: pageUrl,
    pageUrl,
    fileSize: formatUpdateBytes(sizeBytes),
    sizeBytes,
    description: notes || '新版本已在后台下载完成，可直接安装。',
    changelog: notes,
    source: 'nsgo',
    canInstall: true,
    ready: true,
    managed: st.managed,
    store: st.store,
  };
}

/** 旧版云端版本接口（仅作为非 NSGo 或老版本宿主兼容回退）。 */
async function checkLegacyCloudVersion(): Promise<NativeVersion | null> {
  try {
    const latest = await http.get<NativeVersion | null>('/public/app-version/latest', {
      ignoreAuth: true,
      silent: true,
      params: { product: PRODUCT },
    });
    if (!latest) return null;
    return { ...latest, source: 'cloud' };
  } catch {
    return null;
  }
}

/**
 * 统一跨端更新检查入口：
 * - NSGo 宿主优先调用原生 `appUpdate.check`；
 * - 旧宿主不支持 `appUpdate.check` 时自动回退到旧云端接口；
 * - 返回结构化状态（发现更新 / 已就绪 / 已最新 / 商店托管 / 开发构建 / 未开启 / 网页不支持 / 网络错误）。
 */
export async function checkForAppUpdate(opts?: {
  background?: boolean;
}): Promise<AppUpdateCheckOutcome> {
  const background = Boolean(opts?.background);
  const caps = getPlatformCapabilities();

  if (!caps.inNsgo) {
    return {
      kind: 'unsupported',
      message: '当前为网页版，刷新页面即可获取最新版本',
    };
  }

  try {
    if (background) {
      const status = await getNativeUpdateStatus();
      if (status) {
        const readyVer = nativeVersionFromStatus(status);
        if (readyVer) {
          return {
            kind: 'ready',
            update: readyVer,
            managed: status.managed,
            store: status.store,
            pageUrl: readyVer.pageUrl,
            status,
            message: `新版本 ${readyVer.versionName} 已下载完成`,
          };
        }
        if (status.managed === 'development') {
          return {
            kind: 'development',
            managed: 'development',
            status,
            message: '当前为开发构建，不执行自动更新检查',
          };
        }
        if (status.managed === 'store') {
          return {
            kind: 'store-managed',
            managed: 'store',
            store: status.store,
            status,
            message: status.store
              ? `此版本由 ${status.store} 托管更新，请前往对应商店检查`
              : '此版本由应用商店托管更新',
          };
        }
        if (status.managed === 'channel' || status.managed === 'unavailable' || !status.automaticChecks) {
          return {
            kind: 'disabled',
            managed: status.managed,
            status,
            message: '已关闭自动检查更新',
          };
        }
      }
    }

    const res = await checkNativeUpdater({ background });
    if (res === null) {
      // 旧版 Go 壳未实现 appUpdate.check，回退云端接口保持兼容
      const cloud = await checkLegacyCloudVersion();
      if (cloud && (await isNewerThanInstalled(cloud))) {
        return {
          kind: 'available',
          update: cloud,
          pageUrl: cloud.downloadUrl,
          message: `发现新版本 ${cloud.versionName}`,
        };
      }
      return {
        kind: 'up-to-date',
        message: '当前已是最新版本',
      };
    }

    if (res.found) {
      const update = nativeVersionFromNsgoCheck(res);
      const isReady = update.ready;
      return {
        kind: isReady ? 'ready' : 'available',
        update,
        managed: res.managed,
        store: res.store,
        pageUrl: update.pageUrl,
        status: res.status,
        message: isReady
          ? `新版本 ${update.versionName} 已下载完成，可立即安装`
          : `发现新版本 ${update.versionName}`,
      };
    }

    if (res.managed === 'development') {
      return {
        kind: 'development',
        managed: 'development',
        status: res.status,
        message: '当前为开发构建，不检查线上更新',
      };
    }

    if (res.managed === 'store' || res.shown) {
      const storeLabel = res.store || (caps.isIOS ? 'App Store' : '应用商店');
      return {
        kind: 'store-managed',
        managed: res.managed,
        store: storeLabel,
        pageUrl: res.page,
        status: res.status,
        message: res.shown
          ? `已由 ${storeLabel} 接管更新检查`
          : `此版本由 ${storeLabel} 托管更新，请前往 ${storeLabel} 更新`,
      };
    }

    if (res.managed === 'channel' || res.managed === 'unavailable') {
      return {
        kind: 'disabled',
        managed: res.managed,
        status: res.status,
        message: '当前发布渠道未启用应用内自动更新',
      };
    }

    const cur = res.current || res.status?.currentVersion || '';
    return {
      kind: 'up-to-date',
      managed: res.managed,
      status: res.status,
      message: cur ? `当前已是最新版本（v${cur}）` : '当前已是最新版本',
    };
  } catch (err) {
    const detail = err instanceof Error ? err.message : '网络异常';
    return {
      kind: 'error',
      message: `检查更新失败：${detail}`,
    };
  }
}

/** 查原生版本。返回 null 表示已是最新、不可更新或查询失败。 */
export async function checkNativeVersion(): Promise<NativeVersion | null> {
  const caps = getPlatformCapabilities();
  if (caps.inNsgo) {
    const outcome = await checkForAppUpdate({ background: false });
    if (outcome.kind === 'available' || outcome.kind === 'ready') {
      return outcome.update ?? null;
    }
    return null;
  }
  return checkLegacyCloudVersion();
}

export async function isNewerThanInstalled(latest: NativeVersion): Promise<boolean> {
  // NSGo 原生 updater 已由 Go 侧校验签名清单并比对 build_number / 版本号
  if (latest.source === 'nsgo') return true;
  const { build } = await appProfile();
  const installed = Number(build) || 0;
  return installed <= 0 || latest.versionCode > installed;
}

export function nativeUpdateNotificationKey(ver: Pick<NativeVersion, 'versionCode' | 'versionName'>): string {
  if (ver.versionCode && ver.versionCode > 0) return String(ver.versionCode);
  return ver.versionName || '';
}

export function wasNativeVersionNotified(versionKey: number | string): boolean {
  const key = String(versionKey ?? '').trim();
  if (!key) return false;
  return getStorage(NOTIFIED_NATIVE_KEY) === key;
}

export function markNativeVersionNotified(versionKey: number | string): void {
  const key = String(versionKey ?? '').trim();
  if (!key) return;
  setStorage(NOTIFIED_NATIVE_KEY, key);
}

export async function runStartupUpdateCheck(deviceId?: string): Promise<{
  bundle: ApplyResult | null;
  nativeUpdate: NativeVersion | null;
  outcome?: AppUpdateCheckOutcome;
}> {
  await notifyAppReady();
  const update = await checkWebBundle(deviceId);
  const bundle = update.updateAvailable ? await applyWebBundle(update) : null;

  const caps = getPlatformCapabilities();
  if (caps.inNsgo) {
    const outcome = await checkForAppUpdate({ background: true });
    const candidate = outcome.kind === 'available' || outcome.kind === 'ready' ? outcome.update ?? null : null;
    const key = candidate ? nativeUpdateNotificationKey(candidate) : '';
    const nativeUpdate =
      candidate && key && !wasNativeVersionNotified(key) && (await isNewerThanInstalled(candidate))
        ? candidate
        : null;
    return { bundle, nativeUpdate, outcome };
  }

  const native = await checkLegacyCloudVersion();
  const key = native ? nativeUpdateNotificationKey(native) : '';
  const nativeUpdate =
    native && key && !wasNativeVersionNotified(key) && (await isNewerThanInstalled(native))
      ? native
      : null;

  return { bundle, nativeUpdate };
}
