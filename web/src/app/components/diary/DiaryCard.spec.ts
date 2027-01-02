// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import DiaryCard from './DiaryCard.vue';
import DailyGazetteCard from './DailyGazetteCard.vue';
import { getPrefs, setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';
import { listDiaries } from '@/app/services/diary/dailyDiary';

describe('DiaryCard 与 DailyGazetteCard（A3 + C3）', () => {
  beforeEach(() => {
    localStorage.clear();
    removeStorage('appPrefs');
    setActivePinia(createPinia());
  });

  it('DiaryCard：无活动时显示安静空态；有活动时生成日记并支持编辑、删除确认与关闭开关', async () => {
    const store = useCompanionStore();
    await store.control('resume');
    const now = new Date(2027, 0, 2, 20, 0);

    const emptyWrapper = mount(DiaryCard, {
      props: { now, profile: 'u1' },
      global: { stubs: { teleport: true } },
    });
    await flushPromises();
    expect(emptyWrapper.get('[data-testid="diary-empty"]').text()).toContain('静悄悄');
    emptyWrapper.unmount();

    recordActivity('focus', 'f1', 1500, new Date(2027, 0, 2, 14, 0).getTime());
    await flushPromises();

    const wrapper = mount(DiaryCard, {
      props: { now, profile: 'u1' },
      global: { stubs: { teleport: true } },
    });
    await flushPromises();
    expect(wrapper.find('[data-testid="diary-lines"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="diary-lines"]').text()).toContain('25 分钟');

    // 编辑
    await wrapper.get('[data-testid="diary-edit-btn"]').trigger('click');
    await wrapper.get('[data-testid="diary-edit-textarea"]').setValue('我今天专注了很久。\n感觉挺踏实的。\n早点休息。');
    await wrapper.get('[data-testid="diary-edit-save"]').trigger('click');
    await flushPromises();
    expect(wrapper.get('[data-testid="diary-lines"]').text()).toContain('感觉挺踏实的');

    // 删除需二次确认
    await wrapper.get('[data-testid="diary-delete-btn"]').trigger('click');
    await flushPromises();
    expect(listDiaries({ profile: 'u1' })).toHaveLength(1);
    const confirmBtn = wrapper
      .findAll('button')
      .find((b) => b.text() === '删掉' && b.attributes('data-testid') !== 'diary-delete-btn');
    await confirmBtn!.trigger('click');
    await flushPromises();
    expect(listDiaries({ profile: 'u1' })).toHaveLength(0);

    // 关闭开关后隐藏卡片
    await wrapper.get('[data-testid="diary-disable-btn"]').trigger('click');
    await flushPromises();
    expect(getPrefs().diary).toBe(false);
    expect(wrapper.find('[data-testid="diary-card"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('DailyGazetteCard（C3）：有/无活动、关闭隐藏且不产生第二套存储', async () => {
    const store = useCompanionStore();
    await store.control('resume');
    const keysBefore = Object.keys(localStorage);

    const wrapper = mount(DailyGazetteCard, {
      props: { day: '2027-01-02' },
      global: { stubs: { teleport: true } },
    });
    await flushPromises();
    expect(wrapper.get('[data-testid="gazette-empty"]').text()).toContain('今天还没一起做小事');

    recordActivity('focus', 'g-f1', 1200, new Date(2027, 0, 2, 10, 0).getTime());
    recordActivity('pet', 'g-p1', 2, new Date(2027, 0, 2, 11, 0).getTime());
    await flushPromises();

    expect(wrapper.get('[data-testid="gazette-bullets"]').text()).toContain('20 分钟');
    expect(wrapper.get('[data-testid="gazette-bullets"]').text()).toContain('摸了摸头 2 次');
    // 绝不写第二套 localStorage 账本
    expect(Object.keys(localStorage)).toEqual(keysBefore);

    // 关闭隐藏
    await wrapper.get('[data-testid="gazette-hide-btn"]').trigger('click');
    await flushPromises();
    expect(getPrefs().dailyGazette).toBe(false);
    expect(wrapper.find('[data-testid="daily-gazette-card"]').exists()).toBe(false);

    // 恢复开关
    setPrefs({ dailyGazette: true });
    await flushPromises();
    expect(wrapper.find('[data-testid="daily-gazette-card"]').exists()).toBe(true);
    wrapper.unmount();
  });
});
