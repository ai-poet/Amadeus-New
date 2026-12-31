import { afterEach, describe, expect, it, vi } from 'vitest';
import { MicrophoneSession, microphoneInUse } from './microphone';
import {
  openMediaSettings, probeMediaGrant, requestMediaGrant, requiredMediaGranted, type MediaGrant,
} from './mediaPermissions';
import { resolvePlatformCapabilities } from './platformCapabilities';

const web = resolvePlatformCapabilities({ platform: '', inNsgo: false });
function native(platform: string, status: string) {
  const call = vi.fn(async () => ({ status, opened: true }));
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform, call });
  return { caps: resolvePlatformCapabilities({ platform, inNsgo: true }), call };
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  expect(microphoneInUse()).toBe(false);
});

describe('首启必需权限', () => {
  it('两个状态都 granted，或硬件不可用（unavailable）时放行；denied/unknown 拦截', () => {
    const states: MediaGrant[] = ['granted', 'denied', 'unknown', 'unavailable'];
    const satisfied = (state: MediaGrant) => state === 'granted' || state === 'unavailable';
    for (const mic of states) for (const camera of states) {
      expect(requiredMediaGranted(mic, camera)).toBe(satisfied(mic) && satisfied(camera));
    }
  });

  it.each(['android', 'ios'])('%s 使用运行时权限和设置，拒绝后返回重查，不能把不可用当授权', async platform => {
    const { caps, call } = native(platform, 'denied');
    expect(caps.permissionGuideKeys.slice(0, 2)).toEqual(['mic', 'camera']);
    const signal = new AbortController().signal;
    expect(await requestMediaGrant('mic', caps, signal)).toBe('denied');
    expect(call).toHaveBeenCalledWith('permission.request', { name: 'microphone' });
    expect(await openMediaSettings('camera')).toBe(true);
    expect(call).toHaveBeenCalledWith('permission.openSettings', { name: 'camera' });
    for (const status of ['limited', 'not-gated', 'unavailable', 'not-asked']) {
      call.mockResolvedValueOnce({ status, opened: false });
      expect(await probeMediaGrant('camera', caps)).not.toBe('granted');
    }
    call.mockResolvedValue({ status: 'granted', opened: false });
    expect(await probeMediaGrant('mic', caps)).toBe('granted');
    expect(call).toHaveBeenCalledWith('permission.status', { name: 'microphone' });
    expect(await requestMediaGrant('camera', caps, signal)).toBe('granted');
  });

  it.each(['web', 'linux', 'macos', 'windows'])('%s 通过 getUserMedia 授权，不保留音视频流', async platform => {
    const caps = platform === 'web' ? web : native(platform, 'not-gated').caps;
    expect(caps.permissionGuideKeys.slice(0, 2)).toEqual(['mic', 'camera']);
    const stop = vi.fn();
    const tracks = () => [{ stop }];
    const getUserMedia = vi.fn(async () => ({ getTracks: tracks, getAudioTracks: tracks, getVideoTracks: tracks }));
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    for (const key of ['mic', 'camera'] as const) {
      expect(await probeMediaGrant(key, caps)).toBe('unknown');
      expect(await requestMediaGrant(key, caps, new AbortController().signal)).toBe('granted');
      expect(await probeMediaGrant(key, caps, 'granted')).toBe('granted');
    }
    expect(getUserMedia).toHaveBeenCalledWith({ audio: true });
    expect(getUserMedia).toHaveBeenCalledWith({ video: true, audio: false });
    expect(stop).toHaveBeenCalledTimes(2);
  });

  it('预授权后检查无摄像头，拒绝可重试，撤回时不能继续', async () => {
    const query = vi.fn(async () => ({ state: 'granted' }));
    const getUserMedia = vi.fn().mockRejectedValueOnce({ name: 'NotAllowedError' })
      .mockRejectedValueOnce({ name: 'NotFoundError' });
    const enumerateDevices = vi.fn(async () => [{ kind: 'audioinput' }]);
    vi.stubGlobal('navigator', { permissions: { query }, mediaDevices: { getUserMedia, enumerateDevices } });
    expect(await probeMediaGrant('mic', web)).toBe('granted');
    expect(await probeMediaGrant('camera', web)).toBe('unavailable');
    const signal = new AbortController().signal;
    expect(await requestMediaGrant('camera', web, signal)).toBe('denied');
    expect(await requestMediaGrant('camera', web, signal)).toBe('unavailable');
    enumerateDevices.mockResolvedValue([{ kind: 'videoinput' }]);
    expect(await probeMediaGrant('camera', web)).toBe('granted');
    query.mockResolvedValue({ state: 'prompt' });
    expect(await probeMediaGrant('camera', web, 'granted')).toBe('unknown');
    query.mockResolvedValue({ state: 'denied' });
    expect(await probeMediaGrant('camera', web, 'granted')).toBe('denied');
  });

  it('不安全页面和不支持媒体的环境不能默认为已授权', async () => {
    vi.stubGlobal('isSecureContext', false);
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: vi.fn() } });
    for (const key of ['camera', 'mic'] as const) {
      expect(await probeMediaGrant(key, web)).toBe('unavailable');
      await expect(requestMediaGrant(key, web, new AbortController().signal)).rejects.toThrow('HTTPS');
    }
  });

  it('摄像头忙不能当作硬件缺失放行', async () => {
    const getUserMedia = vi.fn().mockRejectedValue({ name: 'NotReadableError' });
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    const camera = await requestMediaGrant('camera', web, new AbortController().signal);
    expect(camera).toBe('unknown');
    expect(requiredMediaGranted('granted', camera)).toBe(false);
  });

  it('权限页申请不能抢占正在通话的麦克风', async () => {
    const session = new MicrophoneSession();
    await session.start(async () => {});
    const getUserMedia = vi.fn();
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    try {
      await expect(requestMediaGrant('mic', web, new AbortController().signal)).rejects.toThrow('请先结束');
      expect(getUserMedia).not.toHaveBeenCalled();
      expect(microphoneInUse()).toBe(true);
    } finally {
      await session.close();
    }
  });

  it.each(['timeout', 'leave'])('摄像头申请 %s 时结束 busy，迟到的流也必须关闭', async mode => {
    vi.useFakeTimers();
    const lifetime = new AbortController();
    let grant!: () => void;
    const stop = vi.fn();
    const tracks = () => [{ stop }];
    const getUserMedia = vi.fn(() => new Promise(resolve => {
      grant = () => resolve({ getTracks: tracks, getVideoTracks: tracks });
    }));
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    const request = requestMediaGrant('camera', web, lifetime.signal);
    if (mode === 'timeout') {
      const result = expect(request).rejects.toThrow('超时');
      await vi.advanceTimersByTimeAsync(30_000);
      await result;
    } else {
      lifetime.abort();
      expect(await request).toBe('unknown');
    }
    grant();
    await Promise.resolve();
    expect(stop).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
  });
});
