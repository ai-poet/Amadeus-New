import { invalidateBridge } from './bridgeV2';
import { readFileSync } from 'node:fs';
import { describe, expect, it, vi } from 'vitest';
import {
  runPetSendText,
  runPetStartRealtime,
  type PetSendTextDeps,
  type PetStartRealtimeDeps,
} from './nsgoDesktopBridge';

const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

function makeSendDeps(overrides: Partial<PetSendTextDeps> = {}): PetSendTextDeps {
  return {
    isLoggedIn: () => true,
    isConnected: () => true,
    ensureSession: vi.fn(async () => {}),
    isSpeaking: () => false,
    isAwaitingReply: () => false,
    abort: vi.fn(),
    sendText: vi.fn(),
    getChatError: () => '',
    toast: vi.fn(),
    showPetBubble: vi.fn(async () => ({})),
    onSent: vi.fn(),
    ...overrides,
  };
}

function makeRealtimeDeps(overrides: Partial<PetStartRealtimeDeps> = {}): PetStartRealtimeDeps {
  return {
    isLoggedIn: () => true,
    supportsVoiceInput: () => true,
    currentRouteName: () => 'chat',
    isConnected: () => true,
    ensureSession: vi.fn(async () => {}),
    startRealtimeCall: vi.fn(async () => {}),
    getChatError: () => '',
    pushVoiceRoute: vi.fn(async () => {}),
    toast: vi.fn(),
    showPetBubble: vi.fn(async () => ({})),
    onVoiceUnsupported: vi.fn(),
    ...overrides,
  };
}

describe('Android overlay pet.quickAction (sendText & startRealtime)', () => {
  it('AppShell wires sendText and startRealtime through runPetSendText / runPetStartRealtime', () => {
    expect(appShell).toContain("ev.action === 'sendText'");
    expect(appShell).toContain('runPetSendText(');
    expect(appShell).toContain("ev.action === 'startRealtime'");
    expect(appShell).toContain('runPetStartRealtime(');
  });

  it('sendText from overlay notifies overlay bubble when unauthenticated or disconnected', async () => {
    const unauth = makeSendDeps({ isLoggedIn: () => false });
    expect(await runPetSendText('你好', 'overlay', unauth)).toBe(false);
    expect(unauth.sendText).not.toHaveBeenCalled();
    expect(unauth.toast).toHaveBeenCalled();
    expect(unauth.showPetBubble).toHaveBeenCalledWith(
      expect.stringContaining('请先登录'),
      expect.objectContaining({ emotion: 'error' }),
    );

    const offline = makeSendDeps({
      isConnected: () => false,
      getChatError: () => '模型连接失败',
    });
    expect(await runPetSendText('你好', 'overlay', offline)).toBe(false);
    expect(offline.ensureSession).toHaveBeenCalledTimes(1);
    expect(offline.showPetBubble).toHaveBeenCalledWith(
      '模型连接失败',
      expect.objectContaining({ emotion: 'error' }),
    );
  });

  it('sendText aborts in-flight reply and sends trimmed text', async () => {
    const deps = makeSendDeps({ isSpeaking: () => true });
    expect(await runPetSendText('  红莉栖在吗  ', 'overlay', deps)).toBe(true);
    expect(deps.abort).toHaveBeenCalledTimes(1);
    expect(deps.sendText).toHaveBeenCalledWith('红莉栖在吗');
    expect(deps.onSent).toHaveBeenCalledTimes(1);
  });

  it('startRealtime rejects unauthenticated or text-only backend with visible overlay feedback', async () => {
    const unauth = makeRealtimeDeps({ isLoggedIn: () => false });
    expect(await runPetStartRealtime(unauth)).toBe('unauthenticated');
    expect(unauth.pushVoiceRoute).not.toHaveBeenCalled();
    expect(unauth.showPetBubble).toHaveBeenCalledWith(
      expect.stringContaining('请先登录'),
      expect.objectContaining({ emotion: 'error' }),
    );

    const textOnly = makeRealtimeDeps({ supportsVoiceInput: () => false });
    expect(await runPetStartRealtime(textOnly)).toBe('unsupported');
    expect(textOnly.pushVoiceRoute).not.toHaveBeenCalled();
    expect(textOnly.onVoiceUnsupported).toHaveBeenCalledTimes(1);
    expect(textOnly.showPetBubble).toHaveBeenCalledWith(
      expect.stringContaining('不支持实时语音'),
      expect.objectContaining({ emotion: 'error' }),
    );
  });

  it('startRealtime navigates to /voice when outside voice route, and ensures session + startRealtimeCall when already on /voice', async () => {
    const navDeps = makeRealtimeDeps({ currentRouteName: () => 'chat' });
    expect(await runPetStartRealtime(navDeps)).toBe('navigated');
    expect(navDeps.pushVoiceRoute).toHaveBeenCalledTimes(1);
    expect(navDeps.startRealtimeCall).not.toHaveBeenCalled();

    let connected = false;
    const onVoiceDeps = makeRealtimeDeps({
      currentRouteName: () => 'voice',
      isConnected: () => connected,
      ensureSession: vi.fn(async () => {
        connected = true;
      }),
    });
    expect(await runPetStartRealtime(onVoiceDeps)).toBe('started');
    expect(onVoiceDeps.ensureSession).toHaveBeenCalledTimes(1);
    expect(onVoiceDeps.startRealtimeCall).toHaveBeenCalledTimes(1);
  });

  it('startRealtime surfaces errors via toast and overlay bubble without failing silently', async () => {
    const errDeps = makeRealtimeDeps({
      currentRouteName: () => 'voice',
      startRealtimeCall: vi.fn(async () => {
        throw new Error('麦克风权限被拒绝');
      }),
    });
    expect(await runPetStartRealtime(errDeps)).toBe('error');
    expect(errDeps.toast).toHaveBeenCalledWith('麦克风权限被拒绝', 'error', 4500);
    expect(errDeps.showPetBubble).toHaveBeenCalledWith(
      '麦克风权限被拒绝',
      expect.objectContaining({ emotion: 'error' }),
    );
  });

  it('等待悬浮窗重连时已经挂断离开，不能在舞台后台重新开麦', async () => {
    let route = 'voice';
    const deps = makeRealtimeDeps({
      currentRouteName: () => route,
      isConnected: () => route !== 'voice',
      ensureSession: async () => { route = 'chat'; },
    });
    await runPetStartRealtime(deps);
    expect(deps.startRealtimeCall).not.toHaveBeenCalled();
  });

  it('切页取消普通录音，隐藏、换号、销毁页面和登出结束通话，保活变化交给 store 切换', () => {
    expect(appShell).toContain('if (previous) void chat.cancelRecording()');
    expect(appShell).toContain("if (document.visibilityState === 'hidden') releasePage()");
    expect(appShell).toContain("window.addEventListener('pagehide', releasePage)");
    expect(appShell).toMatch(/old\?\.\[0\] && old\[0\] !== id[\s\S]*?stopWebMedia\(\)[\s\S]*?chat\.disconnect\(true\)[\s\S]*?chat\.messages = \[\]/);
    expect(appShell).toMatch(/old\[0\] !== id[\s\S]*?stopMobileScreenSession\(\)/);
    expect(appShell).toContain('owner !== subjectGeneration.value || generation !== lookGeneration');
    expect(appShell).toMatch(/stageBus\.stopAutoTick\(\);\s*releasePage\(\)/);
    expect(appShell).toMatch(/const releasePage = [\s\S]*?stopWebMedia\(\)[\s\S]*?stopRealtimeCall\(\)/);
    expect(appShell).toContain('void chat.onKeepAliveChanged()');
    expect(appShell).toContain('chat.realtimeCall || route.fullPath !== sourceRoute');
  });
});

it('drops a desktop quick action if the account changed while connecting', async () => {
  let connected = false;
  const deps = makeSendDeps({
    isConnected: () => connected,
    ensureSession: async () => { invalidateBridge(); connected = true; },
  });
  expect(await runPetSendText('older session', 'overlay', deps)).toBe(false);
  expect(deps.sendText).not.toHaveBeenCalled();
});
