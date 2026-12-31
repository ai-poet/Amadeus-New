import {
  isNsgoDesktop,
  isNsgoHost,
  isNsgoMobile,
  nsgoCall,
  nsgoNative,
  nsgoPlatform,
  onNsgoEvent,
  type NsgoDeviceStatus,
} from './nsgo';

/**
 * 设备、应用与网络的基础信息。
 *
 * 将「NSGo 原生宿主与普通浏览器」的差异收敛到一处。
 * Web 环境下返回安全默认值，不抛异常。
 */

export interface DeviceProfile {
  platform: 'android' | 'ios' | 'web';
  isNative: boolean;
  model: string;
  osVersion: string;
  manufacturer: string;
  /** 设备唯一标识 */
  identifier: string;
}

export interface AppProfile {
  version: string;
  build: string;
}

const WEB_PROFILE: DeviceProfile = {
  platform: 'web',
  isNative: false,
  model: 'browser',
  osVersion: '',
  manufacturer: '',
  identifier: '',
};

let cachedDevice: DeviceProfile | null = null;
let cachedApp: AppProfile | null = null;

/** 非 Capacitor 宿主，始终返回 false；NSGo 能力请按 isNsgoHost / isMobileHost 判定。 */
export function isNativePlatform(): boolean {
  return false;
}

/** 是否运行在手机端 NSGo 壳内（iOS / Android） */
export function isMobileHost(): boolean {
  return isNsgoMobile();
}

/** 是否运行在桌面端 NSGo 壳内（macOS / Windows / Linux） */
export function isDesktopHost(): boolean {
  return isNsgoDesktop();
}

export function isAndroid(): boolean {
  return nsgoPlatform() === 'android';
}

export function isIOS(): boolean {
  return nsgoPlatform() === 'ios';
}

/** 设备信息。结果缓存 —— 这些值在进程生命周期内不会变 */
export async function deviceProfile(): Promise<DeviceProfile> {
  if (cachedDevice) return cachedDevice;
  const host = nsgoNative();
  if (host) {
    const dev = await nsgoCall<NsgoDeviceStatus>('device.status').catch(() => null);
    const plat: 'android' | 'ios' | 'web' =
      host.platform === 'android' || host.platform === 'ios' ? host.platform : 'web';
    cachedDevice = {
      platform: plat,
      isNative: false,
      model: dev?.model || `nsgo:${host.platform}`,
      osVersion: dev?.osVersion || host.info?.os || '',
      manufacturer: 'nsgo',
      identifier: host.info?.deviceId ?? '',
    };
    return cachedDevice;
  }
  cachedDevice = WEB_PROFILE;
  return cachedDevice;
}

/** 应用版本信息 */
export async function appProfile(): Promise<AppProfile> {
  if (cachedApp) return cachedApp;
  const host = nsgoNative();
  if (host) {
    cachedApp = {
      version: host.info?.version || import.meta.env.VITE_APP_VERSION || '2.0.0-alpha-3',
      build: host.info?.build || '0',
    };
    return cachedApp;
  }
  cachedApp = { version: import.meta.env.VITE_APP_VERSION ?? 'dev', build: '0' };
  return cachedApp;
}

// ---------------------------------------------------------------- 前后台

/** 应用进入前台/后台监听 */
export function onAppStateChange(handler: (active: boolean) => void): () => void {
  if (isNsgoHost()) {
    return onNsgoEvent<{ active?: boolean }>('app.stateChange', (ev) => {
      handler(Boolean(ev?.active));
    });
  }
  if (typeof document === 'undefined') return () => {};
  const onVis = () => handler(document.visibilityState !== 'hidden');
  document.addEventListener('visibilitychange', onVis);
  return () => document.removeEventListener('visibilitychange', onVis);
}

/** 仅测试用：清掉缓存，让下次调用重新取 */
export function resetNativeCache(): void {
  cachedDevice = null;
  cachedApp = null;
}
