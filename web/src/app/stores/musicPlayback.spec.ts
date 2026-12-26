import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useAmChatStore } from './chat';

// 使用真实的 AudioPlayer + WebSocketManager + useAmChatStore，仅 mock 浏览器 AudioContext / OpusDecoder / WebSocket，
// 验证非实时（manual）模式唱歌、静默自审、AudioContext 手势解锁与普通 TTS 播放端到端行为。
let userGestureActive = false;
function withUserGesture<T>(fn: () => T): T {
  userGestureActive = true;
  try {
    return fn();
  } finally {
    userGestureActive = false;
  }
}

let decoderDeferred = false;
let decoderReadyResolvers: Array<() => void> = [];

vi.mock('opus-decoder', () => ({
  OpusDecoder: class {
    ready: Promise<void>;
    constructor(public readonly opts: { sampleRate: number; channels: number }) {
      if (decoderDeferred) {
        this.ready = new Promise<void>((resolve) => {
          decoderReadyResolvers.push(resolve);
        });
      } else {
        this.ready = Promise.resolve();
      }
    }
    decodeFrame = (bytes: Uint8Array) => ({
      samplesDecoded: Math.round(this.opts.sampleRate * 0.06),
      channelData: [new Float32Array(Math.round(this.opts.sampleRate * 0.06)).fill(bytes[0] ? 0.4 : 0.1)],
    });
    reset = vi.fn(async () => {});
    free = vi.fn();
  },
}));

vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: vi.fn(async () => ({ keys: [] })), get: vi.fn(async () => ({ value: null })), set: vi.fn(async () => {}), remove: vi.fn(async () => {}) },
}));
vi.mock('./auth', () => ({ useAmAuthStore: () => ({ token: 'token', userId: 'u1' }) }));
vi.mock('./device', () => ({
  useAmDeviceStore: () => ({
    activeAgentId: 'agent',
    activeMac: '00:11:22:33:44:55',
    clientId: () => 'client',
    loadAgents: vi.fn(async () => {}),
    ensureChatDevice: async () => ({ id: 'device' }),
  }),
}));
vi.mock('@/app/services/audio/sfx', () => ({ playSfx: vi.fn(), stopSfx: vi.fn() }));
vi.mock('@/app/services/mcp/McpEndpoint', () => ({
  mcpEndpoint: { attach: vi.fn(), detach: vi.fn(), handle: vi.fn(async () => {}) },
}));
vi.mock('@/app/services/memory/localMemory', () => ({ renderMemory: () => '' }));
vi.mock('@/app/services/memory/sessionLog', () => ({
  logSessionMessage: vi.fn(),
  markUserPlaceholderReplaced: vi.fn(),
  readRecentEntries: vi.fn(async () => []),
}));
vi.mock('@/app/services/chat/localHistory', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/app/services/chat/localHistory')>();
  return { ...actual, appendHistory: vi.fn(), dropLastAssistant: vi.fn(), clearHistory: vi.fn(), loadHistory: vi.fn(() => []) };
});

interface MockSource {
  buffer: { duration: number } | null;
  start: ReturnType<typeof vi.fn>;
  stop: ReturnType<typeof vi.fn>;
  connect: ReturnType<typeof vi.fn>;
  onended: (() => void) | null;
}

interface MockAudioCtx {
  sampleRate: number;
  state: AudioContextState;
  currentTime: number;
  sources: MockSource[];
  audibleStarts: number;
  stoppedCount: number;
  close: ReturnType<typeof vi.fn>;
  resume: ReturnType<typeof vi.fn>;
  createGain: () => { gain: { value: number }; connect: ReturnType<typeof vi.fn> };
  createAnalyser: () => { fftSize: number; frequencyBinCount: number; connect: ReturnType<typeof vi.fn>; getByteTimeDomainData: ReturnType<typeof vi.fn> };
  createBuffer: (ch: number, len: number, sr: number) => { copyToChannel: ReturnType<typeof vi.fn>; duration: number };
  createBufferSource: () => MockSource;
}

const audioContexts: MockAudioCtx[] = [];

function installAudioContextMock() {
  audioContexts.length = 0;
  vi.stubGlobal('AudioContext', vi.fn((opts?: { sampleRate?: number }) => {
    const ctx: MockAudioCtx = {
      sampleRate: opts?.sampleRate ?? 48000,
      state: userGestureActive ? 'running' : 'suspended',
      currentTime: 0,
      sources: [],
      audibleStarts: 0,
      stoppedCount: 0,
      resume: vi.fn(() => {
        if (userGestureActive && ctx.state === 'suspended') {
          ctx.state = 'running';
          return Promise.resolve();
        }
        return new Promise<void>(() => {});
      }),
      close: vi.fn(async () => {
        ctx.state = 'closed';
      }),
      createGain: () => ({ gain: { value: 1 }, connect: vi.fn() }),
      createAnalyser: () => ({
        fftSize: 256,
        frequencyBinCount: 128,
        connect: vi.fn(),
        getByteTimeDomainData: vi.fn((arr: Uint8Array) => arr.fill(140)),
      }),
      createBuffer: (_ch: number, len: number, sr: number) => ({
        copyToChannel: vi.fn(),
        duration: len / sr,
      }),
      createBufferSource: () => {
        const src: MockSource = {
          buffer: null,
          connect: vi.fn(),
          start: vi.fn(() => {
            if (ctx.state === 'running') ctx.audibleStarts += 1;
          }),
          stop: vi.fn(() => {
            ctx.stoppedCount += 1;
          }),
          onended: null,
        };
        ctx.sources.push(src);
        return src;
      },
    };
    audioContexts.push(ctx);
    return ctx;
  }));
}

const sockets: FakeSocket[] = [];
class FakeSocket {
  static OPEN = 1;
  readyState = FakeSocket.OPEN;
  binaryType = 'blob';
  send = vi.fn();
  close = vi.fn((code = 1000, reason = '') => this.onclose?.({ code, reason }));
  onopen?: () => void;
  onmessage?: (ev: { data: string | ArrayBuffer }) => void;
  onclose?: (ev: { code: number; reason: string }) => void;

  constructor(readonly url: string) {
    sockets.push(this);
  }

  hello(sessionId: string, sampleRate = 16000, frameDuration = 60) {
    this.onopen?.();
    this.onmessage?.({
      data: JSON.stringify({
        type: 'hello',
        session_id: sessionId,
        audio_params: { format: 'opus', sample_rate: sampleRate, channels: 1, frame_duration: frameDuration },
      }),
    });
  }

  serverJson(msg: unknown) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }

  serverAudio(tag = 1) {
    const buf = new ArrayBuffer(16);
    new Uint8Array(buf)[0] = tag;
    this.onmessage?.({ data: buf });
  }
}

beforeEach(() => {
  setActivePinia(createPinia());
  installAudioContextMock();
  vi.stubGlobal('WebSocket', FakeSocket);
  sockets.length = 0;
  decoderDeferred = false;
  decoderReadyResolvers = [];
  userGestureActive = false;
});

afterEach(async () => {
  for (const r of decoderReadyResolvers) r();
  decoderReadyResolvers = [];
  decoderDeferred = false;
  vi.useRealTimers();
  await useAmChatStore().disconnect();
  vi.unstubAllGlobals();
});

describe('非实时对话唱歌与真实 AudioPlayer 联调回归', () => {
  it('manual 模式引导语 stop -> Reassert sing -> >500ms 间隙 -> 二进制音乐帧：source.start 正常触发、不误停、不触发自审，结束可收口', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('music-e2e', 16000, 60);
    await vi.advanceTimersByTimeAsync(10);

    // 模拟已对话 9 轮，第 10 轮通过文本点歌（用户手势内解锁 AudioContext）
    chat.userTurnsSinceReview = 9;
    withUserGesture(() => {
      chat.sendText('给我唱一首两只老虎');
    });
    sockets[0].send.mockClear();

    const ctx = audioContexts.at(-1)!;
    expect(ctx.state).toBe('running');

    // 1. 引导语 TTS + 外层 omni stop + ReassertMusicEmotion(sing)
    sockets[0].serverJson({ type: 'llm', emotion: 'sing' });
    sockets[0].serverJson({ type: 'tts', state: 'start', emotion: 'sing' });
    sockets[0].serverJson({ type: 'tts', state: 'sentence_start', text: '给你唱一首两只老虎吧' });
    sockets[0].serverAudio(1);
    await vi.advanceTimersByTimeAsync(20);
    expect(ctx.audibleStarts).toBe(1);

    sockets[0].serverJson({ type: 'tts', state: 'sentence_end' });
    sockets[0].serverJson({ type: 'tts', state: 'stop' });
    sockets[0].serverJson({ type: 'llm', emotion: 'sing' });

    // 2. 引导语播完触发 onPlaybackEnd，并经历 >500ms 的 MP3 拉流间隙
    ctx.currentTime = 0.2;
    ctx.sources[0].onended?.();
    await vi.advanceTimersByTimeAsync(1200);
    expect(chat.emotion).toBe('sing');
    expect(ctx.stoppedCount).toBe(0);
    expect(chat.reviewing).toBe(false);
    expect(sockets[0].send).not.toHaveBeenCalled();

    // 3. 二进制音乐帧到达（无新 tts:start）-> 全部进入真实 AudioPlayer 并调用 source.start
    for (let i = 0; i < 6; i++) {
      sockets[0].serverAudio(2);
      await vi.advanceTimersByTimeAsync(60);
    }
    expect(ctx.audibleStarts).toBe(7);
    expect(ctx.stoppedCount).toBe(0);
    expect(chat.speaking).toBe(true);
    expect(chat.emotion).toBe('sing');
    expect(chat.reviewing).toBe(false);

    // 4. 歌曲结束：收到 tts:stop 且末帧 onended 结束后正常收口
    sockets[0].serverJson({ type: 'tts', state: 'stop' });
    ctx.currentTime = 2.0;
    for (const s of ctx.sources.slice(1)) s.onended?.();
    await vi.advanceTimersByTimeAsync(200);
    expect(chat.speaking).toBe(false);
    expect(chat.emotion).toBe('neutral');
    expect(ctx.stoppedCount).toBe(0);
  });

  it('冷启动 configure 尚在 await decoder.ready 时用户手势 sendText 解锁 AudioContext，非实时正常回复与歌声均可出声', async () => {
    decoderDeferred = true;
    const chat = useAmChatStore();
    await chat.ensureSession();
    // 后台 hello 触发 configure(24000, 1)，此时 decoder.ready 尚未 resolve
    sockets[0].hello('cold-unlock', 24000, 20);
    await new Promise((r) => setTimeout(r, 0));
    expect(decoderReadyResolvers.length).toBeGreaterThan(0);

    // 用户在手势内发送消息：必须同步创建并解锁 AudioContext
    withUserGesture(() => {
      chat.sendText('唱首歌');
    });
    expect(audioContexts).toHaveLength(1);
    expect(audioContexts[0].state).toBe('running');

    // decoder.ready 在手势外完成，不应关闭或新建 suspended AudioContext
    for (const r of decoderReadyResolvers) r();
    decoderReadyResolvers = [];
    await new Promise((r) => setTimeout(r, 10));
    expect(audioContexts).toHaveLength(1);
    expect(audioContexts[0].state).toBe('running');

    // 非实时正常 TTS 帧与音乐帧均能有声播放
    sockets[0].serverJson({ type: 'tts', state: 'sentence_start', text: '好呀，马上唱给你听' });
    sockets[0].serverAudio(1);
    sockets[0].serverAudio(2);
    await new Promise((r) => setTimeout(r, 10));
    expect(audioContexts[0].audibleStarts).toBe(2);
    expect(chat.speaking).toBe(true);
  });

  it('真实时序：Reassert llm(sing) 早于延迟的 tts:stop，间隙 >500ms 后直接涌入无 start 媒体帧仍保持 sing、不误停、不触发静默自审', async () => {
    vi.useFakeTimers();
    const chat = useAmChatStore();
    await chat.ensureSession();
    sockets[0].hello('music-real-order', 16000, 60);
    await vi.advanceTimersByTimeAsync(10);

    chat.userTurnsSinceReview = 9;
    withUserGesture(() => { chat.sendText('给我唱一首两只老虎'); });
    sockets[0].send.mockClear();
    const ctx = audioContexts.at(-1)!;

    sockets[0].serverJson({ type: 'llm', emotion: 'sing' });
    sockets[0].serverJson({ type: 'tts', state: 'start', emotion: 'sing' });
    sockets[0].serverJson({ type: 'tts', state: 'sentence_start', text: '给你唱一首两只老虎吧' });
    sockets[0].serverAudio(1);
    await vi.advanceTimersByTimeAsync(100);
    expect(ctx.audibleStarts).toBe(1);

    sockets[0].serverJson({ type: 'tts', state: 'sentence_end' });
    // ReassertMusicEmotion 直发，早于外层 omni 延迟的 tts:stop
    sockets[0].serverJson({ type: 'llm', emotion: 'sing' });
    ctx.currentTime = 0.2;
    ctx.sources[0].onended?.();
    await vi.advanceTimersByTimeAsync(200);
    // 引导语末帧播完后 tts:stop 才到（此时 speaking=false，不能把后续媒体流的 sing 永久清掉）
    sockets[0].serverJson({ type: 'tts', state: 'stop' });

    // 超过 500ms 的拉流间隙：不误停、不触发静默自审（silent text 会挂起后端媒体）
    await vi.advanceTimersByTimeAsync(1200);
    expect(ctx.stoppedCount).toBe(0);
    expect(sockets[0].send).not.toHaveBeenCalled();
    expect(chat.reviewing).toBe(false);

    // 无新 tts:start / 无新 llm sing 的媒体帧直接涌入
    for (let i = 0; i < 6; i++) {
      sockets[0].serverAudio(2);
      await vi.advanceTimersByTimeAsync(60);
    }
    expect(ctx.audibleStarts).toBe(7);
    expect(ctx.stoppedCount).toBe(0);
    expect(chat.emotion).toBe('sing');
    expect(chat.speaking).toBe(true);
    expect(chat.reviewing).toBe(false);
    expect(sockets[0].send).not.toHaveBeenCalled();

    // 歌曲结束：tts:stop + 末帧 onended 正常收口为 neutral
    sockets[0].serverJson({ type: 'tts', state: 'stop' });
    ctx.currentTime = 2.0;
    for (const s of ctx.sources.slice(1)) s.onended?.();
    await vi.advanceTimersByTimeAsync(200);
    expect(chat.speaking).toBe(false);
    expect(chat.emotion).toBe('neutral');
  });
});
