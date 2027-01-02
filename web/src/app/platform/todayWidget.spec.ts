import { afterEach, expect, it, vi } from 'vitest';
import { bindQuotes, enableQuotes, projectionSubject } from './quoteProjection';
import { buildTodayWidgetSummary, syncWidgetTodaySummary } from './nsgoMobileBridge';
import { capsuleEnabled, gesturesEnabled, setPrefs } from './prefs';
import { removeStorage } from './storage';

const bridge = vi.hoisted(() => ({ call: vi.fn(), host: vi.fn(() => true) }));
vi.mock('./nsgoCore', () => ({
  isNsgoHost: bridge.host, nsgoCall: bridge.call, nsgoCapabilities: () => ({}),
}));
afterEach(() => {
  bindQuotes('', 0);
  bridge.call.mockReset();
  bridge.host.mockReturnValue(true);
  removeStorage('appPrefs');
});
it('旧偏好和保存无关字段不会自动启用新手势或胶囊', () => {
  setPrefs({ diary: false });
  expect(gesturesEnabled()).toBe(false);
  expect(capsuleEnabled()).toBe(false);
  setPrefs({ cameraGestures: true, voiceCapsule: true });
  expect(gesturesEnabled()).toBe(true);
  expect(capsuleEnabled()).toBe(true);
});
it('今日卡白名单不接受自由文本和异常计数，无授权时不显示活动', () => {
  const input = { quoteAllowed: true, hasDiary: true, diaryLine: '家庭住址', status: '对话原文', todoCount: Infinity };
  expect(buildTodayWidgetSummary(input)).toMatchObject({ dailySummary: '今天有一篇本机日记。', todoCount: 0 });
  expect(buildTodayWidgetSummary({ ...input, quoteAllowed: false, todoCount: 5 }))
    .toEqual({ dailySummary: '', todoCount: 0, preview: '使用当前状态或时段问候' });
});
it('先确认同步再刷新，换号、宿主不支持或刷新失败均不报成功', async () => {
  const input = { quoteAllowed: true, hasDiary: true, todoCount: 2 };
  const day = '2027-01-02';
  bindQuotes('test', 0);
  enableQuotes(true);
  bridge.host.mockReturnValue(false);
  expect(await syncWidgetTodaySummary(input, day)).toBe(false);
  expect(bridge.call).not.toHaveBeenCalled();
  bridge.host.mockReturnValue(true);
  bridge.call.mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce({ ok: false, updated: true });
  expect(await syncWidgetTodaySummary(input, day)).toBe(false);
  expect(bridge.call.mock.calls[0]).toEqual(['stage.syncState', {
    stateSubject: projectionSubject(), summaryDay: day, dailySummary: '今天有一篇本机日记。', todoCount: 2,
  }]);
  bridge.call.mockResolvedValueOnce({ ok: true }).mockResolvedValueOnce({ ok: true, updated: true });
  expect(await syncWidgetTodaySummary(input, day)).toBe(true);
  bridge.call.mockImplementationOnce(() => { bindQuotes('other', 0); return { ok: true }; });
  expect(await syncWidgetTodaySummary(input, day)).toBe(false);
  expect(bridge.call).toHaveBeenCalledTimes(5);
});
