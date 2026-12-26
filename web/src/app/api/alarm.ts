import type { Alarm, Paged } from '@/app/types/domain';
import { http } from '@/app/platform/http';

/**
 * 「交给她发挥」的哨兵内容。
 *
 * 后端 DTO 对 message 是 @IsNotEmpty()，发空串直接 400；但产品承诺是
 * 「留空则由她临场生成一句」。触发时 message 会被拼进 LLM prompt
 * （xiaozhi-server buildAlarmPrompt），所以哨兵写成给她的指令即可。
 */
export const ALARM_IMPROV_MESSAGE = '（未指定提醒内容，请根据当前时间和你对用户的了解，自然地说一句提醒）';

/** 字段与固件 self.alarm.add_alarm 的参数完全对齐 */
export interface AlarmPayload {
  deviceId: string;
  agentId?: string;
  hour: number;
  minute: number;
  /** "1,2,3"=周一到周三；空串=每天 */
  repeatDays?: string;
  message: string;
  enabled?: boolean;
}

/**
 * 拼一份后端一定收得下的闹钟 payload。
 *
 * 三个调用点（编辑页保存、列表页开关、MCP 工具）曾各拼各的，
 * 字段少一个就静默 400。归拢到这里：夹住小时/分钟、空 message 换哨兵、
 * agentId 空串归 undefined。
 */
export function buildAlarmPayload(input: {
  deviceId: string;
  agentId?: string | null;
  hour: number;
  minute: number;
  message?: string | null;
  repeatDays?: string | null;
  enabled?: boolean;
}): AlarmPayload {
  const clamp = (v: number, max: number) => Math.min(max, Math.max(0, Math.trunc(v) || 0));
  return {
    deviceId: input.deviceId,
    agentId: input.agentId || undefined,
    hour: clamp(input.hour, 23),
    minute: clamp(input.minute, 59),
    message: (input.message ?? '').trim() || ALARM_IMPROV_MESSAGE,
    repeatDays: input.repeatDays ?? '',
    enabled: input.enabled !== false,
  };
}

export const alarmApi = {
  list: (page = 1, limit = 50) =>
    http.get<Paged<Alarm>>('/alarm/list', { params: { page, limit }, silent: true }),
  byDevice: (deviceId: string) => http.get<Alarm[]>(`/alarm/device/${deviceId}`, { silent: true }),
  create: (payload: AlarmPayload) => http.post<Alarm>('/alarm', payload),
  update: (id: string, payload: AlarmPayload) => http.put<void>(`/alarm/${id}`, payload),
  remove: (id: string) => http.delete<void>(`/alarm/${id}`),
  sync: (deviceId: string) => http.post<void>(`/alarm/sync/${deviceId}`, {}, { silent: true }),
};
