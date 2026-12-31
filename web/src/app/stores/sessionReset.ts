/**
 * Lightweight reset-hook registry breaking the auth <-> device store import cycle.
 * stores/device.ts registers its Pinia $reset callback at module load time so
 * stores/auth.ts can reset device state on login/register/logout without importing it.
 */

type ResetCallback = () => void;

const resetCallbacks = new Set<ResetCallback>();

export function registerSessionReset(fn: ResetCallback): void {
  resetCallbacks.add(fn);
}

export function runSessionResets(): void {
  for (const fn of resetCallbacks) {
    fn();
  }
}
