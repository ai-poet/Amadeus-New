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
