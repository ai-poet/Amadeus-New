import { readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from 'vitest';
import { setPrefs } from '@/app/platform/prefs';
import { getStorageJson, setStorageJson } from '@/app/platform/storage';
import type { PlayerOptions } from '@/app/services/audio/AudioPlayer';
import { playSfx, stopSfx } from '@/app/services/audio/sfx';
import { chatStorageKey } from './chatStorage';
import { appendHistory, loadHistory } from '@/app/services/chat/localHistory';
import { logSessionMessage, markUserPlaceholderReplaced } from '@/app/services/memory/sessionLog';
import { renderUserPersona } from '@/app/services/userPersona';
import { wsManager } from '@/app/services/websocket';
import type { StageEngine } from '@/app/stage';
import { stageBus } from '@/app/stage/bus';
import { BILLING_QUOTA_EXHAUSTED_TEXT, isQuotaExhaustedPrompt, listenStartFrame, useAmChatStore } from './chat';

const { loadAgents, playback, mcpHandle, authState, renderMemoryMock, getUserPersonaMock } = vi.hoisted(() => ({
  loadAgents: vi.fn(),
  playback: { options: {} as PlayerOptions, remainingMs: 0, push: vi.fn(), stop: vi.fn(), unlock: vi.fn() },
  mcpHandle: vi.fn(async () => {}),
  authState: {
    userId: undefined as string | undefined,
    token: 'token',
    isLoggedIn: undefined as boolean | undefined,
    displayName: undefined as string | undefined,
    user: undefined as { username?: string | null; nickname?: string | null } | null | undefined,
  },
  renderMemoryMock: vi.fn(() => ''),
  getUserPersonaMock: vi.fn(() => ''),
}));
vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: vi.fn(async () => ({ keys: [] })), get: vi.fn(async () => ({ value: null })), set: vi.fn(async () => {}), remove: vi.fn(async () => {}) },
}));
vi.mock('./auth', () => ({ useAmAuthStore: () => authState }));
vi.mock('./device', () => ({
  useAmDeviceStore: () => ({
    activeAgentId: 'agent',
    activeMac: '00:11:22:33:44:55',
    clientId: () => 'client',
    loadAgents,
    ensureChatDevice: async () => ({ id: 'device' }),
  }),
}));
vi.mock('@/app/services/audio/sfx', () => ({ playSfx: vi.fn(), stopSfx: vi.fn() }));
vi.mock('@/app/services/audio', () => {
  class StubRecorder {
    start = vi.fn(async () => {});
    stop = vi.fn(async () => {});
    setMuted = vi.fn();
    destroy = vi.fn();
  }
  return {
    AudioPlayer: class {
      constructor(options: PlayerOptions) {
        playback.options = options;
      }
      get playbackRemainingMs() { return playback.remainingMs; }
      setVolume = vi.fn();
      configure = vi.fn();
      unlock = playback.unlock;
      push = playback.push;
      stop = playback.stop;
      destroy = async () => {};
    },
    AudioRecorder: StubRecorder,
    NativeAudioRecorder: StubRecorder,
  };
});
vi.mock('@/app/services/mcp/McpEndpoint', () => ({ mcpEndpoint: { attach: vi.fn(), detach: vi.fn(), handle: mcpHandle } }));
vi.mock('@/app/services/memory/modelContext', () => ({ modelContext: () => renderMemoryMock() }));
vi.mock('@/app/services/userPersona', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/services/userPersona')>();
  return { ...actual, getUserPersona: () => getUserPersonaMock() };
});
vi.mock('@/app/services/memory/sessionLog', () => ({
  logSessionMessage: vi.fn(),
  markUserPlaceholderReplaced: vi.fn(),
  readRecentEntries: vi.fn(async () => []),
}));
// 上下文构建要真的跑，落盘与清空在 node 里不触发真实存储副作用
vi.mock('@/app/services/chat/localHistory', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/services/chat/localHistory')>();
  return { ...actual, appendHistory: vi.fn(), dropLastAssistant: vi.fn(), clearHistory: vi.fn(), loadHistory: vi.fn(() => []) };
});

// 保留真实的连接管理器，只模拟网络边界，便于单独控制 hello 到达的时间。
const sockets: TestSocket[] = [];
class TestSocket {
  static OPEN = 1;
  readyState = TestSocket.OPEN;
  send = vi.fn();
  close = vi.fn((code: number, reason?: string) => this.onclose?.({ code, reason }));
  onopen?: () => void;
  onmessage?: (event: { data: string | ArrayBuffer }) => void;
  onclose?: (event: { code: number; reason?: string }) => void;

  constructor(readonly url: string) {
    sockets.push(this);
  }

  hello(sessionId: string) {
    this.onopen?.();
    this.onmessage?.({ data: JSON.stringify({ type: 'hello', session_id: sessionId }) });
  }
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.stubGlobal('WebSocket', TestSocket);
  sockets.length = 0;
  loadAgents.mockReset();
  mcpHandle.mockReset().mockResolvedValue(undefined);
  playback.remainingMs = 0;
  playback.push.mockReset().mockResolvedValue(undefined);
  playback.stop.mockClear();
  playback.unlock.mockClear();
  authState.token = 'token';
  authState.userId = undefined;
  authState.isLoggedIn = undefined;
  authState.displayName = undefined;
  authState.user = undefined;
  renderMemoryMock.mockReset().mockReturnValue('');
  getUserPersonaMock.mockReset().mockReturnValue('');
  vi.mocked(logSessionMessage).mockClear();
  vi.mocked(markUserPlaceholderReplaced).mockClear();
});

afterEach(async () => {
  await useAmChatStore().disconnect();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const lastSession = () => getStorageJson('lastSessionId', null);

async function startPlayback() {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('first');
  const timers = vi.getTimerCount();
  chat.onServerMessage({ type: 'tts', state: 'start' });
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(playback.push).toHaveBeenCalledOnce();
  playback.options.onLevel?.(0.7);
  expect(chat.speaking).toBe(true);
  expect(chat.level).toBe(0.7);
  return { chat, timers };
}

it('自动播放受限或没有有效音频时，tts:stop 后短暂等待即收口并丢弃挂起的音源', async () => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant?.pending).toBe(false);
  expect(vi.getTimerCount()).toBe(timers + 1);
  vi.advanceTimersByTime(300);
  expect(chat.speaking).toBe(true);
  vi.advanceTimersByTime(500);
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(playback.stop).toHaveBeenCalledOnce();
  expect(vi.getTimerCount()).toBe(timers);
});

it('正常播放等末帧播完，onPlaybackEnd 立即收口、撤掉兜底且不打断播放器', async () => {
  const { chat, timers } = await startPlayback();
  playback.remainingMs = 3000;
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  vi.advanceTimersByTime(3000);
  expect(chat.speaking).toBe(true);
  playback.options.onPlaybackEnd?.();
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(vi.getTimerCount()).toBe(timers);
  expect(playback.stop).not.toHaveBeenCalled();
});

it.each(['stop', 'ended'])('唱歌等服务端 stop 和末帧都结束再退出（先收到 %s）', async (first) => {
  const { chat } = await startPlayback();
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  const stop = () => chat.onServerMessage({ type: 'tts', state: 'stop' });
  const ended = () => playback.options.onPlaybackEnd?.();
  const [before, after] = first === 'stop' ? [stop, ended] : [ended, stop];
  before();
  expect(chat.emotion).toBe('sing');
  after();
  expect(chat.emotion).toBe('neutral');
});

it('打断立即退出唱歌，收尾不覆盖已切换的新表情', async () => {
  const { chat } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', emotion: 'sing' });
  expect(chat.emotion).toBe('sing');
  chat.abort();
  expect(chat.emotion).toBe('neutral');
  chat.onServerMessage({ type: 'tts', state: 'start', emotion: 'sing' });
  chat.onServerMessage({ type: 'llm', emotion: 'happy' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  expect(chat.emotion).toBe('happy');
});

it('尾音兜底结束后，下一轮思考结束不恢复已唱完的歌', async () => {
  const { chat } = await startPlayback();
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  chat.setAwaitingReply(true);
  vi.advanceTimersByTime(500);
  expect(chat.emotion).toBe('thinking');
  chat.setAwaitingReply(false);
  expect(chat.emotion).toBe('neutral');
});

it('stop 后才完成解码时重新估算等待时间，丢失 ended 也会复位', async () => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.remainingMs = 2000;
  vi.advanceTimersByTime(2000);
  expect(chat.speaking).toBe(true);
  playback.remainingMs = 0;
  vi.advanceTimersByTime(1100);
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(vi.getTimerCount()).toBe(timers);
});

it.each(['blocked', 'rejected', 'undefined'])('tts:stop 后迟到的音频帧无法播放（%s），从处理结束起再等 500ms 收口', async (event) => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  vi.advanceTimersByTime(400);
  if (event === 'rejected') playback.push.mockRejectedValueOnce(new Error('decode failed'));
  if (event === 'undefined') playback.push.mockReturnValueOnce(undefined);
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(playback.push).toHaveBeenCalledTimes(2);
  await vi.advanceTimersByTimeAsync(499);
  expect(chat.speaking).toBe(true);
  expect(vi.getTimerCount()).toBe(timers + 1);
  vi.advanceTimersByTime(1);
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(playback.stop).toHaveBeenCalledOnce();
  expect(vi.getTimerCount()).toBe(timers);
});

it('tts:stop 后多帧乱序完成，以最后完成时的播放余量重新计时', async () => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  let release!: () => void;
  playback.push.mockReturnValueOnce(new Promise<void>((resolve) => { release = resolve; }));
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  await vi.advanceTimersByTimeAsync(600);
  expect(chat.speaking).toBe(true);
  playback.remainingMs = 1200;
  release();
  await vi.advanceTimersByTimeAsync(1699);
  expect(chat.speaking).toBe(true);
  expect(vi.getTimerCount()).toBe(timers + 1);
  vi.advanceTimersByTime(1);
  expect(chat.speaking).toBe(false);
  expect(vi.getTimerCount()).toBe(timers);
});

it.each(['start', 'audio'])('新一轮 %s 先到时撤销上轮的兜底，不能打断新回复', async (event) => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  if (event === 'audio') {
    sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
    expect(vi.getTimerCount()).toBe(timers);
  }
  // 首帧可能比新一轮 start 更早到，异步入队完成时不能再挂回上轮的兜底。
  chat.onServerMessage({ type: 'tts', state: 'start' });
  await vi.advanceTimersByTimeAsync(1000);
  expect(vi.getTimerCount()).toBe(timers);
  expect(chat.speaking).toBe(true);
  expect(playback.stop).not.toHaveBeenCalled();
});

it.each(['abort', 'close', 'disconnect'])('%s 清掉播放兜底，不留下旧定时器', async (event) => {
  const { chat, timers } = await startPlayback();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(vi.getTimerCount()).toBe(timers + 1);
  if (event === 'abort') {
    chat.abort();
    chat.onServerMessage({ type: 'tts', state: 'stop' }); // 解除打断静默窗
    expect(vi.getTimerCount()).toBe(timers);
  } else if (event === 'close') {
    sockets[0].onclose?.({ code: 4401 });
    // 连接已终止，只剩闲置搭话定时器（D1: 原 resetMicroTimer 已收编至 stageIdleAmbient）
    expect(vi.getTimerCount()).toBe(1);
  } else {
    await chat.disconnect();
    expect(vi.getTimerCount()).toBe(0);
  }
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
});

it('同目标复用连接，切换目标重建并把会话号送进 hello', () => {
  const opts = { deviceId: 'device', clientId: 'client', url: 'ws://localhost' };
  wsManager.connect(opts);
  wsManager.connect(opts);
  expect(sockets).toHaveLength(1);
  sockets[0].hello('old');
  expect(JSON.parse(sockets[0].send.mock.calls[0][0]).session_id).toBe('');
  wsManager.connect({ ...opts, sessionId: 'next' });
  expect(sockets[0].close).toHaveBeenCalledOnce();
  sockets[1].hello('next');
  expect(JSON.parse(sockets[1].send.mock.calls[0][0]).session_id).toBe('next');
});

it('改密不打断会话，断线后带新 token 和原会话号重连', () => {
  vi.useFakeTimers();
  wsManager.connect({ deviceId: 'device', clientId: 'client', token: 'old', url: 'ws://localhost' });
  sockets[0].hello('first');
  wsManager.updateToken('new');
  expect(sockets).toHaveLength(1);
  expect(sockets[0].close).not.toHaveBeenCalled();
  sockets[0].onclose?.({ code: 1006 });
  vi.advanceTimersByTime(800);
  expect(new URL(sockets[1].url).searchParams.get('token')).toBe('new');
  sockets[1].hello('second');
  expect(JSON.parse(sockets[1].send.mock.calls[0][0]).session_id).toBe('first');
});

const replacedMessage = '当前账号已在其他页面或设备上打开，本页连接已断开。请关闭其他页面后重试。';

it.each([
  [4409, 'server shutdown', replacedMessage],
  [1000, 'Replaced by new connection', replacedMessage],
  [1006, 'socket REPLACED', replacedMessage],
  [4401, '设备未激活', '设备未激活'],
  [4401, '', '服务端拒绝连接（4401）'],
] as const)('关闭 %i（%s）后展示致命错误，只有手动重试才重新连接', async (code, reason, message) => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  const error = vi.fn();
  onTestFinished(wsManager.on('error', error));
  await chat.ensureSession();
  sockets[0].hello('first');
  sockets[0].onclose?.({ code, reason });
  expect(error).toHaveBeenCalledWith({ message, fatal: true });
  expect(chat.error).toBe(message);
  expect(chat.connection).toBe('failed');
  vi.advanceTimersByTime(60_000);
  expect(sockets).toHaveLength(1);

  chat.reconnect();
  expect(chat.error).toBe('');
  sockets[1].hello('first');
  expect(chat.connection).toBe('connected');
});

it('挂断实时通话后清掉麦克风错误条', async () => {
  const chat = useAmChatStore();
  chat.error = '麦克风好像被别的什么占着。等它安静下来再试一次。';
  await chat.stopRealtimeCall({ abort: true });
  expect(chat.error).toBe('');
});

function expectRetryAfter(ms: number) {
  const count = sockets.length;
  expect(wsManager.currentState).toBe('reconnecting');
  vi.advanceTimersByTime(ms - 1);
  expect(sockets).toHaveLength(count);
  vi.advanceTimersByTime(1);
  expect(sockets).toHaveLength(count + 1);
}

const shutdown = { code: 1000, reason: 'server shutdown' };

it.each([false, true])('连续三次服务端关闭后停止重连（每次收到 hello：%s），手动重试重置退避', async (hello) => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  const error = vi.fn();
  onTestFinished(wsManager.on('error', error));
  await chat.ensureSession();
  const close = (socket: TestSocket) => {
    if (hello) socket.hello('first');
    socket.onclose?.(shutdown);
  };
  close(sockets[0]);
  expectRetryAfter(3000);
  close(sockets[1]);
  expectRetryAfter(6000);
  close(sockets[2]);
  expect(chat.connection).toBe('failed');
  expect(chat.error).toMatch(/服务端.*关闭.*其他页面/);
  expect(error).toHaveBeenCalledWith({ message: chat.error, fatal: true });
  vi.advanceTimersByTime(60_000);
  expect(sockets).toHaveLength(3);

  chat.reconnect();
  sockets[3].onclose?.(shutdown);
  expectRetryAfter(3000);
});

it('握手后连接稳定，再次服务端关闭从首次退避开始', () => {
  vi.useFakeTimers();
  wsManager.connect({ deviceId: 'device', clientId: 'client', url: 'ws://localhost' });
  sockets[0].onclose?.(shutdown);
  expectRetryAfter(3000);
  sockets[1].hello('first');
  vi.advanceTimersByTime(30_000);
  sockets[1].onclose?.(shutdown);
  expectRetryAfter(3000);
});

it('普通断线打断连续服务端关闭计数，只有 1000 且原因匹配才放慢重试', () => {
  vi.useFakeTimers();
  wsManager.connect({ deviceId: 'device', clientId: 'client', url: 'ws://localhost' });
  sockets[0].onclose?.({ code: 1000, reason: ' Server Shutdown ' });
  expectRetryAfter(3000);
  sockets[1].hello('first');
  sockets[1].onclose?.({ code: 1006, reason: 'server shutdown' });
  expectRetryAfter(800);
  sockets[2].onclose?.(shutdown);
  expectRetryAfter(3000);
});

it('心跳超时主动断开，即使收到 4xxx 也按普通断线重试', () => {
  vi.useFakeTimers();
  wsManager.connect({ deviceId: 'device', clientId: 'client', url: 'ws://localhost' });
  sockets[0].hello('first');
  sockets[0].close.mockImplementationOnce(() => sockets[0].onclose?.({ code: 4409 }));
  vi.advanceTimersByTime(75_000);
  expect(sockets[0].close).toHaveBeenCalledWith(1000, 'heartbeat timeout');
  expectRetryAfter(800);
});

it('普通 1006 仍从 800ms 指数退避，封顶 20 秒，重试 8 次后停止', () => {
  vi.useFakeTimers();
  wsManager.connect({ deviceId: 'device', clientId: 'client', url: 'ws://localhost' });
  for (const delay of [800, 1600, 3200, 6400, 12800, 20000, 20000, 20000]) {
    sockets[sockets.length - 1].onclose?.({ code: 1006 });
    expectRetryAfter(delay);
  }
  sockets[8].onclose?.({ code: 1006 });
  expect(wsManager.currentState).toBe('failed');
  expect(vi.getTimerCount()).toBe(0);
});

it('准备设备时收到其他目标，等待旧任务结束再为新目标建连', async () => {
  const chat = useAmChatStore();
  let release!: () => void;
  loadAgents.mockReturnValueOnce(new Promise<void>((resolve) => { release = resolve; }));
  const first = chat.ensureSession();
  const again = chat.ensureSession();
  const next = chat.ensureSession('next');
  expect(loadAgents).toHaveBeenCalledOnce();
  release();
  await Promise.all([first, again, next]);
  expect(loadAgents).toHaveBeenCalledTimes(2);
  expect(sockets).toHaveLength(2);
  sockets[1].hello('next');
  expect(chat.sessionId).toBe('next');
});

it('旧目标失败也不会吞掉显式的新建请求', async () => {
  const chat = useAmChatStore();
  loadAgents.mockRejectedValueOnce(new Error('旧目标失败'));
  const first = chat.ensureSession('old');
  const next = chat.ensureSession('');
  await expect(first).rejects.toThrow('旧目标失败');
  await next;
  expect(sockets).toHaveLength(1);
  sockets[0].hello('created');
  expect(JSON.parse(sockets[0].send.mock.calls[0][0]).session_id).toBe('');
});

it('历史先上屏，收到确认后才完成切换；新建清空消息和轮次，断开清掉会话号', async () => {
  const chat = useAmChatStore();
  chat.userTurnsSinceReview = 5;
  chat.setAwaitingReply(true);
  const messages = [{ id: 'h-0', role: 'user' as const, text: '历史', at: 1 }];
  const done = vi.fn();
  const opened = chat.openSession('past', messages).then(done);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  expect(chat.messages).toEqual(messages);
  expect(chat.awaitingReply).toBe(false);
  expect(done).not.toHaveBeenCalled();
  sockets[0].hello('past');
  await opened;
  expect(chat.userTurnsSinceReview).toBe(5);
  expect(chat.sessionId).toBe('past');
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'past' });
  const created = chat.newSession();
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  expect(lastSession()).toBeNull();
  expect(chat.messages).toEqual([]);
  expect(chat.userTurnsSinceReview).toBe(0);
  sockets[1].hello('new');
  await created;
  expect(JSON.parse(sockets[1].send.mock.calls[0][0]).session_id).toBe('');
  expect(chat.sessionId).toBe('new');
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'new' });
  await chat.disconnect();
  expect(chat.sessionId).toBe('');
  expect(lastSession()).toBeNull();
});

it('服务端另发物理会话号时仍切换成功，保留所选会话及其消息', async () => {
  const chat = useAmChatStore();
  chat.sessionId = 'old';
  chat.pushAssistant('原会话');
  const history = [{ id: 'h-0', role: 'assistant' as const, text: '历史', at: 1 }];
  const opened = chat.openSession('past', history);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('unexpected');
  await opened;
  expect(sockets[0].close).not.toHaveBeenCalled();
  expect(chat.canSend).toBe(true);
  expect(chat.sessionId).toBe('past');
  expect(chat.messages).toEqual(history);
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'past' });
});

it('心跳超时和随后断线重连都请求首次分配的会话号，不清空消息', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('first');
  chat.pushAssistant('保留我');

  vi.advanceTimersByTime(75_800);
  expect(sockets[0].close).toHaveBeenCalledWith(1000, 'heartbeat timeout');
  sockets[1].hello('physical-2');
  expect(JSON.parse(sockets[1].send.mock.calls[0][0]).session_id).toBe('first');
  expect(chat.sessionId).toBe('first');
  expect(chat.messages[0].text).toBe('保留我');

  sockets[1].onclose?.({ code: 1006 });
  vi.advanceTimersByTime(800);
  sockets[2].hello('physical-3');
  expect(JSON.parse(sockets[2].send.mock.calls[0][0]).session_id).toBe('first');
  expect(chat.sessionId).toBe('first');
  expect(chat.messages[0].text).toBe('保留我');
  expect(chat.canSend).toBe(true);
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'first' });
});

it('刷新时在 hello 前恢复同角色上次的会话，服务端换号不改变续接目标', async () => {
  setStorageJson('lastSessionId', { agentId: 'agent', sessionId: 'saved' });
  const chat = useAmChatStore();
  await chat.ensureSession();
  expect(chat.sessionId).toBe('saved');
  sockets[0].hello('physical');
  expect(JSON.parse(sockets[0].send.mock.calls[0][0]).session_id).toBe('saved');
  expect(chat.sessionId).toBe('saved');
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'saved' });
});

it('忽略其他角色的会话号，显式空串不恢复已保存的会话', async () => {
  setStorageJson('lastSessionId', { agentId: 'other', sessionId: 'foreign' });
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('first');
  expect(JSON.parse(sockets[0].send.mock.calls[0][0]).session_id).toBe('');
  expect(chat.sessionId).toBe('first');
  await chat.ensureSession('');
  expect(lastSession()).toBeNull();
  sockets[1].hello('second');
  expect(JSON.parse(sockets[1].send.mock.calls[0][0]).session_id).toBe('');
  expect(chat.sessionId).toBe('second');
});

it('真正握手失败时回滚消息、恢复原连接，不把失败目标的上下文带回去', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('old');
  chat.pushAssistant('原会话');
  const opened = chat.openSession('past', [{ id: 'h-0', role: 'user', text: '另一段对话', at: 1 }]);
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  sockets[1].onclose?.({ code: 4401 });
  await expect(opened).rejects.toThrow('会话连接失败');
  expect(chat.sessionId).toBe('old');
  expect(chat.messages[0].text).toBe('原会话');
  await vi.waitFor(() => expect(sockets).toHaveLength(3));
  sockets[2].hello('physical');
  expect(JSON.parse(sockets[2].send.mock.calls[0][0]).session_id).toBe('old');
  expect(chat.canSend).toBe(true);
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'old' });
  chat.sendText('继续');
  const rollbackPayload = JSON.parse(sockets[2].send.mock.calls.at(-1)![0]);
  expect(rollbackPayload.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(JSON.stringify(rollbackPayload.diary_context)).not.toContain('另一段对话');
});

it('新建会话等不到 hello 时还原上次保存的会话和轮次，并重新请求原会话', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('original');
  chat.userTurnsSinceReview = 3;
  const failed = expect(chat.newSession()).rejects.toThrow('会话连接超时');
  await vi.advanceTimersByTimeAsync(0);
  expect(lastSession()).toBeNull();
  await vi.advanceTimersByTimeAsync(15_000);
  await failed;
  expect(chat.userTurnsSinceReview).toBe(3);
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'original' });
  sockets[2].hello('physical');
  expect(JSON.parse(sockets[2].send.mock.calls[0][0]).session_id).toBe('original');
  expect(chat.canSend).toBe(true);
});

it('切换中主动断开不触发旧会话的恢复', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('old');
  const opened = chat.openSession('past', []);
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  await chat.disconnect();
  await expect(opened).rejects.toThrow('会话连接失败');
  expect(sockets).toHaveLength(2);
  expect(chat.sessionId).toBe('');
  expect(lastSession()).toBeNull();
});

it('断开后不复用旧的设备准备任务，迟到的任务也不能重开连接', async () => {
  const chat = useAmChatStore();
  let release!: () => void;
  loadAgents.mockReturnValueOnce(new Promise<void>((resolve) => { release = resolve; }));
  const stale = chat.ensureSession('old');
  await chat.disconnect();
  await chat.ensureSession();
  sockets[0].hello('new');
  release();
  await stale;
  expect(sockets).toHaveLength(1);
  expect(chat.sessionId).toBe('new');
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'new' });
});

it('握手前发图不上屏、不等待回复，握手成功后也不补发', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  chat.sendImage('data:image/png;base64,iVBORw0KGgo=', '');
  expect(socket.send).not.toHaveBeenCalled();
  expect(chat.messages).toEqual([]);
  expect(chat.awaitingReply).toBe(false);

  socket.hello('first');
  expect(socket.send.mock.calls.map(([raw]) => JSON.parse(raw).type)).toEqual(['hello']);
});

it('已连接时发送无提示词的 PNG：帧用纯 base64 和默认提示，本地保留原图并等待回复', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('first');
  socket.send.mockClear();

  const dataUrl = 'data:image/png;base64,iVBORw0KGgo=';
  chat.sendImage(dataUrl, '');
  expect(socket.send).toHaveBeenCalledOnce();
  expect(JSON.parse(socket.send.mock.calls[0][0])).toEqual({
    type: 'image',
    image_data: 'iVBORw0KGgo=',
    image_format: 'png',
    text: '请描述这张图片',
  });
  expect(chat.messages).toMatchObject([{ role: 'user', image: dataUrl, text: '' }]);
  expect(chat.awaitingReply).toBe(true);
});

it('历史文字和重新生成只请求文字，未收到 tts:start 也逐句拼接、落库，下一轮舞台正常播放', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('history');
  const lastFrame = () => JSON.parse(socket.send.mock.calls.at(-1)![0]);
  const textFrame = {
    type: 'text', text: '你好', suppress_tts: true, user_persona: '',
    diary_context: expect.arrayContaining([expect.objectContaining({ id: 'reply-style' })]),
  };

  chat.sendText(' 你好 ', { suppressTts: true });
  expect(lastFrame()).toEqual(textFrame);
  expect(chat.awaitingReply).toBe(true);
  for (const text of ['早上好。', '吃饭了吗？']) {
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text });
    expect(chat.awaitingReply).toBe(false);
    expect(chat.speaking).toBe(false);
    chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  }
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant).toMatchObject({ text: '早上好。吃饭了吗？', pending: false });
  expect(logSessionMessage).toHaveBeenCalledWith(expect.objectContaining({ role: 'assistant', text: '早上好。吃饭了吗？' }));

  socket.send.mockClear();
  expect(chat.regenerateLast({ suppressTts: true })).toBe(true);
  expect(lastFrame()).toEqual(textFrame);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '你好呀！' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  // 只有逐句帧、没有 stop 时也不能一直挂着输入中气泡。
  vi.advanceTimersByTime(2500);
  expect(chat.lastAssistant).toMatchObject({ text: '你好呀！', pending: false });
  expect(chat.awaitingReply).toBe(false);
  expect(chat.speaking).toBe(false);
  expect(playback.unlock).not.toHaveBeenCalled();
  expect(playback.push).not.toHaveBeenCalled();

  chat.sendText('继续');
  expect(lastFrame()).not.toHaveProperty('suppress_tts');
  socket.onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).toHaveBeenCalledOnce();
  expect(chat.speaking).toBe(true);
});

it('历史发图在顶层传 suppress_tts，即使收到旧服务端的 start 和音频帧也只显示文字', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('history-image');
  chat.sendImage('data:image/png;base64,YQ==', ' 看看 ', { suppressTts: true });
  expect(JSON.parse(socket.send.mock.calls.at(-1)![0])).toEqual({
    type: 'image', image_format: 'png', image_data: 'YQ==', text: '看看', suppress_tts: true,
  });
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '是猫。' });
  socket.onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).not.toHaveBeenCalled();
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant).toMatchObject({ text: '是猫。', pending: false });
});

it('历史页本地彩蛋也只显示文字，舞台仍播放原语音', () => {
  // 测试别受真实时钟影响（CI 常在默认免打扰时段 00:30–07:00 跑）
  setPrefs({ dndStart: '00:00', dndEnd: '00:00' });
  onTestFinished(() => { setPrefs({ dndStart: '00:30', dndEnd: '07:00' }); });
  const chat = useAmChatStore();
  vi.mocked(playSfx).mockClear();
  chat.sendText('nullpo', { suppressTts: true });
  expect(chat.lastAssistant?.text).toBeTruthy();
  expect(playSfx).not.toHaveBeenCalled();
  chat.sendText('nullpo');
  expect(playSfx).toHaveBeenCalledOnce();
});

it('C13：nullpo 遵守 prefs.easterEggAudio / 静音 / 免打扰；非 nullpo 彩蛋遇快速 TTS 自动 stopSfx 防叠音', async () => {
  // 同上：避免 CI 在默认免打扰时段运行时 audio 被 DND 静音
  setPrefs({ dndStart: '00:00', dndEnd: '00:00' });
  onTestFinished(() => { setPrefs({ dndStart: '00:30', dndEnd: '07:00' }); });
  const chat = useAmChatStore();
  vi.mocked(playSfx).mockClear();

  // 1. easterEggAudio 关闭时 nullpo 不播原声
  setPrefs({ easterEggAudio: false });
  try {
    chat.sendText('nullpo');
    expect(playSfx).not.toHaveBeenCalled();
  } finally {
    setPrefs({ easterEggAudio: true });
  }

  // 2. 静音时 nullpo 不播原声
  chat.muted = true;
  chat.sendText('nullpo');
  expect(playSfx).not.toHaveBeenCalled();
  chat.muted = false;

  // 3. 非 nullpo 彩蛋播本地原声后，服务端快速下发 tts:start 时立即 stopSfx() 防双声叠音
  const opened = chat.openSession('egg-sfx', []);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('egg-sfx');
  await opened;

  vi.mocked(playSfx).mockClear();
  vi.mocked(stopSfx).mockClear();
  chat.sendText('克莉斯缇娜');
  expect(playSfx).toHaveBeenCalledOnce();
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(stopSfx).toHaveBeenCalledOnce();
});

it('切换会话后只在第一轮注入该会话历史，之后不再重复', async () => {
  const chat = useAmChatStore();
  const messages = [
    { id: 'h-0', role: 'user' as const, text: '以前说过什么', at: 1 },
    { id: 'h-1', role: 'assistant' as const, text: '你说要早睡', at: 2 },
  ];
  const opened = chat.openSession('past', messages);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('past');
  await opened;

  chat.sendText('继续');
  const first = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(JSON.stringify(first.diary_context)).toContain('以前说过什么');
  expect(JSON.stringify(first.diary_context)).toContain('你说要早睡');

  chat.sendText('再来一句');
  const second = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(second.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(JSON.stringify(second.diary_context)).not.toContain('以前说过什么');

  // 新建会话清掉待注入的内容，不能把上一段历史带进新会话
  const created = chat.newSession();
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  sockets[1].hello('new');
  await created;
  chat.sendText('新会话第一句');
  const fresh = JSON.parse(sockets[1].send.mock.calls.at(-1)![0]);
  expect(fresh.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(JSON.stringify(fresh.diary_context)).not.toContain('以前说过什么');
});

it('清空不打断当前会话，重连不恢复旧会话标记，续聊不再注入旧消息', async () => {
  const chat = useAmChatStore();
  const opened = chat.openSession('past', [{ id: 'h-0', role: 'user', text: '旧消息', at: 1 }]);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('past');
  await opened;
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'past' });

  chat.clearMessages();
  chat.clearLocalHistory();
  expect(chat.messages).toEqual([]);
  expect(lastSession()).toBeNull();
  expect(chat.sessionId).toBe('past');
  expect(chat.canSend).toBe(true);
  expect(sockets[0].close).not.toHaveBeenCalled();

  vi.useFakeTimers();
  sockets[0].onclose?.({ code: 1006 });
  vi.advanceTimersByTime(800);
  sockets[1].hello('physical-2');
  expect(lastSession()).toBeNull();

  chat.sendText('新消息');
  const resumed = JSON.parse(sockets[1].send.mock.calls.at(-1)![0]);
  expect(resumed.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(JSON.stringify(resumed.diary_context)).not.toContain('旧消息');
  expect(lastSession()).toEqual({ agentId: 'agent', sessionId: 'past' });
});

it('每轮都按 token 预算带上其它会话的历史，且不含当前会话', async () => {
  const chat = useAmChatStore();
  vi.mocked(loadHistory).mockReturnValue([
    { role: 'user', text: '上次说想学吉他', at: 1, sessionId: 'older' },
    { role: 'assistant', text: '那先从爬格子开始', at: 2, sessionId: 'older' },
    { role: 'user', text: '当前会话里的内容', at: 3, sessionId: 'past' },
  ]);
  const opened = chat.openSession('past', []);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('past');
  await opened;

  chat.sendText('第一句');
  const first = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  const firstCtx = JSON.stringify(first.diary_context);
  expect(firstCtx).toContain('上次说想学吉他');
  expect(firstCtx).not.toContain('当前会话里的内容');

  // 不是「只带一次」：下一轮仍在预算内的旧会话历史照样带上
  chat.sendText('第二句');
  const second = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(JSON.stringify(second.diary_context)).toContain('上次说想学吉他');
  vi.mocked(loadHistory).mockReturnValue([]);
});

it('服务端重放上一轮完整 TTS 或同轮重复 sentence_start 均不产生重复气泡与重复落库', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('dedup');
  vi.mocked(logSessionMessage).mockClear();

  // 同一轮 tts:start 后重复收到相同 sentence_start 两次不会重复拼接
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在听。' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在听。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.messages.map((m) => [m.role, m.text])).toEqual([['assistant', '我在听。']]);

  // 服务端完整重放上一轮 tts:start -> sentence_start(同文本) -> tts:stop，以及重复 stop
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在听。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  // 跨 stop 不带 start 直接重发同文本 sentence_start 也不新增
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在听。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  expect(chat.messages.map((m) => [m.role, m.text])).toEqual([['assistant', '我在听。']]);
  const assistantLogs = vi.mocked(logSessionMessage).mock.calls.filter(([e]) => e.role === 'assistant');
  expect(assistantLogs).toHaveLength(1);
  expect(assistantLogs[0][0].text).toBe('我在听。');
});

it('被用户消息隔开的合法重复助手回复保留为两条气泡，sentence_end 后同句仍可正常拼接', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('legit-repeat');
  vi.mocked(logSessionMessage).mockClear();

  chat.sendText('嗯');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在。' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  chat.sendText('嗯');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在。' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  expect(chat.messages.map((m) => [m.role, m.text])).toEqual([
    ['user', '嗯'],
    ['assistant', '我在。'],
    ['user', '嗯'],
    ['assistant', '我在。'],
  ]);
  const assistantLogs = vi.mocked(logSessionMessage).mock.calls.filter(([e]) => e.role === 'assistant');
  expect(assistantLogs).toHaveLength(2);
});

it('迟到 STT 回填空占位用户气泡时标记替换，避免时间线同时残留语音占位与真实文本', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('stt-late');
  chat.pushMessage({ id: 'u-voice', role: 'user', text: '', at: 12345, pending: false });
  vi.mocked(logSessionMessage).mockClear();
  vi.mocked(markUserPlaceholderReplaced).mockClear();

  chat.onServerMessage({ type: 'stt', text: '帮我定个闹钟' });
  expect(chat.messages).toMatchObject([{ id: 'u-voice', role: 'user', text: '帮我定个闹钟', pending: false }]);
  expect(logSessionMessage).toHaveBeenCalledWith(expect.objectContaining({ at: 12345, role: 'user', text: '帮我定个闹钟' }));
  expect(markUserPlaceholderReplaced).toHaveBeenCalledWith(12345);
});

it('awaitingReply 30 秒超时自动复位；abort 后 speaking/awaitingReply 复位且可继续 sendText', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('unlock');

  chat.sendText('在吗');
  expect(chat.awaitingReply).toBe(true);
  vi.advanceTimersByTime(29_999);
  expect(chat.awaitingReply).toBe(true);
  vi.advanceTimersByTime(1);
  expect(chat.awaitingReply).toBe(false);

  chat.setAwaitingReply(true);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(true);
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(chat.speaking).toBe(true);
  expect(chat.awaitingReply).toBe(true);

  sockets[0].send.mockClear();
  chat.abort();
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(JSON.parse(sockets[0].send.mock.calls[0][0])).toEqual({ type: 'abort' });

  chat.sendText('换个话题');
  expect(chat.aborted).toBe(false);
  expect(chat.awaitingReply).toBe(true);
  expect(JSON.parse(sockets[0].send.mock.calls.at(-1)![0])).toMatchObject({ type: 'text', text: '换个话题' });
});

it('音乐播放：intro tts:stop 后收到 llm(sing) Reassert，间隙排空与等待均不清掉 sing，后续媒体帧正常播放且 MCP 不阻塞', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('music-sing');

  // 1. 锁定 sing 并播报引导语
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '给你唱一首两只老虎吧' });
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(playback.push).toHaveBeenCalledTimes(1);
  expect(chat.emotion).toBe('sing');
  expect(chat.speaking).toBe(true);
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.emotion).toBe('sing');

  // 2. 引导语结束后 ReassertMusicEmotion 重发 sing，撤销上一段 stoppedTts 与兜底定时器
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  expect(chat.emotion).toBe('sing');

  // 3. 模拟 intro 音频排空触发 onPlaybackEnd，以及 intro -> 媒体流之间超过 500ms 的空隙
  playback.options.onPlaybackEnd?.();
  expect(chat.emotion).toBe('sing');
  vi.advanceTimersByTime(1000);
  expect(chat.emotion).toBe('sing');
  expect(playback.stop).not.toHaveBeenCalled();

  // 4. 期间收到耗时 MCP tools/call（未 resolve）也不阻塞 WS 接收后续媒体音频帧
  mcpHandle.mockReturnValueOnce(new Promise<void>(() => {}));
  sockets[0].onmessage?.({
    data: JSON.stringify({
      type: 'mcp',
      payload: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'self.noop', arguments: {} } },
    }),
  });
  expect(mcpHandle).toHaveBeenCalledOnce();

  // 5. 媒体二进制帧（无新 tts:start）直接流式播放，保持 sing 且 speaking=true
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(chat.emotion).toBe('sing');
  expect(chat.speaking).toBe(true);
  expect(playback.push).toHaveBeenCalledTimes(3);
});

it('额度/订阅不足固定文案只展示文字不播放语音，不卡状态且后续正常回复恢复播放', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('quota-prompt');
  vi.mocked(logSessionMessage).mockClear();

  chat.sendText('陪我聊聊吧');
  expect(chat.awaitingReply).toBe(true);
  expect(chat.speaking).toBe(false);

  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(true);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: BILLING_QUOTA_EXHAUSTED_TEXT });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.level).toBe(0);
  expect(chat.lastAssistant?.text).toBe(BILLING_QUOTA_EXHAUSTED_TEXT);

  // 丢弃随后到达的本地提示音音频帧，不能 push 到播放器也不能把 speaking 顶回 true
  sockets[0].onmessage?.({ data: new ArrayBuffer(16) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(16) });
  expect(playback.push).not.toHaveBeenCalled();
  expect(chat.speaking).toBe(false);

  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.lastAssistant?.text).toBe(BILLING_QUOTA_EXHAUSTED_TEXT);
  expect(chat.lastAssistant?.pending).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();
  expect(
    vi.mocked(logSessionMessage).mock.calls.some(
      ([e]) => e.role === 'assistant' && e.text === BILLING_QUOTA_EXHAUSTED_TEXT,
    ),
  ).toBe(true);

  // 随后新一轮正常回复解锁音频并正常 playback.push（同时确认普通提及“订阅/积分”的句子不被误伤）
  expect(isQuotaExhaustedPrompt('今天聊聊会员订阅和积分规则怎么样？')).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '正常回复' });
  expect(chat.speaking).toBe(true);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(chat.speaking).toBe(true);
  expect(chat.lastAssistant?.text).toBe('正常回复');
  expect(playback.push).toHaveBeenCalledOnce();
});

it('纯文字无音频帧响应：保留文本、不调用 playback.push，tts:stop 后 500ms 复位 speaking 与 awaitingReply', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('text-only');

  chat.sendText('你好');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '只显示文字' });
  expect(chat.speaking).toBe(true);
  expect(chat.awaitingReply).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  vi.advanceTimersByTime(500);
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.lastAssistant?.text).toBe('只显示文字');
  expect(chat.lastAssistant?.pending).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();
});

it('额度/积分不足的 error 与 server 帧停播并屏蔽音频，仅展示错误条且不卡状态', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('quota-error');

  chat.setAwaitingReply(true);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '正在处理…' });
  expect(chat.speaking).toBe(true);
  chat.onServerMessage({
    type: 'error',
    code: 'INSUFFICIENT_CREDITS',
    message: '积分余额不足，请充值后继续使用',
  });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('积分余额不足，请充值后继续使用');
  expect(playback.stop).toHaveBeenCalledTimes(1);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).not.toHaveBeenCalled();
  expect(chat.speaking).toBe(false);

  chat.setAwaitingReply(true);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({
    type: 'server',
    status: 'error',
    code: 'OUTSTANDING_DEBT',
    message: '存在未清偿的计费欠额，请充值后再继续使用',
  });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('存在未清偿的计费欠额，请充值后再继续使用');
  expect(playback.stop).toHaveBeenCalledTimes(2);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).not.toHaveBeenCalled();

  // 新一轮 tts:start 恢复播放
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).toHaveBeenCalledOnce();
  expect(chat.speaking).toBe(true);
});

it('非实时模式下 tts:stop 后持续涌入无 start 媒体音频帧时解除上轮兜底，帧间隙不误停播、不掉 sing，最终 stop 后正常收口', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('music-no-start');

  // 引导语播放，且 ReassertMusicEmotion 先于延迟的 tts:stop 到达
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'start', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '给你唱一首星之所在吧' });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  // 随后直接推入连续音乐帧（无新 tts:start、无新 llm），应识别为持续流并解除上轮 stoppedTts
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  await vi.advanceTimersByTimeAsync(1000);
  expect(playback.stop).not.toHaveBeenCalled();
  expect(chat.emotion).toBe('sing');
  expect(chat.speaking).toBe(true);
  expect(playback.push).toHaveBeenCalledTimes(4);

  // 歌曲中间出现短暂断流触发 onPlaybackEnd，仍不提前清掉 sing
  playback.options.onPlaybackEnd?.();
  expect(chat.emotion).toBe('sing');
  expect(playback.stop).not.toHaveBeenCalled();

  // 后续音频帧继续正常 push，直至最终 tts:stop + 播完才收口
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).toHaveBeenCalledTimes(5);
  expect(chat.speaking).toBe(true);
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  expect(chat.speaking).toBe(false);
  expect(chat.emotion).toBe('neutral');
});

it('静默自审（selfReview）不会在 10 轮后触发唱歌/媒体播放期间发送 silent text 或丢弃音频帧；普通回复在播完静默后仍正常触发', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('review-music');

  // 1) 第 10 轮点歌：tts:stop 到达时正在播放/唱歌，不能发 silent REVIEW_PROMPT 也不能置 reviewing=true
  chat.userTurnsSinceReview = 9;
  chat.sendText('给我唱首歌');
  expect(chat.userTurnsSinceReview).toBe(10);
  sockets[0].send.mockClear();

  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'start', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '给你唱一首两只老虎吧' });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });

  // tts:stop 当下不发静默自审，避免服务端挂起 mediaPlayer
  expect(sockets[0].send).not.toHaveBeenCalled();
  expect(chat.reviewing).toBe(false);

  // Reassert sing + >500ms 间隙 + 音乐帧：全程不触发自审、不丢帧
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  playback.options.onPlaybackEnd?.();
  await vi.advanceTimersByTimeAsync(1000);
  expect(sockets[0].send).not.toHaveBeenCalled();
  expect(chat.reviewing).toBe(false);
  expect(chat.emotion).toBe('sing');

  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).toHaveBeenCalledTimes(3);
  expect(chat.speaking).toBe(true);

  // 歌曲彻底结束（tts:stop + onPlaybackEnd）并静默一段时间后，自审才正常触发
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  expect(chat.emotion).toBe('neutral');
  expect(sockets[0].send).not.toHaveBeenCalled();

  await vi.advanceTimersByTimeAsync(2500);
  expect(chat.reviewing).toBe(true);
  expect(sockets[0].send).toHaveBeenCalledOnce();
  const reviewFrame = JSON.parse(sockets[0].send.mock.calls[0][0]);
  expect(reviewFrame).toMatchObject({
    type: 'text',
    silent: true,
  });
  // 自审提示词把范围限定在用户本人透露的信息：不写她自己的设定，也不抄她的回复原文
  expect(reviewFrame.text).toContain('只记用户本人透露的这类信息');
  expect(reviewFrame.text).toContain('不要把你自己的人设或你的回复原文写进去');
  expect(reviewFrame.text).toContain('不要重复用户自己写的设定');
  // 自审回合 stop 后解除 reviewing
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.reviewing).toBe(false);

  // 2) 打断上一轮后立刻发新消息（abort + sendText）收到迟到的 tts:stop，不得误触自审打断新消息
  chat.lastReviewAt = 0;
  chat.userTurnsSinceReview = 10;
  chat.speaking = true;
  chat.abort();
  chat.sendText('下一首');
  sockets[0].send.mockClear();
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  await vi.advanceTimersByTimeAsync(3000);
  expect(chat.reviewing).toBe(false);
  expect(sockets[0].send).not.toHaveBeenCalled();
});

it('已登录有 nickname 与 username 时，sendText 与 regenerateLast 的 diary_context 均注入当前用户身份并保留本地记忆', async () => {
  authState.token = 'token';
  authState.isLoggedIn = true;
  authState.user = { username: 'okabe', nickname: '冈部伦太郎' };
  authState.displayName = '冈部伦太郎';
  renderMemoryMock.mockReturnValue('用户喜欢喝 Dr Pepper');

  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('user-identity');
  sockets[0].send.mockClear();

  chat.sendText('你到底知不知道我是谁？');
  const firstPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(firstPayload.type).toBe('text');
  const userEntry = firstPayload.diary_context.find((item: { id: string }) => item.id === 'current-user');
  const memoryEntry = firstPayload.diary_context.find((item: { id: string }) => item.id === 'local-memory');
  expect(userEntry).toMatchObject({ id: 'current-user', title: '当前用户名' });
  expect(userEntry.content).toContain('冈部伦太郎');
  expect(userEntry.content).toContain('okabe');
  expect(userEntry.content).toMatch(/优先.*冈部伦太郎/);
  expect(userEntry.content).toContain('并非日记条目');
  expect(memoryEntry).toMatchObject({ id: 'local-memory', title: '本地记忆', content: '用户喜欢喝 Dr Pepper' });

  // 助手回复完后触发 regenerateLast，重发同样携带当前用户身份与本地记忆并解锁音频
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '当然知道，冈部伦太郎。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  sockets[0].send.mockClear();
  playback.unlock.mockClear();

  expect(chat.regenerateLast()).toBe(true);
  expect(playback.unlock).toHaveBeenCalledOnce();
  const regenPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(regenPayload.text).toBe('你到底知不知道我是谁？');
  const regenUser = regenPayload.diary_context.find((item: { id: string }) => item.id === 'current-user');
  const regenMem = regenPayload.diary_context.find((item: { id: string }) => item.id === 'local-memory');
  expect(regenUser.content).toContain('冈部伦太郎');
  expect(regenUser.content).toContain('okabe');
  expect(regenMem.content).toBe('用户喜欢喝 Dr Pepper');
});

it('只有 username（无 nickname）时注入 username；未登录或用户名昵称均为空时不追加 current-user', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('user-identity-fallback');

  // 只有 username
  authState.token = 'token';
  authState.isLoggedIn = true;
  authState.user = { username: 'labmem001', nickname: '' };
  authState.displayName = 'labmem001';
  sockets[0].send.mockClear();
  chat.sendText('叫我一声');
  const onlyUser = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(onlyUser.diary_context.map((item: { id: string }) => item.id)).toEqual(['current-user', 'reply-style']);
  expect(onlyUser.diary_context[0]).toMatchObject({ id: 'current-user', title: '当前用户名' });
  expect(onlyUser.diary_context[0].content).toContain('labmem001');
  expect(onlyUser.diary_context[0].content).toContain('并非日记条目');

  // 用户名昵称均为空 -> 不追加 current-user，仅保留 reply-style
  authState.user = { username: '   ', nickname: null };
  authState.displayName = '';
  chat.sendText('匿名测试');
  const emptyNames = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(emptyNames.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);

  // 未登录（isLoggedIn=false）即使残留 user 也不追加 current-user，仅保留已有本地记忆与 reply-style
  authState.token = '';
  authState.isLoggedIn = false;
  authState.user = { username: 'stale', nickname: '旧昵称' };
  authState.displayName = '旧昵称';
  renderMemoryMock.mockReturnValue('本地笔记');
  chat.sendText('登出态测试');
  const loggedOut = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(loggedOut.diary_context.map((item: { id: string }) => item.id)).toEqual(['local-memory', 'reply-style']);
});

it('普通 sendText 与 regenerateLast 均注入 reply-style 回复风格约束，并与 current-user、本地记忆、历史条目按序共存', async () => {
  authState.token = 'token';
  authState.isLoggedIn = true;
  authState.user = { username: 'okabe', nickname: '冈部伦太郎' };
  authState.displayName = '冈部伦太郎';
  renderMemoryMock.mockReturnValue('用户喜欢喝 Dr Pepper');
  vi.mocked(loadHistory).mockReturnValue([
    { role: 'user', text: '上次聊到时间机器', at: 1, sessionId: 'older' },
  ]);

  try {
    const chat = useAmChatStore();
    const opened = chat.openSession('style-coexist', [
      { id: 'h-0', role: 'user', text: '之前在聊实验室', at: 2 },
    ]);
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('style-coexist');
    await opened;
    sockets[0].send.mockClear();

    chat.sendText('今天好累啊');
    const firstPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
    expect(firstPayload.diary_context.map((item: { id: string }) => item.id)).toEqual([
      'current-user',
      'local-memory',
      'session-history',
      'recent-history',
      'reply-style',
    ]);
    const styleEntry = firstPayload.diary_context.find((item: { id: string }) => item.id === 'reply-style');
    expect(styleEntry).toMatchObject({ id: 'reply-style', title: '回复风格' });
    expect(typeof styleEntry.createdAt).toBe('number');
    expect(styleEntry.content).toContain('自然口语');
    expect(styleEntry.content).toContain('简短回应');
    expect(styleEntry.content).toContain('不要写长篇大论');
    expect(styleEntry.content).toContain('说明书式清单');
    expect(styleEntry.content).toContain('不要复述');
    expect(styleEntry.content).toContain('不要客服腔');
    expect(styleEntry.content).toContain('不要主动发散');

    // 完成一轮回复后触发 regenerateLast，仍携带 reply-style 且与 current-user / local-memory / recent-history 共存
    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '辛苦啦，先歇会儿。' });
    chat.onServerMessage({ type: 'tts', state: 'stop' });
    playback.options.onPlaybackEnd?.();
    sockets[0].send.mockClear();

    expect(chat.regenerateLast()).toBe(true);
    const regenPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
    expect(regenPayload.diary_context.map((item: { id: string }) => item.id)).toEqual([
      'current-user',
      'local-memory',
      'recent-history',
      'reply-style',
    ]);
    const regenStyle = regenPayload.diary_context.find((item: { id: string }) => item.id === 'reply-style');
    expect(regenStyle).toMatchObject({ id: 'reply-style', title: '回复风格', content: styleEntry.content });

    // sendSilentText 保持不注入 diary_context
    sockets[0].send.mockClear();
    chat.sendSilentText('系统静默提示');
    const silentPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
    expect(silentPayload).toEqual({ type: 'text', text: '系统静默提示', silent: true });
  } finally {
    vi.mocked(loadHistory).mockReturnValue([]);
  }
});

it('未登录且无本地记忆、无历史时，sendText 与 regenerateLast 仍包含 reply-style 固定条目', async () => {
  authState.token = '';
  authState.isLoggedIn = false;
  authState.user = null;
  authState.displayName = '';
  renderMemoryMock.mockReturnValue('');

  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('guest-style');
  sockets[0].send.mockClear();

  chat.sendText('你好');
  const firstPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(firstPayload.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(firstPayload.diary_context[0]).toMatchObject({ id: 'reply-style', title: '回复风格' });
  expect(firstPayload.diary_context[0].content).toContain('简短回应');
  expect(firstPayload.diary_context[0].content).toContain('不要写长篇大论');

  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '嗨，怎么了？' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  sockets[0].send.mockClear();

  expect(chat.regenerateLast()).toBe(true);
  const regenPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(regenPayload.diary_context.map((item: { id: string }) => item.id)).toEqual(['reply-style']);
  expect(regenPayload.diary_context[0]).toMatchObject({ id: 'reply-style', title: '回复风格' });
  expect(regenPayload.diary_context[0].content).toContain('自然口语');
});

it('buildTextTurn 顶层实时携带 user_persona（空设定发空串以清空缓存），diary_context 不再含 user-persona，sendSilentText 不携带', async () => {
  authState.token = 'token';
  authState.isLoggedIn = true;
  authState.user = { username: 'okabe', nickname: '冈部伦太郎' };
  authState.displayName = '冈部伦太郎';
  renderMemoryMock.mockReturnValue('用户喜欢喝 Dr Pepper');
  getUserPersonaMock.mockReturnValue('  叫我伦太郎，聊实验时可以多展开一点  ');

  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('user-persona-turn');
  sockets[0].send.mockClear();

  chat.sendText('今天实验怎么样？');
  const firstPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(firstPayload.user_persona).toBe('叫我伦太郎，聊实验时可以多展开一点');
  expect(firstPayload.diary_context.map((item: { id: string }) => item.id)).toEqual([
    'current-user',
    'local-memory',
    'reply-style',
  ]);
  expect(firstPayload.diary_context.find((item: { id: string }) => item.id === 'user-persona')).toBeUndefined();

  // regenerateLast 同样顶层携带 user_persona，diary_context 不含 user-persona
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '实验很顺利，伦太郎。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  sockets[0].send.mockClear();

  expect(chat.regenerateLast()).toBe(true);
  const regenPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(regenPayload.user_persona).toBe('叫我伦太郎，聊实验时可以多展开一点');
  expect(regenPayload.diary_context.map((item: { id: string }) => item.id)).toEqual([
    'current-user',
    'local-memory',
    'reply-style',
  ]);

  // 实时读取最新设定（不缓存过期）
  getUserPersonaMock.mockReturnValue('改成叫我凤凰院凶真');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '好的。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  sockets[0].send.mockClear();

  chat.sendText('再叫我一次');
  const updatedPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect(updatedPayload.user_persona).toBe('改成叫我凤凰院凶真');
  expect(updatedPayload.diary_context.find((item: { id: string }) => item.id === 'user-persona')).toBeUndefined();

  // 无设定（空串/纯空白）时顶层显式带 user_persona: ''，让服务端清空缓存回落角色原设定
  getUserPersonaMock.mockReturnValue('   ');
  sockets[0].send.mockClear();
  chat.sendText('清空设定后测试');
  const emptyPersonaPayload = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]);
  expect('user_persona' in emptyPersonaPayload).toBe(true);
  expect(emptyPersonaPayload.user_persona).toBe('');
  expect(emptyPersonaPayload.diary_context.map((item: { id: string }) => item.id)).toEqual([
    'current-user',
    'local-memory',
    'reply-style',
  ]);

  // sendSilentText 不带 user_persona 也不带 diary_context
  getUserPersonaMock.mockReturnValue('仅普通文本带设定');
  sockets[0].send.mockClear();
  chat.sendSilentText('空闲问候');
  expect(JSON.parse(sockets[0].send.mock.calls.at(-1)![0])).toEqual({
    type: 'text',
    text: '空闲问候',
    silent: true,
  });
});

it('listenStartFrame 与 startRecording 实时携带 user_persona（空设定发空串以清空服务端缓存），listen:stop 不带', async () => {
  // 纯函数 listenStartFrame：空设定时字段必须存在且为 ''，非空时等于 renderUserPersona(...)
  getUserPersonaMock.mockReturnValue('');
  const emptyManual = listenStartFrame('manual');
  expect(Object.prototype.hasOwnProperty.call(emptyManual, 'user_persona')).toBe(true);
  expect(emptyManual).toEqual({ type: 'listen', state: 'start', mode: 'manual', user_persona: '' });

  getUserPersonaMock.mockReturnValue('   ');
  expect(listenStartFrame('realtime')).toEqual({
    type: 'listen',
    state: 'start',
    mode: 'realtime',
    user_persona: '',
  });

  getUserPersonaMock.mockReturnValue('叫我伦太郎，说话直率一点');
  expect(listenStartFrame('realtime')).toEqual({
    type: 'listen',
    state: 'start',
    mode: 'realtime',
    user_persona: renderUserPersona('叫我伦太郎，说话直率一点'),
  });

  // 端到端 startRecording / stopRecording / cancelRecording 验证
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('voice-persona-turn');

  // 1. 设定为空时：startRecording 发出的 listen:start 必须存在 user_persona: ''
  getUserPersonaMock.mockReturnValue('');
  sockets[0].send.mockClear();
  await chat.startRecording();
  const emptyStartFrame = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]) as Record<string, unknown>;
  expect('user_persona' in emptyStartFrame).toBe(true);
  expect(emptyStartFrame).toEqual({
    type: 'listen',
    state: 'start',
    mode: 'manual',
    user_persona: '',
  });

  sockets[0].send.mockClear();
  await chat.stopRecording();
  const stopFrame = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]) as Record<string, unknown>;
  expect(stopFrame).toEqual({ type: 'listen', state: 'stop' });
  expect('user_persona' in stopFrame).toBe(false);

  // 2. 写入设定后：下一次 startRecording 实时读取新设定
  getUserPersonaMock.mockReturnValue('请称呼我为冈部，语音回复保持简短');
  sockets[0].send.mockClear();
  await chat.startRecording();
  const withPersonaFrame = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]) as Record<string, unknown>;
  expect(withPersonaFrame).toEqual({
    type: 'listen',
    state: 'start',
    mode: 'manual',
    user_persona: renderUserPersona('请称呼我为冈部，语音回复保持简短'),
  });

  // cancelRecording 的 listen:stop 也不带 user_persona
  sockets[0].send.mockClear();
  await chat.cancelRecording();
  const cancelFrames = sockets[0].send.mock.calls.map(([raw]) => JSON.parse(raw as string) as Record<string, unknown>);
  expect(cancelFrames).toEqual([{ type: 'listen', state: 'stop' }, { type: 'abort' }]);
  expect('user_persona' in cancelFrames[0]).toBe(false);

  // 3. 清空设定（含纯空白）后：再次 startRecording 显式带 user_persona: ''
  getUserPersonaMock.mockReturnValue('   \n  ');
  sockets[0].send.mockClear();
  await chat.startRecording();
  const clearedStartFrame = JSON.parse(sockets[0].send.mock.calls.at(-1)![0]) as Record<string, unknown>;
  expect('user_persona' in clearedStartFrame).toBe(true);
  expect(clearedStartFrame).toEqual({
    type: 'listen',
    state: 'start',
    mode: 'manual',
    user_persona: '',
  });
});

it('唱歌态与无手势池情绪在 sentence_start 路径不触发 playMotion，非唱歌情绪仍正常触发手势', async () => {
  vi.useFakeTimers();
  // 跳过可能被前置用例写入的模块级 lastGestureAt 冷却窗
  vi.setSystemTime(Date.now() + 60_000);
  const randomSpy = vi.spyOn(Math, 'random').mockReturnValue(0);
  const playMotion = vi.fn(async () => '');
  stageBus.engine = { playMotion } as unknown as StageEngine;
  onTestFinished(() => {
    stageBus.engine = null;
    randomSpy.mockRestore();
  });

  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('sing-gesture-guard');

  // 唱歌态 + 首句 sentence_start：不回落 sayhi、不调用 playMotion，保持 sing
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '给你唱一首两只老虎吧' });
  expect(playMotion).not.toHaveBeenCalled();
  expect(chat.emotion).toBe('sing');

  // 未配置手势池的其它情绪也不再兜底落到 sayhi
  chat.onServerMessage({ type: 'llm', emotion: 'listen_song' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在认真听歌' });
  expect(playMotion).not.toHaveBeenCalled();
  expect(chat.emotion).toBe('listen_song');

  // 非唱歌且有手势池的情绪仍按概率触发随机手势
  chat.onServerMessage({ type: 'llm', emotion: 'happy' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '今天真开心！' });
  expect(playMotion).toHaveBeenCalledOnce();
  expect(playMotion).toHaveBeenCalledWith('giggle');
});

it('同值 sing 重发递增 emotionSeq 驱动组件重新 apply，非 sing 同值不额外递增，且 StageCanvas/StageView 接线一致', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('sing-seq');

  expect(chat.emotion).toBe('neutral');
  expect(chat.emotionSeq).toBe(0);

  // 首次进入 sing：emotion 值发生变化，不额外递增 emotionSeq
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  expect(chat.emotion).toBe('sing');
  expect(chat.emotionSeq).toBe(0);

  // 同值 sing 再次下发（llm 与 tts.emotion）：递增 emotionSeq 以便立绘恢复 singing
  chat.onServerMessage({ type: 'llm', emotion: 'sing' });
  expect(chat.emotion).toBe('sing');
  expect(chat.emotionSeq).toBe(1);

  chat.onServerMessage({ type: 'tts', state: 'start', emotion: 'sing' });
  expect(chat.emotion).toBe('sing');
  expect(chat.emotionSeq).toBe(2);

  // 非 sing 同值重发保持原有行为，不递增 emotionSeq
  chat.onServerMessage({ type: 'llm', emotion: 'happy' });
  expect(chat.emotionSeq).toBe(2);
  chat.onServerMessage({ type: 'llm', emotion: 'happy' });
  expect(chat.emotionSeq).toBe(2);

  const stageCanvas = readFileSync(new URL('../components/stage/StageCanvas.vue', import.meta.url), 'utf8');
  // props → 引擎的 watch 在 useStageEngine；emotionSeq 的声明与默认值仍在 StageCanvas
  const stageEngine = readFileSync(new URL('../composables/useStageEngine.ts', import.meta.url), 'utf8');
  const stageView = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
  expect(stageCanvas).toContain('emotionSeq?: number');
  expect(stageCanvas).toContain('emotionSeq: 0');
  expect(stageEngine).toContain('emotionSeq: number');
  expect(stageEngine).toContain('watch([() => props.emotion, () => props.emotionSeq], ([v]) => { void engine?.applyEmotion(v); })');
  expect(stageEngine).toContain("if (props.emotion !== 'neutral') await eng.applyEmotion(props.emotion)");
  expect(stageView).toMatch(/<StageCanvas[^>]*:emotion="chat\.emotion"[^>]*:emotion-seq="chat\.emotionSeq"/);
});

it('额度不足过渡态全程 speaking 保持 false 且不推音频；同轮已静默后后续句不顶回 speaking；空回复 stop 与正常播报复位不回归', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('quota-no-flash');

  // 1. tts:start -> 额度 sentence_start -> 同轮追加句/音频帧 -> tts:stop：每个阶段 speaking 均为 false
  chat.sendText('帮我查一下');
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(true);

  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(true);

  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: BILLING_QUOTA_EXHAUSTED_TEXT });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.level).toBe(0);

  // 同轮若还有后续 sentence_start 或音频帧，已被 suppressAudioForTurn 屏蔽，绝不能把 speaking 顶回 true
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '补充提示' });
  expect(chat.speaking).toBe(false);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(chat.speaking).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();

  chat.onServerMessage({ type: 'tts', state: 'sentence_end' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.speaking).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();

  // 2. 空回复：tts:start 直接到 tts:stop（无 sentence_start/音频帧），speaking 始终 false
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.speaking).toBe(false);

  // 3. 正常非额度播报：tts:start 时 false -> 首个非额度 sentence_start 置 true -> 音频帧入队 -> tts:stop + onPlaybackEnd 复位
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.speaking).toBe(false);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '好的，我来了。' });
  expect(chat.speaking).toBe(true);
  sockets[0].onmessage?.({ data: new ArrayBuffer(8) });
  expect(playback.push).toHaveBeenCalledOnce();
  expect(chat.speaking).toBe(true);
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
});

it('首连服务端主动问候全链路（无用户消息）：重复 hello 幂等、llm 设表情、tts 与音频正常上屏播报并落库', async () => {
  const chat = useAmChatStore();
  const readySpy = vi.fn();
  onTestFinished(wsManager.on('ready', readySpy));

  await chat.ensureSession();
  const socket = sockets[0];
  // 服务端首连刻意连发两次相同 hello，第二次被 WebSocketManager 幂等忽略
  socket.hello('greet-first');
  socket.onmessage?.({ data: JSON.stringify({ type: 'hello', session_id: 'greet-first' }) });

  expect(readySpy).toHaveBeenCalledOnce();
  expect(chat.connection).toBe('connected');
  expect(chat.sessionId).toBe('greet-first');
  expect(chat.messages).toEqual([]);
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.aborted).toBe(false);
  expect(chat.reviewing).toBe(false);
  expect(chat.error).toBe('');
  expect(chat.emotion).toBe('neutral');

  // 无任何用户消息 / sendText，服务端主动下发 llm emotion 与 emoji
  socket.onmessage?.({ data: JSON.stringify({ type: 'llm', emotion: 'happy', text: '😊' }) });
  expect(chat.emotion).toBe('happy');
  expect(chat.messages).toEqual([]);
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('');

  // tts:start 仅建空 pending assistant 气泡，不产生 user 气泡且不提前置 speaking=true
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  expect(chat.messages.some((m) => m.role === 'user')).toBe(false);
  expect(chat.messages).toHaveLength(1);
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: '', pending: true });
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('');
  expect(chat.emotion).toBe('happy');

  // 首个非额度 sentence_start 上屏问候文案并进入「在说」
  const greetingText = '嗨，欢迎回来！今天过得怎么样？';
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: greetingText }) });
  expect(chat.speaking).toBe(true);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('');
  expect(chat.messages).toHaveLength(1);
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: greetingText, pending: true });

  // 二进制 Opus 音频帧正常送入播放器并保持 speaking=true
  const audioFrame = new ArrayBuffer(16);
  socket.onmessage?.({ data: audioFrame });
  expect(playback.push).toHaveBeenCalledOnce();
  expect(playback.push).toHaveBeenCalledWith(audioFrame);
  expect(chat.speaking).toBe(true);
  playback.options.onLevel?.(0.6);
  expect(chat.level).toBe(0.6);
  expect(chat.error).toBe('');

  // sentence_end + tts:stop 收尾气泡文本，onPlaybackEnd 复位口型与 speaking
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  expect(chat.messages).toHaveLength(1);
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: greetingText, pending: false });
  expect(chat.error).toBe('');

  playback.options.onPlaybackEnd?.();
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.error).toBe('');
  expect(chat.emotion).toBe('happy');
  expect(chat.messages).toHaveLength(1);
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: greetingText, pending: false });

  // 全程未发过用户 text，且 logSessionMessage 仅记录一次 assistant 问候
  expect(socket.send.mock.calls.map(([raw]) => JSON.parse(raw).type)).toEqual(['hello']);
  const assistantLogs = vi.mocked(logSessionMessage).mock.calls.filter(([e]) => e.role === 'assistant');
  expect(assistantLogs).toHaveLength(1);
  expect(assistantLogs[0][0]).toMatchObject({
    role: 'assistant',
    text: greetingText,
    sessionId: 'greet-first',
  });
});

it('仅服务端 tts（无 llm emotion）的主动问候与播报不报错，正常上屏并保持当前表情', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('greet-tts-only');

  expect(chat.emotion).toBe('neutral');
  expect(chat.error).toBe('');

  // 无 llm 帧、纯文字 tts 问候（无二进制音频帧）
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  expect(chat.speaking).toBe(false);
  expect(chat.emotion).toBe('neutral');
  expect(chat.messages).toHaveLength(1);
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: '', pending: true });

  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '晚上好，我一直都在哦。' }) });
  expect(chat.speaking).toBe(true);
  expect(chat.awaitingReply).toBe(false);
  expect(chat.emotion).toBe('neutral');
  expect(chat.error).toBe('');
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: '晚上好，我一直都在哦。', pending: true });

  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  expect(chat.messages[0]).toMatchObject({ role: 'assistant', text: '晚上好，我一直都在哦。', pending: false });

  vi.advanceTimersByTime(500);
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(chat.emotion).toBe('neutral');
  expect(chat.error).toBe('');
  expect(playback.push).not.toHaveBeenCalled();

  // 当前已有非默认表情时，仅 tts 播报（甚至省略 tts:start）也保持当前表情不崩
  chat.emotion = 'relaxed';
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '记得早点休息。' }) });
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  vi.advanceTimersByTime(500);

  expect(chat.emotion).toBe('relaxed');
  expect(chat.speaking).toBe(false);
  expect(chat.error).toBe('');
  expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
    ['assistant', '晚上好，我一直都在哦。', false],
    ['assistant', '记得早点休息。', false],
  ]);
});

it('重复 hello 与断线重连不清空不重复追加问候，重连后新服务端播报成为独立下一条 assistant 消息', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  const readySpy = vi.fn();
  onTestFinished(wsManager.on('ready', readySpy));

  await chat.ensureSession();
  sockets[0].hello('greet-reconn');

  // 首连收到一条主动问候并完成播报
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '初次见面，请多关照！' }) });
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  vi.advanceTimersByTime(500);

  expect(readySpy).toHaveBeenCalledTimes(1);
  expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
    ['assistant', '初次见面，请多关照！', false],
  ]);

  // 同连接再次收到 hello：幂等忽略，不触发 ready、不改消息数、不重复落库
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'hello', session_id: 'greet-reconn' }) });
  expect(readySpy).toHaveBeenCalledTimes(1);
  expect(chat.messages).toHaveLength(1);
  expect(vi.mocked(logSessionMessage).mock.calls.filter(([e]) => e.role === 'assistant')).toHaveLength(1);

  // 断线自动重连并完成新连接握手（含重复 hello）：不清空已有消息，不凭空伪造问候
  sockets[0].onclose?.({ code: 1006 });
  vi.advanceTimersByTime(800);
  expect(sockets).toHaveLength(2);
  sockets[1].hello('greet-reconn-physical-2');
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'hello', session_id: 'greet-reconn-physical-2' }) });

  expect(readySpy).toHaveBeenCalledTimes(2);
  expect(chat.connection).toBe('connected');
  expect(chat.sessionId).toBe('greet-reconn');
  expect(chat.error).toBe('');
  expect(chat.speaking).toBe(false);
  expect(chat.awaitingReply).toBe(false);

  vi.advanceTimersByTime(5_000);
  expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
    ['assistant', '初次见面，请多关照！', false],
  ]);

  // 重连后再注入一条服务端主动播报：成为独立第二条 assistant 消息，不串句不重复拼接
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '刚刚网络抖了一下，我已经回来啦。' }) });
  sockets[1].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  playback.options.onPlaybackEnd?.();

  expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
    ['assistant', '初次见面，请多关照！', false],
    ['assistant', '刚刚网络抖了一下，我已经回来啦。', false],
  ]);
  expect(playback.push).toHaveBeenCalledOnce();
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(chat.error).toBe('');
  expect(vi.mocked(logSessionMessage).mock.calls.filter(([e]) => e.role === 'assistant')).toHaveLength(2);
});

it('断线重连后解除残留 aborted/reviewing/suppressAudioForTurn，不吞新连接首帧主动问候且全程无 error', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('guard-1');

  expect(chat.aborted).toBe(false);
  expect(chat.reviewing).toBe(false);
  expect(chat.error).toBe('');

  // 场景 1：旧连接刚触发 abort（2.5s 静默窗内）且 reviewing=true，随即断线并在 800ms 后自动重连
  chat.setReviewing(true);
  chat.abort();
  expect(chat.aborted).toBe(true);
  expect(chat.reviewing).toBe(true);

  sockets[0].onclose?.({ code: 1006 });
  vi.advanceTimersByTime(800);
  sockets[1].hello('guard-2');

  // 新连接握手完成后无需 sendText，aborted 与 reviewing 必须已复位，避免吞掉紧随 hello 的 llm/greeting 帧
  expect(chat.aborted).toBe(false);
  expect(chat.reviewing).toBe(false);
  expect(chat.error).toBe('');

  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'llm', emotion: 'happy', text: '😊' }) });
  expect(chat.emotion).toBe('happy');
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '重新连接成功，欢迎回来！' }) });
  sockets[1].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  playback.options.onPlaybackEnd?.();

  expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
    ['assistant', '重新连接成功，欢迎回来！', false],
  ]);
  expect(playback.push).toHaveBeenCalledTimes(1);
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  expect(chat.error).toBe('');

  // 场景 2：旧连接处于额度静音态（suppressAudioForTurn=true）后异常断开，手动 reconnect 后音频与无 start 问候均不被挡
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'start' }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: BILLING_QUOTA_EXHAUSTED_TEXT }) });
  sockets[1].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  sockets[1].onclose?.({ code: 4401, reason: '暂不可用' });
  expect(chat.connection).toBe('failed');

  chat.reconnect();
  sockets[2].hello('guard-3');
  expect(chat.connection).toBe('connected');
  expect(chat.error).toBe('');
  expect(chat.aborted).toBe(false);
  expect(chat.reviewing).toBe(false);

  sockets[2].onmessage?.({ data: JSON.stringify({ type: 'llm', emotion: 'winking' }) });
  sockets[2].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '额度恢复啦，我们继续聊吧！' }) });
  sockets[2].onmessage?.({ data: new ArrayBuffer(8) });
  sockets[2].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
  sockets[2].onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
  playback.options.onPlaybackEnd?.();

  expect(chat.emotion).toBe('winking');
  expect(chat.lastAssistant).toMatchObject({ text: '额度恢复啦，我们继续聊吧！', pending: false });
  expect(playback.push).toHaveBeenCalledTimes(2);
  expect(chat.speaking).toBe(false);
  expect(chat.error).toBe('');
});

it('lastAssistant 过滤空文本 pending 占位，实时落缓存并在重开页面时 hydrate 秒恢复（含中途关页与 localHistory 兜底）', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('cache-s1');

  // 1. 收到一条完整回复后，新一轮 tts:start 创建空 pending 占位时，lastAssistant 仍返回上一条有效回复
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.lastAssistant).toBeNull();
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '第一条完整回复。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant).toMatchObject({ text: '第一条完整回复。', pending: false });

  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.lastAssistant).toMatchObject({ text: '第一条完整回复。', pending: false });

  // 2. 流式半句尚未 tts:stop 就关页：实时落缓存，重开（新 Pinia 实例）立即 hydrate 并以 pending=false 恢复
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '半句还没说完，' });
  expect(chat.lastAssistant).toMatchObject({ text: '半句还没说完，', pending: true });

  setActivePinia(createPinia());
  const reopened = useAmChatStore();
  expect(reopened.messages).toEqual([]);
  expect(reopened.hydrate('agent')).toBe(true);
  expect(reopened.sessionId).toBe('cache-s1');
  expect(reopened.lastAssistant).toMatchObject({
    text: '半句还没说完，',
    pending: false,
    hydrated: true,
  });

  // 3. 云端补拉返回该会话完整回复时，原地升级半句且不重复
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (url.includes('/agent/agent/chat-history/cache-s1')) {
      return Response.json({
        code: 0,
        data: [
          { id: 101, chatType: 2, createdAt: new Date(reopened.lastAssistant!.at).toISOString(), content: '半句还没说完，现在补全了。' },
        ],
      });
    }
    return Response.json({ code: 0, data: [] });
  }));
  await reopened.syncCloudHistory('agent', { force: true });
  expect(reopened.lastAssistant).toMatchObject({
    serverId: 101,
    text: '半句还没说完，现在补全了。',
    pending: false,
  });
  expect(reopened.messages.filter((m) => m.text.startsWith('半句还没说完'))).toHaveLength(1);

  // 4. clearMessages 清除缓存并记录 clearedAt，旧云端记录无法回弹
  reopened.clearMessages();
  expect(reopened.messages).toEqual([]);
  reopened.mergeHistory([
    { id: 'history-old', serverId: 101, role: 'assistant', text: '旧消息不应回弹', at: Date.now() - 10_000, pending: false },
  ], 'agent');
  expect(reopened.messages).toEqual([]);
  expect(reopened.hydrate('agent')).toBe(false);

  // 5. 升级兼容：无 chat:* 快照时，hydrate 回退同步读取 localHistory
  await reopened.disconnect();
  vi.mocked(loadHistory).mockReturnValueOnce([
    { role: 'user', text: '旧版问题', at: 1000, sessionId: 'legacy-s' },
    { role: 'assistant', text: '旧版最新回复', at: 2000, sessionId: 'legacy-s' },
  ]);
  setActivePinia(createPinia());
  const upgraded = useAmChatStore();
  expect(upgraded.hydrate('agent')).toBe(true);
  expect(upgraded.lastAssistant).toMatchObject({ text: '旧版最新回复', pending: false, hydrated: true });
});

it('StageView / TogetherView / HistoryView 接入缓存水合、已完成回复 instant 上屏与 RINE 自动贴底', () => {
  const stage = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
  const together = readFileSync(new URL('../views/chat/TogetherView.vue', import.meta.url), 'utf8');
  const history = readFileSync(new URL('../views/chat/HistoryView.vue', import.meta.url), 'utf8');
  const rineChat = readFileSync(new URL('../composables/useRineChat.ts', import.meta.url), 'utf8');

  expect(stage).toContain('chat.hydrate(id)');
  expect(stage).toContain('chat.syncCloudHistory(id)');
  expect(stage).toContain('instant: () => !isGuest.value && Boolean(chat.lastAssistant && !chat.lastAssistant.pending)');
  expect(stage).toContain('const showBooting = computed(() => booting.value && !chat.isConnected && !fullSubtitle.value)');
  expect(stage).toContain('v-else-if="showBooting"');

  expect(together).toContain('chat.hydrate(id)');
  expect(together).toContain('chat.syncCloudHistory(id)');
  expect(together).toContain('instant: () => Boolean(chat.lastAssistant && !chat.lastAssistant.pending)');

  expect(history).toContain('useRineChat(');
  expect(history).toContain('@scroll.passive="onScroll"');
  expect(rineChat).toContain('chat.hydrate(id)');
  expect(rineChat).toContain('mergeTimelineEntries(');
  expect(rineChat).toContain('requestAnimationFrame');
  expect(rineChat).toContain('cancelScheduledScroll');
});

it('syncCloudHistory：换设备冷启动无本地缓存时回落拉取近期非空会话；显式 newSession 与访客态不反灌旧会话', async () => {
  const fetchMock = vi.fn(async (url: string) => {
    if (url.includes('/agent/agent/sessions')) {
      return Response.json({
        code: 0,
        data: { total: 1, list: [{ sessionId: 'cloud-prev', createdAt: '2026-12-22 09:00:00', chatCount: 2 }] },
      });
    }
    if (url.includes('/agent/agent/chat-history/cloud-prev')) {
      return Response.json({
        code: 0,
        data: [
          { id: 1, chatType: 1, createdAt: '2026-12-22 09:00:01', content: '昨天的问题' },
          { id: 2, chatType: 2, createdAt: '2026-12-22 09:00:05', content: '昨天最新的 AI 回复' },
        ],
      });
    }
    return Response.json({ code: 0, data: [] });
  });
  vi.stubGlobal('fetch', fetchMock);

  // 1. 访客态不发任何云端请求
  authState.isLoggedIn = false;
  authState.token = '';
  const guestChat = useAmChatStore();
  await guestChat.syncCloudHistory('agent');
  expect(fetchMock).not.toHaveBeenCalled();

  // 2. 已登录冷启动无本地缓存：自动拉取最近非空会话并恢复最新 AI 回复
  authState.isLoggedIn = true;
  authState.token = 'token';
  await guestChat.syncCloudHistory('agent');
  expect(guestChat.lastAssistant).toMatchObject({
    serverId: 2,
    text: '昨天最新的 AI 回复',
    sessionId: 'cloud-prev',
    pending: false,
  });

  // 3. 显式 newSession 后调用 syncCloudHistory 不把旧会话反灌覆盖空新会话
  const created = guestChat.newSession();
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('brand-new');
  await created;
  expect(guestChat.messages).toEqual([]);
  fetchMock.mockClear();
  await guestChat.syncCloudHistory('agent');
  expect(fetchMock).not.toHaveBeenCalled();
  expect(guestChat.messages).toEqual([]);
});

it('预约点回原会话时不播放第二遍拨号音，不自动开麦，不切换已清除的会话', async () => {
  const chat = useAmChatStore();
  chat.clearedSessionId = 'cleared';
  await chat.returnToAppointment('cleared');
  expect(sockets).toHaveLength(0);
  vi.mocked(playSfx).mockClear();
  const opened = chat.returnToAppointment('booked');
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('booked');
  await opened;
  expect(chat.sessionId).toBe('booked');
  expect(chat.recording).toBe(false);
  expect(chat.realtimeCall).toBe(false);
  expect(playSfx).not.toHaveBeenCalledWith('call-tone.ogg', expect.anything());
  expect(sockets[0].send.mock.calls.some(([s]) => typeof s === 'string' && s.includes('"listen"'))).toBe(false);
});

function transcript(socket: TestSocket, text: string, cursor?: number) {
  socket.onmessage?.({ data: JSON.stringify({ type: 'stt', text, text_cursor: cursor }) });
}

function deferredHistory() {
  let resolve!: (response: Response) => void;
  const response = new Promise<Response>(done => { resolve = done; });
  const fetch = vi.fn(() => response);
  vi.stubGlobal('fetch', fetch);
  return {
    fetch,
    async finish(data: unknown[]) {
      resolve(Response.json({ code: 0, data }));
      await new Promise<void>(done => setImmediate(done));
    },
  };
}

const historyRow = (id: number, content: string, chatType = 1) => ({
  id, content, chatType, createdAt: new Date(Date.now() - 1000).toISOString(),
});

it('重连后跳号只补拉原会话，和强制同步共用请求，保留新帧并按服务端 ID 去重', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  const chat = useAmChatStore();
  const history = deferredHistory();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  transcript(sockets[0], '第一句', 1);
  chat.pushAssistant('第二句');
  vi.setSystemTime(Date.now() + 2000);
  chat.historySyncedAgentId = 'agent';
  wsManager.reconnectNow();
  sockets[1].hello('physical');
  const start = vi.spyOn(chat, 'startRecording');
  const call = vi.spyOn(chat, 'startRealtimeCall');
  const current = sockets[1];
  transcript(current, '第四句', 4);
  transcript(current, '第四句', 4);
  transcript(current, '第五句', 5);
  expect(chat.messages.map(m => m.text)).toEqual(['第一句', '第二句', '第四句', '第五句']);
  expect(history.fetch).toHaveBeenCalledOnce();
  expect(history.fetch).toHaveBeenCalledWith(
    '/xiaozhi/agent/agent/chat-history/timeline', expect.objectContaining({ method: 'GET' }),
  );
  const sync = chat.syncCloudHistory('agent', { force: true });
  const missing = historyRow(3, '第三句', 2);
  await history.finish([
    missing, missing, historyRow(4, '第四句'),
    ...['image', 'audio', 'video'].map((contentType, i) => ({ ...historyRow(10 + i, '媒体'), contentType })),
  ]);
  await sync;
  transcript(current, '第四句', 4);
  expect(history.fetch).toHaveBeenCalledOnce();
  expect(chat.messages.map(m => m.text)).toEqual(['第一句', '第二句', '第三句', '第四句', '第五句']);
  expect(chat.messages.filter(m => m.serverId === 3)).toMatchObject([{ sessionId: 'timeline', hydrated: true }]);
  expect(chat.messages.filter(m => m.serverId === 4)).toHaveLength(1);
  expect(vi.mocked(logSessionMessage).mock.calls.some(([m]) => m.text === '第三句')).toBe(false);
  expect(current.send).toHaveBeenCalledOnce();
  expect(start).not.toHaveBeenCalled();
  expect(call).not.toHaveBeenCalled();
  expect(chat.recording).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();
});

it('已在同步时复用当前会话的请求，跳号的流式字幕只保留一份且可以继续拼接', async () => {
  const chat = useAmChatStore();
  const history = deferredHistory();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  chat.pushAssistant('上一轮');
  const sync = chat.syncCloudHistory('agent');
  expect(history.fetch).toHaveBeenCalledOnce();
  sockets[0].onmessage?.({ data: JSON.stringify({
    type: 'tts', state: 'sentence_start', textCursor: 3, text: '本轮',
  }) });
  const current = historyRow(2, '本轮', 2);
  await history.finish([historyRow(1, '补入'), current, current]);
  await sync;
  expect(history.fetch).toHaveBeenCalledOnce();
  expect(chat.lastAssistant).toMatchObject({ pending: true, text: '本轮' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '继续' });
  expect(chat.messages.map(m => m.text)).toEqual(['补入', '上一轮', '本轮继续']);
});

it('无游标、异会话、访客和已清空会话均不触发历史补拉', async () => {
  const chat = useAmChatStore();
  const fetch = vi.fn(async () => Response.json({ code: 0, data: [] }));
  vi.stubGlobal('fetch', fetch);
  await chat.ensureSession();
  sockets[0].hello('timeline');
  transcript(sockets[0], '无游标');
  expect(chat.messages.map(m => m.text)).toEqual(['无游标']);
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'llm', text: '旧', session_id: 'other', cursor: 8 }) });
  chat.clearMessages();
  chat.clearLocalHistory();
  transcript(sockets[0], '清空后', 3);
  authState.isLoggedIn = false;
  transcript(sockets[0], '访客', 5);
  expect(fetch).not.toHaveBeenCalled();
  expect(chat.messages.map(m => m.text)).toEqual(['清空后', '访客']);
  expect(sockets[0].send).toHaveBeenCalledOnce();
});

it('补拉失败不上报正文，不取其他会话，不丢新帧，下一缺口可重试', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  const logs = (['log', 'warn', 'error', 'debug', 'info'] as const).map(key => vi.spyOn(console, key));
  onTestFinished(() => logs.forEach(log => log.mockRestore()));
  const fetch = vi.fn()
    .mockRejectedValueOnce(new Error('PRIVATE_MARKER'))
    .mockResolvedValueOnce(Response.json({ code: 0, data: [historyRow(1, '补入')] }));
  vi.stubGlobal('fetch', fetch);
  transcript(sockets[0], '新帧', 3);
  await new Promise<void>(done => setImmediate(done));
  expect(chat.messages.map(m => m.text)).toEqual(['新帧']);
  expect(fetch).toHaveBeenCalledOnce();
  expect(chat.isConnected).toBe(true);
  expect(chat.error).toBe('');
  transcript(sockets[0], '后续', 5);
  await vi.waitFor(() => expect(chat.messages.map(m => m.text)).toEqual(['补入', '新帧', '后续']));
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(sockets[0].send).toHaveBeenCalledOnce();
  for (const log of logs) expect(log).not.toHaveBeenCalled();
});

it.each(['会话', '账号', '角色', '清空', '断线重连', '登出'])('补拉期间发生%s，迟到结果与旧连接都不能回灌', async (change) => {
  authState.userId = 'first';
  const chat = useAmChatStore();
  const history = deferredHistory();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  const old = sockets[0].onmessage!;
  transcript(sockets[0], '当前', 3);
  expect(history.fetch).toHaveBeenCalledOnce();
  if (change === '会话') {
    const switched = chat.openSession('next', []);
    await vi.waitFor(() => expect(sockets).toHaveLength(2));
    sockets[1].hello('next');
    await switched;
  } else if (change === '账号') {
    authState.userId = 'second';
  } else if (change === '角色') {
    chat.load('other');
  } else if (change === '清空') {
    chat.clearMessages();
    chat.clearLocalHistory();
  } else if (change === '断线重连') {
    sockets[0].onclose?.({ code: 1006 });
    wsManager.reconnectNow();
    sockets[1].hello('timeline');
  } else {
    await chat.disconnect();
  }
  await history.finish([historyRow(1, '迟到')]);
  old({ data: JSON.stringify({ type: 'llm', text: '旧', cursor: 6 }) });
  expect(chat.messages.some(m => m.text === '迟到')).toBe(false);
  expect(history.fetch).toHaveBeenCalledOnce();
  expect(chat.recording).toBe(false);
  expect(playback.push).not.toHaveBeenCalled();
});

it('普通同步已在查询近期会话时，新缺口只补当前会话，旧列表返回后不能再拉其他会话', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('current');
  let release!: (response: Response) => void;
  const sessions = new Promise<Response>(done => { release = done; });
  const fetch = vi.fn()
    .mockResolvedValueOnce(Response.json({ code: 0, data: [] }))
    .mockReturnValueOnce(sessions)
    .mockResolvedValueOnce(Response.json({ code: 0, data: [historyRow(1, '缺失')] }));
  vi.stubGlobal('fetch', fetch);
  const sync = chat.syncCloudHistory('agent');
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  transcript(sockets[0], '实时', 3);
  release(Response.json({ code: 0, data: [{ sessionId: 'other', chatCount: 1 }] }));
  await sync;
  await vi.waitFor(() => expect(chat.messages.map(m => m.text)).toEqual(['缺失', '实时']));
  expect(fetch.mock.calls.map(([url]) => url)).toEqual([
    '/xiaozhi/agent/agent/chat-history/current',
    '/xiaozhi/agent/agent/sessions?page=1&limit=20',
    '/xiaozhi/agent/agent/chat-history/current',
  ]);
});

it('同一会话重连后可立即补新缺口，旧请求晚于新请求返回也不能覆盖', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  const previous = deferredHistory();
  transcript(sockets[0], '前', 2);
  transcript(sockets[0], '中', 4);
  wsManager.reconnectNow();
  sockets[1].hello('timeline');
  const next = deferredHistory();
  transcript(sockets[1], '后', 6);
  await next.finish([historyRow(3, '补入')]);
  await previous.finish([historyRow(10, '迟到')]);
  expect(previous.fetch).toHaveBeenCalledOnce();
  expect(next.fetch).toHaveBeenCalledOnce();
  expect(chat.messages.map(m => m.text)).toEqual(['补入', '前', '中', '后']);
});

it('L1 单帧带隔离标记，回复和附言不进记忆、聊天快照和后续普通对话', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('screen-test');
  vi.mocked(appendHistory).mockClear();
  chat.sendImage('data:image/png;base64,YQ==', '临时附言', { screenLook: true });
  expect(JSON.parse(socket.send.mock.calls.at(-1)![0])).toMatchObject({ type: 'image', screen_look: true });
  expect(JSON.stringify(chat.messages)).not.toMatch(/临时附言|YQ==/);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '临时点评' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant).toMatchObject({ text: '临时点评', screenLook: true, pending: false });
  expect(logSessionMessage).not.toHaveBeenCalled();
  expect(appendHistory).not.toHaveBeenCalled();
  expect(chat.regenerateLast()).toBe(false);
  chat.stopScreenLook();
  expect(JSON.parse(socket.send.mock.calls.at(-1)![0])).toMatchObject({ type: 'abort', reason: 'screen_look_end' });
  expect(chat.messages.some(m => m.screenLook)).toBe(false);
  chat.sendText('普通对话');
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '普通回复' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  const stored = JSON.stringify(getStorageJson(chatStorageKey('agent'), null));
  expect(stored).toContain('普通回复');
  expect(stored).not.toMatch(/临时|看看这条|YQ==/);
  expect(JSON.stringify(vi.mocked(logSessionMessage).mock.calls)).not.toContain('临时');
});
