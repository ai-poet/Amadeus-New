import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AudioRecorder } from './AudioRecorder';

const { openMicrophone, encoderState } = vi.hoisted(() => ({
  openMicrophone: vi.fn(),
  encoderState: {
    frames: [] as Float32Array[],
    init: vi.fn(async () => {}),
    destroy: vi.fn(),
  },
}));

vi.mock('@/app/platform/media', () => ({
  openMicrophone,
}));

vi.mock('./OpusEncoder', () => ({
  OpusEncoder: class {
    readonly sampleRate: number;
    readonly frameDuration: number;
    readonly frameSize: number;

    constructor(opts: { sampleRate?: number; frameDuration?: number } = {}) {
      this.sampleRate = opts.sampleRate ?? 16000;
      this.frameDuration = opts.frameDuration ?? 60;
      this.frameSize = (this.sampleRate * this.frameDuration) / 1000;
    }

    init = encoderState.init;
    destroy = encoderState.destroy;

    encode(pcm: Float32Array): Uint8Array {
      encoderState.frames.push(new Float32Array(pcm));
      // 用首样本是否为 0 标记该帧是否为静音帧
      const nonZero = pcm.some((v) => Math.abs(v) > 1e-6);
      return new Uint8Array([nonZero ? 1 : 0, pcm.length & 0xff]);
    }

    encodeSilence(): Uint8Array {
      return this.encode(new Float32Array(this.frameSize));
    }
  },
}));

beforeEach(() => {
  encoderState.frames.length = 0;
  encoderState.init.mockClear();
  encoderState.destroy.mockClear();
  openMicrophone.mockReset().mockResolvedValue({
    getTracks: () => [{ stop: vi.fn() }],
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('AudioRecorder 采集、重采样与静音链路', () => {
  it('AudioWorklet 节点通过静音 GainNode 接入 destination，静音切换置零电平并持续输出静音 Opus 帧', async () => {
    const workletState: { onmessage: ((e: MessageEvent<Float32Array>) => void) | null } = {
      onmessage: null,
    };
    const sinkGain = { gain: { value: 1 }, connect: vi.fn(), disconnect: vi.fn() };
    const sourceNode = { connect: vi.fn(), disconnect: vi.fn() };
    const destination = {};

    class MockWorkletNode {
      port = {
        set onmessage(fn: ((e: MessageEvent<Float32Array>) => void) | null) {
          workletState.onmessage = fn;
        },
        get onmessage() {
          return workletState.onmessage;
        },
        postMessage: vi.fn(),
      };
      connect = vi.fn();
      disconnect = vi.fn();
      constructor(
        _ctx: unknown,
        _name: string,
        readonly options: { numberOfInputs: number; numberOfOutputs: number; processorOptions: { frameSize: number } },
      ) {}
    }

    const ctx = {
      state: 'running',
      sampleRate: 16000,
      destination,
      resume: vi.fn(async () => {}),
      close: vi.fn(async () => {}),
      createMediaStreamSource: vi.fn(() => sourceNode),
      createGain: vi.fn(() => sinkGain),
      audioWorklet: { addModule: vi.fn(async () => {}) },
    };

    vi.stubGlobal('AudioContext', vi.fn(() => ctx));
    vi.stubGlobal('AudioWorkletNode', MockWorkletNode);

    const onFrame = vi.fn();
    const onLevel = vi.fn();
    const recorder = new AudioRecorder({ sampleRate: 16000, frameDuration: 60, onFrame, onLevel });
    await recorder.start();

    expect(sinkGain.gain.value).toBe(0);
    expect(sinkGain.connect).toHaveBeenCalledWith(destination);
    expect(sourceNode.connect).toHaveBeenCalledOnce();

    // 送入一帧 960 样本有效语音
    const loud = new Float32Array(960).fill(0.25);
    workletState.onmessage?.({ data: loud } as MessageEvent<Float32Array>);
    expect(onFrame).toHaveBeenCalledTimes(1);
    expect(onFrame.mock.calls[0][0][0]).toBe(1);
    expect(onLevel).toHaveBeenLastCalledWith(1);

    // 开启静音：不停止 worklet 吐帧，立即把电平置 0，且继续发送静音 Opus 帧保活服务端会话
    recorder.setMuted(true);
    expect(onLevel).toHaveBeenLastCalledWith(0);
    workletState.onmessage?.({ data: loud } as MessageEvent<Float32Array>);
    expect(onFrame).toHaveBeenCalledTimes(2);
    expect(onFrame.mock.calls[1][0][0]).toBe(0);
    expect(onLevel).toHaveBeenLastCalledWith(0);

    // 取消静音立即恢复真实语音
    recorder.setMuted(false);
    workletState.onmessage?.({ data: loud } as MessageEvent<Float32Array>);
    expect(onFrame).toHaveBeenCalledTimes(3);
    expect(onFrame.mock.calls[2][0][0]).toBe(1);

    recorder.destroy();
  });

  it('16k AudioContext 与 48k MediaStream 采样率冲突或无 AudioWorklet 时，自动回退原生采样率 + ScriptProcessor 重采样', async () => {
    const processorState: { handler: ((ev: AudioProcessingEvent) => void) | null } = {
      handler: null,
    };
    const processor = {
      set onaudioprocess(fn: ((ev: AudioProcessingEvent) => void) | null) {
        processorState.handler = fn;
      },
      get onaudioprocess() {
        return processorState.handler;
      },
      connect: vi.fn(),
      disconnect: vi.fn(),
    };

    const AudioContextMock = vi.fn((opts?: { sampleRate?: number }) => {
      if (opts?.sampleRate === 16000) {
        return {
          state: 'running',
          sampleRate: 16000,
          close: vi.fn(async () => {}),
          createMediaStreamSource: () => {
            throw new DOMException('Connecting AudioNodes with different sample-rate is not supported', 'NotSupportedError');
          },
        };
      }
      return {
        state: 'suspended',
        sampleRate: 48000,
        destination: {},
        resume: vi.fn(async () => {}),
        close: vi.fn(async () => {}),
        createMediaStreamSource: vi.fn(() => ({ connect: vi.fn(), disconnect: vi.fn() })),
        createGain: vi.fn(() => ({ gain: { value: 1 }, connect: vi.fn(), disconnect: vi.fn() })),
        createScriptProcessor: vi.fn(() => processor),
      };
    });

    vi.stubGlobal('AudioContext', AudioContextMock);

    const onFrame = vi.fn();
    const recorder = new AudioRecorder({ sampleRate: 16000, frameDuration: 60, onFrame });
    await recorder.start();

    expect(AudioContextMock).toHaveBeenCalledTimes(2);
    // 48kHz 下送入 2880 样本（60ms）应重采样为精确的 960 样本（16kHz 60ms）一帧
    const pcm48k = new Float32Array(2880).fill(0.2);
    processorState.handler?.({
      inputBuffer: { getChannelData: () => pcm48k },
    } as unknown as AudioProcessingEvent);

    expect(onFrame).toHaveBeenCalledOnce();
    expect(encoderState.frames[0]).toHaveLength(960);

    recorder.destroy();
  });
});

describe('AudioRecorder 失败和取消', () => {
  it('两次创建 source 都失败时，释放 track 并等待两个 context 关闭', async () => {
    const stop = vi.fn();
    openMicrophone.mockResolvedValue({ getTracks: () => [{ stop }] });
    let finish!: () => void;
    const close = vi.fn().mockResolvedValueOnce(undefined)
      .mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve; }));
    vi.stubGlobal('AudioContext', vi.fn(() => ({
      close, createMediaStreamSource() { throw new Error('no source'); },
    })));
    const recorder = new AudioRecorder({ onFrame: vi.fn() });
    const starting = recorder.start();
    await vi.waitFor(() => expect(close).toHaveBeenCalledTimes(2));
    expect(stop).toHaveBeenCalledOnce();
    finish();
    await expect(starting).rejects.toThrow('no source');
    await Promise.all([recorder.destroy(), recorder.stop()]);
    expect(stop).toHaveBeenCalledOnce();
  });

  it('取消授权中的录音后，迟到的流立即停止', async () => {
    const stop = vi.fn();
    let grant!: () => void;
    openMicrophone.mockReturnValue(new Promise(resolve => {
      grant = () => resolve({ getTracks: () => [{ stop }] });
    }));
    const recorder = new AudioRecorder({ onFrame: vi.fn() });
    const result = expect(recorder.start()).rejects.toThrow('取消');
    await recorder.destroy();
    await result;
    grant();
    await vi.waitFor(() => expect(stop).toHaveBeenCalledOnce());
    expect(recorder.isRecording).toBe(false);
  });
});

it('静音帧延续采集，断帧后只释放一次且不补编码尾帧', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  const stop = vi.fn();
  openMicrophone.mockResolvedValueOnce({ getTracks: () => [{ stop }] });
  const processor = { connect: vi.fn(), disconnect: vi.fn(), onaudioprocess: null as ((e: AudioProcessingEvent) => void) | null };
  vi.stubGlobal('AudioContext', vi.fn(() => ({
    state: 'running', sampleRate: 16000, close: async () => {},
    createMediaStreamSource: () => ({ connect: vi.fn(), disconnect: vi.fn() }),
    createGain: () => ({ gain: {}, connect: vi.fn(), disconnect: vi.fn() }),
    createScriptProcessor: () => processor,
  })));
  const onFrame = vi.fn();
  const onError = vi.fn();
  const recorder = new AudioRecorder({ onFrame, onError });
  try {
    await recorder.start();
    recorder.setMuted(true);
    await vi.advanceTimersByTimeAsync(9000);
    processor.onaudioprocess?.({ inputBuffer: { getChannelData: () => new Float32Array(960) } } as unknown as AudioProcessingEvent);
    await vi.advanceTimersByTimeAsync(9999);
    expect(recorder.isRecording).toBe(true);
    await vi.advanceTimersByTimeAsync(1);
    expect(recorder.isRecording).toBe(false);
    expect(onError).toHaveBeenCalledOnce();
    expect(onFrame).toHaveBeenCalledOnce();
    expect(stop).toHaveBeenCalledOnce();
  } finally {
    await recorder.destroy();
    vi.useRealTimers();
  }
});
