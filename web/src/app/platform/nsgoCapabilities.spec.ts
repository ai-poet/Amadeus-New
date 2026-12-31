import { afterEach, describe, expect, it, vi } from 'vitest';
import { AudioBackground, syncStandbyService } from './audioBackground';
import { MicrophoneSession } from './microphone';
import { pickNsgoFile, pickNsgoImage, takeNsgoPhoto } from './filePicker';
import { consumePendingCall, onIncomingCall } from './fullScreenCall';
import { appProfile, isAndroid, isDesktopHost, isIOS, isMobileHost, isNativePlatform, resetNativeCache } from './native';
import { NativeAlarm } from './nativeAlarm';

function installMockNsgo(opts: {
  platform: string;
  androidHost?: boolean;
  handler: (op: string, args?: Record<string, unknown>) => unknown;
}) {
  const listeners = new Map<string, Set<(e: { data?: unknown }) => void>>();
  const win = {
    addEventListener(type: string, fn: (e: { data?: unknown }) => void) {
      if (!listeners.has(type)) listeners.set(type, new Set());
      listeners.get(type)!.add(fn);
    },
    removeEventListener(type: string, fn: (e: { data?: unknown }) => void) {
      listeners.get(type)?.delete(fn);
    },
    dispatch(type: string, ev: { data?: unknown }) {
      for (const fn of listeners.get(type) ?? []) fn(ev);
    },
    __AMADEUS_NATIVE__: {
      version: 1,
      host: 'nsgo',
      platform: opts.platform,
      token: 'tok-test',
      info: { platform: opts.platform, os: opts.platform, version: '2.0.0-alpha-5', build: '204' },
      capabilities: {
        notify: true,
        clipboard: true,
        camera: true,
        filePicker: 'bridge',
        location: true,
        haptics: opts.platform === 'ios' || opts.platform === 'android',
        androidHost: Boolean(opts.androidHost),
      },
      call: async <T,>(op: string, args?: Record<string, unknown>) => opts.handler(op, args) as T,
    },
  };
  vi.stubGlobal('window', win);
  return win;
}

describe('NSGo hybrid capabilities adapters', () => {
  afterEach(() => {
    resetNativeCache();
    vi.unstubAllGlobals();
  });

  it('distinguishes macOS desktop vs iOS/Android mobile without faking Capacitor', async () => {
    installMockNsgo({ platform: 'macos', handler: () => ({}) });
    expect(isNativePlatform()).toBe(false);
    expect(isDesktopHost()).toBe(true);
    expect(isMobileHost()).toBe(false);
    expect(isIOS()).toBe(false);
    expect(isAndroid()).toBe(false);
    await expect(appProfile()).resolves.toEqual({ version: '2.0.0-alpha-5', build: '204' });

    resetNativeCache();
    installMockNsgo({ platform: 'ios', handler: () => ({}) });
    expect(isNativePlatform()).toBe(false);
    expect(isIOS()).toBe(true);
    expect(isMobileHost()).toBe(true);
    expect(isDesktopHost()).toBe(false);
  });

  it('picks images, files, and camera photos via NSGo bridge and fetches with X-Amadeus-Token', async () => {
    installMockNsgo({
      platform: 'macos',
      handler: (op) => {
        if (op === 'file.pickImages') {
          return { files: [{ id: '1', name: 'cat.png', mime: 'image/png', size: 3, url: '/api/system/picked/1' }] };
        }
        if (op === 'file.pickFiles') {
          return { files: [{ id: '2', name: 'bgm.mp3', mime: 'audio/mpeg', size: 3, url: '/api/system/picked/2' }] };
        }
        if (op === 'camera.takePhoto') {
          return { file: { id: '3', name: 'shot.jpg', mime: 'image/jpeg', size: 3, url: '/api/system/picked/3' } };
        }
        return {};
      },
    });
    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init?: RequestInit) => {
        const headers = (init?.headers ?? {}) as Record<string, string>;
        expect(headers['X-Amadeus-Token']).toBe('tok-test');
        return {
          ok: true,
          status: 200,
          blob: async () => new Blob(['abc'], { type: url.endsWith('/2') ? 'audio/mpeg' : 'image/png' }),
        };
      }),
    );

    const img = await pickNsgoImage();
    expect(img?.name).toBe('cat.png');
    expect(img?.type).toBe('image/png');

    const aud = await pickNsgoFile({ types: ['audio/*'] });
    expect(aud?.name).toBe('bgm.mp3');
    expect(aud?.type).toBe('audio/mpeg');

    const shot = await takeNsgoPhoto();
    expect(shot?.name).toBe('shot.jpg');
    expect(shot?.type).toBe('image/jpeg');
  });

  it('关闭常驻通知只停空闲服务，不打断已开麦或正在启动的采集', async () => {
    let capturing = true;
    const handler = vi.fn((_op: string) => ({ running: true, capturing }));
    installMockNsgo({ platform: 'android', androidHost: true, handler });
    await syncStandbyService(false);
    capturing = false;
    const session = new MicrophoneSession();
    await session.start(async () => {});
    try {
      await syncStandbyService(false);
    } finally {
      await session.close();
    }
    await syncStandbyService(false);
    expect(handler.mock.calls.map(args => args[0])).toEqual([
      'audioBg.getStatus', 'audioBg.getStatus', 'audioBg.getStatus', 'audioBg.stopBackground',
    ]);
  });

  it('bridges android-host alarms, incoming calls, and AudioBackground PCM frames', async () => {
    const calls: string[] = [];
    const win = installMockNsgo({
      platform: 'android',
      androidHost: true,
      handler: (op) => {
        calls.push(op);
        if (op === 'alarm.capabilities') return { exactAlarm: true, fullScreenIntent: true };
        if (op === 'call.consumePending') return { pending: true, message: '起床', source: 'alarm', alarmId: 'a1' };
        if (op === 'audioBg.getOemProfile') return { vendor: 'xiaomi', hasAutostartPage: true, hasPopupPage: true };
        return { ok: true };
      },
    });

    await expect(NativeAlarm.getCapabilities()).resolves.toEqual({ exactAlarm: true, fullScreenIntent: true });
    await expect(consumePendingCall()).resolves.toEqual({ message: '起床', source: 'alarm', alarmId: 'a1' });
    await expect(AudioBackground.getOemProfile()).resolves.toEqual({
      vendor: 'xiaomi',
      hasAutostartPage: true,
      hasPopupPage: true,
    });

    const receivedCalls: unknown[] = [];
    const offCall = onIncomingCall((c) => receivedCalls.push(c));
    win.dispatch('message', {
      data: JSON.stringify({ event: 'amadeusIncomingCall', data: { message: '喂', source: 'alarm', alarmId: 'a2' } }),
    });
    offCall();
    expect(receivedCalls).toEqual([{ message: '喂', source: 'alarm', alarmId: 'a2' }]);

    const pcmFrames: unknown[] = [];
    const sub = await AudioBackground.addListener('pcmFrame', (f) => pcmFrames.push(f));
    win.dispatch('message', {
      data: JSON.stringify({ event: 'audioBg.pcmFrame', data: { data: 'AAAA', samples: 960 } }),
    });
    await sub.remove();
    expect(pcmFrames).toEqual([{ data: 'AAAA', samples: 960 }]);
    expect(calls).toEqual(['alarm.capabilities', 'call.consumePending', 'audioBg.getOemProfile']);
  });
});
