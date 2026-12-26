import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { isNsgoHostMock, nsgoCallMock } = vi.hoisted(() => ({
  isNsgoHostMock: vi.fn(() => false),
  nsgoCallMock: vi.fn(),
}));

vi.mock('@/app/platform/nsgo', () => ({
  isNsgoHost: isNsgoHostMock,
  nsgoCall: nsgoCallMock,
}));

import {
  GEO_FAILURE_CACHE_MS,
  GEO_SUCCESS_CACHE_MS,
  GEO_TIMEOUT_MS,
  getCachedClientLocation,
  requestClientLocation,
  resetClientLocationCache,
} from './geo';

beforeEach(() => {
  resetClientLocationCache();
  isNsgoHostMock.mockReset().mockReturnValue(false);
  nsgoCallMock.mockReset();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

afterEach(() => {
  resetClientLocationCache();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe('geo requestClientLocation', () => {
  it('navigator 无 geolocation 时返回 null 且不抛错', async () => {
    vi.stubGlobal('navigator', { mediaDevices: {} });

    await expect(requestClientLocation()).resolves.toBeNull();
    expect(getCachedClientLocation()).toBeNull();
  });

  it('Web 定位成功：保留 4 位小数，30 分钟内命中缓存不重复调用', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-19T00:00:00Z'));

    const getCurrentPosition = vi.fn((success: PositionCallback) => {
      success({
        coords: { latitude: 36.08126, longitude: 120.38451 },
      } as GeolocationPosition);
    });
    vi.stubGlobal('navigator', { geolocation: { getCurrentPosition } });

    const first = await requestClientLocation();
    expect(first).toEqual({ latitude: 36.0813, longitude: 120.3845 });
    expect(getCachedClientLocation()).toEqual({ latitude: 36.0813, longitude: 120.3845 });
    expect(getCurrentPosition).toHaveBeenCalledTimes(1);
    expect(getCurrentPosition).toHaveBeenCalledWith(
      expect.any(Function),
      expect.any(Function),
      {
        enableHighAccuracy: false,
        timeout: GEO_TIMEOUT_MS,
        maximumAge: GEO_SUCCESS_CACHE_MS,
      },
    );

    // 30 分钟内命中缓存
    vi.advanceTimersByTime(GEO_SUCCESS_CACHE_MS - 1000);
    const cached = await requestClientLocation();
    expect(cached).toEqual({ latitude: 36.0813, longitude: 120.3845 });
    expect(getCurrentPosition).toHaveBeenCalledTimes(1);

    // 超过 30 分钟重新获取
    vi.advanceTimersByTime(2000);
    expect(getCachedClientLocation()).toBeNull();
    await requestClientLocation();
    expect(getCurrentPosition).toHaveBeenCalledTimes(2);
  });

  it('Web 定位被拒绝时返回 null，并在 10 分钟内缓存失败不重复弹窗', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-12-19T00:00:00Z'));

    const getCurrentPosition = vi.fn((_success: PositionCallback, error?: PositionErrorCallback | null) => {
      error?.({ code: 1, message: 'User denied Geolocation' } as GeolocationPositionError);
    });
    vi.stubGlobal('navigator', { geolocation: { getCurrentPosition } });

    await expect(requestClientLocation()).resolves.toBeNull();
    expect(getCachedClientLocation()).toBeNull();
    expect(getCurrentPosition).toHaveBeenCalledTimes(1);

    // 10 分钟内不再触发定位
    vi.advanceTimersByTime(GEO_FAILURE_CACHE_MS - 1000);
    await expect(requestClientLocation()).resolves.toBeNull();
    expect(getCurrentPosition).toHaveBeenCalledTimes(1);

    // 超过 10 分钟后允许重试
    vi.advanceTimersByTime(2000);
    await expect(requestClientLocation()).resolves.toBeNull();
    expect(getCurrentPosition).toHaveBeenCalledTimes(2);
  });

  it('Web 定位超时（回调不触发）时 10s 返回 null', async () => {
    vi.useFakeTimers();
    const getCurrentPosition = vi.fn();
    vi.stubGlobal('navigator', { geolocation: { getCurrentPosition } });

    const pending = requestClientLocation();
    vi.advanceTimersByTime(GEO_TIMEOUT_MS);
    await expect(pending).resolves.toBeNull();
    expect(getCurrentPosition).toHaveBeenCalledTimes(1);
  });

  it('非法坐标（0,0 或越界）一律按 null 忽略', async () => {
    const getCurrentPosition = vi.fn((success: PositionCallback) => {
      success({ coords: { latitude: 0, longitude: 0 } } as GeolocationPosition);
    });
    vi.stubGlobal('navigator', { geolocation: { getCurrentPosition } });

    await expect(requestClientLocation()).resolves.toBeNull();
    expect(getCachedClientLocation()).toBeNull();
  });

  it('NSGo 宿主：定位失败返回 null；成功时调 location.current 并取 4 位小数', async () => {
    isNsgoHostMock.mockReturnValue(true);
    nsgoCallMock.mockRejectedValueOnce(new Error('denied'));

    await expect(requestClientLocation()).resolves.toBeNull();

    resetClientLocationCache();
    nsgoCallMock.mockResolvedValueOnce({ latitude: 31.23041, longitude: 121.47372 });

    await expect(requestClientLocation()).resolves.toEqual({ latitude: 31.2304, longitude: 121.4737 });
    expect(nsgoCallMock).toHaveBeenCalledWith('location.current');
  });
});
