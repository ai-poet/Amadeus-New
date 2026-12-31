import { AppFilesystem as Filesystem } from '@/app/platform/fs';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  appendSessionLogEntries,
  groupSessions,
  logSessionMessage,
  markAssistantReplaced,
  markUserPlaceholderReplaced,
  readRecentEntries,
  readSessionEntries,
  searchSessions,
} from './sessionLog';

vi.mock('@/app/platform/fs', () => ({
  Directory: { Data: 'DATA' },
  Encoding: { UTF8: 'utf8' },
  AppFilesystem: { mkdir: vi.fn(), appendFile: vi.fn(), readFile: vi.fn() },
}));

beforeEach(() => {
  vi.clearAllMocks();
});

it('logSessionMessage 只写时间、角色、正文与会话标识，排除内存原图', async () => {
  const entry = { at: 123, role: 'user' as const, text: '[图片]', sessionId: 'session' };
  logSessionMessage({ ...entry, image: 'data:image/png;base64,YQ==' });
  await vi.waitFor(() => expect(Filesystem.appendFile).toHaveBeenCalledOnce());
  expect(vi.mocked(Filesystem.appendFile).mock.calls[0][0].data).toBe(`${JSON.stringify(entry)}\n`);
});

it('迁移等待实时消息写完再追加，避免 Web 端读改写冲突', async () => {
  const live = { at: Date.now(), role: 'user' as const, text: '新消息' };
  const old = { at: 123, role: 'assistant' as const, text: '旧消息' };
  const events: string[] = [];
  vi.mocked(Filesystem.readFile).mockResolvedValue({ data: '' });
  vi.mocked(Filesystem.appendFile)
    .mockImplementationOnce(async () => {
      await new Promise((resolve) => setTimeout(resolve, 5));
      events.push('实时消息写完');
    })
    .mockImplementationOnce(async () => { events.push('开始写旧消息'); });
  logSessionMessage(live);
  await appendSessionLogEntries([old]);
  expect(events).toEqual(['实时消息写完', '开始写旧消息']);
  expect(vi.mocked(Filesystem.appendFile).mock.calls.map(([{ data }]) => JSON.parse(data)))
    .toEqual([live, old]);
});

it('重载时间线时先排除旧回答再分页，同毫秒的提问和可检索的原文都保留', async () => {
  const at = Date.now();
  const user = { at, role: 'user', text: '提问' };
  const old = { at, role: 'assistant', text: '旧回答' };
  const reply = { at: at + 1, role: 'assistant', text: '新回答' };
  markAssistantReplaced(at);
  await vi.waitFor(() => expect(Filesystem.appendFile).toHaveBeenCalledOnce());
  const marker = vi.mocked(Filesystem.appendFile).mock.calls[0][0].data;
  const data = [JSON.stringify(user), JSON.stringify(old), marker, JSON.stringify(reply)].join('\n');
  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data }).mockResolvedValue({ data: '' });

  expect(await readRecentEntries(2)).toEqual([user, reply]);
  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data });
  expect(await searchSessions('旧回答', 1)).toEqual([old]);
});

it('批量只追加一次到本月，保留原时间和标题；跨文件按时间排序后再分页和检索', async () => {
  const now = new Date();
  const path = `sessions/${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}.jsonl`;
  const at = Date.UTC(2018, 0, 1);
  const first = { at, role: 'user' as const, text: '原文一', sessionId: 'legacy-1', sessionTitle: ' 标题 ' };
  const second = { ...first, role: 'assistant' as const, text: '原文二' };
  const recent = { ...first, at: now.getTime(), text: '原文四' };
  const previous = { ...first, at: new Date(now.getFullYear(), now.getMonth() - 1, 1).getTime(), text: '原文三' };
  vi.mocked(Filesystem.readFile).mockResolvedValue({ data: '' });
  await appendSessionLogEntries([{ ...first, image: 'data:big' }, second]);
  expect(Filesystem.appendFile).toHaveBeenCalledOnce();
  const batch = vi.mocked(Filesystem.appendFile).mock.calls[0][0];
  expect(batch.path).toBe(path);
  expect(batch.data).toBe(`${JSON.stringify(first)}\n${JSON.stringify(second)}\n`);
  const mockMonths = () => vi.mocked(Filesystem.readFile)
    .mockResolvedValueOnce({ data: `${JSON.stringify(recent)}\n${batch.data}` })
    .mockResolvedValueOnce({ data: JSON.stringify(previous) });
  mockMonths();
  const entries = await readSessionEntries('legacy-1');
  expect(entries).toEqual([first, second, previous, recent]);
  expect(groupSessions(entries)[0].title).toBe('标题');
  mockMonths();
  expect(await readRecentEntries(2)).toEqual([previous, recent]);
  mockMonths();
  expect((await searchSessions('原文', 2)).map((e) => e.text)).toEqual(['原文四', '原文三']);
});

describe('groupSessions', () => {
  it('按 sessionId 归并，标题取第一句用户消息、摘要取最后一条', () => {
    const groups = groupSessions([
      { at: 100, role: 'user', text: '明天七点叫我', sessionId: 'a' },
      { at: 200, role: 'assistant', text: '好，七点。', sessionId: 'a' },
      { at: 300, role: 'user', text: '另一个会话', sessionId: 'b' },
      { at: 400, role: 'assistant', text: '收到', sessionId: 'b' },
      { at: 500, role: 'assistant', text: '她先开的口', sessionId: 'c' },
    ]);
    expect(groups.map((g) => g.sessionId)).toEqual(['c', 'b', 'a']);
    expect(groups[2]).toEqual({ sessionId: 'a', title: '明天七点叫我', preview: '好，七点。', at: 200, count: 2 });
    // 没有用户消息的会话退到第一条正文，不能空标题
    expect(groups[0]).toMatchObject({ title: '她先开的口', at: 500, count: 1 });
  });

  it('同一会话内乱序条目仍按时间取首句与末句', () => {
    const groups = groupSessions([
      { at: 300, role: 'assistant', text: '最后一句', sessionId: 'x' },
      { at: 100, role: 'user', text: '先说的', sessionId: 'x' },
    ]);
    expect(groups[0]).toMatchObject({ title: '先说的', preview: '最后一句', at: 300, count: 2 });
  });

  it('无 sessionId 的旧记录归到空串桶，脏条目被忽略', () => {
    const groups = groupSessions([
      { at: 100, role: 'user', text: '旧日志' },
      { at: Number.NaN, role: 'user', text: '坏时间' },
      { at: 200, role: 'assistant', text: '' },
    ]);
    expect(groups).toEqual([{ sessionId: '', title: '旧日志', preview: '旧日志', at: 100, count: 1 }]);
  });

  it('空输入得到空列表', () => {
    expect(groupSessions([])).toEqual([]);
  });
});

it('readSessionEntries 只取指定会话，正序返回', async () => {
  const lines = [
    { at: 1, role: 'user', text: 'a1', sessionId: 'a' },
    { at: 2, role: 'user', text: 'b1', sessionId: 'b' },
    { at: 3, role: 'assistant', text: 'a2', sessionId: 'a' },
  ].map((e) => JSON.stringify(e)).join('\n');
  // 只让第一个月份文件有内容：其它月份返回空，避免同一份数据被读六次
  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data: lines }).mockResolvedValue({ data: '' });
  expect((await readSessionEntries('a')).map((e) => e.text)).toEqual(['a1', 'a2']);
  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data: lines });
  expect((await readSessionEntries('a', 1, 3)).map((e) => e.text)).toEqual(['a1']);
  expect(await readSessionEntries('missing')).toEqual([]);
});

it('markUserPlaceholderReplaced 后时间线隐藏同时间戳的 [语音输入] 占位并保留真实文本，检索归档不变', async () => {
  const at = Date.now();
  const placeholder = { at, role: 'user' as const, text: '[语音输入]' };
  const real = { at, role: 'user' as const, text: '明天七点叫我' };
  const otherPlaceholder = { at: at + 1, role: 'user' as const, text: '[语音输入]' };
  const reply = { at: at + 2, role: 'assistant' as const, text: '好的。' };

  markUserPlaceholderReplaced(at);
  await vi.waitFor(() => expect(Filesystem.appendFile).toHaveBeenCalledOnce());
  const marker = vi.mocked(Filesystem.appendFile).mock.calls[0][0].data;
  expect(JSON.parse(marker)).toEqual({ replacedUserAt: at });

  const data = [
    JSON.stringify(placeholder),
    JSON.stringify(real),
    marker,
    JSON.stringify(otherPlaceholder),
    JSON.stringify(reply),
  ].join('\n');

  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data }).mockResolvedValue({ data: '' });
  expect(await readRecentEntries(10)).toEqual([real, otherPlaceholder, reply]);

  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data }).mockResolvedValue({ data: '' });
  expect(await searchSessions('[语音输入]', 5)).toEqual([otherPlaceholder, placeholder]);
  vi.mocked(Filesystem.readFile).mockResolvedValueOnce({ data }).mockResolvedValue({ data: '' });
  expect(await searchSessions('明天七点叫我', 5)).toEqual([real]);
});

it('写入完成前不通知，跨窗口只广播时间索引，不向 localStorage 写入会话副本', async () => {
  const postMessage = vi.fn();
  const setItem = vi.fn();
  class Channel { postMessage = postMessage; close() {} }
  vi.stubGlobal('window', { BroadcastChannel: Channel });
  vi.stubGlobal('BroadcastChannel', Channel);
  vi.stubGlobal('localStorage', { setItem });
  try {
    let finish!: () => void;
    vi.mocked(Filesystem.appendFile).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    logSessionMessage({ at: 100, role: 'user', text: 'PRIVATE_MESSAGE' });
    await vi.waitFor(() => expect(Filesystem.appendFile).toHaveBeenCalled());
    expect(postMessage).not.toHaveBeenCalled();
    finish();
    await vi.waitFor(() => expect(postMessage).toHaveBeenCalledWith({ tabId: expect.any(String), at: 100 }));
    expect(setItem).not.toHaveBeenCalled();
  } finally { vi.unstubAllGlobals(); }
});
