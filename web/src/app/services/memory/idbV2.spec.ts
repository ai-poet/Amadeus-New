import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { IDBFactory, IDBObjectStore } from 'fake-indexeddb';
import cases from '../../../../../contracts/memory.v2.cases.json';
import { type MemoryInputs, type Op, validRecord } from '@/app/platform/memoryClient';
import { IDBMemoryClient } from './idbV2';
import { allowContext, bindMemoryPolicy } from './modelContext';
import { ToolRegistry } from '../mcp/ToolRegistry';
import { createMemoryTools } from '../mcp/tools/memory';

const options = { profileAlias: 'profile_0123456789', actor: 'model', session: 'a',
  authorized: () => true, plaintextShadow: true };
let client: IDBMemoryClient;
beforeEach(() => {
  vi.stubGlobal('indexedDB', new IDBFactory());
  client = new IDBMemoryClient(options);
});
afterEach(() => {
  client.close();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  vi.useRealTimers();
});
const path = 'memories/topics/a.md';
const mutation = (i: number, ifRevision: number, content = 'line') => ({
  path, ifRevision, content, requestId: 'request_' + String(i).padStart(10, '0'),
});
function normalized(v: unknown) {
  return JSON.parse(JSON.stringify(v, (key, value) =>
    ['modifiedAtMs', 'restoreUntilMs'].includes(key) ? 1 : key === 'deleteId' ? 'delete_123456789' : value));
}
it('与 Go 共用七工具结构与运行夹具', async () => {
  for (const c of cases.valid) {
    expect(validRecord(c)).toBe(true);
    const op = c.tool.slice(7) as Op;
    const args = JSON.parse(JSON.stringify(c.input));
    if (c.result.ok && (op === 'rename' || op === 'delete')) client.approve(op, args);
    const result = await client.call(op, args);
    expect(normalized(result)).toEqual(c.result);
  }
  for (const c of cases.invalidInput) {
    expect(validRecord(c)).toBe(false);
    expect(await client.call(c.tool.slice(7) as Op, c.input as MemoryInputs[Op])).toEqual(c.result);
  }
  for (const c of cases.invalidResult) expect(validRecord(c)).toBe(false);
});

it('跨连接 CAS、重放、不同参数拒绝、跨身份隔离、watch 只发提交元数据', async () => {
  const other = new IDBMemoryClient(options);
  const watch = vi.fn();
  client.watch(watch);
  const write = mutation(0, 0);
  await client.call('write', write);
  expect(watch).toHaveBeenCalledWith({ revision: 1, paths: [path] });
  const a = mutation(1, 1, 'a');
  const b = mutation(2, 1, 'b');
  const results = await Promise.all([client.call('append', a), other.call('append', b)]);
  expect(results.filter(r => r.ok)).toHaveLength(1);
  expect(results).toContainEqual(expect.objectContaining({ code: 'CONFLICT', currentRevision: 2 }));
  const first = results[0].ok ? a : b;
  expect(await client.call('append', first)).toMatchObject({ ok: true, revision: 2 });
  expect(await client.call('append', { ...first, content: 'x' })).toMatchObject({ code: 'IDEMPOTENCY_MISMATCH' });
  const separate = new IDBMemoryClient({ ...options, profileAlias: 'profile_9876543210' });
  expect(await separate.call('read', { path })).toMatchObject({ code: 'NOT_FOUND' });
  other.close();
  separate.close();
});

it('put 请求成功后主动中止，不发变更，不留下对象、修订或回执', async () => {
  const changes = vi.fn();
  client.watch(changes);
  const original = IDBObjectStore.prototype.put;
  const spy = vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function(this: IDBObjectStore, value, key) {
    const req = original.call(this, value, key);
    req.addEventListener('success', () => this.transaction.abort());
    return req;
  });
  const a = mutation(1, 0);
  expect(await client.call('write', a)).toMatchObject({ code: 'IO_ERROR' });
  expect(changes).not.toHaveBeenCalled();
  spy.mockRestore();
  expect(await client.call('read', { path })).toMatchObject({ code: 'NOT_FOUND' });
  expect(await client.call('write', a)).toMatchObject({ revision: 1, ok: true });
});

it('游标绑定参数、快照和期限，字面匹配且不执行正则', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  await client.call('write', mutation(1, 0, '.[*]\n.[*]'));
  const args = { query: '.[*]', limit: 1 };
  const page = await client.call('search', args);
  if (!page.ok) throw new Error(page.code);
  expect(page.items[0].line).toBe(1);
  const more = { ...args, cursor: page.cursor };
  expect(await client.call('search', more)).toMatchObject({ items: [{ line: 2 }] });
  expect(await client.call('search', { ...more, limit: 2 })).toMatchObject({ code: 'CURSOR_STALE' });
  vi.setSystemTime(Date.now() + 300001);
  expect(await client.call('search', more)).toMatchObject({ code: 'CURSOR_STALE' });
  const fresh = await client.call('search', args);
  if (!fresh.ok) throw new Error(fresh.code);
  await client.call('append', mutation(2, 1));
  expect(await client.call('search', { ...args, cursor: fresh.cursor })).toMatchObject({ code: 'CURSOR_STALE' });
});

it('无密钥、不支持 IDB 和授权失败均不报告成功', async () => {
  const locked = new IDBMemoryClient({ ...options, plaintextShadow: false });
  expect(await locked.call('list', {})).toMatchObject({ code: 'LOCKED' });
  const denied = new IDBMemoryClient({ ...options, authorized: () => false });
  expect(await denied.call('list', {})).toMatchObject({ code: 'FORBIDDEN' });
  vi.stubGlobal('indexedDB', undefined);
  const onState = vi.fn();
  const unavailable = new IDBMemoryClient({ ...options, onState });
  expect(await unavailable.call('list', {})).toMatchObject({ code: 'NOT_READY' });
  expect(onState).toHaveBeenCalledWith('volatile');
});

it('旧名字通过先读后追加、唯一匹配和覆盖确认，不能删除核心档案', async () => {
  const registry = new ToolRegistry();
  bindMemoryPolicy(() => 'session');
  allowContext('archive', true);
  registry.registerAll(createMemoryTools(client));
  const path = 'memories/notes.md';
  await client.call('write', { ...mutation(0, 0, '- 周三上课'), path });
  const add = await registry.call('self.memory.add', { target: 'notes', content: '周三聚餐' });
  expect(add.isError).toBe(false);
  const remove = async (old_text: string) => JSON.parse((await registry.call('self.memory.remove', { target: 'notes', old_text })).content[0].text);
  expect(await remove('周三')).toMatchObject({ code: 'DUPLICATE' });
  expect(await remove('明天')).toMatchObject({ code: 'NOT_FOUND' });
  expect(await remove('聚餐')).toMatchObject({ code: 'NEED_CONFIRMATION' });
  expect(await client.call('read', { path })).toMatchObject({ content: '- 周三上课\n- 周三聚餐' });
});

it('本地确认展示唯一匹配差异，重试原请求，等待确认期间发生并发修改则拒绝覆盖', async () => {
  const confirm = vi.fn(async () => true);
  const ui = new IDBMemoryClient({ ...options, confirm });
  const r = new ToolRegistry();
  bindMemoryPolicy(() => 'local');
  allowContext('archive', true);
  r.registerAll(createMemoryTools(ui));
  const path = 'memories/notes.md';
  await ui.call('write', { ...mutation(1, 0, '- 保留\n- 移除'), path });
  const result = await r.call('self.memory.remove', { target: 'notes', old_text: '移除' });
  expect(result.isError).toBe(false);
  expect(confirm).toHaveBeenCalledWith(expect.objectContaining({ before: '- 保留\n- 移除', after: '- 保留' }));
  confirm.mockImplementationOnce(async () => {
    await client.call('append', { ...mutation(2, 2, '并发'), path });
    return true;
  });
  const replace = await r.call('self.memory.replace', { target: 'notes', old_text: '保留', content: '改后' });
  expect(JSON.parse(replace.content[0].text)).toMatchObject({ code: 'CONFLICT' });
  expect(await ui.call('read', { path })).toMatchObject({ content: '- 保留\n并发' });
  ui.close();
});

it('quota 失败显式提示且不能覆盖最后的完整提交', async () => {
  const onState = vi.fn();
  const limited = new IDBMemoryClient({ ...options, onState });
  await limited.call('write', mutation(1, 0, '原文'));
  vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementationOnce(() => {
    throw new DOMException('full', 'QuotaExceededError');
  });
  expect(await limited.call('append', mutation(2, 1, '新增'))).toMatchObject({ code: 'QUOTA_EXCEEDED' });
  expect(onState).toHaveBeenCalledWith('quota');
  expect(await client.call('read', { path })).toMatchObject({ revision: 1, content: '原文' });
  limited.close();
});
