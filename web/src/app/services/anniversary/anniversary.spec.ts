// @vitest-environment happy-dom
import { defineComponent, ref } from 'vue';
import { bindQuotes } from '@/app/platform/quoteProjection';
import { useCompanionStore } from '@/app/stores/companion';
import { useMeetingAnniversary } from './useMeetingAnniversary';
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, describe, expect, it } from 'vitest';
import { setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import AnniversaryCard from '@/app/components/anniversary/AnniversaryCard.vue';
import { buildTimeline } from '@/app/services/diary/memoryBook';
import type { Activity } from '@/app/stores/companion';
import {
  buildRoutineGreeting,
  evaluateTodayAnniversaries,
  getActiveFestival,
  getTodayOnceAnniversaryPrompt,
  markAnniversarySeen,
  toAnniversaryTimelineCard,
} from './anniversary';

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
  };
}

describe('B4「纪念日与共同回忆」纯逻辑模块', () => {
  it('当天命中一次、同天不重复、跨天或跨时区进入新本地日后重新评估', () => {
    const storage = createMemoryStorage();
    const activities: Activity[] = [
      { id: 'a1', kind: 'answered', at: new Date(2026, 8, 25, 10, 0).getTime(), result: 1, day: '2026-09-25' },
    ];
    // 2026-09-25 算第 1 天，2027-01-02 为第 100 天（即使中间 98 天完全空白也不清零！）
    const day100 = new Date(2027, 0, 2, 10, 0);

    const first = getTodayOnceAnniversaryPrompt({
      activities,
      now: day100,
      localDayOverride: '2027-01-02',
      profile: 'p1',
      storage,
      enabled: true,
      markSeen: true,
    });
    expect(first).not.toBeNull();
    expect(first!.moment.title).toContain('认识第 100 天');

    // 同日再次查询：不再重复提醒
    const repeat = getTodayOnceAnniversaryPrompt({
      activities,
      now: new Date(2027, 0, 2, 19, 0),
      localDayOverride: '2027-01-02',
      profile: 'p1',
      storage,
      enabled: true,
      markSeen: true,
    });
    expect(repeat).toBeNull();

    // 跨天或跨时区进入 2027-01-03（仍在元旦节日期内），新的一天可再次评估
    const nextDay = getTodayOnceAnniversaryPrompt({
      activities,
      now: new Date(2027, 0, 3, 9, 0),
      localDayOverride: '2027-01-03',
      profile: 'p1',
      storage,
      enabled: true,
      markSeen: true,
    });
    expect(nextDay).toBeNull(); // 节日只在主动打开卡片时出现
  });

  it('无活动数据绝不编造认识天数或首次事件，关闭开关绝不提醒', () => {
    const storage = createMemoryStorage();
    // 普通非节日日期（2027-03-10）且无活动
    const plainHits = evaluateTodayAnniversaries({
      activities: [],
      now: new Date(2027, 2, 10, 14, 0),
      localDayOverride: '2027-03-10',
      enabled: true,
    });
    expect(plainHits).toHaveLength(0);

    // 即使有首次来电、首次听歌、首次猜题，关闭提醒后也必须返回空
    const activities: Activity[] = [
      { id: 'c1', kind: 'answered', at: new Date(2027, 2, 10, 9, 0).getTime(), result: 1, day: '2027-03-10' },
      { id: 'm1', kind: 'music', at: new Date(2027, 2, 10, 10, 0).getTime(), result: 180, day: '2027-03-10' },
      { id: 'e1', kind: 'egg', at: new Date(2027, 2, 10, 11, 0).getTime(), result: 1, day: '2027-03-10' },
    ];
    expect(
      evaluateTodayAnniversaries({
        activities,
        now: new Date(2027, 2, 10, 12, 0),
        localDayOverride: '2027-03-10',
        enabled: false,
      }),
    ).toHaveLength(0);

    const at = new Date(2027, 2, 10, 12, 0);
    expect(evaluateTodayAnniversaries({ activities, now: at, enabled: true }).map(h => h.title))
      .toEqual(['第一次接听来电', '第一次一起听歌']);
    activities.push({ ...activities[1], id: 'playlist-complete-1' }, { ...activities[2], id: 'quiz-correct-1' });
    const timeline = buildTimeline({ activities, now: at, diaries: [] });
    expect(timeline.map(t => t.title)).toEqual(expect.arrayContaining(['第一次猜对题', '第一次一起听完歌单']));
    expect(buildTimeline({ activities, now: at, diaries: [], hiddenIds: ['activity:quiz-correct-1'] })
      .some(t => t.title === '第一次猜对题')).toBe(false);
    const hiddenIds = new Set(['milestone:first-guess', 'activity:playlist-complete-1', 'milestone:first-call']);
    expect(evaluateTodayAnniversaries({ activities, now: at, enabled: true, hiddenIds }).map(h => h.title))
      .toEqual(['第一次一起听歌']);
    expect(evaluateTodayAnniversaries({ activities, now: at, enabled: true, hiddenIds: new Set(['*']) })).toEqual([]);
    const yearly = evaluateTodayAnniversaries({ activities, now: new Date(2030, 2, 10), enabled: true });
    expect(yearly.some(h => h.line.includes('去年'))).toBe(false);
    expect(yearly[0].title).toContain('3 周年');
    expect(evaluateTodayAnniversaries({ activities: [], now: new Date(2027, 0, 1), enabled: true })).toEqual([]);
    expect(evaluateTodayAnniversaries({ activities, localDayOverride: '2027-02-30', enabled: true })).toEqual([]);
    const hits = evaluateTodayAnniversaries({
      activities,
      now: new Date(2027, 2, 10, 12, 0),
      localDayOverride: '2027-03-10',
      enabled: true,
    });
    expect(hits.map((h) => h.title)).toEqual(
      expect.arrayContaining(['第一次接听来电', '第一次一起听歌', '第一次猜对题', '第一次一起听完歌单']),
    );

    const card = toAnniversaryTimelineCard(hits[0], Date.now());
    expect(card.kind).toBe('milestone');
    expect(card.day).toBe('2027-03-10');
    expect(markAnniversarySeen('2027-03-10', { profile: 'p1', storage })).toBe(true);
  });

  it('按用户真实作息调整问候，节日返回圣诞皮肤提示或文字彩蛋而不新画皮肤', () => {
    const nightActivities: Activity[] = [
      { id: 'n1', kind: 'focus', at: new Date(2027, 0, 1, 23, 10).getTime(), result: 600, day: '2027-01-01' },
      { id: 'n2', kind: 'music', at: new Date(2027, 0, 2, 23, 30).getTime(), result: 300, day: '2027-01-02' },
      { id: 'n3', kind: 'egg', at: new Date(2027, 0, 3, 0, 15).getTime(), result: 1, day: '2027-01-03' },
    ];
    const nightGreet = buildRoutineGreeting({ activities: nightActivities, now: new Date(2027, 0, 3, 23), localHourOverride: 23 });
    expect(nightGreet.routine).toBe('night-owl');
    expect(nightGreet.greeting).toContain('夜里安静');

    const xmas = getActiveFestival('2026-12-25');
    expect(xmas?.skinHint).toBe('christmas');
    expect(getActiveFestival('2027-05-12')).toBeNull();
  });
});

describe('B4 AnniversaryCard.vue 组件与 J 组节日纸饰撤饰联动', () => {
  beforeEach(() => {
    setActivePinia(createPinia());
    localStorage.clear();
    removeStorage('appPrefs');
    setPrefs({ anniversaryReminders: true });
  });

  it('元旦活动期内用户主动打开节日问候卡才叠加 J 组冬铃角花与纪念印，关闭立即撤饰', async () => {
    const wrapper = mount(AnniversaryCard, {
      props: {
        now: new Date(2027, 0, 2, 10, 0),
        activities: [
          { id: 'a1', kind: 'music', at: new Date(2027, 0, 2, 9, 0).getTime(), result: 200, day: '2027-01-02' },
        ],
      },
    });
    // 未主动打开节日问候卡前不叠加 J 组装饰
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(false);

    // 主动打开节日问候卡后叠加 J 组
    await wrapper.get('[data-testid="festival-greeting-toggle"]').trigger('click');
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(true);

    // 关闭问候卡后立即撤两件
    await wrapper.get('[data-testid="festival-greeting-toggle"]').trigger('click');
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(false);
    wrapper.unmount();
  });
});

it('舞台实际挂载时等待空闲，展示即记为已看，停用立即撤下且同日不再出现', async () => {
  setActivePinia(createPinia());
  setPrefs({ anniversaryReminders: true });
  bindQuotes('meeting-test', Date.now() + 60_000);
  const store = useCompanionStore();
  await store.control('resume');
  const at = Date.now();
  const { recordActivity } = await import('@/app/stores/companion');
  recordActivity('egg', 'minigame-twenty-q-solved-meeting', 1, at);
  await flushPromises();
  const blocked = ref(true);
  const Meeting = defineComponent({
    setup: () => useMeetingAnniversary(() => blocked.value),
    template: '<p v-if="notice">{{ notice.moment.title }}</p>',
  });
  const wrapper = mount(Meeting);
  await flushPromises();
  expect(wrapper.text()).toBe('');
  blocked.value = false;
  await flushPromises();
  expect(wrapper.text()).toBe('第一次猜对题');
  setPrefs({ anniversaryReminders: false });
  await flushPromises();
  expect(wrapper.text()).toBe('');
  wrapper.unmount();
  setPrefs({ anniversaryReminders: true });
  const second = mount(Meeting);
  await flushPromises();
  expect(second.text()).toBe('');
  second.unmount();
  bindQuotes('', 0);
});

it('本次见面没有纪念日时，随后完成的活动要到下次见面才提及', async () => {
  setActivePinia(createPinia());
  setPrefs({ anniversaryReminders: true });
  bindQuotes('meeting-snapshot-test', Date.now() + 60_000);
  await useCompanionStore().control('resume');
  const blocked = ref(false);
  const Meeting = defineComponent({
    setup: () => useMeetingAnniversary(() => blocked.value),
    template: '<p v-if="notice">{{ notice.moment.title }}</p>',
  });
  const wrapper = mount(Meeting);
  await flushPromises();
  blocked.value = true;
  const { recordActivity } = await import('@/app/stores/companion');
  recordActivity('answered', 'new-call');
  await flushPromises();
  blocked.value = false;
  await flushPromises();
  expect(wrapper.text()).toBe('');
  wrapper.unmount();
  const next = mount(Meeting);
  await flushPromises();
  expect(next.text()).toBe('第一次接听来电');
  next.unmount();
  bindQuotes('', 0);
});
