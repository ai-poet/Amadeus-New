import { isNsgoHost, nsgoCall } from '@/app/platform/nsgo';

export interface ClientLocation {
  latitude: number;
  longitude: number;
}

/** 定位成功缓存时长：30 分钟 */
export const GEO_SUCCESS_CACHE_MS = 30 * 60 * 1000;
/** 定位失败/拒绝/不支持缓存时长：10 分钟 */
export const GEO_FAILURE_CACHE_MS = 10 * 60 * 1000;
/** 单次定位超时：10 秒 */
export const GEO_TIMEOUT_MS = 10_000;

interface GeoCacheEntry {
  value: ClientLocation | null;
  expiresAt: number;
}

let cache: GeoCacheEntry | null = null;
let inflight: Promise<ClientLocation | null> | null = null;

function normalizeLocation(lat: unknown, lon: unknown): ClientLocation | null {
  if (typeof lat !== 'number' || typeof lon !== 'number') return null;
  if (!Number.isFinite(lat) || !Number.isFinite(lon)) return null;
  if (lat < -90 || lat > 90 || lon < -180 || lon > 180) return null;
  const latitude = +lat.toFixed(4);
  const longitude = +lon.toFixed(4);
  if (latitude === 0 && longitude === 0) return null;
  return { latitude, longitude };
}

async function fetchLocationOnce(): Promise<ClientLocation | null> {
  try {
    if (isNsgoHost()) {
      const loc = await nsgoCall<{ latitude: number; longitude: number }>('location.current').catch(() => null);
      if (!loc) return null;
      return normalizeLocation(loc.latitude, loc.longitude);
    }

    if (typeof navigator === 'undefined' || typeof navigator.geolocation?.getCurrentPosition !== 'function') {
      return null;
    }

    return await new Promise<ClientLocation | null>((resolve) => {
      let settled = false;
      const finish = (loc: ClientLocation | null) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        resolve(loc);
      };
      const timer = setTimeout(() => finish(null), GEO_TIMEOUT_MS);
      try {
        navigator.geolocation.getCurrentPosition(
          (pos) => finish(normalizeLocation(pos?.coords?.latitude, pos?.coords?.longitude)),
          () => finish(null),
          {
            enableHighAccuracy: false,
            timeout: GEO_TIMEOUT_MS,
            maximumAge: GEO_SUCCESS_CACHE_MS,
          },
        );
      } catch {
        finish(null);
      }
    });
  } catch {
    return null;
  }
}

/** 同步读取尚未过期的定位缓存；无缓存或缓存为失败/过期时返回 null，永不阻塞。 */
export function getCachedClientLocation(): ClientLocation | null {
  if (!cache || Date.now() >= cache.expiresAt || !cache.value) return null;
  return { ...cache.value };
}

/** 取一次大致位置：NSGo 宿主走原生定位桥，浏览器走 navigator.geolocation；10s 超时/拒绝/不支持 → null。 */
export async function requestClientLocation(): Promise<ClientLocation | null> {
  if (cache && Date.now() < cache.expiresAt) {
    return cache.value ? { ...cache.value } : null;
  }
  if (inflight) return inflight;

  const task = fetchLocationOnce()
    .then((loc) => {
      cache = {
        value: loc,
        expiresAt: Date.now() + (loc ? GEO_SUCCESS_CACHE_MS : GEO_FAILURE_CACHE_MS),
      };
      return loc ? { ...loc } : null;
    })
    .catch(() => {
      cache = {
        value: null,
        expiresAt: Date.now() + GEO_FAILURE_CACHE_MS,
      };
      return null;
    })
    .finally(() => {
      if (inflight === task) inflight = null;
    });

  inflight = task;
  return task;
}

/** 仅测试用：清掉模块级定位缓存与在途请求。 */
export function resetClientLocationCache(): void {
  cache = null;
  inflight = null;
}
