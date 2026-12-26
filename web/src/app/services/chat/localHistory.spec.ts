import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  appendHistory,
  buildHistoryContext,
  clearHistory,
  dropLastAssistant,
  DEFAULT_HISTORY_BUDGET,
  estimateTokens,
  HISTORY_LIMIT,
  historyKey,
  loadHistory,
  MAX_TURN_CHARS,
  sanitizeTurns,
  truncateToTokens,
} from './localHistory';

const store: Record<string, string> = {};
vi.mock('@/app/platform/storage', () => ({
  getStorageJson: <T>(key: string, fallback: T): T => {
    const raw = store[key];
    if (!raw) return fallback;
    try {
      return JSON.parse(raw) as T;
    } catch {
      return fallback;
    }
  },
  setStorageJson: (key: string, value: unknown) => {
    store[key] = JSON.stringify(value);
  },
}));

beforeEach(() => {
  for (const k of Object.keys(store)) delete store[k];
});

const turn = (role: 'user' | 'assistant', text: string, at: number, sessionId?: string) =>
  ({ role, text, at, ...(sessionId ? { sessionId } : {}) });

describe('estimateTokens', () => {
  it('中文按 0.7、ASCII 按 4 字符/token，向上取整', () => {
    expect(estimateTokens('')).toBe(0);
    expect(estimateTokens('你好')).toBe(2); // 1.4 → 2
    expect(estimateTokens('abcd')).toBe(1);
    expect(estimateTokens('abcde')).toBe(2);
    expect(estimateTokens('你好abcd')).toBe(Math.ceil(1.4 + 1));
  });

  it('全角标点按宽字符计，emoji 不炸代理对', () => {
    expect(estimateTokens('，。！')).toBe(3); // 2.1 → 3
    expect(estimateTokens('😀')).toBe(1); // 非宽字符按 1/4 token 计，单字符向上取整
  });
});

describe('truncateToTokens', () => {
  it('不超预算原样返回', () => {
    expect(truncateToTokens('你好', 10)).toBe('你好');
  });

  it('超预算保留开头并留标记，结果不再超预算', () => {
    const out = truncateToTokens('中'.repeat(100), 10);
    expect(out.endsWith('…（超长已截断）')).toBe(true);
    expect(estimateTokens(out)).toBeLessThanOrEqual(10);
    expect(out.startsWith('中')).toBe(true);
  });

  it('预算为 0 时返回空串', () => {
    expect(truncateToTokens('你好', 0)).toBe('');
  });
});

describe('storage', () => {
  it('键按 用户 + 角色 分桶，缺失时落到默认桶', () => {
    expect(historyKey('u1', 'a1')).toBe('am:chat:history:v1:u1:a1');
    expect(historyKey('', '')).toBe('am:chat:history:v1:anonymous:default');
  });

  it('追加后可读回，跨角色互不可见', () => {
    appendHistory('u1', 'a1', turn('user', '在吗', 1));
    appendHistory('u1', 'a1', turn('assistant', '在', 2));
    expect(loadHistory('u1', 'a1').map((t) => t.text)).toEqual(['在吗', '在']);
    expect(loadHistory('u1', 'a2')).toEqual([]);
    expect(loadHistory('u2', 'a1')).toEqual([]);
  });

  it('同一条消息重复写入只留一份', () => {
    appendHistory('u1', 'a1', turn('user', '在吗', 1));
    appendHistory('u1', 'a1', turn('user', '在吗', 1));
    expect(loadHistory('u1', 'a1')).toHaveLength(1);
  });

  it(`最多保留 ${HISTORY_LIMIT} 条，丢最旧`, () => {
    for (let i = 0; i < HISTORY_LIMIT + 5; i++) appendHistory('u1', 'a1', turn('user', `第${i}条`, i));
    const list = loadHistory('u1', 'a1');
    expect(list).toHaveLength(HISTORY_LIMIT);
    expect(list[0].text).toBe('第5条');
  });

  it('单条正文截断到上限，空正文不落盘', () => {
    appendHistory('u1', 'a1', turn('user', 'x'.repeat(MAX_TURN_CHARS + 100), 1));
    appendHistory('u1', 'a1', turn('user', '   ', 2));
    const list = loadHistory('u1', 'a1');
    expect(list).toHaveLength(1);
    expect(list[0].text).toHaveLength(MAX_TURN_CHARS);
  });

  it('重新生成时只撤最后一条助手回答，提问与更早的对话保留', () => {
    appendHistory('u1', 'a1', turn('user', '问', 1));
    appendHistory('u1', 'a1', turn('assistant', '旧答', 2));
    appendHistory('u1', 'a1', turn('user', '再问', 3));
    appendHistory('u1', 'a1', turn('assistant', '旧答二', 4));
    dropLastAssistant('u1', 'a1');
    expect(loadHistory('u1', 'a1').map((t) => t.text)).toEqual(['问', '旧答', '再问']);
    // 空列表调用不报错
    clearHistory('u1', 'a1');
    expect(dropLastAssistant('u1', 'a1')).toEqual([]);
  });

  it('切回旧会话重新生成时不撤掉另一个会话的回答', () => {
    appendHistory('u1', 'a1', turn('assistant', '旧回答', 1, 'past'));
    appendHistory('u1', 'a1', turn('assistant', '其他会话', 2, 'other'));
    expect(dropLastAssistant('u1', 'a1', 'past').map((t) => t.text)).toEqual(['其他会话']);
    expect(dropLastAssistant('u1', 'a1', 'missing').map((t) => t.text)).toEqual(['其他会话']);
  });

  it('清空只清当前桶', () => {
    appendHistory('u1', 'a1', turn('user', 'a', 1));
    appendHistory('u1', 'a2', turn('user', 'b', 2));
    clearHistory('u1', 'a1');
    expect(loadHistory('u1', 'a1')).toEqual([]);
    expect(loadHistory('u1', 'a2')).toHaveLength(1);
  });

  it('脏数据被清洗：坏角色、坏时间、空正文、非数组', () => {
    expect(sanitizeTurns('nope')).toEqual([]);
    expect(sanitizeTurns([null, { role: 'system', text: 'x', at: 1 }, { role: 'user', text: 'ok', at: 2 }]))
      .toEqual([{ role: 'user', text: 'ok', at: 2 }]);
    expect(sanitizeTurns([{ role: 'user', text: '  ', at: 1 }])).toEqual([]);
    expect(sanitizeTurns([{ role: 'user', text: 'x', at: Number.NaN }])).toEqual([]);
  });
});

describe('buildHistoryContext', () => {
  it('空历史得到空上下文', () => {
    expect(buildHistoryContext([])).toMatchObject({ turns: [], text: '', tokens: 0, bytes: 0 });
  });

  it('按预算从最新往前取，旧消息被丢弃', () => {
    const turns = Array.from({ length: 50 }, (_, i) => turn(i % 2 ? 'assistant' : 'user', '这是一条比较长的历史消息'.repeat(4), i));
    const result = buildHistoryContext(turns, { budgetTokens: 120 });
    expect(result.text.length).toBeGreaterThan(0);
    expect(result.tokens).toBeLessThanOrEqual(120);
    expect(result.droppedTurns).toBeGreaterThan(0);
    // 保留的一定是最新的那条
    expect(result.turns[result.turns.length - 1].at).toBe(49);
    // 正序输出
    expect(result.turns.map((t) => t.at)).toEqual([...result.turns.map((t) => t.at)].sort((a, b) => a - b));
  });

  it('单条超长先截断，不会挤掉其它历史', () => {
    const turns = [
      turn('user', '短问题', 1),
      turn('assistant', '短回答', 2),
      turn('user', '长'.repeat(5000), 3),
    ];
    const result = buildHistoryContext(turns, { budgetTokens: 200 });
    expect(result.truncatedTurns).toBe(1);
    expect(result.turns.map((t) => t.at)).toEqual([1, 2, 3]);
    expect(result.text).toContain('短问题');
  });

  it('排除当前会话，避免与服务端已有上下文重复', () => {
    const turns = [
      turn('user', '上一轮会话', 1, 'old-session'),
      turn('user', '当前会话内容', 2, 'now-session'),
    ];
    const result = buildHistoryContext(turns, { excludeSessionId: 'now-session' });
    expect(result.text).toContain('上一轮会话');
    expect(result.text).not.toContain('当前会话内容');
  });

  it('字节硬顶：token 预算还很宽裕时也按 2 MB 口径丢最旧', () => {
    // 单条落盘上限 2000 字，中文 UTF-8 约 6 KB/条
    const big = '中'.repeat(2000);
    const turns = Array.from({ length: 10 }, (_, i) => turn('user', big, i));
    const result = buildHistoryContext(turns, { budgetTokens: 1_000_000, maxBytes: 20_000 });
    expect(result.bytes).toBeLessThanOrEqual(20_000);
    expect(result.droppedTurns).toBeGreaterThan(0);
    expect(result.turns[result.turns.length - 1].at).toBe(9);
  });

  it('默认预算 = min(128k 的一半, 65536)', () => {
    expect(DEFAULT_HISTORY_BUDGET).toBe(65536);
  });
});
