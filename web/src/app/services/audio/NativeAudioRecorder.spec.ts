import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { AudioBackground } from '@/app/platform/audioBackground';
import { MicrophoneSession, microphoneInUse } from '@/app/platform/microphone';
import { NativeAudioRecorder } from './NativeAudioRecorder';

const { remove, listeners } = vi.hoisted(() => ({
  remove: vi.fn(async () => {}),
  listeners: new Map<string, (e: { message: string; epoch?: number }) => void>(),
}));
vi.mock('@/app/platform/audioBackground', () => ({
  AudioBackground: {
    addListener: vi.fn(async (event, fn) => {
      listeners.set(event, fn);
      return { remove };
    }),
    startBackground: vi.fn(async () => ({ running: true })),
    activateCapture: vi.fn(async () => ({ running: true, capturing: true, epoch: 5 })),
    deactivateCapture: vi.fn(async () => ({ running: true })),
    stopBackground: vi.fn(async () => ({ running: false })),
  },
}));
vi.mock('./OpusEncoder', () => ({
  OpusEncoder: class {
    init = async () => {};
    destroy = vi.fn();
    encodeSilence = () => null;
  },
}));

beforeEach(() => { vi.clearAllMocks(); listeners.clear(); });
afterEach(() => { vi.useRealTimers(); expect(microphoneInUse()).toBe(false); });

describe('NativeAudioRecorder', () => {
  it('激活回包缺少代次，停止原生采集且不接受音频', async () => {
    vi.mocked(AudioBackground.activateCapture).mockResolvedValueOnce({
      running: true, capturing: true, manufacturer: 'test', batteryOptimizationExempt: false,
    });
    const onFrame = vi.fn();
    const recorder = new NativeAudioRecorder({ onFrame });
    await expect(recorder.start()).rejects.toThrow('录音代次未确认');
    expect(recorder.isRecording).toBe(false);
    expect(onFrame).not.toHaveBeenCalled();
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
  });

  it('停麦携带申请时的会话和宿主实际授予的代次', async () => {
    vi.mocked(AudioBackground.activateCapture).mockResolvedValueOnce({
      running: true, capturing: true, epoch: 71, manufacturer: 'test', batteryOptimizationExempt: false,
    });
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
    await recorder.start();
    const session = vi.mocked(AudioBackground.activateCapture).mock.calls[0][0];
    expect(session).toBeTruthy();
    listeners.get('captureError')!({ message: 'old generation' });
    expect(recorder.isRecording).toBe(true);
    await recorder.destroy();
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledWith(session, 71);
  });

  it('激活异常后等待 deactivate 完成，回落采集不能提前获得麦克风', async () => {
    let release!: () => void;
    vi.mocked(AudioBackground.activateCapture).mockRejectedValueOnce(new Error('activate failed'));
    vi.mocked(AudioBackground.deactivateCapture).mockImplementationOnce(() =>
      new Promise(resolve => {
        release = () => resolve({ running: true, batteryOptimizationExempt: true, manufacturer: 'test' });
      }));
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
    const failed = expect(recorder.start()).rejects.toThrow('activate failed');
    await vi.waitFor(() => expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce());
    const next = new MicrophoneSession();
    const open = vi.fn(async () => {});
    const fallback = next.start(open);
    expect(open).not.toHaveBeenCalled();
    release();
    await Promise.all([failed, fallback, recorder.destroy()]);
    expect(open).toHaveBeenCalledOnce();
    expect(remove).toHaveBeenCalledTimes(2);
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
    await next.close();
  });

  it('注册第二个监听失败也移除首个监听并确认停麦', async () => {
    vi.mocked(AudioBackground.addListener).mockResolvedValueOnce({ remove }).mockRejectedValueOnce(new Error('listener'));
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
    await expect(recorder.start()).rejects.toThrow('listener');
    expect(remove).toHaveBeenCalledOnce();
    expect(AudioBackground.activateCapture).not.toHaveBeenCalled();
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
  });

  it('captureError 自动收麦，重复 stop/destroy 只触发一次，deactivate 失败撤销服务', async () => {
    vi.mocked(AudioBackground.deactivateCapture).mockRejectedValueOnce(new Error('service'));
    const onError = vi.fn();
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn(), onError });
    await Promise.all([recorder.start(), recorder.start()]);
    expect(AudioBackground.activateCapture).toHaveBeenCalledOnce();
    expect(recorder.isRecording).toBe(true);
    listeners.get('captureError')!({ message: 'read failed', epoch: 5 });
    expect(recorder.isRecording).toBe(false);
    await Promise.all([recorder.destroy(), recorder.stop()]);
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
    expect(AudioBackground.stopBackground).toHaveBeenCalledOnce();
    expect(onError).toHaveBeenCalledOnce();
  });

  it('deactivate 和 stop 都失败时，下一次开麦必须先确认旧服务释放', async () => {
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
    await recorder.start();
    vi.mocked(AudioBackground.deactivateCapture).mockRejectedValueOnce(new Error('deactivate'));
    vi.mocked(AudioBackground.stopBackground).mockRejectedValueOnce(new Error('stop'));
    await expect(recorder.destroy()).rejects.toThrow('stop');
    const next = new MicrophoneSession();
    await next.start(async () => {
      expect(AudioBackground.deactivateCapture).toHaveBeenCalledTimes(2);
    });
    await next.close();
  });

  it('等待启动超时也会停原生服务采集', async () => {
    vi.useFakeTimers();
    vi.mocked(AudioBackground.activateCapture).mockImplementationOnce(() => new Promise(() => {}));
    const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
    const failed = expect(recorder.start()).rejects.toThrow('超时');
    await vi.advanceTimersByTimeAsync(30_000);
    await failed;
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
  });
});

it('旧代释放状态和未释放状态均须等待服务停止回执', async () => {
  const recorder = new NativeAudioRecorder({ onFrame: vi.fn() });
  await recorder.start();
  vi.mocked(AudioBackground.deactivateCapture).mockResolvedValueOnce({
    running: true, epoch: 4, released: true, manufacturer: 'test', batteryOptimizationExempt: false,
  });
  vi.mocked(AudioBackground.stopBackground).mockResolvedValueOnce({
    running: true, epoch: 5, released: false, manufacturer: 'test', batteryOptimizationExempt: false,
  });
  await expect(recorder.destroy()).rejects.toThrow('等待释放');
  const replacement = new MicrophoneSession();
  await replacement.start(async () => {
    expect(AudioBackground.deactivateCapture).toHaveBeenCalledTimes(2);
  });
  await replacement.close();
});

it('采集无帧超时只停一次，过期代次不能延长占用', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  const onError = vi.fn();
  const onFrame = vi.fn();
  const recorder = new NativeAudioRecorder({ onFrame, onError });
  await recorder.start();
  await vi.advanceTimersByTimeAsync(9999);
  listeners.get('pcmFrame')!({ message: '', epoch: 4 });
  expect(recorder.isRecording).toBe(true);
  await vi.advanceTimersByTimeAsync(1);
  expect(recorder.isRecording).toBe(false);
  expect(onError).toHaveBeenCalledWith(expect.objectContaining({ name: 'TimeoutError' }));
  await vi.advanceTimersByTimeAsync(30_000);
  expect(onError).toHaveBeenCalledOnce();
  expect(AudioBackground.deactivateCapture).toHaveBeenCalledOnce();
  expect(onFrame).not.toHaveBeenCalled();
  await recorder.destroy();
});
