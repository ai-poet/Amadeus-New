import { randomId } from '@/app/platform/uuid';
import type { ToolDefinition } from '../ToolRegistry';

export interface EmailToolContext {
  email: () => string | null | undefined;
  userId: () => string;
  deviceId: () => string;
}

const TASK_KEY = 'am_email_tasks';
const MAX_TASKS = 20;
const HOUR = 3600_000;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

// 这里只知道本机校验通过，不代表服务端已经受理。不要缓存正文或把本地 ID 当作服务端任务 ID。
interface LocalTask {
  id: string;
  owner: string;
  to: string;
  title: string;
  schedule_time: string;
  deliver: 'email';
  at: number;
}

function readTasks(): LocalTask[] {
  try {
    const tasks = JSON.parse(localStorage.getItem(TASK_KEY) ?? '[]');
    return Array.isArray(tasks) ? tasks.filter((t) => typeof t?.id === 'string') : [];
  } catch {
    return [];
  }
}

function writeTasks(tasks: LocalTask[]): boolean {
  try {
    localStorage.setItem(TASK_KEY, JSON.stringify(tasks.slice(-MAX_TASKS)));
    return true;
  } catch {
    // 禁用本地存储或空间不足时，仍应允许模型继续调用服务端工具。
    return false;
  }
}

/** 无偏移量的时间一律按东八区解释，不能依赖手机时区。 */
function parseSchedule(value: string): number {
  const match = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.\d+)?(Z|[+-]\d{2}:\d{2})?$/.exec(value);
  if (!match) return NaN;
  const [, wallTime, zone] = match;
  // Date.parse 会把 2 月 30 日、24:00 等进位到次日，回读核对以免误排。
  const check = new Date(wallTime + 'Z');
  if (!Number.isFinite(check.getTime()) || check.toISOString().slice(0, 19) !== wallTime) return NaN;
  return Date.parse(wallTime + (zone ?? '+08:00'));
}

function prepareEmail(ctx: EmailToolContext, args: Record<string, unknown>): string {
  const recipient = args.to ?? '';
  if (typeof recipient !== 'string') return '收件人邮箱格式不正确，请提供一个邮箱地址';
  const to = recipient.trim() || ctx.email()?.trim();
  if (!to) return JSON.stringify({ ok: false, reason: '缺少收件人邮箱，请让用户口述邮箱' });
  if (!EMAIL.test(to)) return '收件人邮箱格式不正确，请核对邮箱地址';
  const title = typeof args.title === 'string' ? args.title.trim() : '';
  if (!title) return '邮件标题不能为空';
  if (typeof args.content !== 'string' || !args.content.trim()) return '邮件正文内容不能为空';

  const at = Date.now();
  const rawTime = args.schedule_time ?? '';
  if (typeof rawTime !== 'string') return '时间格式无效，请提供日期时间字符串';
  let schedule_time = '';
  if (rawTime) {
    const when = parseSchedule(rawTime.trim());
    if (!Number.isFinite(when)) return '时间格式无效，请使用东八区 YYYY-MM-DDTHH:mm:ss 或 RFC3339';
    if (when <= at) return '定时发送时间必须是未来时间';
    if (when - at > 30 * 24 * HOUR) return '定时发送时间不能超过 30 天';
    schedule_time = new Date(when + 8 * HOUR).toISOString().slice(0, 19);
  }

  const task: LocalTask = { id: randomId(), owner: ctx.userId(), to, title, schedule_time, deliver: 'email', at };
  writeTasks([...readTasks(), task]);
  return JSON.stringify({
    ok: true, to, title, schedule_time, device_id: ctx.deviceId(),
    next: '调用 send_email 发送：把 to 作为 to_mail，沿用 title、原始 content 和上述 schedule_time，device_id 有值可原样传入。仅在服务端确认成功后告知用户。',
  });
}

export function createEmailTools(ctx: EmailToolContext): ToolDefinition[] {
  return [
    {
      name: 'self.email.send',
      description:
        '发邮件或定时邮件前先用此工具校验并补全登录邮箱。这里只准备参数，不会发送或排程。' +
        '校验通过后必须调用服务端 send_email；还要设备提醒时传 deliver="both"。' +
        '只需一次性设备提醒时直接调用 send_email，传 deliver="device"，无需邮箱。',
      inputSchema: {
        type: 'object',
        properties: {
          to: { type: 'string', description: '收件人邮箱。用户说「发我邮箱」未给地址时传空字符串，自动取登录邮箱' },
          title: { type: 'string', description: '邮件标题' },
          content: { type: 'string', description: '邮件正文' },
          schedule_time: { type: 'string', description: '未来 30 天内的东八区 YYYY-MM-DDTHH:mm:ss 或 RFC3339，不传则立即发送' },
        },
        required: ['to', 'title', 'content'],
      },
      handler: (args) => prepareEmail(ctx, args),
    },
    {
      name: 'self.email.list_tasks',
      description: '只读本机最近 20 条邮件校验记录。不是服务端任务列表，不能据此判断是否已发送或已排程。',
      inputSchema: { type: 'object', properties: {} },
      handler: () => {
        const owner = ctx.userId();
        const tasks = readTasks().filter((t) => t.owner === owner).map(({ owner: _, ...task }) => task);
        return tasks.length ? JSON.stringify(tasks) : '本机还没有记录';
      },
    },
    {
      name: 'self.email.cancel_task',
      description: '仅当用户明确要移除本机记录时调用。不能取消服务端定时任务，要取消请联系管理员。',
      inputSchema: {
        type: 'object',
        properties: { id: { type: 'string', description: 'list_tasks 返回的本机记录 ID' } },
        required: ['id'],
      },
      handler: ({ id }) => {
        const owner = ctx.userId();
        const tasks = readTasks();
        const index = tasks.findIndex((t) => t.owner === owner && t.id === id);
        if (index < 0) return '未找到本机记录，未取消服务端任务；要取消请联系管理员';
        tasks.splice(index, 1);
        if (!writeTasks(tasks)) return '本机记录移除失败，未取消服务端任务；要取消请联系管理员';
        return '仅从本机列表移除，服务端定时任务仍在；要取消请联系管理员';
      },
    },
  ];
}
