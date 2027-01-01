import { randomId } from './uuid';
import { getStorageJson, setStorageJson } from './storage';
import { contactProfile, projectionSubject } from './quoteProjection';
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
  notifications?: boolean;
  localAppointments?: boolean;
  appointments?: Appointment[];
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

export type AlarmMethod = 'notification' | 'call';
export interface Occurrence {
  occurrenceId: string;
  invitationId: string;
  actionId: string;
}
export interface Appointment extends Occurrence {
  triggerAt: number;
  method: AlarmMethod;
  zone: string;
  state: string;
}

export function appointmentHint(caps: AlarmCapabilities | null, method: AlarmMethod) {
  if (!caps?.localAppointments) return '本机暂不支持锁屏预约。';
  if (caps.notifications === false) return '通知已关闭，无法在锁屏提醒。请先在系统设置中开启通知。';
  return [
    caps.exactAlarm ? '' : '没有精确闹钟权限，可能延迟，不能保证准点。',
    method === 'call' && !caps.fullScreenIntent ? '无法全屏来电，到点改发普通通知。' : '',
    '免扰或忙碌时跳过，超过五分钟不补响。点按回到聊天，麦克风保持关闭。',
  ].join('');
}

export function tomorrowAt(hour: number, minute: number, now = new Date()) {
  const at = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1, hour, minute);
  if (at.getHours() !== hour || at.getMinutes() !== minute) return null;
  return at;
}

export function newAppointment(at: Date, method: AlarmMethod): Appointment {
  return {
    triggerAt: at.getTime(), zone: Intl.DateTimeFormat().resolvedOptions().timeZone, method,
    occurrenceId: randomId(), invitationId: randomId(), actionId: randomId(), state: 'scheduled',
  };
}

// The OS gets opaque occurrence IDs only. The original conversation stays
// in this WebView and is discarded on cancellation or one-time consumption.
type ReturnTarget = { session: string; expires: number };
function updateTarget(item: Occurrence, target?: ReturnTarget) {
  const owner = contactProfile();
  if (!owner) return '';
  const key = 'appointment.sessions.' + owner;
  const targets = getStorageJson<Record<string, ReturnTarget>>(key, {});
  for (const [id, row] of Object.entries(targets)) {
    if (row.expires <= Date.now()) delete targets[id];
  }
  const session = targets[item.actionId]?.session ?? '';
  if (target) targets[item.actionId] = target;
  else delete targets[item.actionId];
  void setStorageJson(key, targets);
  return session;
}

export function takeAppointmentSession(item: Occurrence) {
  return updateTarget(item);
}

// Manager CRUD stays independent. Neither a manager refresh nor switching
// profiles can replay a one-shot. Retry a lost reply only with the same IDs.
export async function syncAppointment(op: 'book' | 'cancel' | 'connected', item: Occurrence, session = '') {
  const subject = projectionSubject();
  if (!subject || !hasAndroidHost()) throw new Error('请在本机登录后再操作');
  const caps = await NativeAlarm.getCapabilities();
  if (subject !== projectionSubject() || !caps.localAppointments) throw new Error('当前会话不支持本机预约');
  if (op === 'book' && caps.notifications === false) throw new Error('请先开启通知');
  if (op === 'book' && session && 'triggerAt' in item && typeof item.triggerAt === 'number') {
    updateTarget(item, { session, expires: item.triggerAt + 420_000 });
  }
  const result = await nsgoCall<AlarmCapabilities>('alarm.sync', { subject, appointment: { ...item, op } });
  if (subject !== projectionSubject() || !result.localAppointments) throw new Error('预约状态未知，请返回列表核对');
  if (op === 'cancel') updateTarget(item);
  return result.appointments ?? [];
}
