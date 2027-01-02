// @vitest-environment happy-dom
import { nextTick, reactive } from 'vue';
import { mount } from '@vue/test-utils';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import {
  acceptProjection, answerQuote, bindQuotes, projectionSubject, quote, takeAnswer,
} from '@/app/platform/quoteProjection';
import { callAfterglow, clearMissedCalls, readMissedCalls, recordMissedCall } from '@/app/services/call/callExperience';
import { farewell } from '@/app/services/call/farewell';
import { recordActivity } from '@/app/stores/companion';
import IncomingCallView from './IncomingCallView.vue';
import VisionView from './VisionView.vue';
import TogetherView from './TogetherView.vue';

const { replace, contactEvent, interruptVoice, capture } = vi.hoisted(() => ({
  replace: vi.fn(), contactEvent: vi.fn(), interruptVoice: vi.fn(), capture: vi.fn(),
}));
vi.mock('vue-router', () => ({
  useRouter: () => ({ replace }), useRoute: () => ({ name: 'voice', query: { from: 'call' } }),
}));
const chat = reactive({
  realtimeCall: false, speaking: false, messages: [], stopRealtimeCall: vi.fn(() => {
    chat.recording = false;
    chat.realtimeCall = false;
  }),
  interruptVoice, isConnected: true, connection: 'connected', recording: false, voiceInterrupted: false,
  ensureSession: vi.fn(async () => {}), startRealtimeCall: vi.fn(), unlockAudio: vi.fn(),
});
vi.mock('@/app/stores/chat', () => ({ useAmChatStore: () => chat }));
vi.mock('@/app/stores/device', () => ({ useAmDeviceStore: () => ({}) }));
vi.mock('@/app/services/websocket', () => ({ wsManager: {} }));
vi.mock('@/app/components/stage/StageCanvas.vue', () => ({ default: { template: '<span />' } }));
vi.mock('@/app/components/stage/SingingOverlay.vue', () => ({ default: { template: '<span />' } }));
vi.mock('@/app/components/chat/ChatMarkdown.vue', () => ({ default: { template: '<span />' } }));
vi.mock('@/app/stage', () => ({ isSingingEmotion: () => false, prefersReducedMotion: () => true }));
vi.mock('@/app/stage/bus', () => ({ stageBus: { display: {}, onDisplayChange: () => vi.fn() } }));
vi.mock('@/app/composables/useStageScene', () => ({ useStageScene: () => ({}) }));
vi.mock('@/app/platform/nsgoDesktopBridge', () => ({ createStageSyncBridge: () => ({}) }));
vi.mock('@/app/platform/navigation', () => ({ onBackButton: () => vi.fn() }));
vi.mock('@/app/stores/companion', () => ({ recordActivity: vi.fn() }));
vi.mock('@/app/platform/contacts', () => ({ contactEvent }));
vi.mock('@/app/components/am', () => ({
  AmLogo: { template: '<span />' }, AmStatusBar: { template: '<span />' },
  AmButton: { template: '<button><slot /></button>' },
}));
vi.mock('@/app/platform/feedback', () => ({
  confirmFeedback: vi.fn(), startRingFeedback: vi.fn(), stopRingFeedback: vi.fn(),
}));
vi.mock('@/app/services/audio/sfx', () => ({
  playAlarmRingtone: vi.fn(), playCallTone: vi.fn(), stopSfx: vi.fn(),
}));
vi.mock('@/app/platform/fullScreenCall', () => ({ callSoundForSource: () => 'tone' }));
vi.mock('@/app/services/mcp', () => ({ toolRegistry: { call: capture } }));
vi.mock('@/app/router/backButton', () => ({ backOrChat: vi.fn() }));

beforeEach(() => {
  vi.useFakeTimers();
  Object.assign(chat, { realtimeCall: false, speaking: false, recording: false, voiceInterrupted: false, isConnected: true });
  bindQuotes('alice', 0);
  clearMissedCalls();
  expect(acceptProjection({
    kind: 'call', subject: projectionSubject(), occurrenceId: 'occurrence',
    invitationId: 'invitation', actionId: 'action', revision: 1,
    text: '有一通来电', expiresAt: Date.now() + 1000,
  })).toBe(true);
});

afterEach(() => {
  callAfterglow.dismiss();
  bindQuotes('', 0);
  vi.useRealTimers();
  vi.clearAllMocks();
});

it('接听只交接一次，视觉页不会把路由当成接听或拍照许可', async () => {
  const view = mount(IncomingCallView);
  expect(interruptVoice).toHaveBeenCalledOnce();
  const button = view.get('.call__pill--connect');
  await button.trigger('click');
  await button.trigger('click');
  await vi.advanceTimersByTimeAsync(180);
  expect(contactEvent).toHaveBeenCalledOnce();
  expect(replace).toHaveBeenCalledWith({ name: 'voice', query: { from: 'call' } });
  view.unmount();
  replace.mockClear();
  mount(VisionView).unmount();
  expect(replace).toHaveBeenCalledWith({ name: 'voice', query: { from: 'call' } });
  expect(takeAnswer()?.()).toBe(true);
  const replay = mount(VisionView);
  await replay.findAll('button').at(-1)!.trigger('click');
  expect(capture).not.toHaveBeenCalled();
  expect(replace).toHaveBeenLastCalledWith({ name: 'chat' });
  replay.unmount();
});

it.each(['拒接', '超时', '接听后换号'])('%s 后不交接语音', async reason => {
  const view = mount(IncomingCallView);
  if (reason === '拒接') await view.get('.call__pill--cancel').trigger('click');
  if (reason === '接听后换号') {
    await view.get('.call__pill--connect').trigger('click');
    bindQuotes('bob', 0);
  }
  await vi.advanceTimersByTimeAsync(1100);
  expect(replace).toHaveBeenCalledOnce();
  expect(replace).toHaveBeenCalledWith({ name: 'chat' });
  expect(takeAnswer()).toBeUndefined();
  view.unmount();
});

it('通话页等待本代接听，重进和恢复连接均不自动开麦，点按才重试', async () => {
  const view = mount(TogetherView);
  expect(chat.startRealtimeCall).not.toHaveBeenCalled();
  expect(answerQuote(quote.value)).toBe(true);
  await nextTick();
  expect(chat.startRealtimeCall).toHaveBeenCalledOnce();
  expect(chat.startRealtimeCall.mock.calls[0][0]()).toBe(true);
  view.unmount();
  chat.isConnected = false;
  chat.voiceInterrupted = true;
  const next = mount(TogetherView);
  chat.isConnected = true;
  await nextTick();
  expect(chat.startRealtimeCall).toHaveBeenCalledOnce();
  const mic = next.get('.tg__actions button');
  expect(mic.text()).toBe('点按恢复语音');
  await mic.trigger('click');
  expect(chat.startRealtimeCall).toHaveBeenCalledTimes(2);
  next.unmount();
});

it('投影先到期，未接卡和活动只记一次，不上报拒接', async () => {
  const view = mount(IncomingCallView);
  await vi.advanceTimersByTimeAsync(1000);
  expect(readMissedCalls()).toHaveLength(1);
  recordMissedCall({ occurrenceId: 'occurrence' }, () => recordActivity('missed'));
  await vi.advanceTimersByTimeAsync(60_000);
  expect(recordActivity).toHaveBeenCalledOnce();
  expect(contactEvent).not.toHaveBeenCalled();
  expect(replace).toHaveBeenCalledOnce();
  expect(takeAnswer()).toBeUndefined();
  view.unmount();
});

it('快捷拒接只结算一次，显示本地回执，不留未接卡且不回拨', async () => {
  const view = mount(IncomingCallView);
  const button = view.get('[data-testid="call-reject-busy"]');
  await button.trigger('click');
  expect(callAfterglow.state.value.prompt).toContain('先忙');
  expect(contactEvent).toHaveBeenCalledWith('declined', expect.objectContaining({ occurrenceId: 'occurrence' }));
  await vi.advanceTimersByTimeAsync(61_000);
  expect(contactEvent).toHaveBeenCalledOnce();
  expect(readMissedCalls()).toEqual([]);
  expect(callAfterglow.state.value.active).toBe(false);
  expect(chat.startRealtimeCall).not.toHaveBeenCalled();
  expect(takeAnswer()).toBeUndefined();
  view.unmount();
});

it('尾音未播完不倒计时，点继续通话不会误挂，手动挂断才出现小结', async () => {
  const view = mount(TogetherView);
  answerQuote(quote.value);
  await nextTick();
  chat.realtimeCall = true;
  chat.recording = true;
  chat.speaking = true;
  farewell.user('晚安');
  farewell.finish('好，晚安');
  await nextTick();
  expect(farewell.seconds.value).toBe(0);
  chat.speaking = false;
  await nextTick();
  await view.get('.tg__keep').trigger('click');
  expect(farewell.seconds.value).toBe(0);
  await vi.advanceTimersByTimeAsync(16_000);
  expect(chat.stopRealtimeCall).not.toHaveBeenCalled();
  expect(callAfterglow.state.value.active).toBe(false);
  await view.get('.tg__btn--danger').trigger('click');
  expect(chat.stopRealtimeCall).toHaveBeenCalledOnce();
  expect(callAfterglow.state.value.summary?.durationSec).toBe(16);
  view.unmount();
  expect(chat.stopRealtimeCall).toHaveBeenCalledOnce();
});

it.each(['connect', 'cancel'])('旧来电 %s 延迟交接期间下一个发生号接管，旧页不能导航或清掉新投影', async action => {
  const view = mount(IncomingCallView);
  await view.get('.call__pill--' + action).trigger('click');
  expect(acceptProjection({
    kind: 'call', subject: projectionSubject(), occurrenceId: 'next',
    invitationId: 'next-invite', actionId: 'next-action', revision: 2,
    text: '有一通来电', expiresAt: Date.now() + 1000,
  })).toBe(true);
  await vi.advanceTimersByTimeAsync(200);
  view.unmount();
  expect(replace).not.toHaveBeenCalled();
  expect(quote.value?.occurrenceId).toBe('next');
  expect(takeAnswer()).toBeUndefined();
});

it.each(['Enter', 'Escape'])('来电键盘 %s 只结算一次，输入法、长按重复和焦点按钮不会误接', async key => {
  const view = mount(IncomingCallView, { attachTo: document.body });
  try {
    window.dispatchEvent(new KeyboardEvent('keydown', { key, isComposing: true }));
    window.dispatchEvent(new KeyboardEvent('keydown', { key, repeat: true }));
    await view.get('.call__pill--cancel').trigger('keydown', { key: 'Enter' });
    expect(contactEvent).not.toHaveBeenCalled();
    window.dispatchEvent(new KeyboardEvent('keydown', { key }));
    window.dispatchEvent(new KeyboardEvent('keydown', { key }));
    await vi.advanceTimersByTimeAsync(200);
    expect(contactEvent).toHaveBeenCalledOnce();
    expect(contactEvent).toHaveBeenCalledWith(key === 'Enter' ? 'accepted' : 'declined',
      expect.objectContaining({ occurrenceId: 'occurrence' }));
    expect(replace).toHaveBeenCalledOnce();
    expect(readMissedCalls()).toEqual([]);
  } finally {
    view.unmount();
  }
});

it('投影有效期更长时仍然在 60 秒整结束响铃，只有一张未接卡', async () => {
  expect(acceptProjection({
    kind: 'call', subject: projectionSubject(), occurrenceId: 'long',
    invitationId: 'invitation2', actionId: 'action2', revision: 2,
    text: '有一通来电', expiresAt: Date.now() + 90_000,
  })).toBe(true);
  const view = mount(IncomingCallView);
  try {
    await vi.advanceTimersByTimeAsync(59_999);
    expect(replace).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(replace).toHaveBeenCalledWith({ name: 'chat' });
    expect(readMissedCalls().map(item => item.occurrenceId)).toEqual(['long']);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(recordActivity).toHaveBeenCalledOnce();
    expect(contactEvent).not.toHaveBeenCalled();
  } finally {
    view.unmount();
  }
});
