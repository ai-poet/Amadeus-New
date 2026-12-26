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

export function platformName(): 'android' | 'ios' | 'web' {
  const np = nsgoPlatform();
  if (np === 'android' || np === 'ios') return np;
  return 'web';
}

export function hostName(): 'nsgo' | 'web' {
  return isNsgoHost() ? 'nsgo' : 'web';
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
      version: host.info?.version || import.meta.env.VITE_APP_VERSION || '2.0.0',
      build: host.info?.build || '0',
    };
    return cachedApp;
  }
  cachedApp = { version: import.meta.env.VITE_APP_VERSION ?? 'dev', build: '0' };
  return cachedApp;
}

// ---------------------------------------------------------------- 网络

export type NetworkStatus = { connected: boolean; type: string };

export async function networkStatus(): Promise<NetworkStatus> {
  if (isNsgoHost()) {
    try {
      const s = await nsgoCall<NsgoDeviceStatus>('device.status');
      return { connected: s.connected !== false, type: s.network || 'unknown' };
    } catch {
      return { connected: true, type: 'unknown' };
    }
  }
  const connected = typeof navigator === 'undefined' ? true : navigator.onLine !== false;
  return { connected, type: connected ? 'unknown' : 'none' };
}

/** 监听网络变化。返回取消函数 */
export function onNetworkChange(handler: (s: NetworkStatus) => void): () => void {
  if (isNsgoHost()) {
    return onNsgoEvent<{ connected?: boolean; type?: string }>('network.change', (s) => {
      handler({ connected: s?.connected !== false, type: s?.type ?? 'unknown' });
    });
  }
  if (typeof window === 'undefined') return () => {};
  const onOnline = () => handler({ connected: true, type: 'unknown' });
  const onOffline = () => handler({ connected: false, type: 'none' });
  window.addEventListener('online', onOnline);
  window.addEventListener('offline', onOffline);
  return () => {
    window.removeEventListener('online', onOnline);
    window.removeEventListener('offline', onOffline);
  };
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
