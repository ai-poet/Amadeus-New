import { describe, expect, it, vi } from 'vitest';
import { ackNativeNavigate, navigateToPath, onNativeNavigate } from './nsgoNavigate';

describe('platform/nsgoNavigate', () => {
  it('pushes in-app paths through the router after it is ready and acknowledges them', async () => {
    const posted: string[] = [];
    vi.stubGlobal('window', { nsgo: { postMessage: (s: string) => posted.push(s) } });
    const currentRoute = { value: { path: '/chat' } };
    const push = vi.fn(async (target: string) => {
      currentRoute.value = { path: target };
      return undefined;
    });
    const isReady = vi.fn(async () => true);
    const router = {
      isReady,
      push,
      currentRoute,
    } as unknown as Parameters<typeof navigateToPath>[0];
    await expect(navigateToPath(router, '/reminders')).resolves.toBe(true);
    expect(isReady).toHaveBeenCalled();
    expect(push).toHaveBeenCalledWith('/reminders');
    expect(posted.map((m) => JSON.parse(m))).toEqual([
      { op: 'amadeus.navigate.ack', args: { path: '/reminders' } },
    ]);
    // Rejects non-in-app paths (and does not acknowledge them).
    await expect(navigateToPath(router, 'https://evil.example')).resolves.toBe(false);
    await expect(navigateToPath(router, '//evil.example/x')).resolves.toBe(false);
    expect(push).toHaveBeenCalledTimes(1);
    expect(posted).toHaveLength(1);
    vi.unstubAllGlobals();
  });

  it('does not acknowledge a navigation that failed', async () => {
    const posted: string[] = [];
    vi.stubGlobal('window', { nsgo: { postMessage: (s: string) => posted.push(s) } });
    // push rejects: navigation failed.
    const router = {
      isReady: vi.fn(async () => true),
      push: vi.fn(async () => {
        throw new Error('guard rejected');
      }),
      currentRoute: { value: { path: '/chat' } },
    } as unknown as Parameters<typeof navigateToPath>[0];
    await expect(navigateToPath(router, '/reminders')).resolves.toBe(false);
    expect(posted).toHaveLength(0);
    // push resolves with a NavigationFailure (aborted/redirected): the route is
    // not the target, so no ack.
    const redirected = {
      isReady: vi.fn(async () => true),
      push: vi.fn(async () => ({ type: 4 })),
      currentRoute: { value: { path: '/chat' } },
    } as unknown as Parameters<typeof navigateToPath>[0];
    await expect(navigateToPath(redirected, '/reminders')).resolves.toBe(false);
    expect(posted).toHaveLength(0);
    // Already on the target path counts as applied.
    const atTarget = {
      isReady: vi.fn(async () => true),
      push: vi.fn(async () => undefined),
      currentRoute: { value: { path: '/reminders' } },
    } as unknown as Parameters<typeof navigateToPath>[0];
    await expect(navigateToPath(atTarget, '/reminders')).resolves.toBe(true);
    expect(atTarget.push).not.toHaveBeenCalled();
    expect(posted).toHaveLength(1);
    ackNativeNavigate('/x');
    vi.unstubAllGlobals();
  });

  it('delivers amadeus:navigate events and replays a pending path', async () => {
    const listeners = new Map<string, Set<(e: unknown) => void>>();
    const win = {
      __AMADEUS_PENDING_NAV__: '/reminders',
      addEventListener(type: string, fn: (e: unknown) => void) {
        if (!listeners.has(type)) listeners.set(type, new Set());
        listeners.get(type)!.add(fn);
      },
      removeEventListener(type: string, fn: (e: unknown) => void) {
        listeners.get(type)?.delete(fn);
      },
    };
    vi.stubGlobal('window', win);
    const seen: string[] = [];
    const off = onNativeNavigate((p) => seen.push(p));
    await new Promise((r) => setTimeout(r, 10));
    expect(seen).toEqual(['/reminders']);
    for (const fn of listeners.get('amadeus:navigate') ?? []) {
      fn({ detail: { path: '/system' } });
    }
    expect(seen).toEqual(['/reminders', '/system']);
    off();
    vi.unstubAllGlobals();
  });

  it('routes native "/" notification clicks to Stage (/chat) and acknowledges "/"', async () => {
    const posted: string[] = [];
    vi.stubGlobal('window', { nsgo: { postMessage: (s: string) => posted.push(s) } });
    const currentRoute = { value: { path: '/reminders' } };
    const push = vi.fn(async (target: string) => {
      currentRoute.value = { path: target };
      return undefined;
    });
    const router = {
      isReady: vi.fn(async () => true),
      push,
      currentRoute,
    } as unknown as Parameters<typeof navigateToPath>[0];

    await expect(navigateToPath(router, '/')).resolves.toBe(true);
    expect(push).toHaveBeenCalledWith('/chat');
    expect(posted.map((m) => JSON.parse(m))).toEqual([
      { op: 'amadeus.navigate.ack', args: { path: '/' } },
    ]);
    vi.unstubAllGlobals();
  });
});

it('只在到达接听目标（包含 query）后确认并清除专窗导航', async () => {
  const path = '/voice?from=call';
  const postMessage = vi.fn();
  const host = { nsgo: { postMessage }, __AMADEUS_PENDING_NAV__: path };
  vi.stubGlobal('window', host);
  try {
    const currentRoute = { value: { path: '/voice', fullPath: '/voice' } };
    const push = vi.fn().mockResolvedValue(undefined);
    const router = { currentRoute, push, isReady: async () => {} } as unknown as Parameters<typeof navigateToPath>[0];
    expect(await navigateToPath(router, path)).toBe(false);
    expect(host.__AMADEUS_PENDING_NAV__).toBe(path);
    expect(postMessage).not.toHaveBeenCalled();
    currentRoute.value.fullPath = path;
    expect(await navigateToPath(router, path)).toBe(true);
    expect(host.__AMADEUS_PENDING_NAV__).toBeUndefined();
    expect(postMessage).toHaveBeenCalledOnce();
  } finally {
    vi.unstubAllGlobals();
  }
});
