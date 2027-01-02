import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  buildCallReasonCard,
  buildCallSummaryLine,
  CALL_AFTERGLOW_MS,
  CALL_REJECT_COOLDOWN_MS,
  clearMissedCalls,
  createCallAfterglow,
  dismissMissedCall,
  isCallRejectCooldownActive,
  QUICK_REJECT_REASONS,
  readMissedCalls,
  readSavedCallSummaries,
  recordMissedCall,
  recordQuickReject,
  saveCallSummaryToMemories,
} from './callExperience';

describe('来电体验增强纯逻辑（callExperience）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2027, 0, 2, 20, 15, 0, 0));
    clearMissedCalls('alice');
    clearMissedCalls('bob');
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('来电理由卡：D15 脱敏时不泄露原话，正常时优先展示非敏感理由，缺省用来源内置理由', () => {
    // 脱敏（redacted=true）：绝不泄露原话和显式理由
    const redacted = buildCallReasonCard({
      source: 'amadeus',
      text: '你明天 9 点面试别忘了',
      explicitReason: '私有原因',
      redacted: true,
    });
    expect(redacted.label).toBe('主动来电');
    expect(redacted.reason).not.toContain('面试');
    expect(redacted.reason).not.toContain('私有原因');

    // 未脱敏且非敏感原文
    const normal = buildCallReasonCard({
      source: 'amadeus',
      text: '实验进度怎么样了？想听听你的声音',
      redacted: false,
    });
    expect(normal.reason).toContain('实验进度');

    // 含敏感词时回落来源内置理由，不泄露敏感信息
    const sensitive = buildCallReasonCard({
      source: 'reminder',
      text: '你的银行卡密码是 888888',
      redacted: false,
    });
    expect(sensitive.label).toBe('日程提醒');
    expect(sensitive.reason).not.toContain('888888');
    expect(sensitive.reason).not.toContain('密码');

    // 闹钟来源默认理由
    const alarm = buildCallReasonCard({ source: 'alarm', text: '有一通来电', redacted: false });
    expect(alarm.label).toBe('定时闹钟');
    expect(alarm.reason).toContain('闹钟');
  });

  it('快捷拒接理由覆盖 4 项、回执无施压，并按 profile 记录 7 天不追冷却', () => {
    expect(QUICK_REJECT_REASONS.map((r) => r.key)).toEqual(['busy', 'later', 'typing', 'notNeeded']);
    for (const r of QUICK_REJECT_REASONS) {
      expect(r.reply.length).toBeGreaterThan(0);
      expect(r.reply).not.toMatch(/难过|伤心|不理我|失望/);
    }

    const now = Date.now();
    const rec = recordQuickReject('busy', { now, profile: 'alice' });
    expect(rec.cooldownUntil).toBe(now + CALL_REJECT_COOLDOWN_MS);
    expect(isCallRejectCooldownActive(now + 1000, 'alice')).toBe(true);
    expect(isCallRejectCooldownActive(now + 1000, 'bob')).toBe(false);
    expect(isCallRejectCooldownActive(now + CALL_REJECT_COOLDOWN_MS + 1, 'alice')).toBe(false);
  });

  it('未接来电卡按 profile 隔离、按 occurrenceId 严格去重并支持忽略移除', () => {
    const first = recordMissedCall({
      occurrenceId: 'occ-1',
      source: 'amadeus',
      text: '喂？方便聊两句吗',
      profile: 'alice',
    });
    const dup = recordMissedCall({
      occurrenceId: 'occ-1',
      source: 'amadeus',
      text: '重复记录不应新增',
      profile: 'alice',
    });
    expect(first?.occurrenceId).toBe('occ-1');
    expect(dup?.reason).toBe(first?.reason);
    expect(dup?.reason).toBe('未接来电');
    expect(recordMissedCall({ profile: 'alice', occurrenceId: '密码 123456' })).toBeNull();
    expect(readMissedCalls('alice')).toHaveLength(1);
    expect(readMissedCalls('bob')).toHaveLength(0);

    recordMissedCall({
      occurrenceId: 'occ-2',
      source: 'alarm',
      text: '有一通来电',
      redacted: true,
      profile: 'alice',
    });
    expect(readMissedCalls('alice')).toHaveLength(2);

    dismissMissedCall('occ-1', 'alice');
    expect(readMissedCalls('alice').map((m) => m.occurrenceId)).toEqual(['occ-2']);
    expect(recordMissedCall({ profile: 'alice', occurrenceId: 'occ-1' })).toBeNull();
    expect(readMissedCalls('alice')).toHaveLength(1);
  });

  it('挂断后余韵：进行中通话不触发，15s 内可续聊，超时自动安静收起', () => {
    const onExpire = vi.fn();
    const glow = createCallAfterglow({
      durationMs: CALL_AFTERGLOW_MS,
      now: () => Date.now(),
      onExpire,
    });

    // 通话进行中绝不触发/中断
    expect(
      glow.start({
        endedAt: Date.now(),
        source: 'amadeus',
        outcome: 'ended',
        isInActiveCall: () => true,
      }),
    ).toBe(false);
    expect(glow.state.value.active).toBe(false);

    // 挂断后开启 15s 余韵
    const startedAt = Date.now() - 180_000;
    expect(
      glow.start({
        startedAt,
        endedAt: Date.now(),
        source: 'amadeus',
        outcome: 'ended',
      }),
    ).toBe(true);
    expect(glow.state.value.active).toBe(true);
    expect(glow.state.value.remainingSeconds).toBe(15);
    expect(glow.state.value.summary?.text).toContain('聊了 3 分钟');

    // 10s 内续聊可恢复并取消超时
    vi.advanceTimersByTime(10_000);
    expect(glow.state.value.remainingSeconds).toBe(5);
    const resumed = glow.resume();
    expect(resumed.resumed).toBe(true);
    expect(glow.state.value.active).toBe(false);
    vi.advanceTimersByTime(10_000);
    expect(onExpire).not.toHaveBeenCalled();

    // 再次开启，满 15s 自动收起
    glow.start({ endedAt: Date.now(), source: 'alarm', outcome: 'declined' });
    vi.advanceTimersByTime(CALL_AFTERGLOW_MS);
    expect(glow.state.value.active).toBe(false);
    expect(onExpire).toHaveBeenCalledOnce();
    glow.dispose();
  });

  it('通话一行小结脱敏且不含敏感原文，存回忆册仅使用陪伴档案白名单 kind', async () => {
    const clean = buildCallSummaryLine({
      startedAt: Date.now() - 180_000,
      endedAt: Date.now(),
      source: 'amadeus',
      outcome: 'ended',
      topicHint: '明天面试准备',
      occurrenceId: 'occ-clean',
    });
    expect(clean.text).toBe('📞 20:15 · 聊了 3 分钟 · 来自主动来电 · 明天面试准备');
    expect(clean.companionKind).toBe('answered');

    // 含敏感词或手机号的主题直接剔除，不进小结
    const sensitiveTopic = buildCallSummaryLine({
      startedAt: Date.now() - 60_000,
      endedAt: Date.now(),
      source: 'amadeus',
      outcome: 'ended',
      topicHint: '手机号 13812345678 密码 abc',
    });
    expect(sensitiveTopic.text).not.toContain('13812345678');
    expect(sensitiveTopic.text).not.toContain('密码');

    const recordActivity = vi.fn();
    const res = saveCallSummaryToMemories(clean, { recordActivity, profile: 'alice' });
    expect(res.ok).toBe(true);
    expect(await res.persisted).toBe(true);
    expect(recordActivity).toHaveBeenCalledWith('answered', clean.id, 3, clean.endedAt);
    expect(readSavedCallSummaries('alice')[0]?.text).toBe(clean.text);
    await saveCallSummaryToMemories(clean, { recordActivity, profile: 'alice' }).persisted;
    expect(recordActivity).toHaveBeenCalledOnce();
    expect(readSavedCallSummaries('alice')).toHaveLength(1);
  });

  it('存储失败回滚小结，未实际保存时不重复计入陪伴活动', async () => {
    const { kvStore } = await import('@/app/platform/kv');
    vi.spyOn(kvStore, 'set').mockRejectedValueOnce(new Error('quota'));
    const recordActivity = vi.fn();
    const summary = buildCallSummaryLine({ endedAt: 0, outcome: 'ended' });
    try {
      const res = saveCallSummaryToMemories(summary, { recordActivity, profile: 'bob' });
      const duplicate = saveCallSummaryToMemories(summary, { recordActivity, profile: 'bob' });
      expect(duplicate.persisted).toBe(res.persisted);
      expect(await res.persisted).toBe(false);
      expect(readSavedCallSummaries('bob')).toEqual([]);
      expect(recordActivity).not.toHaveBeenCalled();
    } finally {
      vi.restoreAllMocks();
    }
  });
});

it('忽略的发生号不复活，异常时间不落卡，回拨不延长余韵', () => {
  const first = vi.fn();
  const input = { profile: 'ignore', occurrenceId: 'id', text: '不保存的原话' };
  clearMissedCalls(input.profile);
  expect(recordMissedCall({ ...input, at: NaN }, first)).toBeNull();
  recordMissedCall(input, first);
  dismissMissedCall(input.occurrenceId, input.profile);
  expect(recordMissedCall(input, first)).toBeNull();
  expect(first).toHaveBeenCalledOnce();
  let now = 0;
  const glow = createCallAfterglow({ now: () => now });
  const ended = { endedAt: 0, outcome: 'ended' as const, occurrenceId: 'same' };
  expect(glow.start(ended)).toBe(true);
  expect(glow.start(ended)).toBe(false);
  now = -1;
  expect(glow.resume().resumed).toBe(false);
  expect(glow.state.value.active).toBe(false);
  expect(buildCallSummaryLine({ outcome: 'ended', startedAt: NaN, endedAt: Infinity }).text).not.toContain('NaN');
});
