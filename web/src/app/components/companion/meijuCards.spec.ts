// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import MemoryCallbackCard from '@/app/components/diary/MemoryCallbackCard.vue';
import DiaryCard from '@/app/components/diary/DiaryCard.vue';
import RelationshipCard from '@/app/components/relationship/RelationshipCard.vue';
import SmallThingsCard from './SmallThingsCard.vue';
import { getPrefs, setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import { isDiaryDayExcluded, listDiaries } from '@/app/services/diary/dailyDiary';
import { getRelationshipSummary, recordRelationshipEvent } from '@/app/services/relationship/relationship';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';

describe('第一批 UI 卡片组件（SmallThings / MemoryCallback / Relationship / Diary 2.0）', () => {
  afterEach(() => bindQuotes('', 0));
  beforeEach(() => {
    localStorage.clear();
    removeStorage('appPrefs');
    setActivePinia(createPinia());
  });

  it('RelationshipCard：展示等级、好感/信任数值与两枚图标，支持缺图文字回退与关闭展示', async () => {
    recordRelationshipEvent({
      type: 'promise-done',
      sourceId: 'p-ui-1',
      at: new Date(2027, 0, 2, 10, 0).getTime(),
      profile: 'rel-ui',
    });

    const wrapper = mount(RelationshipCard, { props: { profile: 'rel-ui' } });
    expect(wrapper.get('[data-testid="relationship-level-badge"]').text()).toContain('Lv.1');
    expect(wrapper.get('[data-testid="relationship-affinity"]').text()).toContain('2');
    expect(wrapper.get('[data-testid="relationship-trust"]').text()).toContain('5');
    expect(wrapper.get('[data-testid="relationship-heart-icon"]').attributes('src')).toBe(
      '/alpha8/meiju/heart-bond.webp',
    );
    expect(wrapper.get('[data-testid="relationship-trust-icon"]').attributes('src')).toBe(
      '/alpha8/meiju/trust-shield.webp',
    );

    // 缺图回退纯文字
    await wrapper.get('[data-testid="relationship-heart-icon"]').trigger('error');
    await wrapper.get('[data-testid="relationship-trust-icon"]').trigger('error');
    expect(wrapper.find('[data-testid="relationship-heart-icon"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="relationship-heart-fallback"]').text()).toBe('好感');
    expect(wrapper.get('[data-testid="relationship-trust-fallback"]').text()).toBe('信任');

    // 隐藏展示
    await wrapper.get('[data-testid="relationship-hide-btn"]').trigger('click');
    await flushPromises();
    expect(getPrefs().relationship).toBe(false);
    expect(wrapper.find('[data-testid="relationship-card"]').exists()).toBe(false);
    setPrefs({ relationship: true });
    wrapper.unmount();
  });

  it('SmallThingsCard：展示每日三件小事、每周与节日事件，完成写入真实活动并联动好感信任，支持隐藏', async () => {
    bindQuotes('st-ui', 0);
    const store = useCompanionStore();
    await store.control('resume');
    const newYear = new Date(2027, 0, 1, 14, 0);

    const wrapper = mount(SmallThingsCard, {
      props: { now: newYear, profile: contactProfile() },
    });
    await flushPromises();

    expect(wrapper.findAll('[data-testid="small-things-daily-list"] > li')).toHaveLength(3);
    expect(wrapper.find('[data-testid="small-things-weekly"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="small-things-festival"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="small-things-count"]').text()).toBe('0/3');

    // 完成第一件小事 -> 真实写入 companion activities
    const firstBtn = wrapper.find('[data-testid^="small-thing-complete-"]');
    await firstBtn.trigger('click');
    await flushPromises();
    expect(wrapper.get('[data-testid="small-things-count"]').text()).toBe('1/3');
    expect(store.state.activities?.some((a) => a.id.startsWith('smallthing-2027-01-01-'))).toBe(true);

    expect(getRelationshipSummary().totalPoints).toBe(4);
    // 隐藏开关
    await wrapper.get('[data-testid="small-things-hide-btn"]').trigger('click');
    await flushPromises();
    expect(getPrefs().smallThings).toBe(false);
    expect(wrapper.find('[data-testid="small-things-card"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('MemoryCallbackCard：无真实来源不渲染，有真实 1–3 天来源时展示并可核对来源、缺图回退及关闭不复活', async () => {
    const now = new Date(2027, 0, 5, 10, 0);
    const empty = mount(MemoryCallbackCard, {
      props: { now, profile: 'cb-ui', activities: [], diaries: [], promises: [] },
    });
    expect(empty.find('[data-testid="memory-callback-card"]').exists()).toBe(false);
    empty.unmount();

    const wrapper = mount(MemoryCallbackCard, {
      props: {
        now,
        profile: 'cb-ui',
        activities: [
          {
            id: 'act-real-1',
            kind: 'focus',
            at: new Date(2027, 0, 4, 15, 0).getTime(),
            result: 1800,
            day: '2027-01-04',
          },
        ],
        diaries: [],
        promises: [],
      },
    });
    expect(wrapper.find('[data-testid="memory-callback-card"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="memory-callback-text"]').text()).toContain('她想起了');
    expect(wrapper.get('[data-testid="memory-callback-source"]').text()).toContain('2027-01-04');
    expect(wrapper.get('[data-testid="memory-callback-source"]').text()).not.toContain('act-real-1');

    // 图标加载失败回退纯文字
    await wrapper.get('[data-testid="memory-callback-icon"]').trigger('error');
    expect(wrapper.get('[data-testid="memory-callback-icon-fallback"]').text()).toBe('记忆星图');

    // 关闭后立即消失且不复活
    await wrapper.get('[data-testid="memory-callback-dismiss-btn"]').trigger('click');
    await flushPromises();
    expect(wrapper.find('[data-testid="memory-callback-card"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('DiaryCard 2.0：展示结构化标签、「她今天记住了什么」人类可读来源，并支持「今日不记」排除', async () => {
    const store = useCompanionStore();
    await store.control('resume');
    const now = new Date(2027, 0, 2, 21, 0);
    recordActivity('focus', 'focus-secret-id-88', 1800, new Date(2027, 0, 2, 14, 0).getTime());
    await flushPromises();

    const wrapper = mount(DiaryCard, {
      props: { now, profile: 'd2-ui' },
      global: { stubs: { teleport: true } },
    });
    await flushPromises();

    expect(wrapper.get('[data-testid="diary-tags"]').text()).toContain('#专注陪伴');
    const remembered = wrapper.get('[data-testid="diary-remembered"]').text();
    expect(remembered).toContain('她今天记住了什么');
    expect(remembered).toContain('30 分钟');
    expect(remembered).not.toContain('focus-secret-id-88');

    // 已有正文须确认后才能移除，取消时不排除这一天。
    await wrapper.get('[data-testid="diary-exclude-day-btn"]').trigger('click');
    expect(isDiaryDayExcluded('2027-01-02', { profile: 'd2-ui' })).toBe(false);
    expect(wrapper.find('[data-testid="diary-lines"]').exists()).toBe(true);
    await wrapper.findAll('button').find(b => b.text() === '取消')!.trigger('click');
    expect(listDiaries({ profile: 'd2-ui' })).toHaveLength(1);
    await wrapper.get('[data-testid="diary-exclude-day-btn"]').trigger('click');
    const confirm = wrapper.findAll('button').find(b => b.text() === '删掉' && !b.attributes('data-testid'));
    await confirm!.trigger('click');
    await flushPromises();
    expect(isDiaryDayExcluded('2027-01-02', { profile: 'd2-ui' })).toBe(true);
    expect(wrapper.find('[data-testid="diary-lines"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="diary-empty"]').text()).toContain('不记入日记');
    wrapper.unmount();
  });

  it('翻看昨天的日记时选择今日不记，保留昨天的原文和来源', async () => {
    bindQuotes('diary-history', 0);
    const store = useCompanionStore();
    await store.control('resume');
    await recordActivity('focus', 'yesterday', 1200, +new Date(2027, 0, 1, 14));
    const wrapper = mount(DiaryCard, { props: { now: new Date(2027, 0, 2, 9) } });
    await flushPromises();
    expect(wrapper.get('[data-testid="diary-lines"]').text()).toContain('20 分钟');
    await wrapper.get('[data-testid="diary-exclude-day-btn"]').trigger('click');
    expect(isDiaryDayExcluded('2027-01-02')).toBe(true);
    expect(isDiaryDayExcluded('2027-01-01')).toBe(false);
    expect(listDiaries()).toMatchObject([{ day: '2027-01-01', sourceActivityIds: ['yesterday'] }]);
    expect(wrapper.get('[data-testid="diary-lines"]').text()).toContain('20 分钟');
    wrapper.unmount();
  });
});
