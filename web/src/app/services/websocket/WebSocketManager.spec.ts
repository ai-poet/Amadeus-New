import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { WebSocketManager } from './WebSocketManager';

class FakeWebSocket {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSING = 2;
  static readonly CLOSED = 3;

  readyState = FakeWebSocket.CONNECTING;
  binaryType = 'arraybuffer';
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string | ArrayBuffer }) => void) | null = null;
  onerror: (() => void) | null = null;
  onclose: ((ev: { code: number; reason: string }) => void) | null = null;
  send = vi.fn();
  close = vi.fn(() => {
    this.readyState = FakeWebSocket.CLOSED;
  });

  constructor(public readonly url: string) {
    sockets.push(this);
  }

  open(): void {
    this.readyState = FakeWebSocket.OPEN;
    this.onopen?.();
  }

  serverHello(sessionId = 'sess-1'): void {
    this.onmessage?.({
      data: JSON.stringify({
        type: 'hello',
        session_id: sessionId,
        version: 1,
        transport: 'websocket',
      }),
    });
  }

  drop(code = 1006, reason = ''): void {
    this.readyState = FakeWebSocket.CLOSED;
    this.onclose?.({ code, reason });
  }
}

let sockets: FakeWebSocket[] = [];

beforeEach(() => {
  sockets = [];
  vi.stubGlobal('WebSocket', FakeWebSocket as unknown as typeof WebSocket);
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('WebSocketManager hello location', () => {
  it('opts.location 存在时 hello 帧携带 location，缺失时完全不含 location 字段', () => {
    const withLoc = new WebSocketManager();
    withLoc.connect({
      deviceId: '02:11:22:33:44:55',
      clientId: 'client-1',
      agentId: 'agent-1',
      url: 'wss://example.com/xiaozhi/v1',
      location: { latitude: 36.0813, longitude: 120.3845 },
    });
    sockets[0].open();
    const helloWithLoc = JSON.parse(sockets[0].send.mock.calls[0][0]);
    expect(helloWithLoc).toEqual({
      type: 'hello',
      device_id: '02:11:22:33:44:55',
      client_type: 'app',
      transport: 'websocket',
      version: 1,
      session_id: '',
      agent_id: 'agent-1',
      agentId: 'agent-1',
      listen_mode: 'manual',
      features: { mcp: true },
      audio_params: { format: 'opus', sample_rate: 16000, channels: 1, frame_duration: 60 },
      location: { latitude: 36.0813, longitude: 120.3845 },
    });
    withLoc.disconnect();

    const withoutLoc = new WebSocketManager();
    withoutLoc.connect({
      deviceId: '02:11:22:33:44:55',
      clientId: 'client-1',
      agentId: 'agent-1',
      url: 'wss://example.com/xiaozhi/v1',
    });
    sockets[1].open();
    const helloWithoutLoc = JSON.parse(sockets[1].send.mock.calls[0][0]);
    expect(helloWithoutLoc).not.toHaveProperty('location');
    expect(helloWithoutLoc).toEqual({
      type: 'hello',
      device_id: '02:11:22:33:44:55',
      client_type: 'app',
      transport: 'websocket',
      version: 1,
      session_id: '',
      agent_id: 'agent-1',
      agentId: 'agent-1',
      listen_mode: 'manual',
      features: { mcp: true },
      audio_params: { format: 'opus', sample_rate: 16000, channels: 1, frame_duration: 60 },
    });
    withoutLoc.disconnect();
  });

  it('同参 connect 仅 location 变化时不重连；updateLocation 在未 open 时并入首帧 hello，已发 hello 后只用于下次重连', () => {
    vi.useFakeTimers();
    const manager = new WebSocketManager();
    const baseOpts = {
      deviceId: '02:11:22:33:44:55',
      clientId: 'client-1',
      agentId: 'agent-1',
      url: 'wss://example.com/xiaozhi/v1',
    };

    // 1. 建连尚未 open 时 updateLocation -> 首帧 hello 直接带上
    manager.connect(baseOpts);
    expect(sockets).toHaveLength(1);
    manager.updateLocation({ latitude: 36.08, longitude: 120.38 });
    // 同参仅 location 不同再次 connect -> 去重不重连
    manager.connect({ ...baseOpts, location: { latitude: 31.23, longitude: 121.47 } });
    expect(sockets).toHaveLength(1);

    sockets[0].open();
    expect(JSON.parse(sockets[0].send.mock.calls[0][0]).location).toEqual({
      latitude: 36.08,
      longitude: 120.38,
    });
    sockets[0].serverHello('sess-loc-1');
    expect(sockets[0].send).toHaveBeenCalledTimes(1);

    // 2. 已发过 hello 后更新定位：绝不重发 hello
    manager.updateLocation({ latitude: 31.23, longitude: 121.47 });
    expect(sockets[0].send).toHaveBeenCalledTimes(1);

    // 3. 断线重连后下一次 hello 自动携带最新定位
    sockets[0].drop(1006, 'network lost');
    vi.advanceTimersByTime(2000);
    expect(sockets).toHaveLength(2);
    sockets[1].open();
    const reconnectHello = JSON.parse(sockets[1].send.mock.calls[0][0]);
    expect(reconnectHello.location).toEqual({ latitude: 31.23, longitude: 121.47 });
    expect(reconnectHello.session_id).toBe('sess-loc-1');

    manager.disconnect();
  });
});

it('离线重连队列不携带可撤销的本机档案副本', () => {
  const manager = new WebSocketManager();
  manager.connect({ deviceId: 'device', clientId: 'app', url: 'wss://example.com/' });
  manager.send({
    type: 'text',
    text: 'hello',
    diary_context: [{ id: 'local-memory', title: '本地记忆', content: 'PRIVATE_MARKER', createdAt: 1 }],
  });
  sockets[0].open();
  sockets[0].serverHello();
  expect(sockets[0].send.mock.calls[1][0]).not.toContain('PRIVATE_MARKER');
  manager.disconnect();
});

it('4409 clears unsent writes and disables automatic and manual reconnect', () => {
  vi.useFakeTimers();
  const manager = new WebSocketManager();
  const opts = { deviceId: 'd', clientId: 'c', sessionId: 'same', url: 'wss://example.com/' };
  manager.connect(opts);
  manager.send({ type: 'text', text: 'pending' });
  sockets[0].drop(4409, 'writer:42');
  manager.send({ type: 'text', text: 'readonly' });
  manager.reconnectNow();
  manager.connect(opts);
  vi.advanceTimersByTime(60000);
  expect(manager.readOnly).toBe(true);
  expect(sockets).toHaveLength(1);
  manager.connect({ ...opts, sessionId: 'new' });
  sockets[1].open();
  sockets[1].serverHello('new');
  expect(sockets[1].send).toHaveBeenCalledTimes(1);
  manager.disconnect();
});

it('rejects new work when either limit fills and preserves four stop slots', () => {
  const manager = new WebSocketManager();
  manager.connect({ deviceId: 'd', clientId: 'c', url: 'wss://example.com/' });
  const error = vi.fn();
  manager.on('error', error);
  manager.send({ type: 'text', text: '字'.repeat(90000) });
  for (let i = 0; i < 65; i++) manager.send({ type: 'text', text: String(i) });
  for (let i = 0; i < 5; i++) manager.send({ type: 'abort' });
  sockets[0].open();
  sockets[0].serverHello();
  expect(sockets[0].send).toHaveBeenCalledTimes(69);
  expect(JSON.parse(sockets[0].send.mock.calls[1][0]).text).toBe('0');
  expect(error).toHaveBeenCalledTimes(3);
  manager.disconnect();
});

it('shares one monotonic dial deadline with the v2 proxy and retries at most once', () => {
  vi.useFakeTimers({ toFake: ['performance', 'setTimeout', 'clearTimeout'] });
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', postV2: vi.fn() });
  vi.stubGlobal('location', { host: '127.0.0.1:9123', protocol: 'http:' });
  const manager = new WebSocketManager();
  manager.connect({ deviceId: 'd', clientId: 'c', url: '/xiaozhi/v1' });
  const ttl = (i: number) => Number(new URL(sockets[i].url).searchParams.get('bridge_ttl'));
  expect(ttl(0)).toBe(15000);
  sockets[0].drop();
  vi.advanceTimersByTime(800);
  expect(ttl(1)).toBe(14200);
  sockets[1].drop();
  vi.advanceTimersByTime(60000);
  expect(sockets).toHaveLength(2);
  expect(manager.currentState).toBe('failed');
  manager.reconnectNow();
  sockets[2].open();
  vi.advanceTimersByTime(15000);
  expect(manager.currentState).toBe('failed');
  expect(sockets[2].close).toHaveBeenCalled();
  manager.disconnect();
});

it('requires confirmation on the same writer revision before asking for a transfer', async () => {
  const manager = new WebSocketManager();
  const call = vi.fn();
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', postV2: vi.fn(), call });
  manager.connect({ deviceId: 'd', clientId: 'c', sessionId: 'same', url: 'wss://example.com/' });
  sockets[0].drop(4409, 'writer:17');
  await manager.takeOver(async () => false);
  expect(manager.readOnly).toBe(true);
  await manager.takeOver(async () => {
    manager.disconnect();
    return true;
  });
  expect(call).not.toHaveBeenCalled();
  expect(sockets).toHaveLength(1);
});

const resumeOpts = { deviceId: 'phone', clientId: 'client', url: 'wss://example.com/', token: 'old' };

it('resumes the logical cursor and fresh token once, rejecting late sockets, foreign sessions and media', () => {
  vi.useFakeTimers();
  const manager = new WebSocketManager();
  const message = vi.fn();
  const audio = vi.fn();
  manager.on('message', message);
  manager.on('audio', audio);
  manager.connect(resumeOpts);
  const old = sockets[0];
  old.open();
  old.serverHello('timeline');
  const previous = old.onmessage!;
  const close = old.onclose!;
  const text = (id: string, cursor: number) => ({
    data: JSON.stringify({ type: 'stt', text: 'same', session_id: id, text_cursor: cursor }),
  });
  previous(text('timeline', 1));
  old.drop();
  manager.updateToken('Bearer new');
  manager.send({ type: 'text', text: 'once' });
  manager.send({ type: 'listen', state: 'start', mode: 'realtime' });
  manager.send({ type: 'video_frame', image: 'stale', frame_index: 1, timestamp: 123 });
  manager.sendAudio(new Uint8Array([1]));
  vi.advanceTimersByTime(799);
  expect(sockets).toHaveLength(1);
  vi.advanceTimersByTime(1);
  const next = sockets[1];
  expect(new URL(next.url).searchParams.get('token')).toBe('new');
  next.open();
  next.onmessage?.({ data: new ArrayBuffer(1) });
  expect(JSON.parse(next.send.mock.calls[0][0])).toMatchObject({ session_id: 'timeline', text_cursor: 1 });
  next.serverHello('physical');
  next.serverHello('physical');
  previous(text('timeline', 2));
  previous({ data: new ArrayBuffer(1) });
  close({ code: 4409, reason: 'replaced' });
  next.onmessage?.(text('timeline', 2));
  next.onmessage?.(text('physical', 1));
  next.onmessage?.(text('physical', 2));
  expect(message).toHaveBeenCalledTimes(2);
  expect(audio).not.toHaveBeenCalled();
  expect(manager.currentTextCursor).toBe(2);
  expect(next.send).toHaveBeenCalledTimes(2);
  expect(JSON.parse(next.send.mock.calls[1][0])).toEqual({ type: 'text', text: 'once' });
  next.drop();
  vi.advanceTimersByTime(800);
  sockets[2].open();
  sockets[2].serverHello('newer');
  expect(sockets[2].send).toHaveBeenCalledOnce();
  manager.disconnect();
  expect(manager.currentTextCursor).toBe(0);
  expect(manager.currentSessionId).toBe('');
});

it('pauses redial offline or hidden, backs off while visible and cancels cleanly', () => {
  vi.useFakeTimers();
  const win = new EventTarget();
  const doc = Object.assign(new EventTarget(), { hidden: false });
  vi.stubGlobal('window', win);
  vi.stubGlobal('document', doc);
  const manager = new WebSocketManager();
  manager.connect(resumeOpts);
  sockets[0].drop();
  vi.advanceTimersByTime(800);
  sockets[1].drop();
  vi.advanceTimersByTime(1599);
  expect(sockets).toHaveLength(2);
  win.dispatchEvent(new Event('offline'));
  doc.hidden = true;
  win.dispatchEvent(new Event('online'));
  vi.advanceTimersByTime(100_000);
  expect(sockets).toHaveLength(2);
  doc.hidden = false;
  doc.dispatchEvent(new Event('visibilitychange'));
  expect(sockets).toHaveLength(3);
  sockets[2].drop();
  manager.disconnect();
  win.dispatchEvent(new Event('online'));
  manager.reconnectNow();
  vi.advanceTimersByTime(100_000);
  expect(sockets).toHaveLength(3);
  expect(vi.getTimerCount()).toBe(0);
});

it('reports a bad resume, permits manual retry, and never transfers queued work to a different backend', () => {
  const manager = new WebSocketManager();
  manager.connect(resumeOpts);
  sockets[0].open();
  manager.send({ type: 'text', text: 'pending' });
  sockets[0].onmessage?.({ data: JSON.stringify({ type: 'hello', session_id: 's', text_cursor: 42 }) });
  expect(manager.currentState).toBe('failed');
  manager.reconnectNow();
  expect(sockets).toHaveLength(2);
  manager.connect({ ...resumeOpts, url: 'wss://another.example.com/' });
  sockets[2].open();
  sockets[2].serverHello();
  expect(sockets[2].send).toHaveBeenCalledOnce();
  manager.disconnect();
});

it('does not retry a stalled handshake in a background WebView or replay a partially flushed queue', () => {
  vi.useFakeTimers();
  const win = new EventTarget();
  vi.stubGlobal('window', win);
  const activity = (active: boolean) => win.dispatchEvent(Object.assign(new Event('amadeus:appstate'), { detail: { active } }));
  const manager = new WebSocketManager();
  manager.connect(resumeOpts);
  sockets[0].open();
  manager.send({ type: 'text', text: 'first' });
  manager.send({ type: 'text', text: 'second' });
  activity(false);
  vi.advanceTimersByTime(20_000);
  expect(sockets).toHaveLength(1);
  activity(true);
  sockets[1].open();
  sockets[1].send.mockImplementationOnce(() => {}).mockImplementationOnce(() => { throw new Error('closed'); });
  sockets[1].serverHello();
  expect(manager.currentState).toBe('reconnecting');
  vi.advanceTimersByTime(800);
  sockets[2].open();
  sockets[2].serverHello();
  expect(sockets[2].send).toHaveBeenCalledTimes(2);
  expect(JSON.parse(sockets[2].send.mock.calls[1][0]).text).toBe('second');
  manager.disconnect();
});

it('通话连接半开时主动断开，不等旧连接的关闭通知', () => {
  vi.useFakeTimers();
  const manager = new WebSocketManager();
  manager.connect(resumeOpts);
  sockets[0].open();
  sockets[0].serverHello();
  vi.advanceTimersByTime(50_000);
  expect(manager.currentState).toBe('connected');
  vi.advanceTimersByTime(25_000);
  expect(sockets[0].close).toHaveBeenCalledWith(1000, 'heartbeat timeout');
  expect(manager.currentState).toBe('reconnecting');
  vi.advanceTimersByTime(800);
  expect(sockets).toHaveLength(2);
  manager.disconnect();
});

describe('通话文字游标', () => {
  const frame = (fields: Record<string, unknown>) => ({ data: JSON.stringify(fields) });

  it('旧云省略游标时正常接通，重连保留已有进度，不补发、不推测缺口', () => {
    const manager = new WebSocketManager();
    const gap = vi.fn();
    const message = vi.fn();
    manager.on('gap', gap);
    manager.on('message', message);
    manager.connect(resumeOpts);
    sockets[0].open();
    sockets[0].serverHello();
    sockets[0].onmessage!(frame({ type: 'stt', text: 'a', cursor: 1 }));
    manager.reconnectNow();
    sockets[1].open();
    sockets[1].serverHello();
    for (const type of ['stt', 'llm', 'tts']) sockets[1].onmessage!(frame({ type, text: 'b' }));
    expect(manager.currentState).toBe('connected');
    expect(manager.currentTextCursor).toBe(1);
    expect(message).toHaveBeenCalledTimes(4);
    expect(gap).not.toHaveBeenCalled();
    expect(sockets[1].send).toHaveBeenCalledOnce();
    expect(JSON.parse(sockets[1].send.mock.calls[0][0])).toMatchObject({ type: 'hello', text_cursor: 1 });
    manager.disconnect();
  });

  it.each(['textCursor', 'cursor'])('兼容 %s，重连只发规范字段，物理连接换号后只报告本时间线缺口一次', (alias) => {
    const manager = new WebSocketManager();
    const gap = vi.fn();
    const message = vi.fn();
    manager.on('gap', gap);
    manager.on('message', message);
    manager.connect(resumeOpts);
    sockets[0].open();
    const old = sockets[0].onmessage!;
    old(frame({ type: 'hello', session_id: 'logical', text_cursor: 0, cursor: 0, textCursor: 0 }));
    old(frame({ type: 'stt', text: 'a', [alias]: 1 }));
    old(frame({ type: 'llm', text: 'b', cursor: 2, textCursor: 2, text_cursor: 2 }));
    expect(message.mock.calls.map(([m]) => m)).toEqual([
      { type: 'stt', text: 'a', text_cursor: 1 },
      { type: 'llm', text: 'b', text_cursor: 2 },
    ]);
    manager.reconnectNow();
    sockets[1].open();
    const hello = JSON.parse(sockets[1].send.mock.calls[0][0]);
    expect(hello).toMatchObject({ session_id: 'logical', text_cursor: 2 });
    expect(hello).not.toHaveProperty('textCursor');
    expect(hello).not.toHaveProperty('cursor');
    const next = sockets[1].onmessage!;
    next(frame({ type: 'hello', session_id: 'physical', [alias]: 2 }));
    old(frame({ type: 'stt', session_id: 'logical', cursor: 8 }));
    next(frame({ type: 'stt', session_id: 'logical', textCursor: 8 }));
    expect(gap).not.toHaveBeenCalled();
    for (const cursor of [4, 4, 3, 1]) {
      next(frame({ type: 'tts', state: 'sentence_start', session_id: 'physical', text: 'd', [alias]: cursor }));
    }
    expect(gap.mock.calls).toEqual([[{ sessionId: 'logical', expected: 3, received: 4 }]]);
    expect(message).toHaveBeenCalledTimes(3);
    expect(message).toHaveBeenLastCalledWith({
      type: 'tts', state: 'sentence_start', session_id: 'physical', text: 'd', text_cursor: 4,
    });
    expect(manager.currentTextCursor).toBe(4);
    manager.disconnect();
  });

  const invalid = [
    { text_cursor: 0, cursor: 1 }, { cursor: 0, textCursor: 2 }, { text_cursor: 0, textCursor: null },
    { cursor: '1' }, { text_cursor: false }, { textCursor: -1 }, { cursor: 1.5 },
    { textCursor: Number.MAX_SAFE_INTEGER }, { text_cursor: Number.MAX_SAFE_INTEGER + 1 },
  ];

  it.each([...invalid, { cursor: 1 }, { textCursor: 1 }])('握手拒绝非法或与本地不一致的游标 %#', (fields) => {
    const manager = new WebSocketManager();
    const ready = vi.fn();
    manager.on('ready', ready);
    manager.connect(resumeOpts);
    sockets[0].open();
    sockets[0].onmessage!(frame({ type: 'hello', session_id: 's', ...fields }));
    expect(manager.currentState).toBe('failed');
    expect(sockets[0].close).toHaveBeenCalledOnce();
    expect(ready).not.toHaveBeenCalled();
    manager.disconnect();
  });

  it.each(['stt', 'llm', 'tts'])('%s 非法或冲突字段整帧丢弃，下一合法帧仍可接收', (type) => {
    const manager = new WebSocketManager();
    const message = vi.fn();
    const gap = vi.fn();
    manager.on('message', message);
    manager.on('gap', gap);
    manager.connect(resumeOpts);
    sockets[0].open();
    sockets[0].serverHello();
    for (const fields of [...invalid, { text_cursor: 1, textCursor: 2 }, { cursor: 1, textCursor: 2 }]) {
      sockets[0].onmessage!(frame({ type, text: 'x', ...fields }));
    }
    expect(manager.currentTextCursor).toBe(0);
    expect(message).not.toHaveBeenCalled();
    expect(gap).not.toHaveBeenCalled();
    sockets[0].onmessage!(frame({ type, text: 'a', text_cursor: 1 }));
    expect(manager.currentTextCursor).toBe(1);
    expect(message).toHaveBeenCalledOnce();
    expect(gap).not.toHaveBeenCalled();
    manager.disconnect();
  });
});
