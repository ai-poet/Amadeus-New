// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import LetterBox from '@/app/components/letters/LetterBox.vue';
import { activityOwner } from '@/app/platform/profile';
import { setPrefs } from '@/app/platform/prefs';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { deleteDiary, ensureRecentDiary } from '@/app/services/diary/dailyDiary';
import { settleMinigameRound } from '@/app/services/minigames/minigameProgress';
import { addPromise, toggleDone } from '@/app/services/notebook/promiseBook';
import { useCompanionStore } from '@/app/stores/companion';
import { resetFocusRuntimeForTests, useAmFocusStore } from '@/app/stores/focus';
import { getRelationshipSummary, loadRelationshipState, recordRelationshipActivity } from './relationship';

const at = +new Date(2027, 0, 2, 10);

function rejectWrites(prefix: string) {
  const original = localStorage;
  const fail = vi.fn(() => { throw Error('quota'); });
  vi.stubGlobal('localStorage', {
    getItem: original.getItem.bind(original),
    removeItem: original.removeItem.bind(original),
    setItem(key: string, value: string) {
      if (key.startsWith(prefix)) return fail();
      original.setItem(key, value);
    },
  });
  return fail;
}

describe('关系计分在真实行为完成后结算', () => {
  beforeEach(() => {
    localStorage.clear();
    setActivePinia(createPinia());
    bindQuotes('account-a/agent-a', 0);
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    resetFocusRuntimeForTests();
    activityOwner.value = '';
    bindQuotes('', 0);
    vi.restoreAllMocks();
  });

  it('首条互动等授权和档案回执，暂停、拒绝、重复及切档不串分，关闭展示不影响行为', async () => {
    setPrefs({ relationship: false });
    const store = useCompanionStore();
    await store.refresh();
    const first = contactProfile();
    await recordRelationshipActivity('pet', 'pet', 'pet-one', 1, at);
    expect(store.awaitingConsent).toBe(true);
    expect(getRelationshipSummary().totalEvents).toBe(0);
    await store.control('resume');
    expect(store.state.activities?.map(a => a.id)).toEqual(['pet-one']);
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 2, trust: 1 });
    expect(await recordRelationshipActivity('pet', 'pet', 'pet-one', 1, at + 600_000)).toBe(false);
    await store.control('pause');
    expect(await recordRelationshipActivity('pet', 'pet', 'pet-two', 1, at + 700_000)).toBe(false);
    bindQuotes('account-a/agent-b', 0);
    expect(contactProfile()).not.toBe(first);
    expect(getRelationshipSummary().totalEvents).toBe(0);
    await recordRelationshipActivity('pet', 'pet', 'pet-three', 1, at);
    await store.control('close');
    await store.control('resume');
    expect(store.state.activities).toEqual([]);
    expect(getRelationshipSummary().totalEvents).toBe(0);
    bindQuotes('account-a/agent-a', 0);
    expect(contactProfile()).toBe(first);
    expect(getRelationshipSummary().totalEvents).toBe(1);
  });

  it('专注中断、跨主体到点都不计分，本人完成一轮只结算一次', async () => {
    const store = useCompanionStore();
    await store.control('resume');
    activityOwner.value = 'first';
    const focus = useAmFocusStore();
    focus.start({ now: at, focusMinutes: 1 });
    focus.stop(at + 20_000);
    focus.start({ now: at + 30_000, focusMinutes: 1 });
    activityOwner.value = 'second';
    focus.tick(at + 90_000);
    await flushPromises();
    expect(getRelationshipSummary().totalEvents).toBe(0);
    focus.start({ now: at + 120_000, focusMinutes: 1 });
    focus.tick(at + 180_000);
    focus.tick(at + 181_000);
    await flushPromises();
    expect(store.state.activities).toMatchObject([{ kind: 'focus', result: 60, at: at + 180_000 }]);
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 2, trust: 4 });
  });

  it('小游戏未完成或重复结算不加分，已有真实活动生成日记一次，删日记不减分', async () => {
    const store = useCompanionStore();
    await store.control('resume');
    settleMinigameRound({ game: 'adventure', roundId: 'incomplete', now: () => at });
    await flushPromises();
    expect(getRelationshipSummary().totalEvents).toBe(0);
    for (const time of [at, at + 600_000]) {
      settleMinigameRound({ game: 'ttt', roundId: 'completed', now: () => time });
      await flushPromises();
    }
    expect(store.state.activities).toHaveLength(1);
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 3, trust: 2 });
    const input = { now: new Date(2027, 0, 2, 21), activities: store.state.activities!, enabled: true };
    expect(ensureRecentDiary(input)?.sourceActivityIds).toEqual(['minigame-ttt-completed']);
    ensureRecentDiary(input);
    expect(deleteDiary('2027-01-02')).toBe(true);
    expect(ensureRecentDiary(input)).toBeNull();
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 2, affinity: 5, trust: 4 });
  });

  it('未确认和写入失败的承诺不加分，撤销后再完成也不重复，关系存储不留原话', () => {
    const opts = { now: () => at };
    const input = { kind: 'userPromise' as const, source: 'chat' as const, text: '只在原小本本里出现' };
    const proposed = addPromise({ ...input, confirmation: 'proposed' }, opts);
    toggleDone(proposed.id, opts);
    const promised = addPromise(input, opts);
    const rejected = rejectWrites('amadeus.notebook.promises.');
    expect(toggleDone(promised.id, opts)).toBeNull();
    expect(rejected).toHaveBeenCalledOnce();
    vi.unstubAllGlobals();
    expect(getRelationshipSummary().totalEvents).toBe(0);
    expect(toggleDone(promised.id, opts)?.done).toBe(true);
    expect(toggleDone(promised.id, opts)?.done).toBe(false);
    expect(toggleDone(promised.id, { now: () => at + 86_400_000 })?.done).toBe(true);
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 2, trust: 5 });
    expect(JSON.stringify(loadRelationshipState())).not.toContain(input.text);
  });

  it('本机时钟回拨到承诺创建之前时，不能给时间矛盾的完成记录加分', () => {
    const item = addPromise({ kind: 'userPromise', text: '整理笔记' }, { now: () => at });
    toggleDone(item.id, { now: () => at - 1 });
    expect(getRelationshipSummary().totalEvents).toBe(0);
  });

  it('留言必须真正保存后才计分，关系只记来源 ID', async () => {
    setPrefs({ letters: true });
    const wrapper = mount(LetterBox);
    const text = '今天完成了手头的任务';
    await wrapper.get('[data-testid="letter-draft-input"]').setValue(text);
    const submit = wrapper.get('[data-testid="letter-submit-btn"]');
    const rejected = rejectWrites('amadeus.letters.');
    await submit.trigger('click');
    expect(rejected).toHaveBeenCalledOnce();
    vi.unstubAllGlobals();
    expect(getRelationshipSummary().totalEvents).toBe(0);
    await submit.trigger('click');
    await flushPromises();
    expect(getRelationshipSummary()).toMatchObject({ totalEvents: 1, affinity: 2, trust: 3 });
    expect(JSON.stringify(loadRelationshipState())).not.toContain(text);
    wrapper.unmount();
  });
});
