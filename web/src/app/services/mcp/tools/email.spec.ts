import { readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeAll, beforeEach, expect, it, vi } from 'vitest';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';
import { registerAllTools } from '../registerTools';
import { toolRegistry } from '../ToolRegistry';

// 工具注册只需要 MOTION_ACTIONS，不在 Node 中加载浏览器渲染器。
vi.mock('@/app/stage', () => import('@/app/stage/types'));

const mail = { to: 'friend@example.test', title: '备忘', content: '记得带伞' };
const mac = '02:00:00:00:00:01';
const key = 'am_email_tasks';

beforeAll(() => { registerAllTools(); toolRegistry.setConfirmResolver(async () => true); });

beforeEach(() => {
  setActivePinia(createPinia());
  const auth = useAmAuthStore();
  auth.userId = 'user-1';
  auth.user = { id: auth.userId, username: 'test', email: 'me@example.test' };
  const device = useAmDeviceStore();
  device.devices = [{ id: 'device-1', macAddress: mac, ownerId: auth.userId }];
  device.activeDeviceId = 'device-1';
  vi.useFakeTimers();
  vi.setSystemTime(new Date('2026-12-20T00:00:00Z'));
  const store = new Map<string, string>();
  vi.stubGlobal('localStorage', {
    getItem: (k: string) => store.get(k) ?? null,
    setItem: (k: string, value: string) => store.set(k, value),
  });
  vi.stubGlobal('fetch', vi.fn());
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function call(tool: string, args: Record<string, unknown> = {}) {
  const result = await toolRegistry.call('self.email.' + tool, args);
  expect(result.isError).toBe(false);
  return result.content[0].text;
}

it('全部公开注册工具在 TOOL_GROUPS 中有归属，邮件工具均已上报', () => {
  const source = readFileSync(new URL('../../../views/tools/ToolsView.vue', import.meta.url), 'utf8');
  const groups = source.split('export const TOOL_GROUPS')[1].split('];')[0];
  const names = toolRegistry.list().map((tool) => tool.name);
  expect(names.filter((name) => name.startsWith('self.email.')).sort()).toEqual([
    'self.email.cancel_task', 'self.email.list_tasks', 'self.email.send',
  ]);
  for (const name of names) expect(groups).toContain(`'${name}':`);
});

it.each([
  [{ to: 'invalid' }, '邮箱格式'],
  [{ to: 'ab @example.test' }, '邮箱格式'],
  [{ to: [] }, '邮箱格式'],
  [{ title: '   ' }, '标题不能为空'],
  [{ content: '\n' }, '内容不能为空'],
  [{ schedule_time: '2026-12-20T07:59:59' }, '未来时间'],
  [{ schedule_time: '2026-12-20T08:00:00' }, '未来时间'],
  [{ schedule_time: '2027-01-19T08:00:01' }, '30 天'],
  [{ schedule_time: '2026-12-32T10:00:00' }, '时间格式'],
  [{ schedule_time: '2026-12-20T24:00:00' }, '时间格式'],
  [{ schedule_time: '明天' }, '时间格式'],
  [{ schedule_time: [] }, '时间格式'],
] as const)('无效参数 %o 返回可读错误，不抛异常也不写缓存', async (args, message) => {
  expect(await call('send', { ...mail, ...args })).toContain(message);
  expect(localStorage.getItem(key)).toBeNull();
});

it('发我邮箱时补登录邮箱和当前设备，缺邮箱则请用户口述，不覆盖显式地址', async () => {
  const { title, content } = mail;
  const prepared = JSON.parse(await call('send', { title, content }));
  expect(prepared).toMatchObject({
    ok: true, to: 'me@example.test', title, device_id: mac, schedule_time: '',
  });
  expect(prepared.next).toContain('调用 send_email');
  expect(prepared.next).toContain('to_mail');
  useAmAuthStore().user = null;
  expect(JSON.parse(await call('send', { ...mail, to: '' }))).toEqual({
    ok: false, reason: '缺少收件人邮箱，请让用户口述邮箱',
  });
  expect(JSON.parse(await call('send', mail)).to).toBe(mail.to);
  expect(fetch).not.toHaveBeenCalled();
});

it.each([
  ['2026-12-21T08:00:00', '2026-12-21T08:00:00'],
  ['2026-12-21T00:00:00Z', '2026-12-21T08:00:00'],
  ['2026-12-20T19:00:00-05:00', '2026-12-21T08:00:00'],
  ['2027-01-19T08:00:00', '2027-01-19T08:00:00'],
])('未来时间 %s 规范到东八区；缓存不含正文、不发请求', async (input, expected) => {
  expect(await call('list_tasks')).toBe('本机还没有记录');
  const text = await call('send', { ...mail, schedule_time: input });
  expect(text).not.toContain('\n');
  expect(JSON.parse(text)).toMatchObject({ ok: true, schedule_time: expected, device_id: mac });
  const cached = localStorage.getItem(key)!;
  expect(cached).not.toContain(mail.content);
  expect(JSON.parse(cached)).toHaveLength(1);
  expect(JSON.parse(await call('list_tasks'))).toEqual([{
    id: expect.any(String), at: Date.now(), title: mail.title, to: mail.to, deliver: 'email', schedule_time: expected,
  }]);
  expect(fetch).not.toHaveBeenCalled();
});

it('只保留最近 20 条，切换账号不可读写原记录，移除不等于取消定时任务', async () => {
  for (let i = 0; i < 21; i++) await call('send', { ...mail, title: String(i) });
  const tasks = JSON.parse(await call('list_tasks'));
  expect(tasks).toHaveLength(20);
  expect(tasks[0].title).toBe('1');
  const id = tasks[0].id;
  useAmAuthStore().userId = 'user-2';
  expect(await call('list_tasks')).toBe('本机还没有记录');
  expect(await call('cancel_task', { id })).toContain('未找到本机记录');
  useAmAuthStore().userId = 'user-1';
  expect(await call('cancel_task', { id })).toBe('仅从本机列表移除，服务端定时任务仍在；要取消请联系管理员');
  expect(JSON.parse(await call('list_tasks'))).toEqual(tasks.slice(1));
  expect(fetch).not.toHaveBeenCalled();
});

it('本机存储损坏或禁用不阻断校验', async () => {
  localStorage.setItem(key, 'invalid-json');
  expect(await call('list_tasks')).toBe('本机还没有记录');
  vi.stubGlobal('localStorage', undefined);
  expect(JSON.parse(await call('send', mail)).ok).toBe(true);
});
