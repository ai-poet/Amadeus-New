import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createInnerOsController,
  createInnerOsState,
  INNER_OS_DEFAULT_CONFIG,
  INNER_OS_LINES,
  INNER_OS_MAX_RUNES,
  pickInnerOs,
  shouldShowInnerOs,
  type InnerOsContext,
  type InnerOsScene,
} from './innerOs';

const BASE_CTX: InnerOsContext = {
  enabled: true,
  muted: false,
  speaking: false,
  recording: false,
  inCall: false,
  focusing: false,
};

describe('内心 OS 小气泡纯逻辑（innerOs）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2027, 0, 2, 12, 0, 0, 0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('所有场景内置想法均 <= 18 字且无空串', () => {
    for (const scene of ['pet', 'poke', 'retone', 'idle'] as InnerOsScene[]) {
      const lines = INNER_OS_LINES[scene];
      expect(lines.length).toBeGreaterThanOrEqual(3);
      for (const line of lines) {
        const runes = [...line].length;
        expect(runes).toBeGreaterThan(0);
        expect(runes).toBeLessThanOrEqual(INNER_OS_MAX_RUNES);
      }
    }
  });

  it('pickInnerOs 不会连续两次返回相同想法', () => {
    for (const scene of ['pet', 'poke', 'retone', 'idle'] as InnerOsScene[]) {
      const first = pickInnerOs(scene, '', () => 0);
      const second = pickInnerOs(scene, first, () => 0);
      expect(first).not.toBe('');
      expect(second).not.toBe(first);
    }
  });

  it('关闭、静音、说话中、录音、通话、专注状态均抑制展示', () => {
    const state = createInnerOsState();
    const now = 100_000;
    expect(shouldShowInnerOs({ ...BASE_CTX, enabled: false }, state, now)).toEqual({ ok: false, reason: 'disabled' });
    expect(shouldShowInnerOs({ ...BASE_CTX, muted: true }, state, now)).toEqual({ ok: false, reason: 'muted' });
    expect(shouldShowInnerOs({ ...BASE_CTX, speaking: true }, state, now)).toEqual({ ok: false, reason: 'speaking' });
    expect(shouldShowInnerOs({ ...BASE_CTX, recording: true }, state, now)).toEqual({ ok: false, reason: 'recording' });
    expect(shouldShowInnerOs({ ...BASE_CTX, inCall: true }, state, now)).toEqual({ ok: false, reason: 'in_call' });
    expect(shouldShowInnerOs({ ...BASE_CTX, focusing: true }, state, now)).toEqual({ ok: false, reason: 'focusing' });
    expect(shouldShowInnerOs({ ...BASE_CTX, reducedMotion: true }, state, now)).toEqual({ ok: true });
  });

  it('45s 全局冷却与 10 分钟最多 3 条防刷屏，过期后自动恢复并自动淡出', () => {
    let clock = 1_000_000;
    const ctrl = createInnerOsController({
      now: () => clock,
      random: () => 0,
    });

    // 第 1 条
    const first = ctrl.trigger('pet', BASE_CTX);
    expect(first).not.toBeNull();
    expect(ctrl.current.value?.text).toBe(first?.text);

    // 到期自动淡出
    vi.advanceTimersByTime(INNER_OS_DEFAULT_CONFIG.displayMs);
    expect(ctrl.current.value).toBeNull();

    // 45s 冷却内被拦截
    clock += 44_999;
    expect(ctrl.trigger('poke', BASE_CTX)).toBeNull();

    // 越过 45s：第 2 条
    clock += 1;
    const second = ctrl.trigger('poke', BASE_CTX);
    expect(second).not.toBeNull();

    // 再过 60s：第 3 条
    clock += 60_000;
    const third = ctrl.trigger('retone', BASE_CTX);
    expect(third).not.toBeNull();

    // 再过 60s：仍在 10 分钟内已达 3 条上限 → 限流
    clock += 60_000;
    expect(ctrl.trigger('idle', BASE_CTX)).toBeNull();

    // 越过第 1 条的 10 分钟窗口后恢复允许
    clock = 1_000_000 + INNER_OS_DEFAULT_CONFIG.windowMs + 1;
    const fourth = ctrl.trigger('idle', BASE_CTX);
    expect(fourth).not.toBeNull();
  });

  it('时钟回拨不会永久静默，关闭时同步撤下未消失的气泡', () => {
    const ctrl = createInnerOsController();
    expect(ctrl.trigger('idle', BASE_CTX, 86_400_000)).toBeTruthy();
    vi.advanceTimersByTime(5000);
    expect(ctrl.trigger('idle', BASE_CTX, 0)).toBeTruthy();
    ctrl.trigger('pet', { ...BASE_CTX, enabled: false }, 1);
    expect(ctrl.current.value).toBeNull();
    expect(vi.getTimerCount()).toBe(0);
  });
});
