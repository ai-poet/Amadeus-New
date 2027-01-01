import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { saveLocalTopics, attachContacts, contactEnabled, contactStatus, greetingText, pauseContacts, requestGreeting } from './contacts';
import { contactPolicy, getPrefs, setPrefs } from './prefs';
import { bindQuotes } from './quoteProjection';
import { removeStorage } from './storage';
import { appointmentHint, newAppointment, syncAppointment, takeAppointmentSession, tomorrowAt } from './nativeAlarm';
import { consumePendingCall } from './fullScreenCall';

const call = vi.fn();
const caps = { localAppointments: true, exactAlarm: false, fullScreenIntent: false };
beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(2027, 0, 1, 11, 15));
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', capabilities: { androidHost: true }, call });
  bindQuotes('account', 0);
  call.mockResolvedValue(caps);
});
afterEach(() => {
  bindQuotes('', 0);
  removeStorage('appPrefs');
  call.mockReset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it('默认关闭、保留旧免扰、三档与暂停同步到本机，邀约只用允许的本地主题', async () => {
  expect(getPrefs()).toMatchObject({ invitations: false, dndStart: '22:00', dndEnd: '08:00' });
  const chat = { resetIdleTimer: vi.fn(), stopIdleTimer: vi.fn() };
  const off = attachContacts(chat);
  try {
    expect(contactEnabled()).toBe(false);
    setPrefs({ invitations: true, idleGreeting: true, dndStart: '21:00', contactMode: 'quiet' });
    expect(contactEnabled()).toBe(false);
    setPrefs({ contactMode: 'active', contactTopics: ['quiz'] });
    expect(greetingText()).toContain('猜');
    expect(contactPolicy().quiet).toBe('21:00-08:00');
    expect(chat.resetIdleTimer).toHaveBeenCalled();
    call.mockResolvedValueOnce({ unread: { occurrenceId: 'o', invitationId: 'i', actionId: 'a' }, expiresAt: Date.now() + 100 });
    await requestGreeting();
    expect(contactStatus.value.unread?.actionId).toBe('a');
    await vi.advanceTimersByTimeAsync(100);
    expect(contactStatus.value.unread).toBeUndefined();
    pauseContacts('today');
    expect(getPrefs().quietUntil).toBe(new Date(2027, 0, 2).getTime());
    expect(contactEnabled()).toBe(false);
    pauseContacts('call');
    pauseContacts('bubble');
    pauseContacts('greeting');
    expect(contactPolicy()).toMatchObject({ calls: false, bubbles: false, greeting: false });
    pauseContacts('resume');
    expect(contactPolicy().greeting).toBe(true);
    expect(call.mock.calls.at(-1)?.[1].contact.op).toBe('resume');
    pauseContacts('all');
    expect(chat.stopIdleTimer).toHaveBeenCalled();
    expect(call.mock.calls.at(-1)?.[1].contact.prefs.enabled).toBe(false);
    expect(call.mock.calls.every(([op]) => op === 'stage.syncState')).toBe(true);
  } finally { off(); }
});

it('切换身份不会继承邀请授权，重新授权后同机仅一个发起身份', () => {
  setPrefs({ invitations: true });
  expect(contactEnabled()).toBe(true);
  bindQuotes('second', 0);
  expect(contactEnabled()).toBe(false);
  setPrefs({ vibration: false });
  bindQuotes('account', 0);
  expect(contactEnabled()).toBe(true);
  bindQuotes('second', 0);
  setPrefs({ invitations: true });
  bindQuotes('account', 0);
  expect(contactEnabled()).toBe(false);
});

it('明天按本机日历计算，锁定时区，预约和撤销使用同一组三个不同的号', async () => {
  const at = tomorrowAt(7, 5, new Date(2027, 11, 31, 1))!;
  expect(at).toEqual(new Date(2028, 0, 1, 7, 5));
  const a = newAppointment(at, 'call');
  expect(a.zone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone);
  expect(new Set([a.occurrenceId, a.invitationId, a.actionId]).size).toBe(3);
  await syncAppointment('book', a);
  await syncAppointment('cancel', a);
  expect(call.mock.calls.map(([op]) => op)).toEqual(['alarm.capabilities', 'alarm.sync', 'alarm.capabilities', 'alarm.sync']);
  expect(call.mock.calls[1][1].appointment).toEqual({ ...a, op: 'book' });
  expect(call.mock.calls[3][1].appointment).toEqual({ ...a, op: 'cancel' });
  expect(appointmentHint(caps, 'call')).toContain('不能保证准点');
  expect(appointmentHint(caps, 'call')).toContain('普通通知');
  expect(appointmentHint(caps, 'notification')).not.toContain('全屏');
  expect(appointmentHint({ ...caps, notifications: false }, 'call')).toContain('通知已关闭');
});
it('旧壳、权限关闭或换号中途不下发预约', async () => {
  const a = newAppointment(tomorrowAt(7, 0)!, 'notification');
  call.mockResolvedValueOnce({}).mockResolvedValueOnce({ ...caps, notifications: false });
  await expect(syncAppointment('book', a)).rejects.toThrow();
  await expect(syncAppointment('book', a)).rejects.toThrow();
  const inFlight = syncAppointment('book', a);
  bindQuotes('other', 0);
  await expect(inFlight).rejects.toThrow();
  expect(call.mock.calls.every(([op]) => op === 'alarm.capabilities')).toBe(true);
});
it('冷启动消费只一次，过期或重复回执不再响，预约点击只回聊天', async () => {
  const a = newAppointment(tomorrowAt(7, 0)!, 'call');
  const payload = { ...a, local: true, pending: true, answered: true, expiresAt: Date.now() + 60_000 };
  call.mockResolvedValue(payload);
  const calls = await Promise.all([consumePendingCall(), consumePendingCall()]);
  expect(calls.filter(Boolean)).toHaveLength(1);
  expect(calls[0]?.appointment?.actionId).toBe(a.actionId);
  call.mockResolvedValueOnce({ ...payload, actionId: 'expired', expiresAt: Date.now() });
  expect(await consumePendingCall()).toBeNull();
  const shell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');
  const route = shell.slice(shell.indexOf('if (call.appointment)'), shell.indexOf('if (call.answered)'));
  expect(route).toContain("name: 'chat'");
  expect(route).not.toMatch(/startRealtimeCall|startRecording|answerQuote|voice/);
  const list = readFileSync(new URL('../views/tools/AlarmsView.vue', import.meta.url), 'utf8');
  expect(list).toContain("syncAppointment('cancel', cancel)");
});

it('元旦使用本机日历，生日和当天天气只从本人输入选择，换号不串用', () => {
  setPrefs({ contactMode: 'active', contactTopics: ['calendar'] });
  expect(greetingText()).toContain('新年');
  setPrefs({ contactTopics: ['birthday', 'weather'] });
  expect(greetingText()).toBe('');
  saveLocalTopics('01-01', '晴');
  expect(greetingText()).toContain('生日');
  setPrefs({ contactTopics: ['weather'] });
  expect(greetingText()).toContain('晴天');
  expect(greetingText(new Date(2027, 0, 2))).toBe('');
  bindQuotes('someone else', 0);
  expect(greetingText()).toBe('');
  expect(call).not.toHaveBeenCalled();
});

it('会话号只存本机，切换身份不能取，撤销和消费会清除返回目标', async () => {
  const a = newAppointment(tomorrowAt(7, 0)!, 'call');
  await syncAppointment('book', a, 'private-session');
  expect(JSON.stringify(call.mock.calls)).not.toContain('private-session');
  bindQuotes('other', 0);
  expect(takeAppointmentSession(a)).toBe('');
  bindQuotes('account', 0);
  expect(takeAppointmentSession(a)).toBe('private-session');
  expect(takeAppointmentSession(a)).toBe('');
  const b = newAppointment(tomorrowAt(7, 5)!, 'notification');
  await syncAppointment('book', b, 'second');
  await syncAppointment('cancel', b);
  expect(takeAppointmentSession(b)).toBe('');
});

it('重建 WebView 后由宿主已消费状态阻止再次响铃', async () => {
  const a = newAppointment(tomorrowAt(7, 0)!, 'call');
  let consumed = false;
  call.mockImplementation(async () => {
    if (consumed) return { pending: false };
    consumed = true;
    return { ...a, local: true, answered: true, pending: true, expiresAt: Date.now() + 60_000 };
  });
  expect((await consumePendingCall())?.appointment?.actionId).toBe(a.actionId);
  vi.resetModules();
  const rebuilt = await import('./fullScreenCall');
  (await import('./quoteProjection')).bindQuotes('account', 0);
  expect(await rebuilt.consumePendingCall()).toBeNull();
  expect(call).toHaveBeenCalledTimes(2);
});
