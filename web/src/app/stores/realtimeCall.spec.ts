import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PlayerOptions } from '@/app/services/audio/AudioPlayer';
import type { RecorderOptions } from '@/app/services/audio/AudioRecorder';
import { appendHistory } from '@/app/services/chat/localHistory';
import { VideoCall } from '@/app/services/media/videoCall';
import { logSessionMessage } from '@/app/services/memory/sessionLog';
import { renderUserPersona } from '@/app/services/userPersona';
import { wsManager } from '@/app/services/websocket';
import { useAmChatStore } from './chat';

const { loadAgents, playback, capture, getUserPersonaMock } = vi.hoisted(() => ({
  loadAgents: vi.fn(),
  playback: {
    options: {} as PlayerOptions,
    remainingMs: 0,
    replayLast: vi.fn(() => true),
    push: vi.fn(),
    stop: vi.fn(),
    unlock: vi.fn(),
    configure: vi.fn(),
  },
  capture: {
    instances: [] as Array<{
      opts: RecorderOptions;
      muted: boolean;
      stopped: boolean;
      destroyed: boolean;
    }>,
    startImpl: vi.fn(async () => {}),
    destroyImpl: vi.fn(async () => {}),
  },
  getUserPersonaMock: vi.fn(() => ''),
}));

vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: vi.fn(async () => ({ keys: [] })), get: vi.fn(async () => ({ value: null })), set: vi.fn(async () => {}), remove: vi.fn(async () => {}) },
}));
vi.mock('./auth', () => ({
  useAmAuthStore: () => ({ token: 'Bearer test-token-123', userId: '42' }),
}));
vi.mock('./device', () => ({
  useAmDeviceStore: () => ({
    activeAgentId: 'agent-kurisu',
    activeMac: '02:11:22:33:44:55',
    clientId: () => '021122334455-42-amadeus',
    loadAgents,
    ensureChatDevice: async () => ({ id: '02:11:22:33:44:55', macAddress: '02:11:22:33:44:55' }),
  }),
}));
vi.mock('@/app/services/audio/sfx', () => ({ playSfx: vi.fn(), stopSfx: vi.fn() }));
vi.mock('@/app/services/audio', () => {
  class MockRecorder {
    muted = false;
    stopped = false;
    destroyed = false;

    constructor(readonly opts: RecorderOptions) {
      capture.instances.push(this);
    }

    async start() {
      await capture.startImpl();
    }

    setMuted(m: boolean) {
      this.muted = m;
    }

    async stop() {
      this.stopped = true;
    }

    destroy() {
      this.destroyed = true;
      return capture.destroyImpl();
    }
  }

  return {
    AudioPlayer: class {
      constructor(options: PlayerOptions) {
        playback.options = options;
      }
      get playbackRemainingMs() {
        return playback.remainingMs;
      }
      setVolume = vi.fn();
      configure = playback.configure;
      replayLast = playback.replayLast;
      hasReplayCache = true;
      push = playback.push;
      stop = playback.stop;
      unlock = playback.unlock;
      destroy = async () => {};
    },
    AudioRecorder: MockRecorder,
    NativeAudioRecorder: MockRecorder,
  };
});
vi.mock('@/app/services/mcp/McpEndpoint', () => ({
  mcpEndpoint: { attach: vi.fn(), detach: vi.fn() },
}));
vi.mock('@/app/services/memory/localMemory', () => ({ renderMemory: () => '' }));
vi.mock('@/app/services/userPersona', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/services/userPersona')>();
  return { ...actual, getUserPersona: () => getUserPersonaMock() };
});
vi.mock('@/app/services/memory/sessionLog', () => ({
  logSessionMessage: vi.fn(),
  markUserPlaceholderReplaced: vi.fn(),
  readRecentEntries: vi.fn(async () => []),
}));
vi.mock('@/app/services/chat/localHistory', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/services/chat/localHistory')>();
  return {
    ...actual,
    appendHistory: vi.fn(),
    dropLastAssistant: vi.fn(),
    clearHistory: vi.fn(),
    loadHistory: vi.fn(() => []),
  };
});

const sockets: TestSocket[] = [];
class TestSocket {
  static OPEN = 1;
  readyState = TestSocket.OPEN;
  binaryType = 'blob';
  send = vi.fn();
  close = vi.fn((code: number, reason?: string) => this.onclose?.({ code, reason }));
  onopen?: () => void;
  onmessage?: (event: { data: string | ArrayBuffer }) => void;
  onclose?: (event: { code: number; reason?: string }) => void;

  constructor(readonly url: string) {
    sockets.push(this);
  }

  hello(
    sessionId: string,
    audioParams = { format: 'opus', sample_rate: 24000, channels: 1, frame_duration: 20 },
  ) {
    this.onopen?.();
    this.onmessage?.({
      data: JSON.stringify({
        type: 'hello',
        session_id: sessionId,
        agent_id: 'agent-kurisu',
        audio_params: audioParams,
      }),
    });
  }
}

function sentJsonFrames(socket: TestSocket): Array<Record<string, unknown>> {
  return socket.send.mock.calls
    .filter(([arg]) => typeof arg === 'string')
    .map(([arg]) => JSON.parse(arg as string) as Record<string, unknown>);
}

beforeEach(() => {
  setActivePinia(createPinia());
  vi.stubGlobal('WebSocket', TestSocket);
  sockets.length = 0;
  capture.instances.length = 0;
  capture.destroyImpl.mockReset().mockResolvedValue(undefined);
  capture.startImpl.mockReset().mockResolvedValue(undefined);
  loadAgents.mockReset().mockResolvedValue([]);
  playback.remainingMs = 0;
  playback.push.mockReset().mockResolvedValue(undefined);
  playback.stop.mockClear();
  playback.replayLast.mockClear();
  playback.unlock.mockClear();
  playback.configure.mockClear();
  getUserPersonaMock.mockReset().mockReturnValue('');
  vi.mocked(logSessionMessage).mockClear();
  vi.mocked(appendHistory).mockClear();
});

afterEach(async () => {
  await useAmChatStore().disconnect();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe('实时通话链路（TogetherView / startRealtimeCall）', () => {
  it('100 轮取消录音、通话、挂断与再接听，旧录音器没有新上行', async () => {
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('switch');
    for (let i = 0; i < 100; i++) {
      await chat.startRecording();
      expect(chat.recording).toBe(true);
      await chat.cancelRecording();
      for (let turn = 0; turn < 2; turn++) {
        const before = sockets.length;
        const opening = chat.startRealtimeCall();
        for (let tick = 0; tick < 20 && sockets.length === before; tick++) await Promise.resolve();
        const socket = sockets.at(-1)!;
        socket.hello('switch');
        await opening;
        expect(chat.recording).toBe(true);
        const mic = capture.instances.at(-1)!;
        await chat.stopRealtimeCall();
        const sent = socket.send.mock.calls.length;
        mic.opts.onFrame(new Uint8Array([1]));
        expect(socket.send).toHaveBeenCalledTimes(sent);
        expect(mic.destroyed).toBe(true);
        expect(chat.recording).toBe(false);
      }
    }
    expect(capture.instances).toHaveLength(300);
    expect(capture.instances.every(m => m.destroyed)).toBe(true);
  });

  it('初次握手中断后自动重连只恢复文字', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].onclose?.({ code: 1006 });
    vi.advanceTimersByTime(800);
    sockets[1].hello('reconnected');
    await start;
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(0);
    expect(sentJsonFrames(sockets[1])).toHaveLength(1);
  });

  it.each(['缺少麦克风权限', '采集已取消', '录音代次未确认'])('%s 后不能回落 Web 重新申请', async reason => {
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', capabilities: { androidHost: true } });
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('permission');
    capture.startImpl.mockRejectedValueOnce(new Error(reason));
    await chat.startRecording();
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(1);
    expect(capture.instances[0].destroyed).toBe(true);
  });

  it('原生启动失败后等完整释放再回落 Web，忽略原生迟到音频和错误', async () => {
    vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', capabilities: { androidHost: true } });
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('native-fallback');
    let released!: () => void;
    capture.startImpl.mockRejectedValueOnce(new Error('activate failed'));
    capture.destroyImpl.mockImplementationOnce(() => new Promise<void>(resolve => { released = resolve; }));
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      const opening = chat.startRecording();
      await vi.waitFor(() => expect(capture.destroyImpl).toHaveBeenCalledOnce());
      expect(capture.instances).toHaveLength(1);
      expect(chat.recording).toBe(false);
      released();
      await opening;
      expect(capture.instances).toHaveLength(2);
      expect(chat.recording).toBe(true);
      const sent = sockets[0].send.mock.calls.length;
      capture.instances[0].opts.onFrame(new Uint8Array([1]));
      capture.instances[0].opts.onError?.(new Error('stale error'));
      expect(sockets[0].send).toHaveBeenCalledTimes(sent);
      expect(chat.recording).toBe(true);
      capture.instances[1].opts.onFrame(new Uint8Array([2]));
      expect(sockets[0].send).toHaveBeenCalledTimes(sent + 1);
    } finally {
      released?.();
      warn.mockRestore();
    }
  });

  it('取消和重新开麦严格等待上一支 recorder 销毁，连续点击不会开两路', async () => {
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('manual');
    await Promise.all([chat.startRecording(), chat.startRecording()]);
    expect(capture.instances).toHaveLength(1);
    let release!: () => void;
    capture.destroyImpl.mockImplementationOnce(() => new Promise<void>((r) => { release = r; }));
    const closing = chat.cancelRecording();
    const opening = chat.startRecording();
    await Promise.resolve();
    expect(capture.instances).toHaveLength(1);
    release();
    await Promise.all([closing, opening]);
    expect(capture.instances).toHaveLength(2);
    expect(chat.recording).toBe(true);
    chat.abort();
    expect(capture.instances[1].destroyed).toBe(true);
    expect(chat.recording).toBe(false);
  });

  it('授权中切页取消、运行时采集错误都释放且不会误发迟到的 listen:start', async () => {
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('manual');
    let grant!: () => void;
    capture.startImpl.mockImplementationOnce(() => new Promise<void>((resolve) => { grant = resolve; }));
    const opening = chat.startRecording();
    await chat.cancelRecording();
    grant();
    await opening;
    expect(chat.recording).toBe(false);
    expect(capture.instances[0].destroyed).toBe(true);
    expect(sentJsonFrames(sockets[0]).filter(f => f.type === 'listen')).toEqual([]);
    await chat.startRecording();
    capture.instances[1].opts.onError?.(new Error('read failed'));
    expect(chat.recording).toBe(false);
    expect(capture.instances[1].destroyed).toBe(true);
    expect(chat.messages).toEqual([]);
  });

  it('切换保活策略重新采集但不重拨、不取消静音；打断回复不挂断通话', async () => {
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('keep-alive');
    await start;
    chat.setMuted(true);
    await chat.onKeepAliveChanged();
    expect(capture.instances[0].destroyed).toBe(true);
    expect(capture.instances[1].muted).toBe(true);
    chat.abort();
    expect(chat).toMatchObject({ realtimeCall: true, recording: true, muted: true });
    expect(sockets).toHaveLength(1);
    expect(capture.instances[1].destroyed).toBe(false);
  });

  it('冷启动进通话屏：等待 hello 握手完成后才开麦并发送 listen:start(realtime)，上行固定 16k/60ms', async () => {
    const chat = useAmChatStore();
    const starting = chat.startRealtimeCall();

    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    // 握手尚未返回 hello 时，不能提前跳过或漏开麦
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(0);

    const wsUrl = new URL(sockets[0].url);
    expect(wsUrl.searchParams.get('device-id')).toBe('02:11:22:33:44:55');
    expect(wsUrl.searchParams.get('client-id')).toBe('021122334455-42-amadeus');
    expect(wsUrl.searchParams.get('agent-id')).toBe('agent-kurisu');
    expect(wsUrl.searchParams.get('token')).toBe('test-token-123');
    expect(wsUrl.searchParams.get('protocol-version')).toBe('1');

    // 即使服务端下行 TTS 为 24kHz / 20ms，上行编码仍严格保持 16kHz / 60ms
    sockets[0].hello('sess-rt-1', { format: 'opus', sample_rate: 24000, channels: 1, frame_duration: 20 });
    await starting;

    expect(playback.unlock).toHaveBeenCalled();
    expect(playback.configure).toHaveBeenCalledWith(24000, 1);
    expect(chat.isConnected).toBe(true);
    expect(chat.realtimeCall).toBe(true);
    expect(chat.recording).toBe(true);
    // 实时通话开麦不预插空的用户占位气泡
    expect(chat.messages).toEqual([]);

    expect(capture.instances).toHaveLength(1);
    expect(capture.instances[0].opts.sampleRate).toBe(16000);
    expect(capture.instances[0].opts.frameDuration).toBe(60);

    const frames = sentJsonFrames(sockets[0]);
    expect(frames[0]).toMatchObject({
      type: 'hello',
      device_id: '02:11:22:33:44:55',
      client_type: 'app',
      transport: 'websocket',
      version: 1,
      agent_id: 'agent-kurisu',
      agentId: 'agent-kurisu',
      listen_mode: 'realtime',
      features: { mcp: true },
      audio_params: { format: 'opus', sample_rate: 16000, channels: 1, frame_duration: 60 },
    });
    expect(frames[1]).toEqual({ type: 'listen', state: 'start', mode: 'realtime', user_persona: '' });

    // 上行裸 Opus 二进制帧直发 WebSocket
    const opusPacket = new Uint8Array([1, 2, 3, 4]);
    capture.instances[0].opts.onFrame(opusPacket);
    expect(sockets[0].send).toHaveBeenLastCalledWith(opusPacket);
  });

  it('WebSocketManager 支持相对路径 URL（如 /xiaozhi/v1）建连', () => {
    vi.stubGlobal('location', { protocol: 'https:', host: 'amadeus.example.com' });
    wsManager.connect({
      url: '/xiaozhi/v1',
      deviceId: '02:AA:BB:CC:DD:EE',
      clientId: 'client-1',
      agentId: 'agent-1',
      token: 'tok',
    });
    expect(sockets).toHaveLength(1);
    expect(sockets[0].url).toContain('wss://amadeus.example.com/xiaozhi/v1?');
    expect(new URL(sockets[0].url).searchParams.get('device-id')).toBe('02:AA:BB:CC:DD:EE');
  });

  it('从已连接舞台屏切入实时通话：若残留 manual 录音先撤销，再切换为 realtime 持续拾音', async () => {
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('sess-1');

    // 先在舞台屏触发一次 manual 录音（带空占位气泡）
    await chat.startRecording();
    expect(chat.messages).toHaveLength(1);
    expect(chat.messages[0].pending).toBe(true);

    sockets[0].send.mockClear();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(2));
    expect(sockets[0].close).toHaveBeenCalledOnce();
    expect(sentJsonFrames(sockets[0])).toEqual([
      { type: 'listen', state: 'stop' },
      { type: 'abort' },
    ]);
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(1);
    sockets[1].hello('sess-1');
    await start;

    // 旧 manual 占位被撤掉，重新开启 realtime 监听
    expect(chat.messages).toEqual([]);
    expect(chat.realtimeCall).toBe(true);
    expect(chat.recording).toBe(true);
    expect(sentJsonFrames(sockets[1])).toEqual([
      expect.objectContaining({ type: 'hello', session_id: 'sess-1', listen_mode: 'realtime' }),
      { type: 'listen', state: 'start', mode: 'realtime', user_persona: '' },
    ]);
  });

  it('舞台屏已发出 manual hello 但未收到响应：进通话屏重新握手，旧响应不能触发开麦', async () => {
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].onopen?.();
    expect(sentJsonFrames(sockets[0])[0]).toMatchObject({ type: 'hello', listen_mode: 'manual' });
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(2));
    sockets[0].hello('old');
    expect(capture.instances).toHaveLength(0);
    sockets[1].hello('new');
    await start;
    expect(capture.instances).toHaveLength(1);
    expect(sentJsonFrames(sockets[1])).toEqual([
      expect.objectContaining({ type: 'hello', listen_mode: 'realtime' }),
      { type: 'listen', state: 'start', mode: 'realtime', user_persona: '' },
    ]);
  });

  it('开关摄像头只增减视频帧，同一支 realtime 麦克风在视频中和关摄像头后都能上行', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    const socket = sockets[0];
    socket.hello('sess-video');
    await start;
    const mic = capture.instances[0];
    const getUserMedia = vi.fn(async () => ({ getTracks: () => [] }));
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    vi.stubGlobal('document', {
      createElement: (tag: string) => tag === 'video'
        ? { readyState: 1, play: async () => {} }
        : { getContext: () => ({ drawImage: vi.fn() }), toDataURL: () => 'data:image/jpeg;base64,AAAA' },
    });
    const camera = new VideoCall({ send: (msg) => wsManager.send(msg) });
    socket.send.mockClear();
    await camera.start();
    expect(getUserMedia).toHaveBeenCalledWith(expect.objectContaining({ audio: false }));
    const sendAudio = (value: number) => {
      expect(wsManager.currentListenMode).toBe('realtime');
      expect(chat).toMatchObject({ realtimeCall: true, recording: true, muted: false });
      expect(mic).toMatchObject({ stopped: false, destroyed: false, muted: false });
      const frame = new Uint8Array([value]);
      mic.opts.onFrame(frame);
      expect(socket.send).toHaveBeenLastCalledWith(frame);
    };
    sendAudio(1);
    vi.advanceTimersByTime(3000);
    camera.stop();
    sendAudio(2);
    expect(sockets).toHaveLength(1);
    expect(capture.instances).toHaveLength(1);
    expect(sentJsonFrames(socket)).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
      expect.objectContaining({ type: 'video_frame', frame_index: 1 }),
      { type: 'video_control', state: 'stop' },
    ]);
  });

  it('实时通话多轮 STT、连续相同短句与晚于 tts:start 到达的异步 STT 均按序上屏并落库', async () => {
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-multi');
    await start;

    // 第 1 轮：STT 先到 -> 进入等回复 -> TTS 流式回复
    chat.onServerMessage({ type: 'stt', text: '嗯' });
    expect(chat.awaitingReply).toBe(true);
    expect(chat.messages.map((m) => [m.role, m.text])).toEqual([['user', '嗯']]);
    // 同一轮重复 STT 事件去重
    chat.onServerMessage({ type: 'stt', text: '嗯' });
    expect(chat.messages).toHaveLength(1);

    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '我在听。' });
    expect(chat.awaitingReply).toBe(false);
    chat.onServerMessage({ type: 'tts', state: 'stop' });

    // 第 2 轮：用户再次说相同的短句「嗯」，由于上一轮助手已完结，不应被误判去重丢弃
    chat.onServerMessage({ type: 'stt', text: '嗯' });
    expect(chat.messages.map((m) => [m.role, m.text])).toEqual([
      ['user', '嗯'],
      ['assistant', '我在听。'],
      ['user', '嗯'],
    ]);
    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '怎么啦？' });
    chat.onServerMessage({ type: 'tts', state: 'stop' });

    // 第 3 轮：Omni 异步转写晚于 tts:start + 首句到达，用户气泡插在流式助手气泡之前，不拆裂回复
    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '当然记得，' });
    chat.onServerMessage({ type: 'stt', text: '你还记得实验吗？' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '那是助手第 8 号实验。' });
    chat.onServerMessage({ type: 'tts', state: 'stop' });

    expect(chat.messages.map((m) => [m.role, m.text])).toEqual([
      ['user', '嗯'],
      ['assistant', '我在听。'],
      ['user', '嗯'],
      ['assistant', '怎么啦？'],
      ['user', '你还记得实验吗？'],
      ['assistant', '当然记得，那是助手第 8 号实验。'],
    ]);
    expect(logSessionMessage).toHaveBeenCalledTimes(6);
    expect(appendHistory).toHaveBeenCalledTimes(6);
  });

  it('通话转写和跨分句的敏感回复不会原样写入缓存、会话记录或下一轮历史', async () => {
    const { kvStore } = await import('@/app/platform/kv');
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-private');
    await start;
    vi.mocked(kvStore.set).mockClear();
    chat.onServerMessage({ type: 'stt', text: '我的密\u200b码是 abcDEF123' });
    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '联系我 13812' });
    chat.persist();
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '345678' });
    chat.onServerMessage({ type: 'tts', state: 'stop' });
    chat.persist();
    for (const sink of [kvStore.set, logSessionMessage, appendHistory]) {
      expect(JSON.stringify(vi.mocked(sink).mock.calls)).not.toMatch(/abcDEF123|13812|345678/);
    }
    expect(chat.messages.at(-1)?.text).toContain('已隐藏');
  });

  it('电平仲裁与静音：她说话时麦克风静默不覆盖口型包络；静音时立即归零电平', async () => {
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-level');
    await start;

    const rec = capture.instances[0];
    rec.opts.onLevel?.(0.55);
    expect(chat.level).toBe(0.55);

    // 她开始说话：tts:start 不提前置 speaking，音频帧到达后 TTS 包络接管口型，麦克风 0 电平不能把口型打回 0
    chat.onServerMessage({ type: 'tts', state: 'start' });
    expect(chat.speaking).toBe(false);
    sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
    playback.options.onLevel?.(0.82);
    rec.opts.onLevel?.(0);
    expect(chat.speaking).toBe(true);
    expect(chat.level).toBe(0.82);

    playback.options.onPlaybackEnd?.();
    expect(chat.speaking).toBe(false);
    rec.opts.onLevel?.(0.4);
    expect(chat.level).toBe(0.4);

    chat.setMuted(true);
    expect(rec.muted).toBe(true);
    expect(chat.level).toBe(0);
  });

  it('打断后 2.5s 静默窗内若全新一轮 tts:start 到达，立即放行新回复而不误吞', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-barge');
    await start;

    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '旧的一轮长回复' });
    chat.abort();
    expect(chat.aborted).toBe(true);

    // 旧轮残余帧仍被挡住
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '残余尾巴' });
    sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
    expect(playback.push).not.toHaveBeenCalled();

    // 500ms 后新一轮回复以 tts:start 开始（即使旧轮未回 tts:stop），必须立即解除静默窗
    vi.advanceTimersByTime(500);
    chat.onServerMessage({ type: 'tts', state: 'start' });
    chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '新回复正常送达' });
    sockets[0].onmessage?.({ data: new ArrayBuffer(4) });

    expect(chat.aborted).toBe(false);
    expect(chat.lastAssistant?.text).toBe('新回复正常送达');
    expect(playback.push).toHaveBeenCalledOnce();
  });

  it('服务端 session_ended 错误帧与超过 25s 静默后再开口均自动补发 listen:start(realtime) 自愈', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-revive');
    await start;

    sockets[0].send.mockClear();
    chat.onServerMessage({
      type: 'error',
      code: 'session_ended',
      action: 'restart_listen',
      message: '语音会话已结束，请重新开始监听。',
    });
    expect(chat.error).toBe('');
    expect(sentJsonFrames(sockets[0])).toEqual([
      { type: 'listen', state: 'start', mode: 'realtime', user_persona: '' },
    ]);

    // 静默 26 秒（其间 25s 心跳发过一次 ping）后用户再次开口说话，发送音频帧前自动先发一条幂等 listen:start 唤醒服务端会话
    sockets[0].send.mockClear();
    vi.advanceTimersByTime(26_000);
    expect(sentJsonFrames(sockets[0])).toEqual([{ type: 'ping' }]);

    sockets[0].send.mockClear();
    const rec = capture.instances[0];
    rec.opts.onLevel?.(0.15);
    const frame = new Uint8Array([9, 9]);
    rec.opts.onFrame(frame);

    expect(sockets[0].send).toHaveBeenCalledTimes(2);
    expect(JSON.parse(sockets[0].send.mock.calls[0][0] as string)).toEqual({
      type: 'listen',
      state: 'start',
      mode: 'realtime',
      user_persona: '',
    });
    expect(sockets[0].send.mock.calls[1][0]).toBe(frame);
  });

  it('通话中断线自动重连与 4409 手动重连保留通话，点按后才恢复监听', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-rc');
    await start;

    // 1. 普通网络闪断自动重连：hello 携带 listen_mode=realtime，握手完成等待点按
    sockets[0].onclose?.({ code: 1006 });
    vi.advanceTimersByTime(800);
    expect(sockets).toHaveLength(2);
    expect(chat.recording).toBe(false);
    expect(capture.instances[0].destroyed).toBe(true);
    sockets[1].hello('sess-rc');
    await Promise.resolve();
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(1);
    expect(sentJsonFrames(sockets[1])).toHaveLength(1);
    await chat.startRealtimeCall();
    await vi.waitFor(() => expect(chat.recording).toBe(true));
    expect(sentJsonFrames(sockets[1])).toEqual([
      expect.objectContaining({ type: 'hello', listen_mode: 'realtime', session_id: 'sess-rc' }),
      { type: 'listen', state: 'start', mode: 'realtime', user_persona: '' },
    ]);

    // 2. 4409 被其他页面顶掉：进入 failed 并释放当前录音器；用户点「重新连接」后仍须主动开麦
    expect(capture.instances[1].destroyed).toBe(false);
    sockets[1].onclose?.({ code: 4409, reason: 'replaced' });
    expect(chat.connection).toBe('failed');
    expect(chat.recording).toBe(false);
    expect(chat.realtimeCall).toBe(true);
    expect(capture.instances[1].destroyed).toBe(true);

    chat.reconnect();
    expect(sockets).toHaveLength(3);
    sockets[2].hello('sess-rc');
    await Promise.resolve();
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(2);
    expect(sentJsonFrames(sockets[2])).toHaveLength(1);
    await chat.startRealtimeCall();
    await vi.waitFor(() => expect(chat.recording).toBe(true));
    expect(capture.instances).toHaveLength(3);
    expect(sentJsonFrames(sockets[2])).toEqual([
      expect.objectContaining({ type: 'hello', listen_mode: 'realtime' }),
      { type: 'listen', state: 'start', mode: 'realtime', user_persona: '' },
    ]);
  });

  it('挂断与握手中途退屏：立即销毁采集、发 listen:stop + abort、恢复 manual 且不误亮 awaitingReply', async () => {
    const chat = useAmChatStore();

    // 场景 A：握手中途直接挂断，随后 hello 到达也不能迟到开麦
    const pendingStart = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    await chat.stopRealtimeCall({ abort: true });
    sockets[0].hello('sess-cancel');
    await pendingStart;
    expect(sentJsonFrames(sockets[0])).toEqual([
      expect.objectContaining({ type: 'hello', listen_mode: 'manual' }),
    ]);
    expect(chat.recording).toBe(false);
    expect(chat.realtimeCall).toBe(false);
    expect(capture.instances).toHaveLength(0);

    // 场景 B：正常通话中挂断，不补尾静音（destroy 而非 stop）、不亮 awaitingReply
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(2));
    sockets[1].hello('sess-cancel');
    await start;
    expect(chat.recording).toBe(true);
    sockets[1].send.mockClear();
    chat.onServerMessage({ type: 'stt', text: '还在吗？' });
    chat.onServerMessage({ type: 'tts', state: 'start' });
    expect(chat.awaitingReply).toBe(true);
    expect(chat.speaking).toBe(false);
    sockets[1].onmessage?.({ data: new ArrayBuffer(4) });
    expect(chat.awaitingReply).toBe(true);
    expect(chat.speaking).toBe(true);

    await chat.stopRealtimeCall({ abort: true });
    expect(capture.instances[0].destroyed).toBe(true);
    expect(capture.instances[0].stopped).toBe(false);
    expect(chat.recording).toBe(false);
    expect(chat.realtimeCall).toBe(false);
    expect(chat.awaitingReply).toBe(false);
    expect(chat.speaking).toBe(false);
    expect(wsManager.currentListenMode).toBe('manual');
    expect(sentJsonFrames(sockets[1])).toEqual([
      { type: 'listen', state: 'stop', mode: 'realtime' },
      { type: 'abort' },
    ]);
    chat.onServerMessage({ type: 'stt', text: '迟到的转写' });
    sockets[1].onmessage?.({ data: new ArrayBuffer(4) });
    expect(chat.awaitingReply).toBe(false);
    expect(chat.speaking).toBe(false);
  });

  it('离屏立即恢复 manual，断线重连的 hello 和舞台屏按住说话都使用 manual', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-manual');
    await start;
    await chat.stopRealtimeCall({ abort: true });
    expect(wsManager.currentListenMode).toBe('manual');
    expect(sockets).toHaveLength(1);
    sockets[0].onclose?.({ code: 1006 });
    vi.advanceTimersByTime(800);
    sockets[1].hello('sess-manual');
    expect(sentJsonFrames(sockets[1])).toEqual([
      expect.objectContaining({ type: 'hello', listen_mode: 'manual', session_id: 'sess-manual' }),
    ]);
    expect(chat).toMatchObject({ realtimeCall: false, recording: false, speaking: false, awaitingReply: false });

    await chat.startRecording();
    expect(chat.recording).toBe(true);
    const mic = capture.instances[1];
    const audio = new Uint8Array([1, 2]);
    mic.opts.onFrame(audio);
    await chat.stopRecording();
    expect(sockets[1].send.mock.calls.slice(1)).toEqual([
      [JSON.stringify({ type: 'listen', state: 'start', mode: 'manual', user_persona: '' })],
      [audio],
      [JSON.stringify({ type: 'listen', state: 'stop' })],
    ]);
    expect(mic.stopped).toBe(true);
    expect(chat).toMatchObject({ realtimeCall: false, recording: false, awaitingReply: true });
  });

  it('挂断后才拿到的麦克风授权不能上行，也不能销毁舞台屏新开的 manual 采集器', async () => {
    let grant!: () => void;
    capture.startImpl.mockImplementationOnce(() => new Promise<void>((resolve) => { grant = resolve; }));
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-permission');
    await vi.waitFor(() => expect(capture.instances).toHaveLength(1));
    await chat.stopRealtimeCall({ abort: true });
    await chat.startRecording();
    grant();
    await start;
    expect(capture.instances[0].destroyed).toBe(true);
    expect(capture.instances[1].destroyed).toBe(false);
    expect(chat).toMatchObject({ realtimeCall: false, recording: true });
    expect(wsManager.currentListenMode).toBe('manual');
    sockets[0].send.mockClear();
    capture.instances[0].opts.onFrame(new Uint8Array([1]));
    expect(sockets[0].send).not.toHaveBeenCalled();
    await chat.stopRecording();
    expect(capture.instances[1].stopped).toBe(true);
  });

  function stubFakeCamera() {
    const getUserMedia = vi.fn(async () => ({ getTracks: () => [] }));
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    vi.stubGlobal('document', {
      createElement: (tag: string) => tag === 'video'
        ? { readyState: 1, play: async () => {} }
        : { getContext: () => ({ drawImage: vi.fn() }), toDataURL: () => 'data:image/jpeg;base64,AAAA' },
    });
    return { getUserMedia };
  }

  it('打开摄像头首帧后发送 silent 问候（不带 diary_context），无 tts:start 回复正常上屏且不写用户历史，同通话不重复发', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    const socket = sockets[0];
    socket.hello('sess-cam-greet');
    await start;

    stubFakeCamera();
    const camera = new VideoCall({
      send: (msg) => wsManager.send(msg),
      onFirstFrame: () => chat.greetOnCameraOpen(),
    });
    socket.send.mockClear();

    await camera.start();
    const frames = sentJsonFrames(socket);
    expect(frames).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
      { type: 'text', text: expect.stringContaining('摄像头'), silent: true },
    ]);
    expect(frames[2]).not.toHaveProperty('diary_context');
    expect(chat.cameraGreeted).toBe(true);
    expect(chat.awaitingReply).toBe(true);
    expect(chat.messages).toEqual([]);

    // 3s 后第二帧到达，不再重复发 text
    vi.advanceTimersByTime(3000);
    const framesAfter3s = sentJsonFrames(socket);
    expect(framesAfter3s.filter((f) => f.type === 'text')).toHaveLength(1);
    expect(framesAfter3s.at(-1)).toMatchObject({ type: 'video_frame', frame_index: 1 });

    // 模拟 App client 下无 tts:start 直接 sentence_start -> tts:stop 回复
    socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '呀，终于看到你啦！' }) });
    expect(chat.awaitingReply).toBe(false);
    expect(chat.speaking).toBe(true);
    socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_end' }) });
    socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
    playback.options.onPlaybackEnd?.();

    expect(chat.speaking).toBe(false);
    expect(chat.messages.map((m) => [m.role, m.text, m.pending])).toEqual([
      ['assistant', '呀，终于看到你啦！', false],
    ]);
    expect(chat.lastAssistant?.text).toBe('呀，终于看到你啦！');
    expect(vi.mocked(appendHistory).mock.calls.some(([, , entry]) => entry.role === 'user')).toBe(false);
    expect(vi.mocked(logSessionMessage).mock.calls.some(([entry]) => entry.role === 'user')).toBe(false);
    expect(
      vi.mocked(appendHistory).mock.calls.some(([, , entry]) => entry.role === 'assistant' && entry.text === '呀，终于看到你啦！'),
    ).toBe(true);
    expect(
      vi.mocked(logSessionMessage).mock.calls.some(([entry]) => entry.role === 'assistant' && entry.text === '呀，终于看到你啦！'),
    ).toBe(true);

    // 同一通话内关闭摄像头再重新开摄像头，不再重复发 silent text
    camera.stop();
    socket.send.mockClear();
    await camera.start();
    expect(sentJsonFrames(socket)).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
    ]);
    camera.stop();
  });

  it('正在说话或忙态下开摄像头不抢话且不消耗 cameraGreeted，空闲后可触发一次', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    const socket = sockets[0];
    socket.hello('sess-cam-busy');
    await start;

    stubFakeCamera();
    const camera = new VideoCall({
      send: (msg) => wsManager.send(msg),
      onFirstFrame: () => chat.greetOnCameraOpen(),
    });

    // 正在说话时开摄像头：只发 video 控制和首帧，不发 silent text、不打断 speaking、不置 cameraGreeted
    socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'sentence_start', text: '我先把这句说完。' }) });
    expect(chat.speaking).toBe(true);
    socket.send.mockClear();
    await camera.start();
    expect(sentJsonFrames(socket)).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
    ]);
    expect(chat.speaking).toBe(true);
    expect(chat.cameraGreeted).toBe(false);

    socket.onmessage?.({ data: JSON.stringify({ type: 'tts', state: 'stop' }) });
    playback.options.onPlaybackEnd?.();
    camera.stop();
    socket.send.mockClear();

    // 等回复 / 静默审查 / 刚被打断 / 唱歌态均跳过且不置 cameraGreeted
    chat.setAwaitingReply(true);
    expect(chat.greetOnCameraOpen()).toBe(false);
    chat.setAwaitingReply(false);

    chat.setReviewing(true);
    expect(chat.greetOnCameraOpen()).toBe(false);
    chat.setReviewing(false);

    chat.setAborted(true);
    expect(chat.greetOnCameraOpen()).toBe(false);
    chat.setAborted(false);

    chat.setEmotion('sing');
    expect(chat.greetOnCameraOpen()).toBe(false);
    chat.setEmotion('neutral');

    expect(chat.cameraGreeted).toBe(false);
    expect(sentJsonFrames(socket)).toEqual([]);

    // 空闲后重新开摄像头，正常触发一次
    await camera.start();
    expect(chat.cameraGreeted).toBe(true);
    expect(sentJsonFrames(socket)).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
      { type: 'text', text: expect.stringContaining('摄像头'), silent: true },
    ]);
    camera.stop();
  });

  it('挂断后不再触发问候并复位 cameraGreeted，新一轮实时通话可再次触发一次，disconnect 同样复位', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    const start1 = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    const socket1 = sockets[0];
    socket1.hello('sess-cam-1');
    await start1;

    stubFakeCamera();
    const camera = new VideoCall({
      send: (msg) => wsManager.send(msg),
      onFirstFrame: () => chat.greetOnCameraOpen(),
    });

    await camera.start();
    expect(chat.cameraGreeted).toBe(true);
    camera.stop();

    // 同通话重开摄像头不重复触发
    socket1.send.mockClear();
    await camera.start();
    expect(sentJsonFrames(socket1).filter((f) => f.type === 'text')).toEqual([]);
    camera.stop();

    // 挂断后复位 cameraGreeted 且非 realtimeCall 拒绝触发
    await chat.stopRealtimeCall({ abort: false });
    expect(chat.realtimeCall).toBe(false);
    expect(chat.cameraGreeted).toBe(false);
    socket1.send.mockClear();
    expect(chat.greetOnCameraOpen()).toBe(false);
    expect(sentJsonFrames(socket1)).toEqual([]);

    // 新一轮实时通话可再次触发一次
    const start2 = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(2));
    const socket2 = sockets[1];
    socket2.hello('sess-cam-2');
    await start2;
    expect(chat.cameraGreeted).toBe(false);

    socket2.send.mockClear();
    await camera.start();
    expect(chat.cameraGreeted).toBe(true);
    expect(sentJsonFrames(socket2)).toEqual([
      { type: 'video_control', state: 'start' },
      expect.objectContaining({ type: 'video_frame', frame_index: 0 }),
      { type: 'text', text: expect.stringContaining('摄像头'), silent: true },
    ]);
    camera.stop();

    // disconnect 同样复位并阻断触发
    await chat.disconnect();
    expect(chat.cameraGreeted).toBe(false);
    expect(chat.greetOnCameraOpen()).toBe(false);
  });

  it('全部 5 处 listen:start 均实时携带 user_persona（空时发空串），listen:stop 不带', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();

    // 1. startRealtimeCall 初次发送
    getUserPersonaMock.mockReturnValue('叫我伦太郎');
    const start = chat.startRealtimeCall();
    await vi.waitFor(() => expect(sockets).toHaveLength(1));
    sockets[0].hello('sess-persona');
    await start;
    expect(sentJsonFrames(sockets[0])[1]).toEqual({
      type: 'listen',
      state: 'start',
      mode: 'realtime',
      user_persona: renderUserPersona('叫我伦太郎'),
    });

    // 2. session_ended 自动补发：实时读取更新后的设定
    getUserPersonaMock.mockReturnValue('改成叫我凤凰院凶真');
    sockets[0].send.mockClear();
    chat.onServerMessage({ type: 'error', code: 'session_ended', action: 'restart_listen' });
    expect(sentJsonFrames(sockets[0])).toEqual([
      {
        type: 'listen',
        state: 'start',
        mode: 'realtime',
        user_persona: renderUserPersona('改成叫我凤凰院凶真'),
      },
    ]);

    // 3. 长静默后再开口补发：实时读取再次更新的设定
    getUserPersonaMock.mockReturnValue('说话像科研搭档');
    vi.advanceTimersByTime(26_000);
    sockets[0].send.mockClear();
    const rec = capture.instances[0];
    rec.opts.onLevel?.(0.2);
    rec.opts.onFrame(new Uint8Array([7]));
    expect(JSON.parse(sockets[0].send.mock.calls[0][0] as string)).toEqual({
      type: 'listen',
      state: 'start',
      mode: 'realtime',
      user_persona: renderUserPersona('说话像科研搭档'),
    });

    // 4. 断线重连后主动恢复：清空设定后显式发送 user_persona: ''
    getUserPersonaMock.mockReturnValue('  ');
    sockets[0].onclose?.({ code: 1006 });
    vi.advanceTimersByTime(800);
    sockets[1].hello('sess-persona');
    await Promise.resolve();
    expect(chat.recording).toBe(false);
    expect(capture.instances).toHaveLength(1);
    expect(sentJsonFrames(sockets[1])).toHaveLength(1);
    await chat.startRealtimeCall();
    await vi.waitFor(() => expect(chat.recording).toBe(true));
    const reconnectListen = sentJsonFrames(sockets[1])[1];
    expect('user_persona' in reconnectListen).toBe(true);
    expect(reconnectListen).toEqual({
      type: 'listen',
      state: 'start',
      mode: 'realtime',
      user_persona: '',
    });

    // stopRealtimeCall 的 listen:stop 不带 user_persona
    sockets[1].send.mockClear();
    await chat.stopRealtimeCall({ abort: false });
    const stopRtFrame = sentJsonFrames(sockets[1])[0];
    expect(stopRtFrame).toEqual({ type: 'listen', state: 'stop', mode: 'realtime' });
    expect('user_persona' in stopRtFrame).toBe(false);

    // 5. manual startRecording 实时读取设定，stopRecording 的 listen:stop 不带 user_persona
    getUserPersonaMock.mockReturnValue('语音按住说话时的设定');
    sockets[1].send.mockClear();
    await chat.startRecording();
    expect(sentJsonFrames(sockets[1])).toEqual([
      {
        type: 'listen',
        state: 'start',
        mode: 'manual',
        user_persona: renderUserPersona('语音按住说话时的设定'),
      },
    ]);
    sockets[1].send.mockClear();
    await chat.stopRecording();
    const stopManualFrame = sentJsonFrames(sockets[1])[0];
    expect(stopManualFrame).toEqual({ type: 'listen', state: 'stop' });
    expect('user_persona' in stopManualFrame).toBe(false);
  });
});

it('系统中断先封上行，等旧释放回执，再由点按恢复且拒绝迟到帧', async () => {
  const chat = useAmChatStore();
  const start = chat.startRealtimeCall();
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('live');
  await start;
  const old = capture.instances[0];
  let release!: () => void;
  capture.destroyImpl.mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
  const stopping = chat.interruptVoice();
  expect(chat.voiceInterrupted).toBe(true);
  expect(chat.recording).toBe(false);
  const retry = chat.startRealtimeCall();
  await Promise.resolve();
  old.opts.onFrame(new Uint8Array([9]));
  expect(capture.instances).toHaveLength(1);
  release();
  await Promise.all([stopping, retry]);
  expect(chat.voiceInterrupted).toBe(false);
  expect(chat.recording).toBe(true);
  old.opts.onFrame(new Uint8Array([9]));
  capture.instances[1].opts.onFrame(new Uint8Array([8]));
  expect(sockets[0].send.mock.calls.filter(([data]) => typeof data !== 'string')).toEqual([[new Uint8Array([8])]]);
});

it('接听在授权中失效则丢流，失败重试不假接通', async () => {
  const chat = useAmChatStore();
  let valid = true;
  capture.startImpl.mockImplementationOnce(async () => { valid = false; });
  const start = chat.startRealtimeCall(() => valid);
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('answer');
  await start;
  expect(chat.recording).toBe(false);
  expect(chat.voiceInterrupted).toBe(true);
  expect(capture.instances[0].destroyed).toBe(true);
  capture.startImpl.mockRejectedValueOnce(new Error('麦克风权限被拒绝'));
  await chat.startRealtimeCall();
  expect(chat.error).toBeTruthy();
  expect(chat.recording).toBe(false);
  expect(sentJsonFrames(sockets[0])).toHaveLength(1);
  await chat.startRealtimeCall();
  expect(chat.recording).toBe(true);
  expect(chat.error).toBe('');
});

it('服务端打断立即停播，迟到尾帧越过静默窗也不播放，当前说话轮不受影响', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  const start = chat.startRealtimeCall();
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('barge');
  await start;
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '上一句' });
  chat.onServerMessage({ type: 'tts', state: 'stop', interrupted: true });
  expect(playback.stop).toHaveBeenCalled();
  expect(chat.speaking).toBe(false);
  expect(chat.level).toBe(0);
  vi.advanceTimersByTime(3000);
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(playback.push).not.toHaveBeenCalled();
  capture.instances[0].opts.onFrame(new Uint8Array([4]));
  expect(sockets[0].send).toHaveBeenLastCalledWith(new Uint8Array([4]));
  chat.onServerMessage({ type: 'stt', text: '新一轮' });
  chat.onServerMessage({ type: 'tts', state: 'start' });
  sockets[0].onmessage?.({ data: new ArrayBuffer(4) });
  expect(playback.push).toHaveBeenCalledOnce();
  expect(chat.messages.some(m => m.role === 'user' && m.text === '新一轮')).toBe(true);
  expect(chat.recording).toBe(true);
});

it('断线期间新文字只发一次，恢复原游标且不重开麦', async () => {
  vi.useFakeTimers();
  const history = vi.fn(async () => Response.json({ code: 0, data: [] }));
  vi.stubGlobal('fetch', history);
  const chat = useAmChatStore();
  const start = chat.startRealtimeCall();
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0].hello('timeline');
  await start;
  const data = JSON.stringify({ type: 'stt', text_cursor: 8, session_id: 'timeline', text: 'before' });
  sockets[0].onmessage?.({ data });
  sockets[0].onclose?.({ code: 1006 });
  chat.sendText('during');
  vi.advanceTimersByTime(800);
  sockets[1].hello('timeline');
  sockets[1].onmessage?.({ data });
  expect(sentJsonFrames(sockets[1])).toEqual([
    expect.objectContaining({ session_id: 'timeline', text_cursor: 8 }),
    expect.objectContaining({ type: 'text', text: 'during' }),
  ]);
  expect(chat.messages.map(m => m.text)).toEqual(['before', 'during']);
  expect(history).toHaveBeenCalledOnce();
  expect(chat.recording).toBe(false);
  expect(chat.voiceInterrupted).toBe(true);
  expect(capture.instances).toHaveLength(1);
});

it('重连超时把未发文字退回草稿，不能作为已发历史写入或跨账号发送', async () => {
  vi.useFakeTimers({ toFake: ['performance', 'setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
  const win = new EventTarget();
  vi.stubGlobal('window', win);
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('main');
  win.dispatchEvent(new Event('offline'));
  chat.sendText('draft', { suppressTts: true });
  vi.advanceTimersByTime(61_000);
  win.dispatchEvent(new Event('online'));
  sockets[1].hello('main');
  expect(chat.recoveredDraft).toBe('draft');
  expect(chat.messages).toHaveLength(0);
  expect(sentJsonFrames(sockets[1])).toHaveLength(1);
  await chat.disconnect();
  expect(chat.recoveredDraft).toBe('');
});

it('主动打断后先停播放器，旧 stop 不能清掉新文字或误开口', async () => {
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('text');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  sockets[0].send.mockClear();
  chat.abort();
  expect(playback.stop.mock.invocationCallOrder.at(-1)).toBeLessThan(sockets[0].send.mock.invocationCallOrder[0]);
  chat.sendText('new', { suppressTts: true });
  chat.onServerMessage({ type: 'tts', state: 'stop', interrupted: true });
  expect(chat.awaitingReply).toBe(true);
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: 'answer' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  expect(chat.lastAssistant?.text).toBe('answer');
  expect(chat.speaking).toBe(false);
});

it('设备准备失败后点按可以重新接通，准备期间没有上行', async () => {
  const chat = useAmChatStore();
  loadAgents.mockRejectedValueOnce(new Error('设备暂不可用'));
  await chat.startRealtimeCall();
  expect(chat.voiceInterrupted).toBe(true);
  expect(chat.recording).toBe(false);
  const retry = chat.startRealtimeCall();
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  expect(capture.instances).toHaveLength(0);
  sockets[0].hello('retry');
  await retry;
  expect(chat.recording).toBe(true);
  expect(chat.voiceInterrupted).toBe(false);
});

it('恢复时变为只读，待发文字退回草稿且不再自动发送', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  sockets[0].hello('timeline');
  sockets[0].onclose?.({ code: 1006 });
  chat.sendText('unsent');
  vi.advanceTimersByTime(800);
  sockets[1].onclose?.({ code: 4409, reason: 'writer:42' });
  expect(chat.recoveredDraft).toBe('unsent');
  expect(chat.messages).toHaveLength(0);
  vi.advanceTimersByTime(60_000);
  expect(sockets).toHaveLength(2);
  expect(wsManager.readOnly).toBe(true);
});

it('换语气只重播当前回复，停止或自然结束均不发送消息或写入历史', async () => {
  vi.useFakeTimers();
  const chat = useAmChatStore();
  await chat.ensureSession();
  const socket = sockets[0];
  socket.hello('local-replay');
  chat.onServerMessage({ type: 'tts', state: 'start' });
  chat.onServerMessage({ type: 'tts', state: 'sentence_start', text: '今天休息吧。' });
  chat.onServerMessage({ type: 'tts', state: 'stop' });
  playback.options.onPlaybackEnd?.();
  const last = chat.messages.at(-1)!;
  const input = { role: last.role, text: last.text, key: last.at + '|assistant' };
  const initial = chat.emotion;
  const messages = JSON.stringify(chat.messages);
  const effects = () => [socket.send, logSessionMessage, appendHistory].map(fn => vi.mocked(fn).mock.calls.length);
  const before = effects();
  expect(chat.retoneMessage({ ...input, key: 'older' })).toMatchObject({ ok: true, fallbackVisual: true });
  expect(playback.replayLast).not.toHaveBeenCalled();
  vi.advanceTimersByTime(500);
  expect(chat.retoneMessage(input)).toMatchObject({ ok: true, fallbackVisual: false });
  expect(chat.speaking).toBe(true);
  expect(chat.retoneMessage(input).ok).toBe(false);
  chat.abort();
  expect(chat.speaking).toBe(false);
  vi.advanceTimersByTime(500);
  expect(chat.retoneMessage(input).ok).toBe(true);
  expect(playback.replayLast).toHaveBeenCalledTimes(2);
  playback.options.onPlaybackEnd?.();
  vi.advanceTimersByTime(5000);
  expect(chat.speaking).toBe(false);
  expect(chat.emotion).toBe(initial);
  expect(chat.activeRetone).toBeNull();
  expect(JSON.stringify(chat.messages)).toBe(messages);
  expect(effects()).toEqual(before);
  chat.onServerMessage({ type: 'tts', state: 'start' });
  expect(chat.messages.at(-1)?.pending).toBe(true);
  expect(chat.retoneMessage(input).ok).toBe(false);
  expect(playback.replayLast).toHaveBeenCalledTimes(2);
});
