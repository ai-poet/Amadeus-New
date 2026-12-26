import type { Alarm } from '@/app/types/domain';
import { alarmApi, buildAlarmPayload } from '@/app/api';
import type { ToolDefinition } from '../ToolRegistry';
import { clampInt } from './stage';

/**
 * 闹钟工具。与固件 self.alarm.* 同名同签名，参数逐字对齐
 * （hour / minute / message / repeat_days / agent_id），
 * 服务端与 LLM 感知不到对面是芯片还是手机。
 *
 * 数据落在 manager-api，这样手机与桌面终端看到的是同一份闹钟。
 */

export interface AlarmToolContext {
  deviceId: () => string;
  agentId: () => string;
  /** 落库成功后同步排一个本地通知，保证断网也能响 */
  scheduleLocal?: (alarm: Alarm) => Promise<void>;
  cancelLocal?: (alarmId: string) => Promise<void>;
}

function describe(a: Alarm): string {
  const time = `${String(a.hour).padStart(2, '0')}:${String(a.minute).padStart(2, '0')}`;
  const days = a.repeatDays
    ? a.repeatDays.split(',').map((d) => '一二三四五六日'[Number(d) - 1] ?? d).join('')
    : '仅一次';
  return `${a.id} ${time} ${days} ${a.enabled === false ? '（已关闭）' : ''}「${a.message}」`;
}

export function createAlarmTools(ctx: AlarmToolContext): ToolDefinition[] {
  const requireDevice = () => {
    const id = ctx.deviceId();
    if (!id) throw new Error('尚未绑定设备，无法操作闹钟');
    return id;
  };

  return [
    {
      name: 'self.alarm.list_alarms',
      description: '列出这台设备上的全部闹钟，返回 JSON 数组。',
      inputSchema: { type: 'object', properties: {} },
      handler: async () => {
        const list = await alarmApi.byDevice(requireDevice());
        if (!list.length) return '当前没有任何闹钟';
        return JSON.stringify(
          list.map((a) => ({
            id: a.id,
            hour: a.hour,
            minute: a.minute,
            repeat_days: a.repeatDays ?? '',
            message: a.message,
            enabled: a.enabled !== false,
          })),
        );
      },
    },

    {
      name: 'self.alarm.add_alarm',
      description:
        '新增一个闹钟。\n' +
        '重要：请用系统提示里的当前时间来推算目标时刻，hour/minute 是设备本地时区的 24 小时制。\n' +
        'repeat_days 用逗号分隔的星期（1=周一，7=周日），留空表示只响一次。\n' +
        '例：当前是 19:30，用户说「一分钟后提醒我」，则 hour=19、minute=31。',
      inputSchema: {
        type: 'object',
        properties: {
          hour: { type: 'integer', description: '小时 0-23' },
          minute: { type: 'integer', description: '分钟 0-59' },
          message: { type: 'string', description: '到点时要说的话' },
          repeat_days: { type: 'string', description: '重复星期，如 1,2,3；留空为仅一次' },
          agent_id: { type: 'string', description: '指定触发的角色，一般留空' },
        },
        required: ['hour', 'minute', 'message'],
      },
      handler: async (args) => {
        const message = String(args.message ?? '').trim();
        if (!message) return '闹钟内容不能为空';
        const payload = buildAlarmPayload({
          deviceId: requireDevice(),
          agentId: String(args.agent_id ?? '') || ctx.agentId(),
          hour: clampInt(args.hour, 0, 23, 8),
          minute: clampInt(args.minute, 0, 59, 0),
          message,
          repeatDays: normalizeDays(args.repeat_days),
          enabled: true,
        });
        const created = await alarmApi.create(payload);
        await ctx.scheduleLocal?.(created).catch(() => {});
        const t = `${String(payload.hour).padStart(2, '0')}:${String(payload.minute).padStart(2, '0')}`;
        return JSON.stringify({ success: true, alarm_id: created?.id ?? '', message: `闹钟已设置在 ${t}` });
      },
    },

    {
      name: 'self.alarm.update_alarm',
      description: '修改一个已有闹钟。只传要改的字段，alarm_id 必填。',
      inputSchema: {
        type: 'object',
        properties: {
          alarm_id: { type: 'string', description: '闹钟 ID' },
          hour: { type: 'integer', description: '小时 0-23' },
          minute: { type: 'integer', description: '分钟 0-59' },
          message: { type: 'string', description: '到点时要说的话' },
          repeat_days: { type: 'string', description: '重复星期' },
          enabled: { type: 'boolean', description: '是否启用' },
        },
        required: ['alarm_id'],
      },
      handler: async (args) => {
        const id = String(args.alarm_id ?? '');
        if (!id) return 'alarm_id 不能为空';
        const deviceId = requireDevice();
        const list = await alarmApi.byDevice(deviceId);
        const old = list.find((a) => String(a.id) === id);
        if (!old) return `找不到闹钟 ${id}`;

        const payload = buildAlarmPayload({
          deviceId,
          agentId: old.agentId ?? ctx.agentId(),
          hour: args.hour === undefined ? old.hour : clampInt(args.hour, 0, 23, old.hour),
          minute: args.minute === undefined ? old.minute : clampInt(args.minute, 0, 59, old.minute),
          message: args.message === undefined ? old.message : String(args.message),
          repeatDays: args.repeat_days === undefined ? (old.repeatDays ?? '') : normalizeDays(args.repeat_days),
          enabled: args.enabled === undefined ? old.enabled !== false : Boolean(args.enabled),
        });
        await alarmApi.update(id, payload);
        await ctx.cancelLocal?.(id).catch(() => {});
        if (payload.enabled) await ctx.scheduleLocal?.({ ...old, ...payload, id } as Alarm).catch(() => {});
        return JSON.stringify({ success: true, alarm_id: id });
      },
    },

    {
      name: 'self.alarm.delete_alarm',
      description: '删除一个闹钟。',
      inputSchema: {
        type: 'object',
        properties: { alarm_id: { type: 'string', description: '闹钟 ID' } },
        required: ['alarm_id'],
      },
      handler: async (args) => {
        const id = String(args.alarm_id ?? '');
        if (!id) return 'alarm_id 不能为空';
        await alarmApi.remove(id);
        await ctx.cancelLocal?.(id).catch(() => {});
        return JSON.stringify({ success: true, alarm_id: id });
      },
    },

    {
      name: 'self.alarm.clear_all_alarms',
      description: '清空这台设备上的全部闹钟。这是不可撤销的操作。',
      inputSchema: { type: 'object', properties: {} },
      confirm: true,
      handler: async () => {
        const list = await alarmApi.byDevice(requireDevice());
        if (!list.length) return '本来就没有闹钟';
        for (const a of list) {
          await alarmApi.remove(String(a.id));
          await ctx.cancelLocal?.(String(a.id)).catch(() => {});
        }
        return `已删除 ${list.length} 个闹钟：${list.map(describe).join('；')}`;
      },
    },
  ];
}

/** "1,2,3" / [1,2,3] / "周一" 都归一成服务端要的逗号串 */
function normalizeDays(v: unknown): string {
  if (v === undefined || v === null || v === '') return '';
  const raw = Array.isArray(v) ? v.join(',') : String(v);
  const days = raw
    .split(/[,，\s]+/)
    .map((d) => Number(d))
    .filter((d) => Number.isInteger(d) && d >= 1 && d <= 7);
  return [...new Set(days)].sort().join(',');
}
