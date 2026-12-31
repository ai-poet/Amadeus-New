import { beforeEach, expect, it, vi } from 'vitest';
import { getMemory, hydrateLocalMemory, setMemory } from '@/app/services/memory/localMemory';
import { allowContext, bindMemoryPolicy, modelContext } from '@/app/services/memory/modelContext';
import { ToolRegistry } from '../ToolRegistry';
import { createMemoryTools, memoryAddDescription } from './memory';
import { McpEndpoint } from '../McpEndpoint';

let registry: ToolRegistry;
let principal = '';
beforeEach(async () => {
  await hydrateLocalMemory();
  await setMemory('user', '标记正文蓝色');
  await setMemory('notes', '约定周三');
  principal = 'a';
  bindMemoryPolicy(() => principal);
  registry = new ToolRegistry();
  registry.setConfirmResolver(async () => true);
  registry.registerAll(createMemoryTools());
});

async function denied(name: string, args: Record<string, unknown>, code: string) {
  const result = await registry.call(name, args);
  expect(result.isError).toBe(true);
  expect(JSON.parse(result.content[0].text)).toMatchObject({ ok: false, code });
}

it('旧 hidden 删除和伪造确认都不能清库，旧自动写也不污染档案', async () => {
  for (const args of [{}, { agent_id: 'a' }, { confirm: true }]) {
    await denied('memory_delete', args, 'INVALID_ARGUMENT');
  }
  await denied('memory_delete', { path: 'memories/user.md' }, 'PATH_DENIED');
  await denied('memory_add', { role: 'user', content: '流水' }, 'INVALID_ARGUMENT');
  await denied('self.memory.remove', { target: 'user', old_text: '标记' }, 'NOT_READY');
  expect(getMemory('user')).toBe('标记正文蓝色');
  expect(getMemory('notes')).toBe('约定周三');
});

it('未授权、空查询、跨账号和非法范围不返回正文，长期检索不扩展到会话', async () => {
  for (const query of [undefined, 1, {}, '   ']) await denied('memory_search', { query }, 'INVALID_ARGUMENT');
  await denied('memory_search', { query: '蓝色' }, 'FORBIDDEN');
  expect(modelContext('蓝色')).toBe('');
  allowContext('archive', true);
  await denied('memory_search', { query: '蓝色', top_k: 0 }, 'INVALID_ARGUMENT');
  await denied('self.memory.search_sessions', { query: '蓝色' }, 'FORBIDDEN');
  const text = (await registry.call('memory_search', { query: '蓝色' })).content[0].text;
  expect(text).toContain('蓝色');
  expect(text).not.toContain('约定');
  principal = 'b';
  expect(modelContext('蓝色')).toBe('');
  registry.setPermissionResolver(() => false);
  await denied('memory_add', {}, 'FORBIDDEN');
});

it('上下文只含匹配行，受总预算与设备内开关约束', async () => {
  allowContext('archive', true);
  await setMemory('notes', Array.from({length: 18}, (_, i) => '约定' + i + '例'.repeat(100)).join('\n'));
  const text = modelContext('约定');
  expect(text.length).toBe(1500);
  expect(text).not.toContain('标记正文');
  allowContext('archive', false);
  expect(modelContext('约定')).toBe('');
});

it('新旧目录描述静态，握手通知两套缓存重拉', async () => {
  registry.registerAll(createMemoryTools({ call: vi.fn(), watch: vi.fn() }));
  expect(registry.list()).toEqual([]);
  allowContext('archive', true);
  const list = JSON.stringify(registry.list());
  expect(list).not.toContain('标记正文');
  expect(list).toContain(memoryAddDescription());
  expect(memoryAddDescription()).toContain('只记对方是谁');
  await setMemory('notes', '变更后的正文');
  expect(JSON.stringify(registry.list())).toBe(list);
  const ep = new McpEndpoint(registry);
  const send = vi.fn();
  ep.attach(send);
  await ep.handle({ jsonrpc: '2.0', id: 1, method: 'initialize' });
  expect(JSON.stringify(send.mock.calls)).toContain('static-v2');
  expect(send.mock.calls.slice(1).map(([p]) => p.method)).toEqual(['notifications/tools/list_changed', 'notifications/tools/updated']);
});

it('原始 WebSocket 信封拒绝重复键和超额空白，不能先 JSON.parse 再信任折叠结果', async () => {
  const endpoint = new McpEndpoint(registry);
  const send = vi.fn();
  endpoint.attach(send);
  for (const [args, code] of [
    [String.raw`{"query":"a","qu\u0065ry":"b"}`, 'INVALID_ARGUMENT'],
    ['{' + ' '.repeat(524288) + '}', 'TOO_LARGE'],
  ]) {
    const raw = '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":' + args + '}}';
    await endpoint.handle(JSON.parse(raw), raw);
    expect(JSON.parse(send.mock.calls.pop()![0].result.content[0].text).code).toBe(code);
  }
});
