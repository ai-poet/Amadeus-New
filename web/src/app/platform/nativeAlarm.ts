import { projectionSubject } from './quoteProjection';
import type { Alarm } from '@/app/types/domain';
import { nsgoCall } from './nsgo';
import { getPlatformCapabilities } from './platformCapabilities';

function hasAndroidHost(): boolean {
  return getPlatformCapabilities().hasAndroidHost;
}

/**
 * 闹钟与全屏来电的 JS 桥（仅在 android-host 嵌入壳下激活）。
 */

export interface AlarmCapabilities {
  exactAlarm: boolean;
  fullScreenIntent: boolean;
}

interface NativeAlarmPlugin {
  sync(opts: { alarms: NativeAlarm[] }): Promise<AlarmCapabilities>;
  getCapabilities(): Promise<AlarmCapabilities>;
  openExactAlarmSettings(): Promise<void>;
  openFullScreenIntentSettings(): Promise<void>;
}

export interface NativeAlarm {
  id: string;
  hour: number;
  minute: number;
  /** "1,2,3"；空串表示仅一次 */
  repeatDays: string;
  message: string;
  enabled: boolean;
}

export const NativeAlarm: NativeAlarmPlugin = {
  sync: (opts) =>
    hasAndroidHost()
      ? nsgoCall<AlarmCapabilities>('alarm.sync', { alarms: opts.alarms, subject: projectionSubject() })
      : Promise.resolve({ exactAlarm: false, fullScreenIntent: false }),
  getCapabilities: () =>
    hasAndroidHost()
      ? nsgoCall<AlarmCapabilities>('alarm.capabilities')
      : Promise.resolve({ exactAlarm: false, fullScreenIntent: false }),
  openExactAlarmSettings: async () => {
    if (hasAndroidHost()) {
      await nsgoCall('alarm.openExactSettings');
    }
  },
  openFullScreenIntentSettings: async () => {
    if (hasAndroidHost()) {
      await nsgoCall('alarm.openFullScreenSettings');
    }
  },
};

/** 服务端模型 → 原生要的形态 */
export function toNativeAlarms(list: Alarm[]): NativeAlarm[] {
  return list.map((a) => ({
    id: String(a.id),
    hour: a.hour,
    minute: a.minute,
    repeatDays: a.repeatDays ?? '',
    message: a.message || '到点了。',
    enabled: a.enabled !== false,
  }));
}
