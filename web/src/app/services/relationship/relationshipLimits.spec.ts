// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import { bindQuotes, contactProfile } from '@/app/platform/quoteProjection';
import { profilePort } from '@/app/platform/profile';
import { sessionProgress, useCompanionStore } from '@/app/stores/companion';
import {
  awardRelationshipEvent, getRelationshipSummary, loadRelationshipState, recordRelationshipActivity,
  recordRelationshipEvent, RELATIONSHIP_EVENT_RULES, type RelationshipEventType,
} from './relationship';

const profile = 'limits';
const at = +new Date(2027, 0, 2, 12);
const pet = { type: 'pet' as const, profile, sourceId: 'pet-1', at };

beforeEach(() => {
  localStorage.clear();
  setActivePinia(createPinia());
});
afterEach(() => {
  vi.unstubAllGlobals();
  profilePort.value = undefined;
  bindQuotes('', 0);
});

it('跨零点也必须等到冷却结束，回拨和无效事件都不增加分值', () => {
  const start = +new Date(2027, 0, 1, 23, 59);
  const end = start + RELATIONSHIP_EVENT_RULES.pet.cooldownMs;
  expect(recordRelationshipEvent({ ...pet, at: start }).accepted).toBe(true);
  for (const time of [start - 1, start, end - 1]) {
    expect(recordRelationshipEvent({ ...pet, sourceId: 'pet-2', at: time }).reason).toBe('cooldown');
  }
  expect(recordRelationshipEvent({ ...pet, sourceId: 'pet-2', at: end }).accepted).toBe(true);
  for (const time of [NaN, Infinity, -1, 0, 1.5, Number.MAX_SAFE_INTEGER]) {
    expect(recordRelationshipEvent({ ...pet, at: time }).reason).toBe('invalid-input');
  }
  expect(getRelationshipSummary({ profile })).toMatchObject({ totalEvents: 2, affinity: 4, trust: 2 });
});

it('每日总点数封顶 40，最后一次只记余量，超出部分不会补记', () => {
  const send = (type: RelationshipEventType, i: number) => recordRelationshipEvent({
    type, sourceId: 'limited-' + i, profile, at: at + i * 600_000,
  });
  for (let i = 0; i < 5; i++) expect(send('promise-done', i).accepted).toBe(true);
  expect(send('focus', 5)).toMatchObject({ accepted: true, affinityDelta: 2, trustDelta: 3 });
  expect(send('pet', 6).reason).toBe('daily-cap');
  expect(getRelationshipSummary({ profile })).toMatchObject({ totalEvents: 6, totalPoints: 40 });
});

it('保留 500 次前的幂等键，单项满值后每日仍限 15 次，隔月和回拨不扣分', () => {
  for (let i = 0; i < 501; i++) {
    const when = +new Date(2025, 0, 1 + Math.floor(i / 6), 8, (i % 6) * 10);
    expect(recordRelationshipEvent({ ...pet, sourceId: 'pet-' + i, at: when }).accepted).toBe(true);
  }
  expect(recordRelationshipEvent({ ...pet, sourceId: 'pet-0' }).reason).toBe('duplicate');
  const batch: RelationshipEventType[] = [
    'pet', 'pet', 'pet', 'pet', 'pet', 'pet', 'listen-music', 'listen-music', 'listen-music', 'listen-music',
    'minigame', 'minigame', 'minigame', 'minigame', 'minigame',
  ];
  batch.forEach((type, i) => expect(recordRelationshipEvent({
    profile, type, sourceId: 'after-' + i, at: at + i * 600_000,
  })).toMatchObject({ accepted: true, affinityDelta: 0 }));
  expect(recordRelationshipEvent({ ...pet, sourceId: 'extra', type: 'letter', at: at + 16 * 600_000 }).reason).toBe('daily-cap');
  expect(getRelationshipSummary({ profile })).toMatchObject({ totalEvents: 516, affinity: 1000, trust: 525 });
});

it('主记录损坏后按同档案备份保留冷却、幂等与分值，读写失败不会报告成功', () => {
  const saved = recordRelationshipEvent(pet).state;
  const key = 'amadeus.relationship.v1.' + profile;
  for (const broken of ['{', JSON.stringify({ ...saved, processedSourceIds: [] }),
    JSON.stringify({ ...saved, lastEventAtByType: {} }), JSON.stringify({ ...saved, dailyStatsByDay: {} })]) {
    localStorage.setItem(key, broken);
    expect(loadRelationshipState({ profile })).toMatchObject({ recovered: true, state: saved });
    expect(recordRelationshipEvent(pet).reason).toBe('duplicate');
    expect(recordRelationshipEvent({ ...pet, sourceId: 'later' }).reason).toBe('cooldown');
  }
  const setItem = vi.fn(() => { throw Error('quota'); });
  const storage = { setItem, getItem: () => { throw Error('disabled'); } };
  expect(recordRelationshipEvent({ ...pet, storage }).reason).toBe('storage');
  expect(setItem).not.toHaveBeenCalled();
  expect(recordRelationshipEvent({ ...pet, storage: { setItem, getItem: () => null } }).reason).toBe('storage');
  expect(recordRelationshipEvent({ ...pet, profile: '' }).accepted).toBe(false);
  expect(getRelationshipSummary({ profile })).toMatchObject({ affinity: 2, trust: 1 });
});

it('主记录只丢失当日统计也须恢复备份，不能重新领取当日额度', () => {
  const send = (i: number) => recordRelationshipEvent({ ...pet, sourceId: 'today-' + i, at: at + i * 300_000 });
  expect(recordRelationshipEvent({ ...pet, at: at - 86_400_000 }).accepted).toBe(true);
  for (let i = 0; i < 6; i++) expect(send(i).accepted).toBe(true);
  const saved = loadRelationshipState({ profile }).state;
  const broken = structuredClone(saved);
  delete broken.dailyStatsByDay['2027-01-02'];
  localStorage.setItem('amadeus.relationship.v1.' + profile, JSON.stringify(broken));
  expect(send(6)).toMatchObject({ accepted: false, reason: 'daily-cap', state: saved });
});

it('两份存档均损坏时不会把错误的分数或冷却字段继续写回', () => {
  for (const key of ['amadeus.relationship.v1.', 'amadeus.relationship.backup.v1.']) {
    localStorage.setItem(key + profile, JSON.stringify({ version: 1, affinity: 999, trust: 222 }));
  }
  expect(loadRelationshipState({ profile })).toMatchObject({ recovered: true, state: { affinity: 0, trust: 0 } });
  expect(recordRelationshipEvent(pet).accepted).toBe(true);
  expect(getRelationshipSummary({ profile })).toMatchObject({ recovered: false, affinity: 2, trust: 1 });
});

it('切换主体后晚到的宿主回执不进入新档案，也不能凭旧会话继续计分', async () => {
  bindQuotes('account-a/one', 0);
  const first = contactProfile();
  const client = sessionProgress();
  let release!: () => void;
  const delay = new Promise<void>(resolve => { release = resolve; });
  profilePort.value = async <T>(action: string, args?: Record<string, unknown>) => {
    if (action === 'settle') await delay;
    return client<T>(action, args);
  };
  const store = useCompanionStore();
  await store.refresh();
  await store.control('resume');
  const pending = recordRelationshipActivity('pet', 'pet', 'delayed', 1, at);
  bindQuotes('account-b/two', 0);
  release();
  expect(await pending).toBe(false);
  expect(store.persistent).toBe(false);
  expect(store.state.activities).toEqual([]);
  expect(getRelationshipSummary().totalEvents).toBe(0);
  expect(getRelationshipSummary({ profile: first }).totalEvents).toBe(0);
});

it('多窗口等待锁期间固定最初的账号和来源，重复请求仅结算一次', async () => {
  bindQuotes('first', 0);
  const first = contactProfile();
  const request = vi.fn(async (_key: string, apply: () => unknown) => {
    await Promise.resolve();
    return apply();
  });
  vi.stubGlobal('navigator', { locks: { request } });
  const send = () => awardRelationshipEvent({ type: 'letter', sourceId: 'letter:one', at });
  const pending = [send(), send()];
  bindQuotes('second', 0);
  const results = await Promise.all(pending);
  expect(request).toHaveBeenCalledTimes(2);
  expect(results.map(result => result.accepted)).toEqual([true, false]);
  expect(getRelationshipSummary().totalEvents).toBe(0);
  expect(getRelationshipSummary({ profile: first }).totalEvents).toBe(1);
});
