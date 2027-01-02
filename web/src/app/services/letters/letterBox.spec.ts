// @vitest-environment happy-dom
import { mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import LetterBox from '@/app/components/letters/LetterBox.vue';
import {
  archiveLetterToMemory,
  clearAllLetters,
  deleteLetter,
  leaveLetter,
  listLetters,
  revealDueLetters,
} from './letterBox';

function createMemoryStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      map.set(k, v);
    },
    removeItem: (k: string) => {
      map.delete(k);
    },
    keys: () => [...map.keys()],
  };
}

describe('B3「她的信 / 留言条」纯逻辑模块', () => {
  it('隔天回来展示 2–3 句小纸条、幂等不重复生成、无施压文案且不产生第二套聊天原文', () => {
    const storage = createMemoryStorage();
    const day1 = new Date(2027, 0, 1, 20, 0).getTime();
    const sameNight = new Date(2027, 0, 1, 20, 30).getTime();
    const day2Morning = new Date(2027, 0, 2, 9, 0).getTime();
    const day3 = new Date(2027, 0, 3, 10, 0).getTime();

    const saved = leaveLetter(
      { content: '周三下午记得整理实验总结', kind: 'user-letter', id: 'l-1' },
      { profile: 'p1', now: () => day1, storage, enabled: true },
    );
    expect(saved).not.toBeNull();
    expect(saved!.reply).toBeNull();

    // 30 分钟后不秒回催促
    const early = revealDueLetters({}, { profile: 'p1', now: () => sameNight, storage, enabled: true });
    expect(early.newlyRevealed).toHaveLength(0);
    expect(early.letters[0].reply).toBeNull();

    // 隔天早上回来展示 2–3 句温和纸条
    const revealed = revealDueLetters(
      {
        activities: [
          { id: 'f1', kind: 'focus', at: day1 - 3600_000, result: 1500, day: '2027-01-01' },
        ],
      },
      { profile: 'p1', now: () => day2Morning, storage, enabled: true },
    );
    expect(revealed.newlyRevealed).toHaveLength(1);
    const lines = revealed.letters[0].reply!.lines;
    expect(lines.length).toBeGreaterThanOrEqual(2);
    expect(lines.length).toBeLessThanOrEqual(3);
    const joined = lines.join(' ');
    expect(joined).toContain('周三下午记得整理实验总结');
    // 禁止施压/内疚文案
    expect(joined).not.toMatch(/等你多久|你忘了我|怎么不理我|好难过/);

    // 再次查看与隔天再查看绝不重复生成覆盖
    const again = revealDueLetters({}, { profile: 'p1', now: () => day3, storage, enabled: true });
    expect(again.newlyRevealed).toHaveLength(0);
    expect(again.letters[0].reply!.generatedAt).toBe(day2Morning);

    // 不会产生任何聊天记录存储键（只存在 amadeus.letters.v1.*）
    expect(storage.keys()).toEqual(['amadeus.letters.v1.p1']);
  });

  it('账号/角色 profile 隔离、清空与单删、开关关闭绝不生成、纳入长期记忆必须确认', () => {
    const storage = createMemoryStorage();
    const day1 = new Date(2027, 0, 1, 10, 0).getTime();
    const day2 = new Date(2027, 0, 2, 10, 0).getTime();

    // 关闭开关：不能新建也不能生成小纸条
    expect(
      leaveLetter({ content: '测试关闭态' }, { profile: 'p1', now: () => day1, storage, enabled: false }),
    ).toBeNull();

    const entry = leaveLetter(
      { content: '先记下晚点看：查一下图书归还日期', kind: 'save-for-later', id: 'l-2' },
      { profile: 'p1', now: () => day1, storage, enabled: true },
    )!;
    // profile p2 读不到 p1 的留言
    expect(listLetters({ profile: 'p2', storage })).toHaveLength(0);

    // 开关关闭后即使隔天也不生成回信
    const closedReveal = revealDueLetters({}, { profile: 'p1', now: () => day2, storage, enabled: false });
    expect(closedReveal.newlyRevealed).toHaveLength(0);
    expect(closedReveal.letters[0].reply).toBeNull();

    // 纳入长期记忆前未确认必须拒绝
    const writeSpy = vi.fn(() => true);
    expect(
      archiveLetterToMemory(entry.id, { confirmed: false, writeMemory: writeSpy }, { profile: 'p1', storage }).ok,
    ).toBe(false);
    expect(writeSpy).not.toHaveBeenCalled();

    // 确认后才写入记忆
    expect(
      archiveLetterToMemory(entry.id, { confirmed: true, writeMemory: writeSpy }, { profile: 'p1', storage }).ok,
    ).toBe(true);
    expect(writeSpy).toHaveBeenCalledOnce();

    // 单删与一键清空
    expect(deleteLetter(entry.id, { profile: 'p1', storage })).toBe(true);
    expect(listLetters({ profile: 'p1', storage })).toHaveLength(0);

    leaveLetter({ content: '第二条' }, { profile: 'p1', now: () => day1, storage, enabled: true });
    expect(clearAllLetters({ profile: 'p1', storage })).toBe(true);
    expect(listLetters({ profile: 'p1', storage })).toHaveLength(0);
  });
});

describe('B3 LetterBox.vue 组件交互（可写/可读/确认入记忆/清空二次确认/关闭停用）', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    localStorage.clear();
    removeStorage('appPrefs');
    setPrefs({ letters: true });
  });

  it('支持写入留言、展示空态、一键清空二次确认', async () => {
    const wrapper = mount(LetterBox, { props: { profile: 'ui-test' } });
    expect(wrapper.text()).toContain('留言盒还空着');

    await wrapper.get('[data-testid="letter-draft-input"]').setValue('今天把实验笔记收尾了');
    await wrapper.get('[data-testid="letter-submit-btn"]').trigger('click');
    expect(wrapper.text()).toContain('今天把实验笔记收尾了');

    await wrapper.get('[data-testid="letter-clear-btn"]').trigger('click');
    // 二次确认前数据仍在
    expect(listLetters({ profile: 'ui-test' })).toHaveLength(1);
    const confirmBtn = document.body.querySelector<HTMLButtonElement>('[data-testid="am-dialog-confirm"]');
    if (confirmBtn) {
      confirmBtn.click();
    } else {
      // 兼容 AmDialog 按钮文字确认
      const btn = Array.from(document.body.querySelectorAll('button')).find((b) => b.textContent?.trim() === '清空');
      btn?.click();
    }
    await wrapper.vm.$nextTick();
    expect(listLetters({ profile: 'ui-test' })).toHaveLength(0);
    wrapper.unmount();
  });
});
