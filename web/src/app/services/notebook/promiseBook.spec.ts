// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  addPromise,
  clearPromiseReminder,
  confirmProposal,
  detectCompletion,
  detectPromiseCandidates,
  dueState,
  loadPromises,
  markAsked,
  removePromise,
  savePromises,
  setPromiseReminderAdapterForTests,
  syncPromiseReminder,
  toggleDone,
  updatePromise,
  type PromiseReminderAdapter,
} from './promiseBook';

describe('A2 承诺/待办小本本 promiseBook', () => {
  // 2027-01-02 周六 14:00
  const baseNow = new Date(2027, 0, 2, 14, 0, 0, 0);

  beforeEach(() => {
    localStorage.clear();
    setPromiseReminderAdapterForTests(null);
  });

  afterEach(() => {
    setPromiseReminderAdapterForTests(null);
  });

  describe('detectPromiseCandidates 中文时间+事项识别', () => {
    it('识别「明天9点面试」「下周三交报告」「今晚把图发你」', () => {
      const interview = detectPromiseCandidates('明天9点面试', baseNow);
      expect(interview).toHaveLength(1);
      expect(interview[0].ok).toBe(true);
      expect(interview[0].kind).toBe('userPromise');
      const d1 = new Date(interview[0].dueAt!);
      expect([d1.getFullYear(), d1.getMonth() + 1, d1.getDate(), d1.getHours(), d1.getMinutes()]).toEqual([
        2027, 1, 3, 9, 0,
      ]);

      // 2027-01-02 是周六，下周三是 2027-01-06
      const report = detectPromiseCandidates('下周三交报告', baseNow);
      expect(report).toHaveLength(1);
      const d2 = new Date(report[0].dueAt!);
      expect([d2.getFullYear(), d2.getMonth() + 1, d2.getDate()]).toEqual([2027, 1, 6]);

      const photo = detectPromiseCandidates('今晚把图发你', baseNow);
      expect(photo).toHaveLength(1);
      const d3 = new Date(photo[0].dueAt!);
      expect([d3.getFullYear(), d3.getMonth() + 1, d3.getDate(), d3.getHours()]).toEqual([2027, 1, 2, 20]);
    });

    it('识别「她要做的」（提醒/叫我）与后天/月日/下午钟点', () => {
      const wake = detectPromiseCandidates('明天上午8点半叫我起床', baseNow);
      expect(wake).toHaveLength(1);
      expect(wake[0].kind).toBe('herTask');
      const d = new Date(wake[0].dueAt!);
      expect([d.getDate(), d.getHours(), d.getMinutes()]).toEqual([3, 8, 30]);

      const doc = detectPromiseCandidates('后天下午3点看医生', baseNow);
      expect(doc).toHaveLength(1);
      const d2 = new Date(doc[0].dueAt!);
      expect([d2.getDate(), d2.getHours()]).toEqual([4, 15]);
    });

    it('不把吃饭睡觉/普通闲聊提议成待办', () => {
      for (const casual of [
        '今晚早点睡觉',
        '明天去吃饭',
        '吃饭睡觉',
        '今天天气不错',
        '哈哈好的',
        '好累想躺着',
        '刚喝了口水',
      ]) {
        expect(detectPromiseCandidates(casual, baseNow), casual).toEqual([]);
      }
    });

    it('无法解析时间且非明确承诺时返回空；明确答应无时间给低置信文本', () => {
      expect(detectPromiseCandidates('改天再说吧', baseNow)).toEqual([]);
      const low = detectPromiseCandidates('我答应你把报告写完', baseNow);
      expect(low).toHaveLength(1);
      expect(low[0].dueAt).toBeNull();
      expect(low[0].confidence).toBe('low');
    });
  });

  describe('本地存储、隔离、损坏兜底与 CRUD', () => {
    it('按 profile 隔离存储，支持新增、编辑、完成、删除与容量裁剪', () => {
      const itemA = addPromise(
        { kind: 'userPromise', text: '提交周报', dueAt: baseNow.getTime() + 3_600_000 },
        { profile: 'alice', now: () => baseNow.getTime() },
      );
      expect(loadPromises({ profile: 'alice' })).toHaveLength(1);
      expect(loadPromises({ profile: 'bob' })).toHaveLength(0);

      const edited = updatePromise(itemA.id, { text: '提交季度报告' }, { profile: 'alice' });
      expect(edited?.text).toBe('提交季度报告');

      const doneItem = toggleDone(itemA.id, { profile: 'alice', now: () => baseNow.getTime() + 1000 });
      expect(doneItem?.done).toBe(true);
      expect(doneItem?.doneAt).toBe(baseNow.getTime() + 1000);

      removePromise(itemA.id, { profile: 'alice' });
      expect(loadPromises({ profile: 'alice' })).toHaveLength(0);
    });

    it('localStorage 数据损坏或超出上限时不崩溃', () => {
      localStorage.setItem('amadeus.notebook.promises.v1.broken', '{bad json');
      expect(loadPromises({ profile: 'broken' })).toEqual([]);

      const many = Array.from({ length: 210 }, (_, idx) => ({
        id: `p-${idx}`,
        kind: 'userPromise' as const,
        text: `任务 ${idx}`,
        dueAt: null,
        done: idx >= 100,
        createdAt: 1000 + idx,
        doneAt: idx >= 100 ? 2000 + idx : null,
        askedAt: null,
        confirmation: 'confirmed' as const,
        source: 'manual' as const,
      }));
      savePromises(many, { profile: 'cap', maxItems: 200 });
      expect(loadPromises({ profile: 'cap' })).toHaveLength(200);
    });
  });

  describe('到期轻问一次（不连环催）与完成语句识别', () => {
    it('dueState 覆盖 upcoming / due / overdue / asked / done，markAsked 只置一次', () => {
      const dueAt = baseNow.getTime() + 60 * 60_000;
      const item = addPromise(
        { kind: 'userPromise', text: '把图发你', dueAt },
        { profile: 'p1', now: () => baseNow.getTime() },
      );
      expect(dueState(item, dueAt - 1000)).toBe('upcoming');
      expect(dueState(item, dueAt)).toBe('due');
      expect(dueState(item, dueAt + 3 * 60 * 60_000)).toBe('overdue');

      const asked1 = markAsked(item.id, dueAt + 5000, { profile: 'p1' })!;
      expect(asked1.askedAt).toBe(dueAt + 5000);
      expect(dueState(asked1, dueAt + 10_000)).toBe('asked');
      expect(dueState(asked1, dueAt + 5 * 60 * 60_000)).toBe('asked');

      // 再次调用 markAsked 不覆盖原时间戳
      const asked2 = markAsked(item.id, dueAt + 99_000, { profile: 'p1' })!;
      expect(asked2.askedAt).toBe(dueAt + 5000);

      const finished = toggleDone(item.id, { profile: 'p1', now: () => dueAt + 20_000 })!;
      expect(dueState(finished, dueAt + 20_000)).toBe('done');
    });

    it('detectCompletion 匹配未完成项并跳过已勾选条目', () => {
      const a = addPromise({ kind: 'userPromise', text: '下周三交报告' }, { profile: 'c1' });
      const b = addPromise({ kind: 'userPromise', text: '明天9点面试' }, { profile: 'c1' });
      toggleDone(b.id, { profile: 'c1' });

      const items = loadPromises({ profile: 'c1' });
      const hits = detectCompletion('报告已经交了！', items);
      expect(hits).toHaveLength(1);
      expect(hits[0].item.id).toBe(a.id);

      // 已勾完的面试不再重复提议
      expect(detectCompletion('面试结束了', [items.find((x) => x.id === b.id)!])).toEqual([]);
    });
  });

  describe('与现有提醒系统接线（避免重复响铃、失败不伪造、删除彻底清除）', () => {
    it('确认入本同步创建提醒，避免重复创建，删除时同步清除提醒', async () => {
      const create = vi.fn().mockResolvedValue({ id: 'rem-99' });
      const remove = vi.fn().mockResolvedValue(undefined);
      const list = vi.fn().mockResolvedValue([]);
      const adapter: PromiseReminderAdapter = {
        isSupported: () => true,
        list,
        create,
        remove,
      };
      const [cand] = detectPromiseCandidates('明天9点面试', baseNow);
      const item = confirmProposal(cand, { profile: 'rem', now: () => baseNow.getTime() });
      const synced = await syncPromiseReminder(item, {
        profile: 'rem',
        now: () => baseNow.getTime(),
        adapter,
      });

      expect(create).toHaveBeenCalledTimes(1);
      expect(synced.reminderId).toBe('rem-99');
      expect(synced.reminderStatus).toBe('synced');

      // 已有相近时间同正文提醒时，直接复用不重复创建
      list.mockResolvedValueOnce([
        { id: 'rem-existing', body: item.text, at: new Date(item.dueAt!).toISOString(), enabled: true },
      ]);
      const item2 = confirmProposal(cand, { profile: 'rem', now: () => baseNow.getTime() });
      const deduped = await syncPromiseReminder(item2, {
        profile: 'rem',
        now: () => baseNow.getTime(),
        adapter,
      });
      expect(create).toHaveBeenCalledTimes(1);
      expect(deduped.reminderId).toBe('rem-existing');

      // 删除承诺后清除对应系统提醒
      const removed = removePromise(synced.id, { profile: 'rem' });
      await clearPromiseReminder(removed?.reminderId, adapter);
      expect(remove).toHaveBeenCalledWith('rem-99');
    });

    it('提醒不可用或创建失败时仅存本地并如实标注，绝不伪造成功', async () => {
      const item = addPromise(
        { kind: 'userPromise', text: '发邮件', dueAt: baseNow.getTime() + 3_600_000 },
        { profile: 'fallback', now: () => baseNow.getTime() },
      );

      const localOnly = await syncPromiseReminder(item, {
        profile: 'fallback',
        now: () => baseNow.getTime(),
        adapter: { isSupported: () => false, create: vi.fn(), remove: vi.fn() },
      });
      expect(localOnly.reminderId).toBeUndefined();
      expect(localOnly.reminderStatus).toBe('local-only');
      expect(localOnly.reminderNote).toContain('不支持系统提醒');

      const failed = await syncPromiseReminder(item, {
        profile: 'fallback',
        now: () => baseNow.getTime(),
        adapter: {
          isSupported: () => true,
          create: vi.fn().mockRejectedValue(new Error('permission denied')),
          remove: vi.fn(),
        },
      });
      expect(failed.reminderId).toBeUndefined();
      expect(failed.reminderStatus).toBe('failed');
      expect(failed.reminderNote).toContain('未成功');
    });
  });
});
