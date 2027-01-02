// @vitest-environment happy-dom
import { createMemoryHistory, createRouter, RouterView } from 'vue-router';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import MemoryView from '@/app/views/memory/MemoryView.vue';
import * as localMemory from '@/app/services/memory/localMemory';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import LetterBox from '@/app/components/letters/LetterBox.vue';
import {
  archiveLetterToMemory,
  archiveLetterToMemoryAsync,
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

  it('跨午夜仍遵守最早展露时间，档案暂停不生成，回到前台后才可见', async () => {
    const profile = 'after-midnight';
    const at = new Date(2027, 0, 1, 23, 30).getTime();
    const entry = leaveLetter({ content: '下次继续' }, { profile, now: () => at })!;
    expect(revealDueLetters({}, { profile, now: () => at + 7200000 }).newlyRevealed).toHaveLength(0);
    const clock = vi.spyOn(Date, 'now').mockReturnValue(entry.deliverAfterAt - 1);
    const wrapper = mount(LetterBox, { props: { profile } });
    const { useCompanionStore } = await import('@/app/stores/companion');
    const owner = useCompanionStore();
    await owner.control('pause');
    clock.mockReturnValue(entry.deliverAfterAt);
    window.dispatchEvent(new Event('focus'));
    expect(listLetters({ profile })[0].reply).toBeNull();
    await owner.control('resume');
    await wrapper.vm.$nextTick();
    expect(wrapper.get('[data-testid="letter-reply-note"]').text()).toContain('下次继续');
    wrapper.unmount();
    clock.mockRestore();
  });

  it('确认才写入记忆，异步完成时不复活已清空的信，也不覆盖后来新写的信', async () => {
    const opts = { profile: 'archive', storage: createMemoryStorage() };
    const entry = leaveLetter({ content: '今天的笔记' }, opts)!;
    const writeMemory = vi.fn(async () => {});
    expect((await archiveLetterToMemoryAsync(entry.id, { confirmed: false, writeMemory }, opts)).ok).toBe(false);
    expect(writeMemory).not.toHaveBeenCalled();
    const saved = archiveLetterToMemoryAsync(entry.id, { confirmed: true, writeMemory }, opts);
    clearAllLetters(opts);
    leaveLetter({ content: '新的信' }, opts);
    expect((await saved).ok).toBe(true);
    expect(writeMemory).toHaveBeenCalledOnce();
    expect(listLetters(opts).map(l => l.content)).toEqual(['新的信']);
  });

  it('实际点击到记忆页，只带 ID，不读服务器，取消不写，确认后才写笔记', async () => {
    bindQuotes('letter-ui', Date.now() + 60_000);
    expect(contactProfile()).toBeTruthy();
    const entry = leaveLetter({ content: '核对后才会保存的文字' })!;
    const router = createRouter({ history: createMemoryHistory(), routes: [
      { path: '/memory-book', component: LetterBox }, { path: '/memory', name: 'memory', component: MemoryView },
    ] });
    const global = { plugins: [router], stubs: { AmStatusBar: true, AmNavDrawer: true } };
    await router.push('/memory-book');
    const box = mount(RouterView, { global });
    await flushPromises();
    const write = vi.spyOn(localMemory, 'addEntry').mockResolvedValue();
    const fetch = vi.spyOn(globalThis, 'fetch').mockRejectedValue(Error('offline'));
    const xhr = vi.spyOn(XMLHttpRequest.prototype, 'send').mockImplementation(() => { throw Error('offline'); });
    await box.get('[data-testid="letter-archive-btn"]').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ letter: entry.id });
    const btn = (label: string) => Array.from(document.body.querySelectorAll('button')).find(b => b.textContent?.trim() === label)!;
    await flushPromises();
    expect(document.body.textContent).toContain(entry.content);
    btn('取消').click();
    await flushPromises();
    expect(write).not.toHaveBeenCalled();
    await router.push('/memory-book');
    await flushPromises();
    await box.get('[data-testid="letter-archive-btn"]').trigger('click');
    await flushPromises();
    btn('确认存入').click();
    await flushPromises();
    expect(write).toHaveBeenCalledWith('notes', expect.stringContaining(entry.content));
    expect(listLetters()[0].archivedToMemory).toBe(true);
    expect(fetch).not.toHaveBeenCalled();
    expect(xhr).not.toHaveBeenCalled();
    box.unmount();
    xhr.mockRestore();
    write.mockRestore();
    fetch.mockRestore();
    bindQuotes('', 0);
  });

  it('支持写入留言、展示空态、一键清空二次确认', async () => {
    const wrapper = mount(LetterBox, { props: { profile: 'ui-test' } });
    expect(wrapper.text()).toContain('留言盒还空着');

    await wrapper.get('[data-testid="letter-draft-input"]').setValue('今天把实验笔记收尾了');
    await wrapper.get('[data-testid="letter-submit-btn"]').trigger('click');
    expect(wrapper.text()).toContain('今天把实验笔记收尾了');

    await wrapper.get('[data-testid="letter-draft-input"]').setValue('未发送');
    await wrapper.setProps({ profile: 'ui-other' });
    expect(wrapper.text()).not.toContain('今天把实验笔记收尾了');
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('');
    await wrapper.setProps({ profile: 'ui-test' });
    await wrapper.get('[data-testid="letter-disable-btn"]').trigger('click');
    expect(wrapper.find('textarea').exists()).toBe(false);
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
