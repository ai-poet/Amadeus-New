import { describe, expect, it, vi } from 'vitest';
import { askWhatAreYouDoingOnce, mapScreenToAttentionHint } from './deskCompanion';

describe('C1 桌边陪工 deskCompanion（单次读取、不轮询、三路径覆盖）', () => {
  it('未授权/未开启路径：非 NSGo、未开开关（缺 screen）或系统拒绝时明确说明，不假装读到', async () => {
    const nonNsgo = await askWhatAreYouDoingOnce({ isNsgo: () => false });
    expect(nonNsgo.status).toBe('unauthorized');
    expect(nonNsgo.reply).toContain('没有读取权限');
    expect(nonNsgo.attentionHint).toEqual({ userBusyHint: false, idleMinutes: 0 });

    const readDisabled = vi.fn().mockResolvedValue({
      platform: 'linux',
      battery: 80,
      charging: false,
      connected: true,
      network: 'wifi',
      foreground: true,
    });
    const disabled = await askWhatAreYouDoingOnce({
      isNsgo: () => true,
      readDeviceStatus: readDisabled,
    });
    expect(readDisabled).toHaveBeenCalledTimes(1);
    expect(disabled.status).toBe('unauthorized');
    expect(disabled.reply).toContain('看屏轻量版');
    expect(disabled.attentionHint).toEqual({ userBusyHint: false, idleMinutes: 0 });

    const denied = await askWhatAreYouDoingOnce({
      isNsgo: () => true,
      readDeviceStatus: async () => ({
        platform: 'linux',
        battery: 80,
        charging: false,
        connected: true,
        network: 'wifi',
        foreground: true,
        screen: { available: false, reason: 'frontmost app not readable on Wayland' },
      }),
    });
    expect(denied.status).toBe('unauthorized');
    expect(denied.reply).toContain('没读到');
    expect(denied.attentionHint).toEqual({ userBusyHint: false, idleMinutes: 0 });
  });

  it('读取失败路径：桥接抛错或返回空时明确告知失败，不假装读到', async () => {
    const failed = await askWhatAreYouDoingOnce({
      isNsgo: () => true,
      readDeviceStatus: async () => {
        throw new Error('bridge timeout');
      },
    });
    expect(failed.status).toBe('failed');
    expect(failed.reply).toContain('失败');
    expect(failed.attentionHint).toEqual({ userBusyHint: false, idleMinutes: 0 });

    const empty = await askWhatAreYouDoingOnce({
      isNsgo: () => true,
      readDeviceStatus: async () => null,
    });
    expect(empty.status).toBe('failed');
    expect(empty.reply).toContain('没能看到');
  });

  it('成功路径：单次读取并正确映射 A1 的 UserBusyHint / IdleMinutes，绝不启动定时器或轮询', async () => {
    const setIntervalSpy = vi.spyOn(globalThis, 'setInterval');
    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout');

    try {
      const readBusy = vi.fn().mockResolvedValue({
        platform: 'linux',
        battery: 90,
        charging: true,
        connected: true,
        network: 'wifi',
        foreground: true,
        screen: {
          available: true,
          appName: 'VS Code',
          fullScreen: true,
          idleSeconds: 12,
        },
      });
      const busyRes = await askWhatAreYouDoingOnce({
        isNsgo: () => true,
        readDeviceStatus: readBusy,
      });
      expect(readBusy).toHaveBeenCalledTimes(1);
      expect(busyRes.status).toBe('ok');
      expect(busyRes.reply).toContain('VS Code');
      expect(busyRes.attentionHint).toEqual({ userBusyHint: true, idleMinutes: 0 });

      const idleRes = await askWhatAreYouDoingOnce({
        isNsgo: () => true,
        readDeviceStatus: async () => ({
          platform: 'macos',
          battery: 90,
          charging: true,
          connected: true,
          network: 'wifi',
          foreground: true,
          screen: {
            available: true,
            appName: 'Firefox',
            fullScreen: false,
            idleSeconds: 420,
          },
        }),
      });
      expect(idleRes.status).toBe('ok');
      expect(idleRes.reply).toContain('Firefox');
      expect(idleRes.reply).toContain('7 分钟');
      expect(idleRes.attentionHint).toEqual({ userBusyHint: false, idleMinutes: 7 });

      // 验证不新增任何定时器或轮询
      expect(setIntervalSpy).not.toHaveBeenCalled();
      expect(setTimeoutSpy).not.toHaveBeenCalled();
    } finally {
      setIntervalSpy.mockRestore();
      setTimeoutSpy.mockRestore();
    }
  });

  it('mapScreenToAttentionHint 边界值处理准确', () => {
    expect(mapScreenToAttentionHint(null)).toEqual({ userBusyHint: false, idleMinutes: 0 });
    expect(mapScreenToAttentionHint({ available: true, fullScreen: false, idleSeconds: 29 })).toEqual({
      userBusyHint: true,
      idleMinutes: 0,
    });
    expect(mapScreenToAttentionHint({ available: true, fullScreen: false, idleSeconds: 180 })).toEqual({
      userBusyHint: false,
      idleMinutes: 3,
    });
  });
});
