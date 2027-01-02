// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { bindQuotes } from '@/app/platform/quoteProjection';
import {
  addPromise, detectPromiseCandidates, loadPromises, setPromiseReminderAdapterForTests,
  syncPromiseReminder, usePromiseBook,
} from './promiseBook';

const at = new Date(2027, 0, 2, 23, 50);
const dueAt = +new Date(2027, 0, 3, 9);
const input = { kind: 'userPromise' as const, text: '交报告', dueAt };

describe('小本本边界', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(at);
    localStorage.clear();
    bindQuotes('first', 0);
    usePromiseBook().reload();
  });
  afterEach(() => {
    setPromiseReminderAdapterForTests(null);
    bindQuotes('', 0);
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });
  it('跨午夜只取动作名称，否定、敏感内容和超长输入不入本', () => {
    const [candidate] = detectPromiseCandidates('明天9点给小林交报告', at);
    expect(candidate).toMatchObject({ text: '交报告', dueAt });
    for (const text of ['明天不交报告', '明天交报告，密码是abc', '明天9点交报告'.repeat(800)]) {
      expect(detectPromiseCandidates(text, at)).toEqual([]);
    }
    expect(loadPromises()).toEqual([]);
  });
  it('同一提醒并发同步只创建一次，正文不带待办内容，禁用回执不能报成功', async () => {
    const create = vi.fn(async () => ({ id: 'inactive', enabled: false }));
    const remove = vi.fn(async () => {});
    const adapter = { isSupported: () => true, create, remove };
    const item = addPromise(input);
    const [a, b] = await Promise.all([syncPromiseReminder(item, { adapter }), syncPromiseReminder(item, { adapter })]);
    expect(create).toHaveBeenCalledTimes(1);
    expect(JSON.stringify(create.mock.calls)).not.toContain(input.text);
    expect(remove).toHaveBeenCalledWith('inactive');
    expect(a.reminderStatus).toBe('failed');
    expect(a).toEqual(b);
  });
  it('改期前撤老提醒，撤销失败保留记录，成功后可彻底删除', async () => {
    const remove = vi.fn(async (_id: string) => {});
    const create = vi.fn().mockResolvedValueOnce({ id: 'one' }).mockResolvedValueOnce({ id: 'two' });
    setPromiseReminderAdapterForTests({ isSupported: () => true, remove, create });
    const book = usePromiseBook();
    const item = await book.add(input);
    await book.update(item.id, { dueAt: dueAt + 3600000 });
    expect(remove).toHaveBeenCalledWith('one');
    remove.mockRejectedValueOnce(new Error('denied'));
    await expect(book.remove(item.id)).rejects.toThrow('仍保留');
    expect(loadPromises()[0].reminderId).toBe('two');
    await book.remove(item.id);
    expect(remove).toHaveBeenLastCalledWith('two');
    expect(loadPromises()).toEqual([]);
  });
  it('两个界面只有一个能领取到期问句，切换主体不带走待办', async () => {
    const a = usePromiseBook();
    const b = usePromiseBook();
    const item = await a.add(input, false);
    const claims = await Promise.all([a.markAsked(item.id, dueAt), b.markAsked(item.id, dueAt)]);
    expect(claims.filter(Boolean)).toHaveLength(1);
    bindQuotes('second', 0);
    expect(usePromiseBook().items.value).toEqual([]);
    bindQuotes('first', 0);
    expect(loadPromises()[0].askedAt).toBe(dueAt);
  });
  it('容量、配额和损坏数据安全回退', () => {
    const profile = 'capacity';
    localStorage.setItem('amadeus.notebook.promises.v1.' + profile, 'bad json');
    expect(loadPromises({ profile })).toEqual([]);
    const saved = addPromise(input, { profile });
    expect(() => addPromise(input, { profile, maxItems: 1 })).toThrow('已满');
    expect(loadPromises({ profile })[0].id).toBe(saved.id);
    vi.stubGlobal('localStorage', {
      getItem: localStorage.getItem.bind(localStorage),
      setItem: () => { throw Error('quota'); },
    });
    expect(() => addPromise(input, { profile })).toThrow('没有保存');
  });
});
