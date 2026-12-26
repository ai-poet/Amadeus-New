import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  buildBridgeRequest,
  isNsgoHost,
  nsgoCall,
  nsgoCapabilities,
  nsgoNative,
  nsgoSystemFetch,
  nsgoToken,
  onNsgoEvent,
  resolveNsgoNative,
} from './nsgo';

function createFakeWindow() {
  const listeners = new Map<string, Set<(e: unknown) => void>>();
  return {
    addEventListener(type: string, fn: (e: unknown) => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: (e: unknown) => void) {
      listeners.get(type)?.delete(fn);
    },
    dispatch(type: string, event: unknown) {
      for (const fn of listeners.get(type) ?? []) fn(event);
    },
  };
}

describe('platform/nsgo', () => {
  afterEach(() => {
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
    vi.unstubAllGlobals();
  });

  it('detects NSGo host strictly by host==="nsgo"', () => {
    expect(isNsgoHost()).toBe(false);
    expect(nsgoCapabilities()).toBeNull();
    expect(resolveNsgoNative({ __AMADEUS_NATIVE__: { host: 'other' } })).toBeNull();

    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      token: 'tok-abc',
      capabilities: { notify: true, clipboard: true, reminders: true },
    };

    expect(isNsgoHost()).toBe(true);
    expect(nsgoNative()?.platform).toBe('linux');
    expect(nsgoToken()).toBe('tok-abc');
    expect(nsgoCapabilities()?.reminders).toBe(true);
  });

  it('routes nsgoCall over stubbed window.nsgo.postMessage for ok and error replies', async () => {
    const win = createFakeWindow() as Record<string, unknown> & ReturnType<typeof createFakeWindow>;
    win.__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      token: 'tok-1',
    };
    win.nsgo = {
      postMessage(raw: string) {
        const req = JSON.parse(raw) as { id: string; op: string; args: Record<string, unknown> };
        if (req.op === 'notify') {
          win.dispatch('message', {
            data: JSON.stringify({ id: req.id, ok: true, result: { shown: true }, source: 'bridge' }),
          });
        } else {
          win.dispatch('message', {
            data: JSON.stringify({
              id: req.id,
              ok: false,
              error: { code: 'unsupported', message: 'unsupported op' },
              source: 'bridge',
            }),
          });
        }
      },
    };
    vi.stubGlobal('window', win);

    expect(JSON.parse(buildBridgeRequest('r1', 'notify', { body: 'hi' }))).toEqual({
      id: 'r1',
      op: 'notify',
      args: { body: 'hi' },
    });

    await expect(nsgoCall<{ shown: boolean }>('notify', { body: 'hi' })).resolves.toEqual({ shown: true });
    await expect(nsgoCall('unknown.op')).rejects.toThrow('unsupported op');
  });

  it('delivers bridge events once via onNsgoEvent and unsubscribes cleanly', () => {
    const win = createFakeWindow();
    vi.stubGlobal('window', win);

    const received: unknown[] = [];
    const off = onNsgoEvent('reminder.fired', (data) => received.push(data));

    win.dispatch('message', {
      data: JSON.stringify({ event: 'reminder.fired', data: { id: 'r-1' } }),
    });
    // Other channels are not listened to, so one native event is delivered once.
    win.dispatch('amadeus:native', {
      detail: { event: 'reminder.fired', data: { id: 'r-dup' } },
    });
    off();
    win.dispatch('message', {
      data: JSON.stringify({ event: 'reminder.fired', data: { id: 'r-3' } }),
    });

    expect(received).toEqual([{ id: 'r-1' }]);
  });

  it('nsgoSystemFetch omits token on GET, sends X-Amadeus-Token on POST, and throws on code!==0', async () => {
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      token: 'secret-tok',
    };

    const fetchMock = vi.fn(async (path: string, init?: RequestInit) => {
      const headers = (init?.headers ?? {}) as Record<string, string>;
      if (init?.method === 'GET') {
        expect(headers['X-Amadeus-Token']).toBeUndefined();
        return {
          ok: true,
          status: 200,
          json: async () => ({ code: 0, msg: '', data: { ok: true, path } }),
        };
      }
      if (path === '/api/system/fail') {
        return {
          ok: false,
          status: 403,
          json: async () => ({ code: 403, msg: 'reminders are disabled', data: null }),
        };
      }
      expect(headers['X-Amadeus-Token']).toBe('secret-tok');
      expect(headers['Content-Type']).toBe('application/json');
      return {
        ok: true,
        status: 200,
        json: async () => ({ code: 0, msg: '', data: { id: 'r-9' } }),
      };
    });
    vi.stubGlobal('fetch', fetchMock);

    await expect(nsgoSystemFetch('GET', '/api/system/capabilities')).resolves.toEqual({
      ok: true,
      path: '/api/system/capabilities',
    });
    await expect(
      nsgoSystemFetch('POST', '/api/system/reminders', { body: '喝水' }),
    ).resolves.toEqual({ id: 'r-9' });
    await expect(
      nsgoSystemFetch('POST', '/api/system/fail', {}),
    ).rejects.toThrow('reminders are disabled');
  });
});
