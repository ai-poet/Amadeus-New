import { http } from './http';
import { appProfile } from './native';
import { getStorage, setStorage } from './storage';

/**
 * 版本检查与更新编排。
 *
 * NSGo 混合壳直接内置前端产物，客户端更新通过原生安装包 / 商店完成。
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

/** 查原生版本。返回 null 表示已是最新或查询失败 */
export async function checkNativeVersion(): Promise<NativeVersion | null> {
  try {
    const latest = await http.get<NativeVersion | null>('/public/app-version/latest', {
      ignoreAuth: true,
      silent: true,
      params: { product: PRODUCT },
    });
    return latest ?? null;
  } catch {
    return null;
  }
}

export async function isNewerThanInstalled(latest: NativeVersion): Promise<boolean> {
  const { build } = await appProfile();
  const installed = Number(build) || 0;
  return installed <= 0 || latest.versionCode > installed;
}

export function wasNativeVersionNotified(versionCode: number): boolean {
  return getStorage(NOTIFIED_NATIVE_KEY) === String(versionCode);
}

export function markNativeVersionNotified(versionCode: number): void {
  setStorage(NOTIFIED_NATIVE_KEY, String(versionCode));
}

export async function runStartupUpdateCheck(deviceId?: string): Promise<{
  bundle: ApplyResult | null;
  nativeUpdate: NativeVersion | null;
}> {
  await notifyAppReady();
  const update = await checkWebBundle(deviceId);
  const bundle = update.updateAvailable ? await applyWebBundle(update) : null;

  const native = await checkNativeVersion();
  const nativeUpdate =
    native &&
    native.versionCode &&
    !wasNativeVersionNotified(native.versionCode) &&
    (await isNewerThanInstalled(native))
      ? native
      : null;

  return { bundle, nativeUpdate };
}
