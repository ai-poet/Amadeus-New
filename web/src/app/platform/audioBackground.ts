import { microphoneInUse } from './microphone';
import { nsgoCall, onNsgoEvent } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';

/**
 * Android 后台音频保活的 JS 桥（仅在 android-host 嵌入壳下激活）。
 */

export interface AudioBackgroundStatus {
  epoch?: number;
  released?: boolean;
  running: boolean;
  capturing?: boolean;
  batteryOptimizationExempt: boolean;
  manufacturer: string;
}

export interface PcmFrameEvent {
  epoch?: number;
  /** base64 的小端 Int16 PCM */
  data: string;
  samples: number;
}

/** OEM 归一化档案：权限引导页按它出厂商定制文案 */
export interface OemProfile {
  vendor: string;
  hasAutostartPage: boolean;
  hasPopupPage: boolean;
}

interface AudioBackgroundPlugin {
  startBackground(): Promise<AudioBackgroundStatus>;
  activateCapture(sessionId?: string, epoch?: number): Promise<AudioBackgroundStatus>;
  deactivateCapture(sessionId?: string, epoch?: number): Promise<AudioBackgroundStatus>;
  stopBackground(sessionId?: string, epoch?: number): Promise<AudioBackgroundStatus>;
  getStatus(): Promise<AudioBackgroundStatus>;
  wasServiceKilled(): Promise<{ killed: boolean }>;
  isBatteryOptimizationExempt(): Promise<{ exempt: boolean }>;
  requestBatteryOptimizationExemption(): Promise<AudioBackgroundStatus>;
  openManufacturerBatterySettings(): Promise<void>;
  getOemProfile(): Promise<OemProfile>;
  openBackgroundPopupSettings(): Promise<void>;
  addListener(
    event: 'pcmFrame',
    fn: (e: PcmFrameEvent) => void,
  ): Promise<{ remove: () => Promise<void> }>;
  addListener(
    event: 'captureError',
    fn: (e: { message: string; epoch?: number }) => void,
  ): Promise<{ remove: () => Promise<void> }>;
}

function hasAndroidHost(): boolean {
  return getPlatformCapabilities().hasAndroidHost;
}

function idleStatus(): AudioBackgroundStatus {
  return { running: false, batteryOptimizationExempt: false, manufacturer: 'web' };
}

export const AudioBackground: AudioBackgroundPlugin = {
  startBackground: () =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.startBackground')
      : Promise.resolve(idleStatus()),
  activateCapture: (sessionId, epoch) =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.activateCapture', sessionId ? { sessionId, epoch } : {})
      : Promise.resolve(idleStatus()),
  deactivateCapture: (sessionId, epoch) =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.deactivateCapture', sessionId ? { sessionId, epoch } : {})
      : Promise.resolve(idleStatus()),
  stopBackground: (sessionId, epoch) =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.stopBackground', sessionId ? { sessionId, epoch } : {})
      : Promise.resolve(idleStatus()),
  getStatus: () =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.getStatus')
      : Promise.resolve(idleStatus()),
  wasServiceKilled: () =>
    hasAndroidHost()
      ? nsgoCall<{ killed: boolean }>('audioBg.wasServiceKilled')
      : Promise.resolve({ killed: false }),
  isBatteryOptimizationExempt: () =>
    hasAndroidHost()
      ? nsgoCall<{ exempt: boolean }>('audioBg.isBatteryOptimizationExempt')
      : Promise.resolve({ exempt: false }),
  requestBatteryOptimizationExemption: () =>
    hasAndroidHost()
      ? nsgoCall<AudioBackgroundStatus>('audioBg.requestBatteryOptimizationExemption')
      : Promise.resolve(idleStatus()),
  openManufacturerBatterySettings: async () => {
    if (hasAndroidHost()) {
      await nsgoCall('audioBg.openManufacturerBatterySettings');
    }
  },
  getOemProfile: () =>
    hasAndroidHost()
      ? nsgoCall<OemProfile>('audioBg.getOemProfile')
      : Promise.resolve({ vendor: 'web', hasAutostartPage: false, hasPopupPage: false }),
  openBackgroundPopupSettings: async () => {
    if (hasAndroidHost()) {
      await nsgoCall('audioBg.openBackgroundPopupSettings');
    }
  },
  addListener: ((event: 'pcmFrame' | 'captureError', fn: (e: never) => void) => {
    if (hasAndroidHost()) {
      const off = onNsgoEvent(
        event === 'pcmFrame' ? 'audioBg.pcmFrame' : 'audioBg.captureError',
        (data) => (fn as (e: unknown) => void)(data),
      );
      return Promise.resolve({ remove: async () => off() });
    }
    return Promise.resolve({ remove: async () => {} });
  }) as AudioBackgroundPlugin['addListener'],
};

export async function syncStandbyService(enabled: boolean): Promise<void> {
  try {
    if (enabled) {
      await AudioBackground.startBackground();
    } else {
      const { running, capturing } = await AudioBackground.getStatus();
      if (running && !capturing && !microphoneInUse()) await AudioBackground.stopBackground();
    }
  } catch (e) {
    console.warn('[audioBackground] 同步 standby 服务失败', e);
  }
}

export async function getOemProfile(): Promise<OemProfile> {
  try {
    return await AudioBackground.getOemProfile();
  } catch {
    return { vendor: 'other', hasAutostartPage: false, hasPopupPage: false };
  }
}

/** base64 的小端 Int16 → Float32，喂给 OpusEncoder */
export function decodePcmFrame(base64: string): Float32Array {
  const bin = atob(base64);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  const view = new DataView(bytes.buffer);
  const out = new Float32Array(bytes.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = view.getInt16(i * 2, true) / 0x8000;
  }
  return out;
}
