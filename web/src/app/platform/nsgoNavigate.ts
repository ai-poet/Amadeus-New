import type { Router } from 'vue-router';

/**
 * Native navigation bridge for the NSGo shell.
 *
 * The shell injects a script (Ref.InjectJavaScript on the engine goroutine,
 * re-sent on every page load until acknowledged) dispatching `amadeus:navigate`
 * with `detail: { path }` when the user clicks a reminder notification or the
 * tray "提醒" item. The router uses createWebHashHistory(), so the injected
 * script also updates `location.hash`. This module routes through vue-router
 * itself so navigation works even when the request arrives before the app
 * mounted, and acknowledges the applied path back to the host through the
 * bridge (op `amadeus.navigate.ack`).
 */

interface NavigateEventDetail {
  path?: string;
}

type NavigateWindow = Window & { __AMADEUS_PENDING_NAV__?: string };

function win(): NavigateWindow | null {
  return typeof window !== 'undefined' ? (window as NavigateWindow) : null;
}

export function isPendingNativeNavigation(path: string): boolean {
  return win()?.__AMADEUS_PENDING_NAV__ === path;
}

function normalizePath(path: unknown): string | null {
  if (typeof path !== 'string') return null;
  const trimmed = path.trim();
  if (!trimmed || !trimmed.startsWith('/')) return null;
  // Only in-app paths; never absolute URLs or protocol-relative paths.
  if (trimmed.startsWith('//')) return null;
  return trimmed;
}

/**
 * Tells the host shell that a navigation request was applied (or is no longer
 * needed) so the host can clear its pending path. Best effort: the shell may
 * not be there (web/dev builds).
 */
export function ackNativeNavigate(path: string): void {
  const w = win();
  const bridge = (w as (NavigateWindow & { nsgo?: { postMessage?: (s: string) => void } }) | null)?.nsgo;
  if (!bridge || typeof bridge.postMessage !== 'function') return;
  try {
    bridge.postMessage(JSON.stringify({ op: 'amadeus.navigate.ack', args: { path } }));
  } catch {
    // ignore: the ack is advisory
  }
}

/**
 * Navigates to path through vue-router after the router is ready and reports
 * whether the app actually ended up on that route.
 *
 * `router.push` does not reject on every failure: a guard redirect resolves
 * (with a failure object) and leaves the route elsewhere, and an aborted
 * navigation resolves with a failure object too. So success is decided by the
 * final `currentRoute.path`, not by the promise resolving. Only a reached
 * target is acknowledged to the host (clearing its pending path); anything
 * else returns false so the host keeps the pending navigation.
 */
export async function navigateToPath(router: Router, path: string): Promise<boolean> {
  const target = normalizePath(path);
  if (!target) return false;
  // "/" targets the Stage ("/chat") directly so reminder notification clicks
  // always land on the Stage regardless of lastPage history memory.
  const pushTarget = target === '/' ? '/chat' : target;
  const matchesCurrent = () => {
    const route = router.currentRoute.value;
    if (/[?#]/.test(pushTarget)) return route.fullPath === pushTarget;
    const cur = route.path;
    return cur === pushTarget || (target === '/' && (cur === '/' || cur === '/chat'));
  };
  try {
    await router.isReady();
    if (!matchesCurrent()) {
      const failure = await router.push(pushTarget);
      // `push` resolves with a NavigationFailure object for an aborted or
      // redirected navigation instead of rejecting; the route check below is
      // authoritative either way.
      if (failure && !matchesCurrent()) return false;
    }
    if (!matchesCurrent()) return false;
    ackNativeNavigate(target);
    const w = win();
    if (w && w.__AMADEUS_PENDING_NAV__ === target) delete w.__AMADEUS_PENDING_NAV__;
    return true;
  } catch {
    return false;
  }
}

/**
 * Subscribes to `amadeus:navigate` events. If a pending path was stashed by the
 * shell before this listener existed, it is delivered on the next macrotask
 * (only when the pending value is still set, i.e. the event was not already
 * handled). Returns an unsubscribe function.
 */
export function onNativeNavigate(handler: (path: string) => void): () => void {
  const w = win();
  if (!w || typeof w.addEventListener !== 'function') {
    return () => {};
  }
  const onEvent = (e: Event) => {
    const detail = (e as CustomEvent<NavigateEventDetail>).detail;
    const path = normalizePath(detail?.path);
    if (path) handler(path);
  };
  w.addEventListener('amadeus:navigate', onEvent as EventListener);
  const pending = normalizePath(w.__AMADEUS_PENDING_NAV__);
  if (pending) {
    // Macrotask (not a microtask): router.push from a navigation listener needs
    // the current call stack to unwind first (vue-router guards).
    const timer = setTimeout(() => {
      const still = normalizePath(win()?.__AMADEUS_PENDING_NAV__);
      if (still) handler(still);
    }, 0);
    return () => {
      clearTimeout(timer);
      w.removeEventListener('amadeus:navigate', onEvent as EventListener);
    };
  }
  return () => {
    w.removeEventListener('amadeus:navigate', onEvent as EventListener);
  };
}
