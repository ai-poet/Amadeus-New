import { afterEach, describe, expect, it, vi } from 'vitest';
import { ToolRegistry } from '../ToolRegistry';
import { createPhoneTools } from './phone';

const noopCtx = { getVolume: () => 0.5, setVolume: () => {} };

function deviceStatusTool() {
  const tool = createPhoneTools(noopCtx).find((t) => t.name === 'self.get_device_status');
  if (!tool) throw new Error('self.get_device_status is not registered');
  return tool;
}

describe('self.get_device_status 的 2-2 screen 字段', () => {
  afterEach(() => {
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
  });

  it('开关关闭（Go 侧不带 screen）时，模型拿到的 JSON 不含 screen', async () => {
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'macos',
      call: async () => ({
        platform: 'macos',
        battery: 80,
        charging: false,
        connected: true,
        network: 'wifi',
        foreground: true,
      }),
    };
    const out = JSON.parse(await deviceStatusTool().handler({})) as Record<string, unknown>;
    expect(out.platform).toBe('macos');
    expect(out.foreground).toBe(true);
    expect('screen' in out).toBe(false);
  });

  it('开启（Go 侧带 screen）时，返回前台应用名 + 是否全屏 + 空闲秒数', async () => {
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'macos',
      call: async () => ({
        platform: 'macos',
        battery: 80,
        charging: false,
        connected: true,
        network: 'wifi',
        foreground: true,
        screen: {
          available: true,
          appName: 'Visual Studio Code',
          appId: 'com.microsoft.VSCode',
          fullScreen: false,
          idleSeconds: 42,
          readAt: '2026-12-28T10:00:00Z',
        },
      }),
    };
    const out = JSON.parse(await deviceStatusTool().handler({})) as {
      screen?: { available: boolean; appName: string | null; fullScreen: boolean; idleSeconds: number | null };
    };
    expect(out.screen).toEqual({
      available: true,
      appName: 'Visual Studio Code',
      fullScreen: false,
      idleSeconds: 42,
      readAt: '2026-12-28T10:00:00Z',
    });
  });

  it('平台不可读（available:false）时，把 reason 透给模型而不报错', async () => {
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      call: async () => ({
        platform: 'linux',
        battery: null,
        charging: null,
        connected: true,
        network: 'wifi',
        foreground: true,
        screen: { available: false, reason: 'frontmost app not readable on this platform/session' },
      }),
    };
    const out = JSON.parse(await deviceStatusTool().handler({})) as {
      screen?: { available: boolean; reason?: string };
    };
    expect(out.screen).toEqual({
      available: false,
      reason: 'frontmost app not readable on this platform/session',
    });
  });

  it('device.status 调用失败时不抛错、不带 screen（静默降级）', async () => {
    (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__ = {
      version: 1,
      host: 'nsgo',
      platform: 'linux',
      call: async () => {
        throw new Error('deviceStatus timed out');
      },
    };
    const spy = vi.spyOn(console, 'warn').mockImplementation(() => {});
    const out = JSON.parse(await deviceStatusTool().handler({})) as Record<string, unknown>;
    expect(out.platform).toBe('web');
    expect('screen' in out).toBe(false);
    spy.mockRestore();
  });
});

function setup() {
  const call = vi.fn().mockResolvedValue({ opened: true });
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', call });
  const registry = new ToolRegistry();
  registry.registerAll(createPhoneTools({ getVolume: () => 0, setVolume: () => {} }));
  return { call, registry };
}

afterEach(() => vi.unstubAllGlobals());

it('打开地图只允许固定目标，拒绝和任意地址不触发宿主', async () => {
  const { call, registry } = setup();
  expect((await registry.call('self.app.open', { target:'maps' })).isError).toBe(true);
  registry.setConfirmResolver(async () => true);
  for (const args of [{ target:'settings' }, { target:'maps', url:'https://example.test/' }]) {
    expect((await registry.call('self.app.open', args)).isError).toBe(true);
  }
  expect(call).not.toHaveBeenCalled();
  expect((await registry.call('self.app.open', { target:'maps' })).isError).toBe(false);
  expect(call).toHaveBeenCalledWith('openUrl', { url:'https://www.google.com/maps/' });
});

it('读取剪贴板逐次同意，明显敏感信息不能返回给模型', async () => {
  const { call, registry } = setup();
  const approve = vi.fn(async () => true);
  registry.setConfirmResolver(approve);
  for (const text of ['本次验证码为 234567', 'password: secret', '123456']) {
    call.mockResolvedValueOnce({ text });
    const result = await registry.call('self.phone.read_clipboard', {});
    expect(result.isError).toBe(true);
    expect(JSON.stringify(result)).not.toContain(text);
  }
  expect(approve).toHaveBeenCalledTimes(3);
});

it('宿主收到本次确认的业务号，设备调用不能复用上一次的授权',async()=>{
  const {call,registry}=setup();
  let n=0;
  registry.setBroker(()=>true,async()=>String(++n));
  await registry.call('self.app.open',{target:'maps'});
  await registry.call('self.phone.dial',{number:'1234'});
  await registry.call('self.phone.write_clipboard',{text:'note'});
  await registry.call('self.phone.read_clipboard',{});
  expect(call.mock.calls).toEqual([
    ['openUrl',{url:'https://www.google.com/maps/',requestId:'1'}],
    ['openUrl',{url:'tel:1234',requestId:'2'}],
    ['clipboard.write',{text:'note',requestId:'3'}],
    ['clipboard.read',{requestId:'4'}],
  ]);
});
