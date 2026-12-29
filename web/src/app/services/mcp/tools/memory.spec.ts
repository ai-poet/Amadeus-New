import { AppFilesystem as Filesystem } from '@/app/platform/fs';
import { beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import {
  clearMemory,
  getMemory,
  hydrateLocalMemory,
  onMemoryChange,
  renderMemory,
  setMemory,
} from '@/app/services/memory/localMemory';
import { ToolRegistry } from '../ToolRegistry';
import { createMemoryTools, memoryAddDescription } from './memory';

vi.mock('@/app/platform/fs', () => ({
  Directory: { Data: 'DATA' },
  Encoding: { UTF8: 'utf8' },
  AppFilesystem: { readFile: vi.fn(), writeFile: vi.fn() },
}));

let registry: ToolRegistry;
const agent_id = 'agent_123';

beforeEach(async () => {
  vi.mocked(Filesystem.readFile).mockResolvedValue({ data: '' });
  await hydrateLocalMemory();
  clearMemory();
  registry = new ToolRegistry();
  registry.registerAll(createMemoryTools());
});

async function callText(name: string, args: Record<string, unknown>) {
  const result = await registry.call(name, args);
  expect(result).toEqual({ content: [{ type: 'text', text: expect.any(String) }], isError: false });
  return result.content[0].text;
}

it('只列出原有四个工具，仍可增改、搜对话和按条删除', async () => {
  expect(registry.list().map((t) => t.name).sort()).toEqual([
    'self.memory.add', 'self.memory.remove', 'self.memory.replace', 'self.memory.search_sessions',
  ]);
  expect(await callText('self.memory.add', { target: 'notes', content: '周三见' })).toBe('已记住');
  expect(await callText('self.memory.replace', { target: 'notes', old_text: '周三', content: '周四见' }))
    .toBe('已更新');
  expect(getMemory('notes')).toContain('周四见');
  expect(await callText('self.memory.search_sessions', { query: '周四' })).toBe('没有找到相关的历史对话');
  expect(await callText('self.memory.remove', { target: 'notes', old_text: '周四' })).toBe('已删除');
  expect(renderMemory()).toBe('');
});

it('self.memory.remove 命中多条时提示用更长的原文片段，不删除记忆', async () => {
  const notes = '- 周三开会\n- 周三聚餐';
  setMemory('notes', notes);
  const result = await registry.call('self.memory.remove', { target: 'notes', old_text: '周三' });
  expect(result.isError).toBe(true);
  expect(result.content[0].text).toContain('命中了 2 条');
  expect(result.content[0].text).toContain('更长的原文片段');
  expect(getMemory('notes')).toBe(notes);
});

it('self.memory.remove 未命中时提示核对原文后重试，不删除记忆', async () => {
  setMemory('notes', '- 周三开会');
  const result = await registry.call('self.memory.remove', { target: 'notes', old_text: '周四' });
  expect(result.isError).toBe(true);
  expect(result.content[0].text).toContain('没有包含「周四」的记忆条目');
  expect(result.content[0].text).toContain('核对原文后重试');
  expect(getMemory('notes')).toBe('- 周三开会');
});

it('self.memory.remove 唯一命中时仅删除匹配的记忆', async () => {
  setMemory('notes', '- 周三开会\n- 周三聚餐');
  expect(await callText('self.memory.remove', { target: 'notes', old_text: '聚餐' })).toBe('已删除');
  expect(getMemory('notes')).toBe('- 周三开会');
});

it('DEEP-06：memory_add 仅在显式 target 时写入长期档案；无 target 的原始聊天流水不污染档案', async () => {
  // 云端原始聊天钩子不传 target，不应把原始对话塞进 1200/2000 字的长期档案
  expect(await callText('memory_add', { agent_id, role: 'user', content: '红莉栖，测试一下' })).toBe('已归档对话');
  expect(await callText('memory_add', { agent_id, role: 'assistant', content: '收到，教授。' })).toBe('已归档对话');
  expect(getMemory('user')).toBe('');
  expect(getMemory('notes')).toBe('');

  // 显式指定 target 时照常写入对应长期档案
  expect(await callText('memory_add', { agent_id, role: 'user', target: 'user', content: '我喜欢蓝色' })).toBe('已记住');
  await callText('memory_add', { agent_id, role: 'user', target: 'notes', content: '明天有雨' });
  expect(getMemory('user')).toBe('- 我喜欢蓝色');
  expect(getMemory('notes')).toBe('- 明天有雨');
  expect(renderMemory()).toContain('我喜欢蓝色');
});

it('memory_add 显式 target 时与原工具对空内容、重复和超限返回相同提示，不改写档案', async () => {
  setMemory('user', '- 已有');
  for (const content of ['  ', '已有', '字'.repeat(1200)]) {
    const original = await callText('self.memory.add', { target: 'user', content });
    expect(original).not.toBe('已记住');
    expect(await callText('memory_add', { agent_id, role: 'user', target: 'user', content })).toBe(original);
  }
  expect(getMemory('user')).toBe('- 已有');
});

it('memory_delete 一次清空两档，只通知一次', async () => {
  setMemory('user', '用户档案');
  setMemory('notes', '笔记');
  const changed = vi.fn(() => renderMemory());
  onTestFinished(onMemoryChange(changed));
  expect(await callText('memory_delete', { agent_id })).toBe('已清空记忆');
  expect(changed).toHaveBeenCalledOnce();
  expect(changed).toHaveReturnedWith('');
  expect(getMemory('user')).toBe('');
  expect(getMemory('notes')).toBe('');
});

it('memory_search 空查询返回上下文，空档案和无命中也有正文', async () => {
  const args = { agent_id, query: '', max_token: 1024 };
  expect(await callText('memory_search', args)).toContain('记忆目前为空');
  setMemory('user', '喜欢蓝色');
  setMemory('notes', '周三见');
  expect(await callText('memory_search', args)).toBe(renderMemory());
  expect(await callText('memory_search', { agent_id, query: '紫色' })).toBe('没有找到相关的历史记忆');
});

it('memory_search 合并两档和会话原文，按 top_k 限制总条数', async () => {
  setMemory('user', '- 喜欢 Blue\n- 不喝咖啡');
  setMemory('notes', '- BLUE 是蓝色');
  const data = Array.from({ length: 25 }, (_, at) =>
    JSON.stringify({ at, role: 'user', text: `blue 第${at}条` }),
  ).join('\n');
  for (const [top_k, count] of [[undefined, 8], [0, 1], [3, 3], [100, 20]] as const) {
    vi.mocked(Filesystem.readFile).mockResolvedValue({ data });
    const text = await callText('memory_search', { agent_id, query: ' blue ', top_k, time_range_days: 30 });
    expect(text.split('\n')).toHaveLength(count);
    expect(text).toContain('喜欢 Blue');
    expect(text).not.toContain('咖啡');
    if (count > 1) {
      expect(text).toContain('BLUE 是蓝色');
      expect(text).toContain('blue 第24条');
    }
  }
});

it('隐藏别名也要检查 memory 授权，未知工具仍报错', async () => {
  registry.setPermissionResolver((key) => key !== 'memory');
  for (const name of ['memory_add', 'memory_search', 'memory_delete']) {
    expect(await registry.call(name, {})).toEqual({
      content: [{ type: 'text', text: `用户未授权「memory」，无法执行 ${name}` }],
      isError: true,
    });
  }
  expect(await registry.call('unknown_x', {})).toEqual({
    content: [{ type: 'text', text: '未知工具: unknown_x' }],
    isError: true,
  });
});

it('工具描述分清两档用途：user 只记对方是谁，notes 记环境事实/约定/纠正，并提醒不写自己的设定', () => {
  const add = registry.list().find((t) => t.name === 'self.memory.add');
  const target =
    (add?.inputSchema?.properties.target as { description?: string } | undefined)?.description ?? '';
  expect(target).not.toBe('');
  for (const text of [target, memoryAddDescription()]) {
    expect(text).toContain('user=用户档案');
    expect(text).toContain('notes=她的笔记');
    expect(text).toMatch(/人设|设定/);
    expect(text).toContain('回复');
  }
  expect(target).toContain('只记对方是谁');
  expect(target).toContain('环境事实/约定/纠正');
  expect(memoryAddDescription()).toContain('用户自己写的设定不在这两份记忆里，不要重复记');
  expect(memoryAddDescription()).toContain('（本地记忆目前为空）');
  // 记忆全文仍拼在 add 描述尾部，格式没变
  setMemory('user', '- 喜欢蓝色');
  const withMemory = memoryAddDescription();
  expect(withMemory).toContain('=== 当前本地记忆 ===');
  expect(withMemory).toContain('- 喜欢蓝色');
  expect(withMemory.indexOf('用户自己写的设定')).toBeLessThan(withMemory.indexOf('=== 当前本地记忆 ==='));
});
