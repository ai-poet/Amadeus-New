import { describe, expect, it } from 'vitest';
import { parseHistoryImage, restoreSessionImages, toHistoryMessages, toSessionEntries, toSessionMessages } from './historyMapping';

describe('toHistoryMessages', () => {
  it('按原顺序映射角色、正文和云端 UTC 换算后的时间戳（DEEP-01）', () => {
    const items = toHistoryMessages([
      { createdAt: '2026-10-24 12:34:56', chatType: 1, content: '你好' },
      { createdAt: '2026-10-24T12:34:56', chatType: 2, content: '早' },
    ]);
    expect(items[0]).toMatchObject({ role: 'user', text: '你好', at: Date.UTC(2026, 9, 24, 12, 34, 56) });
    expect(items[1]).toMatchObject({ role: 'assistant', text: '早', at: items[0].at });
    expect(items[0].id).not.toBe(items[1].id);
  });
  it('无正文的历史图片保留原图', () => {
    const extra = JSON.stringify({ imageUrl: 'https://e.com/a', thumbnailUrl: 'https://e.com/b' });
    expect(toHistoryMessages([{ chatType: 1, content: null, extra }])[0]).toMatchObject({
      image: 'https://e.com/a', text: '',
    });
  });
  it('缺失和无效时间都回落到零', () => {
    expect(toHistoryMessages([{ createdAt: '坏时间' }, { createdAt: null }]).map((m) => m.at)).toEqual([0, 0]);
  });
  it('空数组不产生消息', () => {
    expect(toHistoryMessages([])).toEqual([]);
  });
});

describe('parseHistoryImage', () => {
  it('原图不可用时使用合法缩略图', () => {
    expect(parseHistoryImage('{"imageUrl":"file:///x","thumbnailUrl":"http://e.com/b"}')).toBe('http://e.com/b');
    expect(parseHistoryImage('{"imageUrl":"https://","thumbnailUrl":"https://e.com/b"}')).toBe('https://e.com/b');
  });
  it('忽略坏 JSON、缺失字段和不安全地址', () => {
    for (const extra of [null, undefined, '{', 'null', '{}', '{"imageUrl":"javascript:alert(1)"}', '{"thumbnailUrl":"data:image/png;base64,YQ=="}']) {
      expect(parseHistoryImage(extra)).toBeNull();
    }
  });
});

describe('restoreSessionImages', () => {
  const image = { at: 3, role: 'user' as const, text: '', image: 'data:image/jpeg;base64,YQ==' };
  it('用内存原图替换占位，不重复追加或覆盖同毫秒的助手消息', () => {
    const reply = { at: 3, role: 'assistant' as const, text: '收到' };
    expect(restoreSessionImages([{ at: 3, role: 'user', text: '[图片]' }, reply], [image]))
      .toEqual([image, reply]);
  });
  it('补入尚未落盘的图片且遵守分页边界', () => {
    expect(restoreSessionImages([], [image])).toEqual([image]);
    expect(restoreSessionImages([], [image], 3)).toEqual([]);
    expect(restoreSessionImages([{ at: 4, role: 'user', text: '新消息' }], [image])).toHaveLength(1);
  });
});

it('两种来源的历史按顺序编号，保留原图与时间，时间线不重复显示流式气泡', () => {
  const image = 'https://e.com/a.png';
  const mapped = toSessionMessages([
    ...toHistoryMessages([{ chatType: 1, extra: JSON.stringify({ imageUrl: image }) }]),
    { role: 'assistant', at: 42, text: '看到了', sessionId: 's' },
  ]);
  expect(mapped).toEqual([
    { id: 'h-0', role: 'user', text: '', at: 0, image },
    { id: 'h-1', role: 'assistant', text: '看到了', at: 42 },
  ]);
  expect(toSessionEntries([...mapped, { ...mapped[1], pending: true }], 's')).toEqual([
    { sessionId: 's', role: 'user', text: '', at: 0, image },
    { sessionId: 's', role: 'assistant', text: '看到了', at: 42 },
  ]);
});
