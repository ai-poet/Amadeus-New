import { afterEach, describe, expect, it } from 'vitest';
import { isDesktopHost, isMobileHost } from '@/app/platform/native';

describe('desktop host status bar hiding & workbench detection', () => {
  const g = globalThis as Record<string, unknown>;

  afterEach(() => {
    delete g.__AMADEUS_NATIVE__;
  });

  it('hides fake phone status bar on macOS / Windows / Linux desktop hosts', () => {
    for (const platform of ['macos', 'windows', 'linux']) {
      g.__AMADEUS_NATIVE__ = { host: 'nsgo', version: 1, platform };
      expect(isDesktopHost()).toBe(true);
      expect(isMobileHost()).toBe(false);
      expect(isMobileHost() || isDesktopHost()).toBe(true);
    }
  });

  it('hides fake phone status bar on iOS / Android mobile hosts', () => {
    for (const platform of ['ios', 'android']) {
      g.__AMADEUS_NATIVE__ = { host: 'nsgo', version: 1, platform };
      expect(isMobileHost()).toBe(true);
      expect(isDesktopHost()).toBe(false);
    }
  });

  it('keeps web browser preview status bar available when outside NSGo', () => {
    delete g.__AMADEUS_NATIVE__;
    expect(isMobileHost()).toBe(false);
    expect(isDesktopHost()).toBe(false);
  });
});
