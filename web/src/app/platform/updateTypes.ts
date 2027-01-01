/**
 * Shared update/OTA payload types extracted to avoid circular imports between
 * platform/appUpdate.ts and platform/ota.ts.
 */

export type NativeUpdateManaged =
  | 'unavailable'
  | 'self'
  | 'page'
  | 'development'
  | 'channel'
  | 'store';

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
  candidateId?: string;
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

export interface ApplyResult {
  applied: boolean;
  immediate: boolean;
  version?: string;
  error?: string;
}
