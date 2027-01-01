import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  checkNativeUpdater,
  downloadAndInstall,
  formatUpdateBytes,
  getNativeUpdateStatus,
  validCandidate,
  setNativeAutoUpdate,
  setNativeUpdateChannel,
  type NativeUpdateCheckResult,
  type NativeUpdateStatus,
} from './appUpdate';
import {
  checkForAppUpdate,
  markNativeVersionNotified,
  nativeUpdateNotificationKey,
  nativeVersionFromNsgoCheck,
  runStartupUpdateCheck,
  wasNativeVersionNotified,
} from './ota';

const mockHttpGet = vi.hoisted(() => vi.fn());
vi.mock('./http', () => ({
  http: {
    get: mockHttpGet,
  },
}));

type MsgListener = (ev: { data: unknown }) => void;

function createStorageMock() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => (map.has(k) ? map.get(k)! : null),
    setItem: (k: string, v: string) => {
      map.set(k, String(v));
    },
    removeItem: (k: string) => {
      map.delete(k);
    },
    clear: () => {
      map.clear();
    },
  };
}

function stubNsgoRuntime(opts: {
  platform: string;
  call: (op: string, args?: Record<string, unknown>) => Promise<unknown>;
}) {
  const listeners = new Set<MsgListener>();
  const storage = createStorageMock();
  vi.stubGlobal('localStorage', storage);
  vi.stubGlobal('window', {
    __AMADEUS_NATIVE__: {
      version: 1,
      host: 'nsgo',
      platform: opts.platform,
      token: 'tok-upd-test',
      info: { platform: opts.platform, version: '2.0.0-alpha-5', build: '204' },
      capabilities: { nativeUpdater: true, androidHost: opts.platform === 'android' },
      call: opts.call,
    },
    addEventListener: (type: string, fn: MsgListener) => {
      if (type === 'message') listeners.add(fn);
    },
    removeEventListener: (type: string, fn: MsgListener) => {
      if (type === 'message') listeners.delete(fn);
    },
    dispatchBridgeEvent: (event: string, data: unknown) => {
      for (const fn of listeners) {
        fn({ data: { source: 'bridge', event, data } });
      }
    },
  });
  return {
    storage,
    emit: (event: string, data: unknown) => {
      for (const fn of listeners) {
        fn({ data: { source: 'bridge', event, data } });
      }
    },
  };
}

function makeStatus(patch: Partial<NativeUpdateStatus> = {}): NativeUpdateStatus {
  return {
    supported: true,
    managed: 'self',
    channels: true,
    channel: '',
    automaticChecks: true,
    automaticDownloads: false,
    phase: 'idle',
    loaded: 0,
    total: 0,
    percent: 0,
    currentVersion: '2.0.0-alpha-5',
    currentBuild: '204',
    ...patch,
  };
}

describe('NSGo 原生自动更新链路（appUpdate + ota）', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    mockHttpGet.mockReset();
  });

  it('格式化字节数，拒绝从 URL 或 MD5 派生候选', () => {
    expect(formatUpdateBytes(0)).toBe('');
    expect(formatUpdateBytes(-1)).toBe('');
    expect(formatUpdateBytes(512)).toBe('512 B');
    expect(formatUpdateBytes(15 * 1024)).toBe('15 KB');
    expect(formatUpdateBytes(42.5 * 1024 * 1024)).toBe('42.5 MB');
    expect(validCandidate('https://cdn.example.com/a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4.apk?v=1')).toBe(false);
    expect(validCandidate('https://cdn.example.com/amadeus-2.1.0-android-arm64.apk')).toBe(false);
    expect(validCandidate('a'.repeat(32))).toBe(false);
  });

  it('桌面端 NSGo 原生检查、下载进度与退出时/立即安装流程完整', async () => {
    const calls: Array<{ op: string; args?: Record<string, unknown> }> = [];
    const checkResult: NativeUpdateCheckResult = {
      found: true, candidateId: 'a'.repeat(64),
      app: 'Amadeus',
      current: '2.0.0-alpha-5',
      version: '2.1.0',
      build: '210',
      page: 'https://github.com/ai-poet/Amadeus-New/releases/tag/v2.1.0',
      notes: '- 支持全端原生自动更新\n- 跨端条件渲染统一',
      size: 52 * 1024 * 1024,
      canInstall: true,
      managed: 'self',
      status: makeStatus({
        available: { version: '2.1.0', build: '210', notes: '- 支持全端原生自动更新' },
      }),
    };

    const rt = stubNsgoRuntime({
      platform: 'macos',
      call: async (op, args) => {
        calls.push({ op, args });
        if (op === 'appUpdate.status') return makeStatus();
        if (op === 'appUpdate.check') return checkResult;
        if (op === 'appUpdate.install') {
          rt.emit('appUpdate.progress', { percent: 50, bytes: 26 * 1024 * 1024, total: 52 * 1024 * 1024 });
          return {
            ok: true,
            mode: args?.onQuit ? 'onQuit' : 'install',
            message: args?.onQuit ? '退出时安装' : '正在重启',
            status: makeStatus({ phase: args?.onQuit ? 'ready' : 'idle' }),
          };
        }
        if (op === 'appUpdate.setAuto') {
          return makeStatus({
            automaticChecks: Boolean(args?.automaticChecks ?? true),
            automaticDownloads: Boolean(args?.automaticDownloads ?? false),
          });
        }
        if (op === 'appUpdate.setChannel') {
          return makeStatus({ channel: String(args?.channel ?? '') });
        }
        throw new Error(`unexpected op: ${op}`);
      },
    });

    const outcome = await checkForAppUpdate({ background: false });
    expect(outcome.kind).toBe('available');
    expect(outcome.update?.source).toBe('nsgo');
    expect(outcome.update?.versionName).toBe('2.1.0');
    expect(outcome.update?.versionCode).toBe(210);
    expect(outcome.update?.fileSize).toBe('52.0 MB');
    expect(outcome.update?.canInstall).toBe(true);

    const stages: string[] = [];
    const percents: number[] = [];
    const done = await downloadAndInstall(outcome.update!, (stage, p) => {
      stages.push(stage);
      if (p) percents.push(p.percent);
    });
    expect(done).toBe(true);
    expect(calls.find(c => c.op === 'appUpdate.install')?.args).toEqual({candidateId: 'a'.repeat(64), onQuit: false});
    expect(stages).toContain('downloading');
    expect(stages).toContain('installing');
    expect(percents).toContain(50);

    // 退出时安装选项
    const stagesOnQuit: string[] = [];
    const doneOnQuit = await downloadAndInstall(
      outcome.update!,
      (stage) => stagesOnQuit.push(stage),
      { onQuit: true },
    );
    expect(doneOnQuit).toBe(true);
    expect(stagesOnQuit).toContain('onQuit');

    // 自动检查与通道偏好桥接
    const autoSt = await setNativeAutoUpdate({ automaticChecks: false, automaticDownloads: true });
    expect(autoSt?.automaticChecks).toBe(false);
    expect(autoSt?.automaticDownloads).toBe(true);

    const chSt = await setNativeUpdateChannel('beta');
    expect(chSt?.channel).toBe('beta');
    expect(calls.some((c) => c.op === 'appUpdate.check')).toBe(true);
  });

  it('Android 缺失安装权限时引导系统设置并返回 false；iOS 商店渠道返回 store-managed', async () => {
    stubNsgoRuntime({
      platform: 'android',
      call: async (op) => {
        if (op === 'appUpdate.install') {
          return {
            ok: false,
            mode: 'permission',
            needsPermission: true,
            message: '需要安装权限',
            status: makeStatus(),
          };
        }
        throw new Error(`unexpected op: ${op}`);
      },
    });
    const ver = nativeVersionFromNsgoCheck({
      found: true, candidateId: 'a'.repeat(64),
      version: '2.1.0',
      build: '210',
      size: 40 * 1024 * 1024,
      canInstall: true,
      managed: 'self',
      status: makeStatus(),
    });
    const stages: string[] = [];
    const ok = await downloadAndInstall(ver, (s) => stages.push(s));
    expect(ok).toBe(false);
    expect(stages).toContain('permission');

    // iOS App Store 托管更新
    stubNsgoRuntime({
      platform: 'ios',
      call: async (op) => {
        if (op === 'appUpdate.check') {
          return {
            found: false,
            managed: 'store',
            store: 'App Store',
            page: 'https://apps.apple.com/app/id000000',
            canInstall: false,
            status: makeStatus({ managed: 'store', store: 'App Store', automaticChecks: false }),
          };
        }
        throw new Error(`unexpected op: ${op}`);
      },
    });
    const iosOutcome = await checkForAppUpdate({ background: false });
    expect(iosOutcome.kind).toBe('store-managed');
    expect(iosOutcome.store).toBe('App Store');
    expect(iosOutcome.message).toContain('App Store');
  });

  it('后台启动检查遵守 automaticChecks=false、已下载 ready 态与去重标记', async () => {
    const checkSpy = vi.fn();
    stubNsgoRuntime({
      platform: 'linux',
      call: async (op) => {
        if (op === 'appUpdate.status') {
          return makeStatus({ automaticChecks: false });
        }
        if (op === 'appUpdate.check') {
          checkSpy();
          return { found: false, managed: 'self', canInstall: false, status: makeStatus() };
        }
        throw new Error(`unexpected op: ${op}`);
      },
    });

    const skipped = await runStartupUpdateCheck('dev-1');
    expect(skipped.nativeUpdate).toBeNull();
    expect(skipped.outcome?.kind).toBe('disabled');
    expect(checkSpy).not.toHaveBeenCalled();

    // 后台已下载完成（phase === 'ready'）时直接提示，且标记已通知后不再重复弹
    stubNsgoRuntime({
      platform: 'windows',
      call: async (op) => {
        if (op === 'appUpdate.status') {
          return makeStatus({
            phase: 'ready', candidateId: 'b'.repeat(64),
            loaded: 30 * 1024 * 1024,
            total: 30 * 1024 * 1024,
            percent: 100,
            available: { version: '2.2.0', build: '220', notes: '- 性能优化' },
          });
        }
        throw new Error(`unexpected op: ${op}`);
      },
    });

    const first = await runStartupUpdateCheck('dev-1');
    expect(first.outcome?.kind).toBe('ready');
    expect(first.nativeUpdate?.versionName).toBe('2.2.0');
    expect(first.nativeUpdate?.ready).toBe(true);

    const key = nativeUpdateNotificationKey(first.nativeUpdate!);
    expect(wasNativeVersionNotified(key)).toBe(false);
    markNativeVersionNotified(key);
    expect(wasNativeVersionNotified(key)).toBe(true);

    const second = await runStartupUpdateCheck('dev-1');
    expect(second.nativeUpdate).toBeNull();
  });

  it('旧版无验签宿主只引导可信 Release，网页版给出诚实提示', async () => {
    stubNsgoRuntime({
      platform: 'android',
      call: async () => {
        const err = new Error('unsupported op: appUpdate.check') as Error & { code?: string };
        err.code = 'unsupported';
        throw err;
      },
    });
    expect(await getNativeUpdateStatus()).toBeNull();
    expect(await checkNativeUpdater()).toBeNull();

    mockHttpGet.mockResolvedValueOnce({
      id: 'cloud-1',
      versionCode: 205,
      versionName: '2.0.5',
      downloadUrl: 'https://cdn.example.com/amadeus.apk',
      fileSize: '36 MB',
      description: '云端回退更新',
      changelog: '修复问题',
    });

    const fallback = await checkForAppUpdate({ background: false });
    expect(fallback.kind).toBe('unsupported');
    expect(fallback.update).toBeUndefined();
    expect(fallback.message).toContain('https://github.com/ai-poet/Amadeus-New/releases');
    expect(mockHttpGet).not.toHaveBeenCalled();
    await expect(downloadAndInstall({ source: 'cloud', downloadUrl: 'https://cdn.example.com/amadeus.apk' } as never,
      vi.fn())).rejects.toThrow('手动核验');

    // 纯网页版
    vi.unstubAllGlobals();
    const webOutcome = await checkForAppUpdate({ background: false });
    expect(webOutcome.kind).toBe('unsupported');
    expect(webOutcome.message).toContain('网页版');
  });

  it('旧壳即使返回 ready 和 URL 也无法触发下载，离线不回退云端', async () => {
    const calls: string[] = [];
    stubNsgoRuntime({ platform: 'android', call: async op => {
      calls.push(op);
      const status = makeStatus({ phase: 'ready', available: { version: '9.0.0' } });
      if (op === 'appUpdate.status') return status;
      return { status, found: true, canInstall: true, page: 'https://example.org/bad.apk' };
    } });
    expect((await runStartupUpdateCheck()).nativeUpdate).toBeNull();
    expect(calls).toEqual(['appUpdate.status', 'appUpdate.check']);
    stubNsgoRuntime({ platform: 'android', call: async () => { throw Error('offline'); } });
    expect((await checkForAppUpdate()).kind).toBe('error');
    expect(mockHttpGet).not.toHaveBeenCalled();
  });

  it('SettingsView 与 AppShell 已接入原生自动更新开关、进度展示与启动弹窗', () => {
    const settingsSfc = readFileSync(new URL('../views/account/SettingsView.vue', import.meta.url), 'utf8');
    const shellSfc = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

    expect(settingsSfc).toContain('checkForAppUpdate');
    expect(settingsSfc).toContain('getNativeUpdateStatus');
    expect(settingsSfc).toContain('setNativeAutoUpdate');
    expect(settingsSfc).toContain('data-testid="settings-auto-update-checks-row"');
    expect(settingsSfc).toContain('data-testid="settings-auto-update-downloads-row"');
    expect(settingsSfc).toContain('下载并在退出时自动安装');

    expect(shellSfc).toContain('data-testid="startup-update-dialog"');
    expect(shellSfc).toContain('onNativeUpdateStatus');
    expect(shellSfc).toContain('confirmStartupUpdate');
  });
});
