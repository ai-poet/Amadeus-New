// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import MemoryCallbackCard from '@/app/components/diary/MemoryCallbackCard.vue';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { setPrefs } from '@/app/platform/prefs';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';
import { getRelationshipSummary } from '@/app/services/relationship/relationship';
import { isDiaryDayExcluded } from '@/app/services/diary/dailyDiary';
import DailyCard from '@/app/views/chat/DailyCard.vue';
import SmallThingsCard from './SmallThingsCard.vue';

beforeEach(async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(2027, 0, 2, 9));
  localStorage.clear();
  setActivePinia(createPinia());
  bindQuotes('visibility-test', 0);
  setPrefs({ diary: true, smallThings: true, memoryCallback: true, relationship: true });
  await useCompanionStore().control('resume');
});
afterEach(() => {
  vi.unstubAllGlobals();
  bindQuotes('', 0);
  vi.useRealTimers();
});

it('另一窗口删除日记时今日卡同步撤去回扣，切换账号不会带入旧来源', async () => {
  await recordActivity('focus', 'focus-yesterday', 1200, +new Date(2027, 0, 1, 9));
  const wrapper = mount(DailyCard);
  try {
    await flushPromises();
    await wrapper.get('button').trigger('click');
    await flushPromises();
    const callback = '[data-testid="daily-memory-callback"]';
    expect(wrapper.get(callback).text()).toContain('2027-01-01');
    const key = 'amadeus.diary.deleted.v1.' + contactProfile();
    localStorage.setItem(key, '["2027-01-01"]');
    window.dispatchEvent(new StorageEvent('storage', { key }));
    await flushPromises();
    expect(wrapper.find(callback).exists()).toBe(false);
    expect(isDiaryDayExcluded('2027-01-01')).toBe(true);
    bindQuotes('second-account', 0);
    await flushPromises();
    expect(isDiaryDayExcluded('2027-01-01')).toBe(false);
    expect(wrapper.text()).not.toContain('20 分钟');
  } finally {
    wrapper.unmount();
  }
});

it('无法写入回扣去重标记时不展示，避免反复打扰', async () => {
  await recordActivity('pet', 'pet-yesterday', 1, +new Date(2027, 0, 1, 19));
  const fail = vi.fn(() => { throw Error('quota'); });
  vi.stubGlobal('localStorage', { getItem: localStorage.getItem.bind(localStorage), setItem: fail });
  const wrapper = mount(MemoryCallbackCard);
  try {
    expect(fail).toHaveBeenCalled();
    expect(wrapper.find('[data-testid="memory-callback-card"]').exists()).toBe(false);
  } finally {
    wrapper.unmount();
  }
});

it('实际删除小事活动后不再显示完成，原按钮停用，分数保留且不再入账', async () => {
  const small = mount(SmallThingsCard);
  const daily = mount(DailyCard);
  try {
    await flushPromises();
    const button = small.findAll('[data-testid^="small-thing-complete-"]')[0];
    await button.trigger('click');
    await flushPromises();
    expect(button.text()).toBe('已完成');
    await daily.get('button').trigger('click');
    await flushPromises();
    await daily.get('details button').trigger('click');
    await flushPromises();
    expect(small.get('[data-testid="small-things-count"]').text()).toBe('0/3');
    expect(button.text()).toBe('记录已移除');
    expect(button.attributes('disabled')).toBeDefined();
    expect(useCompanionStore().state.activities).toEqual([]);
    expect(getRelationshipSummary().totalEvents).toBe(1);
  } finally {
    small.unmount();
    daily.unmount();
  }
});
