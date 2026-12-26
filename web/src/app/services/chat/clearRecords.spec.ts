import { afterEach, expect, it, vi } from 'vitest';
import { clearSessionLog } from '@/app/services/memory/sessionLog';
import { clearChatRecords } from './clearRecords';

vi.mock('@/app/services/memory/sessionLog', () => ({ clearSessionLog: vi.fn() }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

it('只 DELETE 当前角色的用户历史，不带会话号和请求体，成功后清空本机和时间线', async () => {
  const request = vi.fn().mockResolvedValue(Response.json({ code: 0, data: null }));
  vi.stubGlobal('fetch', request);
  const chat = { clearMessages: vi.fn(), clearLocalHistory: vi.fn() };
  const reset = vi.fn();

  await clearChatRecords('agent-42', chat, reset);

  expect(request).toHaveBeenCalledOnce();
  expect(request).toHaveBeenCalledWith('/xiaozhi/agent/agent-42/chat-history', expect.objectContaining({
    method: 'DELETE',
    body: undefined,
  }));
  expect(clearSessionLog).toHaveBeenCalledOnce();
  expect(chat.clearMessages).toHaveBeenCalledOnce();
  expect(chat.clearLocalHistory).toHaveBeenCalledOnce();
  expect(reset).toHaveBeenCalledWith([], true);
});

it('DELETE 即使返回 HTTP 200，业务失败也要上抛错误并保留全部本机记录', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(Response.json({ code: 500, msg: '删除失败' })));
  const chat = { clearMessages: vi.fn(), clearLocalHistory: vi.fn() };
  const reset = vi.fn();

  await expect(clearChatRecords('agent-42', chat, reset)).rejects.toThrow('删除失败');

  expect(clearSessionLog).not.toHaveBeenCalled();
  expect(chat.clearMessages).not.toHaveBeenCalled();
  expect(chat.clearLocalHistory).not.toHaveBeenCalled();
  expect(reset).not.toHaveBeenCalled();
});
