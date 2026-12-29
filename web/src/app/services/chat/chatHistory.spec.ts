import { describe, expect, it } from 'vitest';
import {
  findMatchingTimelineEntry,
  mergeChatMessages,
  mergeTimelineEntries,
  nextMonotonicTimestamp,
  normalizeHistoryContent,
  parseHistoryTimestamp,
  parseServerId,
  sortMessagesChronologically,
  toChatMessageFromHistory,
  type ChronologicalMessage,
} from './chatHistory';

describe('parseHistoryTimestamp / parseServerId / normalizeHistoryContent', () => {
  it('解析 MySQL DATETIME（云端 UTC → 本地 epoch）、ISO、秒/毫秒时间戳与非法值兜底', () => {
    expect(parseHistoryTimestamp('2026-12-22 08:30:15')).toBe(
      Date.UTC(2026, 11, 22, 8, 30, 15, 0),
    );
    expect(parseHistoryTimestamp('2026-12-22 08:30:15.25')).toBe(
      Date.UTC(2026, 11, 22, 8, 30, 15, 250),
    );
    expect(parseHistoryTimestamp('2026-12-22T08:30:15+08:00')).toBe(
      Date.UTC(2026, 11, 22, 0, 30, 15, 0),
    );
    expect(parseHistoryTimestamp('1700000000')).toBe(1_700_000_000_000);
    expect(parseHistoryTimestamp('1700000000123')).toBe(1_700_000_000_123);
    expect(parseHistoryTimestamp('invalid', 42)).toBe(42);
    expect(parseHistoryTimestamp(null, 99)).toBe(99);
  });

  it('DEEP-01：云端 UTC 历史与本地 Date.now() 消息对齐后合并去重，不重复显示两条', () => {
    const cloudAt = parseHistoryTimestamp('2026-12-29 10:39:00');
    const localAt = Date.UTC(2026, 11, 29, 10, 39, 3);
    const merged = mergeChatMessages(
      [{ id: 'local-1', role: 'assistant', text: '教授，晚上好。', at: localAt, sessionId: 's1', pending: false }],
      [{ id: 'history-1', serverId: 1, role: 'assistant', text: '教授，晚上好。', at: cloudAt, sessionId: 's1', pending: false }],
    );
    expect(merged).toHaveLength(1);
    expect(merged[0].text).toBe('教授，晚上好。');
  });

  it('解析有效正整数 serverId 并过滤 0/负数/空值', () => {
    expect(parseServerId(12)).toBe(12);
    expect(parseServerId(' 34 ')).toBe(34);
    expect(parseServerId(0)).toBeUndefined();
    expect(parseServerId('-1')).toBeUndefined();
    expect(parseServerId('')).toBeUndefined();
  });

  it('归一化纯文本、JSON 包装文本与图片/音频占位', () => {
    expect(normalizeHistoryContent({ content: ' 你好 ', contentType: 'text' })).toBe('你好');
    expect(normalizeHistoryContent({ content: '{"type":"text","text":"解包正文"}' })).toBe('解包正文');
    expect(normalizeHistoryContent({ content: '{"type":"image","text":""}' })).toBe('[图片]');
    expect(normalizeHistoryContent({ content: '', contentType: 'audio' })).toBe('[音频消息]');
    expect(normalizeHistoryContent({ content: '{普通花括号文本' })).toBe('{普通花括号文本');
  });
});

describe('nextMonotonicTimestamp / sortMessagesChronologically / toChatMessageFromHistory', () => {
  it('保证客户端时钟落后或同毫秒连发时时间戳严格递增，且高于 clearedAt 下限', () => {
    expect(nextMonotonicTimestamp([], 1000)).toBe(1000);
    expect(nextMonotonicTimestamp([{ at: 2000 }], 1500)).toBe(2001);
    expect(nextMonotonicTimestamp([{ at: 2000 }], 2000)).toBe(2001);
    expect(nextMonotonicTimestamp([{ at: 2000 }], 1500, 3000)).toBe(3001);
  });

  it('按时间、serverId 与原序稳定升序排列', () => {
    const sorted = sortMessagesChronologically([
      { id: 'b', at: 100, serverId: 2 },
      { id: 'a', at: 100, serverId: 1 },
      { id: 'c', at: 50 },
    ]);
    expect(sorted.map((m) => m.id)).toEqual(['c', 'a', 'b']);
  });

  it('映射云端历史记录并保留会话号与合法图片地址', () => {
    const msg = toChatMessageFromHistory(
      {
        id: '88',
        createdAt: '2026-12-22 10:00:00',
        chatType: 2,
        content: '早安。',
        extra: JSON.stringify({ imageUrl: 'https://example.com/a.png' }),
      },
      'sess-1',
      0,
    );
    expect(msg).toMatchObject({
      id: 'history-88',
      serverId: 88,
      role: 'assistant',
      text: '早安。',
      sessionId: 'sess-1',
      image: 'https://example.com/a.png',
      pending: false,
      hydrated: true,
    });
    expect(toChatMessageFromHistory({ createdAt: '2026-12-22 10:00:00', chatType: 2, content: '   ' }, 's', 0)).toBeNull();
  });
});

describe('mergeChatMessages', () => {
  it('云端完整回复可原地升级中途关页缓存的半句，且不产生重复气泡', () => {
    const localPartial: ChronologicalMessage = {
      id: 'a-1',
      role: 'assistant',
      text: '从前有座山，',
      at: 10_500,
      sessionId: 's1',
      pending: false,
      hydrated: true,
    };
    const cloudFull: ChronologicalMessage = {
      id: 'history-10',
      serverId: 10,
      role: 'assistant',
      text: '从前有座山，山里有座庙。',
      at: 10_000,
      sessionId: 's1',
      pending: false,
      hydrated: true,
    };
    const merged = mergeChatMessages([localPartial], [cloudFull]);
    expect(merged).toHaveLength(1);
    expect(merged[0]).toMatchObject({
      serverId: 10,
      text: '从前有座山，山里有座庙。',
      at: 10_500,
    });
  });

  it('保留末尾流式 pending 消息且不被旧历史压住', () => {
    const pending: ChronologicalMessage = {
      id: 'a-live',
      role: 'assistant',
      text: '正在说…',
      at: 500,
      pending: true,
    };
    const cloud: ChronologicalMessage = {
      id: 'history-1',
      serverId: 1,
      role: 'assistant',
      text: '上一句',
      at: 1000,
      pending: false,
    };
    const merged = mergeChatMessages([pending], [cloud]);
    expect(merged.map((m) => [m.id, m.pending, m.at])).toEqual([
      ['history-1', false, 1000],
      ['a-live', true, 1001],
    ]);
  });
});

describe('mergeTimelineEntries / findMatchingTimelineEntry', () => {
  it('合并 store 最新完成回复到时间线末尾，同窗口不重复并原地升级完整正文，且隔离其他会话', () => {
    const log = [
      { at: 1000, role: 'user' as const, text: '你好', sessionId: 's1' },
      { at: 2000, role: 'assistant' as const, text: '你好呀', sessionId: 's1' },
    ];
    const store: ChronologicalMessage[] = [
      { id: 'h-1', role: 'assistant', text: '你好呀，今天过得怎么样？', at: 2400, sessionId: 's1', pending: false },
      { id: 'a-2', role: 'assistant', text: '最新一条回复', at: 5000, sessionId: 's1', pending: false },
      { id: 'a-other', role: 'assistant', text: '别的会话', at: 6000, sessionId: 's2', pending: false },
      { id: 'a-live', role: 'assistant', text: '流式中', at: 7000, sessionId: 's1', pending: true },
    ];
    const merged = mergeTimelineEntries(log, store, { sessionId: 's1' });
    expect(merged.map((e) => [e.role, e.text])).toEqual([
      ['user', '你好'],
      ['assistant', '你好呀，今天过得怎么样？'],
      ['assistant', '最新一条回复'],
    ]);
    expect(findMatchingTimelineEntry(log, { at: 2500, role: 'assistant', text: '你好呀，今天过得怎么样？' })).toBe(1);
  });
});
