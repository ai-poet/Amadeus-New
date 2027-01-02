// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import {
  GLOBAL_DAILY_EVENT_CAP,
  GLOBAL_DAILY_POINTS_CAP,
  INITIAL_AFFINITY,
  INITIAL_TRUST,
  MAX_AFFINITY,
  MAX_TRUST,
  RELATIONSHIP_EVENT_RULES,
  RELATIONSHIP_LEVELS,
  computeRelationshipLevel,
  getRelationshipSummary,
  loadRelationshipState,
  recordRelationshipEvent,
} from './relationship';

describe('好感与信任数值模块 relationship', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('初始值固定为导出的常量，等级与进度计算准确', () => {
    const summary = getRelationshipSummary({ profile: 'fresh' });
    expect(summary.affinity).toBe(INITIAL_AFFINITY);
    expect(summary.trust).toBe(INITIAL_TRUST);
    expect(summary.level).toBe(1);
    expect(summary.title).toBe(RELATIONSHIP_LEVELS[0].title);
    expect(summary.progressRatio).toBe(0);
    expect(summary.heartIcon.path).toBe('/alpha8/meiju/heart-bond.webp');
    expect(summary.trustIcon.path).toBe('/alpha8/meiju/trust-shield.webp');

    // 缺图回退纯文字
    const fallback = getRelationshipSummary({ profile: 'fresh', iconAvailable: () => false });
    expect(fallback.heartIcon.path).toBeNull();
    expect(fallback.heartIcon.textOnly).toBe(true);
    expect(fallback.trustIcon.path).toBeNull();
    expect(fallback.trustIcon.textOnly).toBe(true);

    // 跨级与满级边界
    const mid = computeRelationshipLevel(10, 10);
    expect(mid.level).toBe(2);
    expect(mid.isMaxLevel).toBe(false);

    const max = computeRelationshipLevel(MAX_AFFINITY, MAX_TRUST);
    expect(max.level).toBe(RELATIONSHIP_LEVELS[RELATIONSHIP_LEVELS.length - 1].level);
    expect(max.isMaxLevel).toBe(true);
    expect(max.progressRatio).toBe(1);
    expect(max.nextLevelMin).toBeNull();
  });

  it('各真实事件按规则累加，且严格单调不减（无任何扣分/衰减路径）', () => {
    const base = new Date(2027, 0, 2, 10, 0, 0).getTime();
    let prevAffinity = INITIAL_AFFINITY;
    let prevTrust = INITIAL_TRUST;

    const types = Object.keys(RELATIONSHIP_EVENT_RULES) as Array<keyof typeof RELATIONSHIP_EVENT_RULES>;
    types.forEach((type, idx) => {
      const res = recordRelationshipEvent({
        type,
        sourceId: `src-${type}-1`,
        at: base + idx * 15 * 60_000,
        profile: 'alice',
      });
      expect(res.accepted).toBe(true);
      expect(res.affinityDelta).toBeGreaterThanOrEqual(0);
      expect(res.trustDelta).toBeGreaterThanOrEqual(0);
      expect(res.state.affinity).toBeGreaterThanOrEqual(prevAffinity);
      expect(res.state.trust).toBeGreaterThanOrEqual(prevTrust);
      prevAffinity = res.state.affinity;
      prevTrust = res.state.trust;
    });

    // 非法事件或空 sourceId 被拒绝且不扣分
    const invalid = recordRelationshipEvent({
      type: 'pet',
      sourceId: '   ',
      at: base + 999_999,
      profile: 'alice',
    });
    expect(invalid.accepted).toBe(false);
    expect(invalid.reason).toBe('invalid-input');
    expect(invalid.state.affinity).toBe(prevAffinity);
    expect(invalid.state.trust).toBe(prevTrust);
  });

  it('同 sourceId 严格幂等，冷却期内防刷，超每日上限被拦截', () => {
    const base = new Date(2027, 0, 2, 9, 0, 0).getTime();

    const first = recordRelationshipEvent({
      type: 'pet',
      sourceId: 'pet-1',
      at: base,
      profile: 'guard',
    });
    expect(first.accepted).toBe(true);

    // 重复 sourceId 幂等拒绝
    const dup = recordRelationshipEvent({
      type: 'pet',
      sourceId: 'pet-1',
      at: base + 60 * 60_000,
      profile: 'guard',
    });
    expect(dup.accepted).toBe(false);
    expect(dup.reason).toBe('duplicate');

    // 冷却期内不同 sourceId 拒绝（pet 冷却 5 分钟）
    const cool = recordRelationshipEvent({
      type: 'pet',
      sourceId: 'pet-2',
      at: base + 60_000,
      profile: 'guard',
    });
    expect(cool.accepted).toBe(false);
    expect(cool.reason).toBe('cooldown');

    // 超过冷却后通过，直到达到单日类型上限（pet dailyCap=6）
    for (let i = 2; i <= RELATIONSHIP_EVENT_RULES.pet.dailyCap; i++) {
      const ok = recordRelationshipEvent({
        type: 'pet',
        sourceId: `pet-ok-${i}`,
        at: base + i * 10 * 60_000,
        profile: 'guard',
      });
      expect(ok.accepted).toBe(true);
    }
    const capped = recordRelationshipEvent({
      type: 'pet',
      sourceId: 'pet-over-cap',
      at: base + 20 * 10 * 60_000,
      profile: 'guard',
    });
    expect(capped.accepted).toBe(false);
    expect(capped.reason).toBe('daily-cap');

    // 跨到次日可再次累积，且受全局每日上限保护
    const nextDay = new Date(2027, 0, 3, 8, 0, 0).getTime();
    let acceptedCount = 0;
    const pool = ['pet', 'poke', 'listen-music', 'minigame', 'promise-done', 'small-thing', 'letter', 'focus'] as const;
    for (let i = 0; i < 30; i++) {
      const t = pool[i % pool.length];
      const r = recordRelationshipEvent({
        type: t,
        sourceId: `day2-${i}`,
        at: nextDay + i * 15 * 60_000,
        profile: 'guard',
      });
      if (r.accepted) acceptedCount += 1;
    }
    expect(acceptedCount).toBeLessThanOrEqual(GLOBAL_DAILY_EVENT_CAP);
  });

  it('精确计入第 15 次的剩余点数，跨级进度、事件总数和点数都受限', () => {
    const profile = 'overall';
    const base = +new Date(2027, 0, 2, 8);
    const types = [
      'pet', 'pet', 'pet', 'pet', 'pet', 'pet', 'poke', 'poke', 'poke', 'poke',
      'small-thing', 'small-thing', 'small-thing', 'small-thing', 'diary',
    ] as const;
    for (const [i, type] of types.entries()) {
      const result = recordRelationshipEvent({ type, sourceId: 'event-' + i, at: base + i * 600_000, profile });
      expect(result.accepted).toBe(true);
      if (i === types.length - 1) expect(result.affinityDelta + result.trustDelta).toBe(2);
    }
    const summary = getRelationshipSummary({ profile });
    expect(summary).toMatchObject({
      totalEvents: GLOBAL_DAILY_EVENT_CAP, totalPoints: GLOBAL_DAILY_POINTS_CAP, level: 2,
      pointsIntoLevel: 20, pointsNeededForNext: 20, progressRatio: 0.5,
    });
    const event = { type: 'letter' as const, sourceId: 'extra', at: base + 16 * 600_000, profile };
    expect(recordRelationshipEvent(event).reason).toBe('daily-cap');
    expect(recordRelationshipEvent({ ...event, at: base + 86400_000 }).accepted).toBe(true);
    expect(getRelationshipSummary({ profile }).totalPoints).toBe(45);
  });

  it('超过 500 次仍阻止最早的来源重复计分，回拨和无效时间不绕过保护', () => {
    const profile = 'history';
    const first = +new Date(2025, 0, 1, 8);
    for (let i = 0; i < 501; i++) {
      const at = +new Date(2025, 0, 1 + Math.floor(i / 4), 8, 10 * (i % 4));
      expect(recordRelationshipEvent({ type: 'poke', profile, sourceId: 'poke-' + i, at }).accepted).toBe(true);
    }
    const event = { type: 'poke' as const, profile, sourceId: 'new', at: first };
    expect(recordRelationshipEvent(event).reason).toBe('cooldown');
    expect(recordRelationshipEvent({ ...event, type: 'letter' }).reason).toBe('daily-cap');
    expect(recordRelationshipEvent({ ...event, at: NaN }).reason).toBe('invalid-input');
    expect(recordRelationshipEvent({ ...event, type: 'pet', sourceId: 'poke-0', at: first + 200 * 86400_000 }).reason).toBe('duplicate');
    expect(getRelationshipSummary({ profile })).toMatchObject({ totalEvents: 501, affinity: 501, trust: 0 });
  });

  it('主存档 JSON 或防重字段损坏时用备份保留进度，读写失败不报告成功', () => {
    const profile = 'recover';
    const event = { type: 'pet' as const, sourceId: 'first', at: +new Date(2027, 0, 1), profile };
    const first = recordRelationshipEvent(event);
    const key = 'amadeus.relationship.v1.' + profile;
    for (const raw of ['{', JSON.stringify({ ...first.state, processedSourceIds: [] }),
      JSON.stringify({ ...first.state, affinity: 0 }), JSON.stringify({ ...first.state, updatedAt: 1 })]) {
      localStorage.setItem(key, raw);
      expect(loadRelationshipState({ profile })).toMatchObject({ recovered: true, state: first.state });
      expect(recordRelationshipEvent(event).reason).toBe('duplicate');
    }
    const next = { ...event, sourceId: 'second', at: event.at + 300_000 };
    let writes = 0;
    const fail = () => { throw Error('storage'); };
    const setItem = () => { writes++; fail(); };
    expect(recordRelationshipEvent({ ...next, storage: { getItem: fail, setItem } }).reason).toBe('storage');
    expect(writes).toBe(0);
    expect(recordRelationshipEvent({ ...next, storage: { getItem: key => localStorage.getItem(key), setItem } }))
      .toMatchObject({ accepted: false, reason: 'storage', state: first.state });
    expect(writes).toBe(1);
    expect(recordRelationshipEvent(next).accepted).toBe(true);
    expect(getRelationshipSummary({ profile })).toMatchObject({ recovered: false, affinity: 4, trust: 2 });
  });

  it('按 profile 严格隔离，支持持久化与损坏数据安全恢复', () => {
    const at = new Date(2027, 0, 2, 12, 0, 0).getTime();
    recordRelationshipEvent({ type: 'promise-done', sourceId: 'p1', at, profile: 'user-a' });

    const a = getRelationshipSummary({ profile: 'user-a' });
    const b = getRelationshipSummary({ profile: 'user-b' });
    expect(a.affinity).toBe(RELATIONSHIP_EVENT_RULES['promise-done'].affinity);
    expect(a.trust).toBe(RELATIONSHIP_EVENT_RULES['promise-done'].trust);
    expect(b.affinity).toBe(INITIAL_AFFINITY);
    expect(b.trust).toBe(INITIAL_TRUST);

    // 模拟 JSON 损坏
    localStorage.setItem('amadeus.relationship.v1.broken', '{not-json');
    const broken = loadRelationshipState({ profile: 'broken' });
    expect(broken.recovered).toBe(true);
    expect(broken.state.affinity).toBe(INITIAL_AFFINITY);
    expect(broken.state.trust).toBe(INITIAL_TRUST);

    // 模拟负值篡改
    localStorage.setItem('amadeus.relationship.v1.neg', JSON.stringify({ affinity: -50, trust: -10 }));
    const neg = loadRelationshipState({ profile: 'neg' });
    expect(neg.recovered).toBe(true);
    expect(neg.state.affinity).toBe(INITIAL_AFFINITY);
    expect(neg.state.trust).toBe(INITIAL_TRUST);
  });
});
