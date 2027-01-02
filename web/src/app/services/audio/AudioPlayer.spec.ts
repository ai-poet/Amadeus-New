import { afterEach, expect, it, vi } from 'vitest';
import { AudioPlayer } from './AudioPlayer';

let deferDecoderReady = false;
let resolveDecoderReady: Array<() => void> = [];

vi.mock('opus-decoder', () => ({
  OpusDecoder: class {
    ready: Promise<void>;
    constructor() {
      if (deferDecoderReady) {
        this.ready = new Promise<void>((resolve) => {
          resolveDecoderReady.push(resolve);
        });
      } else {
        this.ready = Promise.resolve();
      }
    }
    decodeFrame = () => ({ samplesDecoded: 320, channelData: [new Float32Array(320)] });
    reset = async () => {};
    free = vi.fn();
  },
}));

function mockAudio(state: AudioContextState) {
  const source = { connect: vi.fn(), start: vi.fn(), stop: vi.fn(), onended: null as (() => void) | null };
  const gainNode = { gain: { value: 1 }, connect: vi.fn() };
  const ctx = {
    state,
    currentTime: 0,
    resume: vi.fn(() => new Promise<void>(() => {})),
    close: vi.fn(async () => {}),
    createGain: () => gainNode,
    createAnalyser: () => ({ connect: vi.fn(), fftSize: 256, frequencyBinCount: 128, getByteTimeDomainData: vi.fn() }),
    createBuffer: () => ({ copyToChannel: vi.fn(), duration: 0.02 }),
    createBufferSource: () => source,
  };
  vi.stubGlobal('AudioContext', vi.fn(() => ctx));
  return { ctx, source, gainNode };
}

afterEach(() => {
  for (const r of resolveDecoderReady) r();
  resolveDecoderReady = [];
  deferDecoderReady = false;
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it('resume 一直等待用户手势时，初始化、解码和销毁仍能依次完成', async () => {
  const { ctx, source } = mockAudio('suspended');
  const player = new AudioPlayer();
  await player.configure(16000);
  expect(ctx.resume).toHaveBeenCalledOnce();
  expect(player.isReady).toBe(true);
  await player.push(new Uint8Array(4));
  expect(source.start).toHaveBeenCalledOnce();
  expect(player.playbackRemainingMs).toBe(0);
  await player.destroy();
  expect(source.stop).toHaveBeenCalledOnce();
  expect(ctx.close).toHaveBeenCalledOnce();
  expect(player.isReady).toBe(false);
});

it('正常播放用音频时钟估算余量，最后一帧 ended 防抖后只通知一次', async () => {
  vi.useFakeTimers();
  const { ctx, source } = mockAudio('running');
  const onPlaybackEnd = vi.fn();
  const player = new AudioPlayer({ onPlaybackEnd });
  await player.push(new Uint8Array(4));
  expect(player.playbackRemainingMs).toBe(100);
  ctx.currentTime = 0.05;
  expect(player.playbackRemainingMs).toBe(50);
  ctx.currentTime = 0.1;
  source.onended?.();
  expect(player.playbackRemainingMs).toBe(0);
  expect(onPlaybackEnd).not.toHaveBeenCalled();
  vi.advanceTimersByTime(200);
  expect(onPlaybackEnd).toHaveBeenCalledOnce();
  await player.destroy();
});

it('打断后不补播排队中的旧帧，已撤销音源迟到的 ended 不影响下一轮', async () => {
  vi.useFakeTimers();
  const { source } = mockAudio('running');
  const onPlaybackEnd = vi.fn();
  const player = new AudioPlayer({ onPlaybackEnd });
  await player.push(new Uint8Array(4));
  const queued = player.push(new Uint8Array(4));
  player.stop();
  await queued;
  expect(source.start).toHaveBeenCalledOnce();
  expect(player.playbackRemainingMs).toBe(0);
  source.onended?.();
  vi.advanceTimersByTime(500);
  expect(onPlaybackEnd).not.toHaveBeenCalled();
  await player.destroy();
});

it('unlock 在用户手势内同步调用 suspended AudioContext.resume 解锁自动播放', async () => {
  const { ctx } = mockAudio('suspended');
  const player = new AudioPlayer();
  await player.configure(16000);
  expect(ctx.resume).toHaveBeenCalledTimes(1);

  player.unlock();
  expect(ctx.resume).toHaveBeenCalledTimes(2);
  await player.destroy();
});

it('configure 尚在 await decoder.ready 时用户手势调用 unlock，同步创建并唤醒 AudioContext，随后推帧可正常播放', async () => {
  deferDecoderReady = true;
  let inUserGesture = false;
  const sources: Array<{ start: ReturnType<typeof vi.fn>; stop: ReturnType<typeof vi.fn>; connect: ReturnType<typeof vi.fn>; onended: (() => void) | null }> = [];
  const ctxs: Array<{ state: AudioContextState; createdInGesture: boolean; close: ReturnType<typeof vi.fn> }> = [];
  vi.stubGlobal('AudioContext', vi.fn(() => {
    const ctx = {
      state: (inUserGesture ? 'running' : 'suspended') as AudioContextState,
      createdInGesture: inUserGesture,
      currentTime: 0,
      resume: vi.fn(() => {
        if (inUserGesture && ctx.state === 'suspended') {
          ctx.state = 'running';
          return Promise.resolve();
        }
        return new Promise<void>(() => {});
      }),
      close: vi.fn(async () => {
        ctx.state = 'closed';
      }),
      createGain: () => ({ gain: { value: 1 }, connect: vi.fn() }),
      createAnalyser: () => ({ connect: vi.fn(), fftSize: 256, frequencyBinCount: 128, getByteTimeDomainData: vi.fn() }),
      createBuffer: () => ({ copyToChannel: vi.fn(), duration: 0.06 }),
      createBufferSource: () => {
        const s = { connect: vi.fn(), start: vi.fn(), stop: vi.fn(), onended: null as (() => void) | null };
        sources.push(s);
        return s;
      },
    };
    ctxs.push(ctx);
    return ctx;
  }));

  const player = new AudioPlayer();
  const configuring = player.configure(16000, 1);
  // 等待 configure 进入 initInner 并停在 decoder.ready
  await Promise.resolve();
  expect(resolveDecoderReady).toHaveLength(1);
  expect(ctxs).toHaveLength(0);

  // 用户手势期间同步 unlock：必须立即在手势栈内创建 running 的 AudioContext
  inUserGesture = true;
  player.unlock();
  inUserGesture = false;
  expect(ctxs).toHaveLength(1);
  expect(ctxs[0].createdInGesture).toBe(true);
  expect(ctxs[0].state).toBe('running');

  // decoder.ready 稍后在手势外完成，复用同一个 running AudioContext
  for (const r of resolveDecoderReady) r();
  resolveDecoderReady = [];
  await configuring;
  expect(ctxs).toHaveLength(1);
  expect(ctxs[0].state).toBe('running');

  await player.push(new Uint8Array(4));
  expect(sources).toHaveLength(1);
  expect(sources[0].start).toHaveBeenCalledOnce();
  expect(player.playbackRemainingMs).toBeGreaterThan(0);

  // 后续 hello 变更采样率（手势外 configure）不关闭已解锁的 AudioContext
  deferDecoderReady = false;
  await player.configure(24000, 1);
  expect(ctxs).toHaveLength(1);
  expect(ctxs[0].close).not.toHaveBeenCalled();
  expect(ctxs[0].state).toBe('running');

  await player.push(new Uint8Array(4));
  expect(sources).toHaveLength(2);
  expect(sources[1].start).toHaveBeenCalledOnce();

  await player.destroy();
  expect(ctxs[0].close).toHaveBeenCalledOnce();
});

it('ctx 创建前调用 setVolume，创建 AudioContext 后音量自动生效', async () => {
  const { gainNode } = mockAudio('running');
  const player = new AudioPlayer();
  player.setVolume(0.42);
  player.unlock();
  expect(gainNode.gain.value).toBe(0.42);
  await player.destroy();
});

it('末轮内存缓存支持微调语速重播、播音中拒绝抢话、挂起回退并可随时清空', async () => {
  vi.useFakeTimers();
  const sources: Array<{
    playbackRate: { value: number };
    connect: ReturnType<typeof vi.fn>;
    start: ReturnType<typeof vi.fn>;
    stop: ReturnType<typeof vi.fn>;
    onended: (() => void) | null;
  }> = [];
  let ctxState: AudioContextState = 'running';
  vi.stubGlobal('AudioContext', vi.fn(() => ({
    get state() { return ctxState; },
    currentTime: 0,
    resume: vi.fn(() => Promise.resolve()),
    close: vi.fn(async () => { ctxState = 'closed'; }),
    createGain: () => ({ gain: { value: 1 }, connect: vi.fn() }),
    createAnalyser: () => ({ connect: vi.fn(), fftSize: 256, frequencyBinCount: 128, getByteTimeDomainData: vi.fn() }),
    createBuffer: () => ({ copyToChannel: vi.fn(), duration: 0.06 }),
    createBufferSource: () => {
      const s = {
        playbackRate: { value: 1 },
        connect: vi.fn(),
        start: vi.fn(),
        stop: vi.fn(),
        onended: null as (() => void) | null,
      };
      sources.push(s);
      return s;
    },
  })));

  const onPlaybackEnd = vi.fn();
  const player = new AudioPlayer({ onPlaybackEnd });
  expect(player.hasReplayCache).toBe(false);
  expect(player.replayLast(1.05)).toBe(false);

  // 推送一轮帧：播音期间拒绝重播，避免抢话
  player.beginReplayTurn();
  await player.push(new Uint8Array(4));
  expect(player.hasReplayCache).toBe(true);
  expect(player.replayLast(1.05)).toBe(false);

  player.finishReplayTurn();
  // 结束当前播音后，允许按指定语速重播
  sources[0].onended?.();
  vi.advanceTimersByTime(200);
  expect(onPlaybackEnd).toHaveBeenCalledTimes(1);

  expect(player.replayLast(1.05)).toBe(true);
  expect(sources).toHaveLength(2);
  expect(sources[1].playbackRate.value).toBe(1.05);
  expect(sources[1].start).toHaveBeenCalledOnce();

  sources[1].onended?.();
  vi.advanceTimersByTime(200);
  expect(onPlaybackEnd).toHaveBeenCalledTimes(2);

  // AudioContext 挂起时安全返回 false（由上层回退纯视觉）
  ctxState = 'suspended';
  expect(player.replayLast(0.95)).toBe(false);
  ctxState = 'running';

  // 清空后不再可重播
  player.clearReplayCache();
  expect(player.hasReplayCache).toBe(false);
  expect(player.replayLast(1.0)).toBe(false);

  await player.destroy();
});

it('清空或换轮使排队帧失效，超长一轮整段丢弃，不能只回放前半句', async () => {
  vi.useFakeTimers();
  const { source } = mockAudio('running');
  const player = new AudioPlayer();
  player.beginReplayTurn();
  const pending = player.push(new Uint8Array(4));
  player.clearReplayCache();
  await pending;
  expect(player.hasReplayCache).toBe(false);
  player.beginReplayTurn();
  for (let i = 0; i < 1502; i++) await player.push(new Uint8Array(4));
  player.finishReplayTurn();
  source.onended?.();
  vi.advanceTimersByTime(250);
  expect(player.hasReplayCache).toBe(false);
  expect(player.replayLast()).toBe(false);
  await player.destroy();
});

it('16 kHz 下按实际 25 秒限制重播缓存，超限后整轮失效', async () => {
  mockAudio('running');
  const player = new AudioPlayer();
  await player.configure(16000);
  player.beginReplayTurn();
  for (let i = 0; i < 1250; i++) await player.push(new Uint8Array(4));
  expect(player.hasReplayCache).toBe(true);
  await player.push(new Uint8Array(4));
  expect(player.hasReplayCache).toBe(false);
  await player.destroy();
});
