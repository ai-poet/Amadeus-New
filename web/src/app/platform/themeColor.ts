import { isNsgoHost, isNsgoMobile, nsgoCall } from './nsgo';

/**
 * 状态栏与系统栏配色。
 *
 * Amadeus 是纯黑底 + 金色点缀的深色界面，状态栏文字保持浅色。
 */

export type BarMode = 'dark-surface' | 'light-surface';

let current: BarMode = 'dark-surface';

export async function setBarMode(mode: BarMode): Promise<void> {
  current = mode;
  if (typeof document !== 'undefined') {
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.setAttribute('content', mode === 'dark-surface' ? '#000000' : '#FFFFFF');
  }

  if (isNsgoHost() && isNsgoMobile()) {
    await nsgoCall('statusBar.set', { mode }).catch(() => {});
  }
}

export function currentBarMode(): BarMode {
  return current;
}

export async function setImmersive(on: boolean): Promise<void> {
  if (isNsgoHost() && isNsgoMobile()) {
    await nsgoCall('statusBar.set', { immersive: on }).catch(() => {});
  }
}

/** 应用启动时调一次，把状态栏定到 Amadeus 的默认样式 */
export async function initBarStyle(): Promise<void> {
  await setBarMode('dark-surface');
}
