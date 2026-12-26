import { afterEach, describe, expect, it, vi } from 'vitest';
import { AudioRecorder } from '@/app/services/audio/AudioRecorder';
import { personify } from '@/app/services/personaText';
import { MEDIA_UNAVAILABLE, mediaEntryDisabled, mediaInputsAvailable, microphonePermission, openMicrophone } from './media';

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('舞台语音与拍照入口', () => {
  it('非安全上下文即使有 getUserMedia 也禁用，直接录音仍提示打开安全页面', async () => {
    const getUserMedia = vi.fn();
    vi.stubGlobal('isSecureContext', false);
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    expect(mediaInputsAvailable()).toBe(false);
    expect(mediaEntryDisabled(true)).toBe(true);
    await expect(openMicrophone()).rejects.toThrow(MEDIA_UNAVAILABLE);
    expect(getUserMedia).not.toHaveBeenCalled();
  });

  it('安全上下文没有 mediaDevices 时仍禁用', () => {
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('navigator', {});
    expect(mediaInputsAvailable()).toBe(false);
    expect(mediaEntryDisabled(true)).toBe(true);
  });

  it('安全上下文有 getUserMedia 时仅在连接成功后启用', () => {
    vi.stubGlobal('isSecureContext', true);
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: vi.fn() } });
    expect(mediaInputsAvailable()).toBe(true);
    expect(mediaEntryDisabled(true)).toBe(false);
    expect(mediaEntryDisabled(false)).toBe(true);
  });
});

describe('麦克风权限与录音', () => {
  it.each([undefined, {}])('mediaDevices 为 %j 时不误报用户拒绝，录音失败提示打开安全页面', async (mediaDevices) => {
    const query = vi.fn().mockResolvedValue({ state: 'denied' });
    vi.stubGlobal('navigator', { mediaDevices, permissions: { query } });
    expect(await microphonePermission()).toBe('unknown');
    expect(query).not.toHaveBeenCalled();

    const recorder = new AudioRecorder({ onFrame: vi.fn() });
    await expect(recorder.start()).rejects.toThrow(MEDIA_UNAVAILABLE);
    expect(recorder.isRecording).toBe(false);
    expect(personify(MEDIA_UNAVAILABLE)).toMatch(/HTTPS.*localhost/);
  });

  it('用户拒绝时提示如何授权，保留查询到的拒绝状态', async () => {
    const getUserMedia = vi.fn().mockRejectedValue({ name: 'NotAllowedError' });
    const query = vi.fn().mockResolvedValue({ state: 'denied' });
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia }, permissions: { query } });
    await expect(openMicrophone()).rejects.toThrow(/麦克风权限被拒绝.*设置/);
    expect(await microphonePermission()).toBe('denied');
  });

  it('不支持权限查询、获取设备同步抛错时仍能返回友好提示', async () => {
    const fail = () => { throw new TypeError('unavailable'); };
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: fail }, permissions: { query: fail } });
    expect(await microphonePermission()).toBe('unknown');
    await expect(openMicrophone()).rejects.toThrow(/麦克风启动失败/);
  });

  it('正常取流时保留 MediaDevices 调用上下文和音频约束', async () => {
    const stream = {};
    const getUserMedia = vi.fn().mockResolvedValue(stream);
    const mediaDevices = { getUserMedia };
    vi.stubGlobal('navigator', { mediaDevices });
    await expect(openMicrophone({ channelCount: 1 })).resolves.toBe(stream);
    expect(getUserMedia.mock.contexts[0]).toBe(mediaDevices);
    expect(getUserMedia).toHaveBeenCalledWith({ audio: { channelCount: 1 } });
  });
});
