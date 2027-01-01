import { bridgeFor, usesEnvelope } from './bridgeV2';
import type {
  NsgoCaps,
  NsgoNative,
  NsgoSystemEnvelope,
  NsgoSystemError,
} from './nsgoTypes';

function runtimeHostObject(): Record<string, unknown> | null {
  if (typeof window !== 'undefined' && window) {
    return window as unknown as Record<string, unknown>;
  }
  if (typeof globalThis !== 'undefined' && globalThis) {
    return globalThis as unknown as Record<string, unknown>;
  }
  return null;
}

export function resolveNsgoNative(target: unknown): NsgoNative | null {
  if (!target || typeof target !== 'object') return null;
  const candidate = (target as Record<string, unknown>).__AMADEUS_NATIVE__;
  if (!candidate || typeof candidate !== 'object') return null;
  const obj = candidate as Partial<NsgoNative>;
  if (obj.host !== 'nsgo') return null;
  return obj as NsgoNative;
}

export function nsgoNative(): NsgoNative | null {
  const win = typeof window !== 'undefined' ? resolveNsgoNative(window) : null;
  if (win) return win;
  return resolveNsgoNative(globalThis);
}

export function isNsgoHost(): boolean {
  return nsgoNative() !== null;
}

export function nsgoPlatform(): string {
  return nsgoNative()?.platform ?? '';
}

export function isNsgoMobile(): boolean {
  const p = nsgoPlatform();
  return p === 'ios' || p === 'android';
}

export function isNsgoAndroid(): boolean {
  return nsgoPlatform() === 'android';
}

export function isNsgoDesktop(): boolean {
  const p = nsgoPlatform();
  return p === 'macos' || p === 'windows' || p === 'linux';
}


export function hasNsgoAndroidHost(): boolean {
  return isNsgoHost() && Boolean(nsgoCapabilities()?.androidHost);
}

export function nsgoCapabilities(): NsgoCaps | null {
  return nsgoNative()?.capabilities ?? null;
}

export function nsgoToken(): string {
  return nsgoNative()?.token ?? '';
}

export function buildBridgeRequest(
  id: string,
  op: string,
  args?: Record<string, unknown>,
): string {
  return JSON.stringify({ id, op, args: args ?? {} });
}

let fallbackSeq = 0;
const legacyDirectory = new WeakMap<NsgoNative, Set<string>>();

export function nsgoCall<T = unknown>(
  op: string,
  args?: Record<string, unknown>,
  requestId?: string,
): Promise<T> {
  const native = nsgoNative();
  if (!native) {
    return Promise.reject(new Error('not running in NSGo host'));
  }
  if (usesEnvelope(op)) {
    const v2 = bridgeFor(native);
    if (v2) return v2.call<T>(op, args ?? {}, requestId);
    const advertised = legacyDirectory.get(native);
    if (advertised && !advertised.has(op)) return Promise.reject(new Error('unsupported'));
    if (op.startsWith('bridge.') || op === 'ability.execute' || op === 'ability.stopTask') return Promise.reject(new Error('unsupported'));
  }
  if (typeof native.call === 'function') {
    const result = native.call<T>(op, args ?? {});
    if (op !== 'system.capabilities') return result;
    return result.then(snapshot => {
      const s = snapshot as {platform?:string; capabilities?: {bridge?: {version?:number; ops?:string[]}}};
      const bridge = s?.capabilities?.bridge;
      const valid = (!s?.platform || s.platform === native.platform) &&
        (bridge?.version === undefined || bridge.version === 1);
      legacyDirectory.set(native, new Set(valid && Array.isArray(bridge?.ops) ? bridge.ops : []));
      return snapshot;
    });
  }

  // Fallback for environments/tests where window.nsgo.postMessage is stubbed directly.
  const hostObj = runtimeHostObject();
  const bridge = hostObj?.nsgo as { postMessage?: (data: string) => void } | undefined;
  if (!bridge || typeof bridge.postMessage !== 'function') {
    return Promise.reject(new Error('bridge unavailable'));
  }

  const id = `nsgo-fe-${++fallbackSeq}`;
  const addListener = hostObj?.addEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  const removeListener = hostObj?.removeEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;

  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      if (removeListener) removeListener('message', onMsg);
      fn();
    };
    const onMsg = (ev: { data?: unknown }) => {
      let msg = ev?.data;
      if (typeof msg === 'string') {
        try {
          msg = JSON.parse(msg);
        } catch {
          return;
        }
      }
      if (!msg || typeof msg !== 'object') return;
      const rec = msg as {
        id?: string;
        ok?: boolean;
        result?: T;
        error?: { message?: string };
      };
      if (rec.id !== id) return;
      finish(() => {
        if (rec.ok) resolve(rec.result as T);
        else reject(new Error(rec.error?.message || 'bridge error'));
      });
    };
    const timer = setTimeout(() => {
      finish(() => reject(new Error(`bridge timeout: ${op}`)));
    }, 15_000);

    if (addListener) addListener('message', onMsg);
    try {
      bridge.postMessage!(buildBridgeRequest(id, op, args));
    } catch (err) {
      finish(() => reject(err instanceof Error ? err : new Error(String(err))));
    }
  });
}

/**
 * Subscribes to native events pushed by the shell.
 *
 * Native events arrive through exactly one channel: the window `message`
 * event that NSGo's Ref.PostMessage dispatches, carrying `{event, data}`.
 * (The old injected script also re-dispatched each event as a CustomEvent
 * `amadeus:native`, and listening to both delivered every event twice.)
 * Returns an unsubscribe function.
 */
export function onNsgoEvent<T = unknown>(
  event: string,
  handler: (data: T) => void,
): () => void {
  const target = runtimeHostObject();
  const addListener = target?.addEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  const removeListener = target?.removeEventListener as
    | ((type: string, fn: (e: { data?: unknown }) => void) => void)
    | undefined;
  if (!addListener || !removeListener) {
    return () => {};
  }

  const onMessage = (e: { data?: unknown; origin?: string; source?: unknown }) => {
    if (e.source && e.source!==globalThis.window) return;
    let payload = e?.data;
    if (typeof payload === 'string') {
      try {
        payload = JSON.parse(payload);
      } catch {
        return;
      }
    }
    if (!payload || typeof payload !== 'object') return;
    const rec = payload as { event?: string; data?: T; source?: string };
    if (['ability.request', 'quote.changed', 'quote.revoked', 'quote.answered', 'media.stop', 'pet.callNotice', 'reminder.stageNotice'].includes(event) && (rec.source !== 'bridge' ||
      (e.origin && e.origin !== 'null' && e.origin !== globalThis.location?.origin))) return;
    if (rec.event === event) {
      handler(rec.data as T);
    }
  };

  addListener('message', onMessage);
  return () => {
    removeListener('message', onMessage);
  };
}

export async function nsgoSystemFetch<T>(
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
): Promise<T> {
  const headers: Record<string, string> = {};
  if (method !== 'GET') {
    const token = nsgoToken();
    if (token) {
      headers['X-Amadeus-Token'] = token;
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
  }

  const res = await fetch(path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });

  let env: NsgoSystemEnvelope<T> | null = null;
  try {
    env = (await res.json()) as NsgoSystemEnvelope<T>;
  } catch {
    env = null;
  }

  if (!env || typeof env !== 'object' || typeof env.code !== 'number') {
    const err: NsgoSystemError = new Error(`HTTP ${res.status}`);
    err.status = res.status;
    throw err;
  }
  if (!res.ok || env.code !== 0) {
    const err: NsgoSystemError = new Error(env.msg || `HTTP ${res.status}`);
    err.status = res.status;
    err.code = env.code;
    throw err;
  }
  return env.data;
}


