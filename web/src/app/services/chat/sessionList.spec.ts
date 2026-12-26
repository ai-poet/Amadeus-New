import { describe, expect, it } from 'vitest';
import { mergeSessionRows, rowTime } from './sessionList';

describe('mergeSessionRows', () => {
  const at = new Date(2026, 1, 3, 4, 5).getTime();

  it('保留服务端三条的顺序，重合会话用本机标题和摘要，时间和条数听服务端的', () => {
    const rows = mergeSessionRows([
      { sessionId: '123456789', createdAt: '2026-10-02 21:09:45', chatCount: 7 },
      { sessionId: 'b', createdAt: '2026-10-01T12:13:14Z', chatCount: 0 },
      { sessionId: 'c' },
    ], [{ sessionId: 'b', title: '晚饭', preview: '去吃面', at, count: 8 }], 'b');
    expect(rows.map((s) => s.sessionId)).toEqual(['123456789', 'b', 'c']);
    expect(rows[0]).toMatchObject({
      title: '会话 12345678', last: '—', chatCount: 7, onDevice: false, active: false,
    });
    expect(rows[1]).toMatchObject({
      title: '晚饭', last: '去吃面', createdAt: '2026-10-01T12:13:14Z', chatCount: 0, onDevice: true, active: true,
    });
    expect(rows[1].localOnly).toBeFalsy();
    expect(rows[2]).toMatchObject({ chatCount: 0, createdAt: '', active: false });
    expect(rows.map(rowTime)).toEqual(['10月2日 21:09', '10月1日 12:13', '—']);
  });

  it('服务端缺少时间或条数时逐项补全，独有日志按最近时间追加', () => {
    const rows = mergeSessionRows([{ sessionId: 'a', createdAt: null }], [
      { sessionId: 'old', at: 1 },
      { sessionId: 'a', at, count: 2 },
      { sessionId: 'recent', at, count: 3 },
    ], 'recent');
    expect(rows.map((s) => s.sessionId)).toEqual(['a', 'recent', 'old']);
    expect(rows[0]).toMatchObject({ createdAt: '2026-02-03 04:05', chatCount: 2, onDevice: true });
    expect(rows[0].localOnly).toBeFalsy();
    expect(rows[1]).toMatchObject({ onDevice: true, localOnly: true, chatCount: 3, active: true });
    expect(rowTime(rows[1])).toBe('2月3日 04:05');
  });

  it('离线桶即使最新也排在最后，空标识按严格相等判定当前会话', () => {
    const rows = mergeSessionRows([], [
      { sessionId: '', title: '旧消息', at },
      { sessionId: 'a', at: 0 },
    ], '');
    expect(rows[0].active).toBe(false);
    expect(rows[1]).toMatchObject({ sessionId: '', title: '未命名会话', onDevice: true, active: true });
  });

  it('空列表不凭空补当前会话', () => {
    expect(mergeSessionRows([], [], 'a')).toEqual([]);
  });
});
