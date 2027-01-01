import { afterEach, describe, expect, it, vi } from 'vitest';
import { MicrophoneSession, microphoneInUse } from './microphone';
import {
  classifyMediaDevices, mediaReasonText, newMediaCheck, openMediaSettings, probeMediaEvidence,
  probeMediaGrant, requestMediaGrant, requiredMediaGranted, type MediaGrant,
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
    const query = vi.fn();
    const enumerateDevices = vi.fn(async () => [{ kind: 'audioinput' }, { kind: 'videoinput' }]);
    vi.stubGlobal('navigator', { permissions: { query }, mediaDevices: { getUserMedia, enumerateDevices } });
    for (const key of ['mic', 'camera'] as const) {
      expect(await probeMediaGrant(key, caps)).toBe('unknown');
      expect(await requestMediaGrant(key, caps, new AbortController().signal)).toBe('granted');
      expect(await probeMediaGrant(key, caps, 'granted')).toBe('unknown');
      query.mockResolvedValueOnce({ state: 'granted' });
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
      expect(await probeMediaGrant(key, web)).toBe('unknown');
      expect(await probeMediaEvidence(key, web)).toMatchObject({ state: 'unknown', reason: 'insecure-context' });
      expect(await requestMediaGrant(key, web, new AbortController().signal, newMediaCheck()))
        .toMatchObject({ state: 'unknown', reason: 'insecure-context' });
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
      expect(await requestMediaGrant('mic', web, new AbortController().signal, newMediaCheck()))
        .toMatchObject({ state: 'unknown', reason: 'busy' });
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

describe('媒体证据只采信当前操作', () => {
  const check = { revision: 4, probeId: 'probe-6', timeoutMs: 100 };
  const signal = new AbortController().signal;
  const granted = async () => ({ state: 'granted' });
  const never = () => new Promise<never>(() => {});

  it('纯判定区分授权、空列表、其他设备和目标设备', () => {
    expect(classifyMediaDevices('mic', false, [{ kind: 'videoinput' }])).toBe('prompt');
    expect(classifyMediaDevices('mic', true, null)).toBe('enumerate-failed');
    expect(classifyMediaDevices('mic', true, [])).toBe('enumerate-restricted');
    expect(classifyMediaDevices('mic', true, [{} as MediaDeviceInfo])).toBe('enumerate-restricted');
    expect(classifyMediaDevices('mic', true, [{ kind: 'videoinput' }])).toBe('no-hardware');
    expect(classifyMediaDevices('camera', true, [{ kind: 'audiooutput' }])).toBe('no-hardware');
    expect(classifyMediaDevices('camera', true, [{ kind: 'videoinput' }])).toBe('granted');
    expect(newMediaCheck().probeId).not.toBe(newMediaCheck().probeId);
  });

  it('没有设备 API 时不能沿用上次的授权或缺硬件证据', async () => {
    vi.stubGlobal('navigator', {});
    expect(await probeMediaEvidence('mic', web, check)).toEqual({
      key: 'mic', state: 'unknown', reason: 'api-unavailable', revision: 4, probeId: 'probe-6',
    });
    expect(await probeMediaGrant('camera', web, 'unavailable')).toBe('unknown');
    expect(await requestMediaGrant('camera', web, signal, check))
      .toMatchObject({ state: 'unknown', reason: 'api-unavailable' });
    vi.stubGlobal('navigator', { get mediaDevices() { throw new DOMException('blocked', 'NotFoundError'); } });
    expect(await probeMediaGrant('camera', web)).toBe('unknown');
    expect(await requestMediaGrant('camera', web, signal, check))
      .toMatchObject({ state: 'unknown', reason: 'api-unavailable' });
  });

  it.each([
    ['missing', undefined], ['throw', () => { throw Error(); }],
    ['reject', async () => { throw new DOMException('unsupported', 'NotFoundError'); }],
  ] as const)('查询 %s 时不弹框、不枚举、不复用旧授权', async (_, query) => {
    const getUserMedia = vi.fn();
    const enumerateDevices = vi.fn();
    vi.stubGlobal('navigator', { permissions: { query }, mediaDevices: { getUserMedia, enumerateDevices } });
    expect(await probeMediaEvidence('camera', web)).toMatchObject({ state: 'unknown', reason: 'query-unavailable' });
    expect(await probeMediaGrant('mic', web, 'granted')).toBe('unknown');
    expect(getUserMedia).not.toHaveBeenCalled();
    expect(enumerateDevices).not.toHaveBeenCalled();
  });

  it.each([
    [undefined, 'enumerate-failed'], [async (): Promise<null> => null, 'enumerate-failed'],
    [() => { throw Error(); }, 'enumerate-failed'], [async () => { throw Error(); }, 'enumerate-failed'],
    [async () => [], 'enumerate-restricted'],
  ] as const)('授权后枚举 %s 失败或受限仍不可放行', async (enumerateDevices, reason) => {
    vi.stubGlobal('navigator', { permissions: { query: granted }, mediaDevices: { getUserMedia: vi.fn(), enumerateDevices } });
    expect(await probeMediaEvidence('camera', web)).toMatchObject({ state: 'unknown', reason });
  });

  it('隐藏文档不枚举，前台按授权和当前设备列表判定无硬件', async () => {
    const enumerateDevices = vi.fn(async () => [{ kind: 'audioinput' }]);
    vi.stubGlobal('navigator', { permissions: { query: granted }, mediaDevices: { getUserMedia: vi.fn(), enumerateDevices } });
    vi.stubGlobal('document', { hidden: true });
    expect(await probeMediaEvidence('camera', web)).toMatchObject({ state: 'unknown', reason: 'enumerate-restricted' });
    expect(enumerateDevices).not.toHaveBeenCalled();
    vi.stubGlobal('document', { hidden: false });
    expect(await probeMediaEvidence('camera', web)).toMatchObject({ state: 'unavailable', reason: 'no-hardware' });
    expect(await probeMediaEvidence('mic', web)).toMatchObject({ state: 'granted', reason: 'granted' });
  });

  it.each(['query', 'enumerate', 'native'] as const)('%s 不返回时超时并清除定时器', async stage => {
    vi.useFakeTimers();
    const { caps, call } = native('android', 'granted');
    call.mockImplementation(never);
    vi.stubGlobal('navigator', { permissions: { query: stage === 'query' ? never : granted },
      mediaDevices: { getUserMedia: vi.fn(), enumerateDevices: never } });
    const result = probeMediaEvidence('mic', stage === 'native' ? caps : web, check);
    await vi.advanceTimersByTimeAsync(100);
    expect(await result).toMatchObject({ state: 'unknown', reason: 'timeout' });
    expect(vi.getTimerCount()).toBe(0);
  });

  it('只有明确报告缺硬件的宿主可跳过，不支持、异常和不完整返回都要阻止', async () => {
    const { caps, call } = native('android', 'unavailable');
    const androidHost = { ...caps, hasAndroidHost: true };
    expect(await probeMediaEvidence('camera', androidHost)).toMatchObject({ state: 'unavailable', reason: 'no-hardware' });
    expect(await requestMediaGrant('mic', androidHost, signal, check)).toMatchObject({ state: 'unavailable', reason: 'no-hardware' });
    expect(await probeMediaEvidence('camera', caps)).toMatchObject({ state: 'unknown', reason: 'native-unsupported' });
    for (const reply of [null, {}, { status: 'unknown' }, { status: 'limited' }, { status: 'not-gated' },
      { status: 'unavailable', reason: 'unsupported' }]) {
      call.mockResolvedValue(reply as { status: string; opened: boolean });
      for (const result of [await probeMediaEvidence('mic', androidHost), await requestMediaGrant('mic', androidHost, signal, check)]) {
        expect(result).toMatchObject({ state: 'unknown', reason: 'native-unsupported' });
      }
    }
    call.mockRejectedValue(new DOMException('bridge', 'NotFoundError'));
    expect(await requestMediaGrant('mic', caps, signal, check)).toMatchObject({ state: 'unknown', reason: 'native-unsupported' });
    call.mockImplementation(() => { throw Error('bridge'); });
    expect(await probeMediaEvidence('mic', androidHost)).toMatchObject({ state: 'unknown', reason: 'native-unsupported' });
    expect(await openMediaSettings('mic')).toBe(false);
  });

  it('桌面宿主超时或中止后迟到的回复不得触发第二个弹窗', async () => {
    vi.useFakeTimers();
    const { caps, call } = native('linux', 'not-gated');
    const getUserMedia = vi.fn();
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    for (const reason of ['aborted', 'timeout']) {
      let finish!: () => void;
      call.mockImplementationOnce(() => new Promise(resolve => {
        finish = () => resolve({ status: 'granted', opened: false });
      }));
      const life = new AbortController();
      const result = requestMediaGrant('camera', caps, life.signal, check);
      if (reason === 'aborted') life.abort();
      else await vi.advanceTimersByTimeAsync(100);
      expect(await result).toMatchObject({ state: 'unknown', reason });
      finish();
      await vi.advanceTimersByTimeAsync(0);
      expect(getUserMedia).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toBe(0);
    }
  });

  it.each([
    ['NotAllowedError', 'denied', 'user-denied'], ['PermissionDeniedError', 'denied', 'user-denied'],
    ['NotReadableError', 'unknown', 'busy'], ['TrackStartError', 'unknown', 'busy'],
    ['NotFoundError', 'unavailable', 'no-hardware'], ['DevicesNotFoundError', 'unavailable', 'no-hardware'],
    ['AbortError', 'unknown', 'aborted'], ['TimeoutError', 'unknown', 'timeout'], ['Error', 'unknown', 'request-failed'],
  ])('双项取流 %s 归一并提供中文提示', async (name, state, reason) => {
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia: vi.fn().mockRejectedValue({ name }) } });
    for (const key of ['mic', 'camera'] as const) {
      const result = await requestMediaGrant(key, web, signal, check);
      expect(result).toEqual({ key, state, reason, revision: 4, probeId: 'probe-6' });
      expect(mediaReasonText[result.reason]).toMatch(/[一-龥]/);
    }
  });

  it.each(['mic', 'camera'] as const)('%s 空轨道不能证明无硬件，超时后迟到的流立即停止', async key => {
    vi.useFakeTimers();
    const stop = vi.fn();
    const stream = { getTracks: () => [{ stop }], getAudioTracks: () => [], getVideoTracks: () => [] };
    let finish!: () => void;
    const getUserMedia = vi.fn().mockResolvedValueOnce(stream).mockImplementationOnce(() =>
      new Promise(resolve => { finish = () => resolve(stream); }));
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } });
    expect(await requestMediaGrant(key, web, signal, check)).toMatchObject({ state: 'unknown', reason: 'request-failed' });
    const result = requestMediaGrant(key, web, signal, check);
    await vi.advanceTimersByTimeAsync(100);
    expect(await result).toMatchObject({ state: 'unknown', reason: 'timeout' });
    expect(microphoneInUse()).toBe(false);
    finish();
    await vi.advanceTimersByTimeAsync(0);
    expect(stop).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(0);
  });
});
