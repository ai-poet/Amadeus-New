import {
  checkNativeUpdater,
  formatUpdateBytes, manualUpdate, releasePage, validCandidate,
  getNativeUpdateStatus,
  type NativeUpdateCheckResult,
  type NativeUpdateManaged,
  type NativeUpdateStatus,
} from './appUpdate';
import { getPlatformCapabilities } from './platformCapabilities';
import { getStorage, setStorage } from './storage';
import type { ApplyResult, NativeVersion, WebBundleUpdate } from './updateTypes';

export type { ApplyResult, NativeVersion, WebBundleUpdate };

const BUNDLE_VERSION_KEY = 'ota.bundleVersion';
const NOTIFIED_NATIVE_KEY = 'ota.notifiedVersionCode';

export function storedBundleVersion(): string {
  return getStorage(BUNDLE_VERSION_KEY) ?? '';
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
  const pageUrl = releasePage;
  const sizeBytes = res.size && res.size > 0 ? res.size : 0;
  const ready = res.status?.phase === 'ready' || res.status?.phase === 'downloaded';

  return {
    candidateId: res.candidateId,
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
    canInstall: validCandidate(res.candidateId) && Boolean(res.canInstall || ready || res.restart),
    restart: Boolean(res.restart),
    ready,
    managed: res.managed,
    store: res.store,
  };
}

/** 若原生更新器已后台下载好新版本（phase === 'ready'），构造可直接安装的 NativeVersion。 */
export function nativeVersionFromStatus(st: NativeUpdateStatus | null | undefined): NativeVersion | null {
  if (!st || !validCandidate(st.candidateId) || !['ready', 'downloaded'].includes(st.phase) || !st.available?.version) return null;
  const avail = st.available;
  const sizeBytes = st.total > 0 ? st.total : 0;
  const notes = (avail.notes ?? '').trim();
  const pageUrl = releasePage;
  return {
    candidateId: st.candidateId,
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
    if (!res || (res.found && (!validCandidate(res.candidateId) || !(caps.isDesktop || caps.isAndroid)))) {
      return { kind: 'unsupported', pageUrl: releasePage, message: manualUpdate };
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
  } catch {
    return { kind: 'error', message: `检查失败，请联网重试或前往 ${releasePage} 手动核验签名和 SHA-256。`, pageUrl: releasePage };
  }
}

export async function isNewerThanInstalled(latest: NativeVersion): Promise<boolean> {
  return latest.source === 'nsgo' && validCandidate(latest.candidateId);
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

  return { bundle, nativeUpdate: null };
}
