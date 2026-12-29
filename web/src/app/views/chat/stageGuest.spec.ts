import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import type { VoiceLine } from '@/app/services/guestGreeting';
import {
  bootStageSession,
  buildLoginRedirectTarget,
  closeGuestLogin,
  createGuestGreetingRunner,
  guestLoginOpen,
  openGuestLogin,
  shouldOpenGuestLoginOnKey,
} from './stageGuest';

// 统一换行成 \n：Windows 检出（autocrlf）下源码是 CRLF，硬编码 \n 的多行断言会误报
const readFile = (relativePath: string) =>
  readFileSync(new URL(relativePath, import.meta.url), 'utf8').replace(/\r\n/g, '\n');

describe('StageView 访客模式（自动打招呼 + 交互弹登录 + 不调 ensureSession）', () => {
  beforeEach(() => {
    closeGuestLogin();
  });

  afterEach(() => {
    closeGuestLogin();
    vi.useRealTimers();
  });

  it('未登录挂载舞台时不调用 ensureSession、不产生 bootError，而是触发本地打招呼', async () => {
    const ensureSession = vi.fn(async () => {
      throw new Error('不应在未登录时调用');
    });
    const startGuestGreeting = vi.fn();

    const result = await bootStageSession({
      isLoggedIn: false,
      ensureSession,
      startGuestGreeting,
    });

    expect(ensureSession).not.toHaveBeenCalled();
    expect(startGuestGreeting).toHaveBeenCalledOnce();
    expect(result).toEqual({ booting: false, bootError: '' });
  });

  it('已登录挂载舞台时正常调用 ensureSession，不触发访客打招呼，失败时返回 bootError', async () => {
    const ensureSession = vi.fn(async () => {});
    const startGuestGreeting = vi.fn();

    const ok = await bootStageSession({
      isLoggedIn: true,
      ensureSession,
      startGuestGreeting,
    });
    expect(ensureSession).toHaveBeenCalledOnce();
    expect(startGuestGreeting).not.toHaveBeenCalled();
    expect(ok).toEqual({ booting: false, bootError: '' });

    const fail = await bootStageSession({
      isLoggedIn: true,
      ensureSession: async () => { throw new Error('网络异常'); },
      startGuestGreeting,
    });
    expect(fail).toEqual({ booting: false, bootError: '网络异常' });
  });

  it('访客打招呼设置本地字幕与表情，播完回到 neutral，自动播放被拦截时保底展示表情，离屏 stop 立即清理', async () => {
    vi.useFakeTimers();

    const line: VoiceLine = {
      id: 'HELLO',
      file: 'hello.ogg',
      text: '你好。',
      emotion: 'happy',
    };
    const texts: string[] = [];
    const emotions: Emotion[] = [];
    const stopAudio = vi.fn();
    let guest = true;
    let nowMs = 1000;

    // 1. 音频播放时长 >= minHoldMs：播完立即恢复 neutral
    let resolveAudio!: () => void;
    const runner = createGuestGreetingRunner({
      isGuest: () => guest,
      onText: (t) => texts.push(t),
      onEmotion: (e) => emotions.push(e),
      pickLine: () => line,
      play: () => new Promise<void>((r) => { resolveAudio = r; }),
      stopAudio,
      minHoldMs: 2000,
      now: () => nowMs,
    });

    const p1 = runner.start();
    expect(texts).toEqual(['你好。']);
    expect(emotions).toEqual(['happy']);

    nowMs += 3000;
    resolveAudio();
    await p1;
    expect(emotions).toEqual(['happy', 'neutral']);

    // 2. 自动播放被拦截（瞬时 resolve）：至少保留 minHoldMs 表情后再恢复 neutral
    emotions.length = 0;
    const blockedRunner = createGuestGreetingRunner({
      isGuest: () => guest,
      onText: (t) => texts.push(t),
      onEmotion: (e) => emotions.push(e),
      pickLine: () => line,
      play: async () => {},
      stopAudio,
      minHoldMs: 2000,
      now: () => nowMs,
    });
    await blockedRunner.start();
    expect(emotions).toEqual(['happy']);
    vi.advanceTimersByTime(1999);
    expect(emotions).toEqual(['happy']);
    vi.advanceTimersByTime(1);
    expect(emotions).toEqual(['happy', 'neutral']);

    // 3. 播到一半 stop()：立即停音并恢复 neutral
    emotions.length = 0;
    stopAudio.mockClear();
    const stoppable = createGuestGreetingRunner({
      isGuest: () => guest,
      onText: (t) => texts.push(t),
      onEmotion: (e) => emotions.push(e),
      pickLine: () => line,
      play: () => new Promise<void>(() => {}),
      stopAudio,
      minHoldMs: 2000,
      now: () => nowMs,
    });
    void stoppable.start();
    expect(emotions).toEqual(['happy']);
    stoppable.stop();
    expect(stopAudio).toHaveBeenCalledOnce();
    expect(emotions).toEqual(['happy', 'neutral']);

    // 4. 非访客状态下 start() 直接返回 null
    guest = false;
    expect(await stoppable.start()).toBeNull();
  });

  it('访客登录弹窗状态开关、redirect 目标构造与键盘拦截判定正确', () => {
    expect(guestLoginOpen.value).toBe(false);
    openGuestLogin();
    expect(guestLoginOpen.value).toBe(true);
    closeGuestLogin();
    expect(guestLoginOpen.value).toBe(false);

    expect(buildLoginRedirectTarget('/chat')).toEqual({
      name: 'login',
      query: { redirect: '/chat' },
    });
    expect(buildLoginRedirectTarget('')).toEqual({
      name: 'login',
      query: { redirect: '/chat' },
    });

    expect(shouldOpenGuestLoginOnKey('a')).toBe(true);
    expect(shouldOpenGuestLoginOnKey('Enter')).toBe(true);
    expect(shouldOpenGuestLoginOnKey(' ')).toBe(true);
    expect(shouldOpenGuestLoginOnKey('Backspace')).toBe(true);
    expect(shouldOpenGuestLoginOnKey('Tab')).toBe(false);
    expect(shouldOpenGuestLoginOnKey('Escape')).toBe(false);
    expect(shouldOpenGuestLoginOnKey('Shift')).toBe(false);
  });

  it('StageView 与 AmNavDrawer 正确接入访客登录弹窗、本地字幕与交互栅栏', () => {
    const stage = readFile('./StageView.vue');
    const drawer = readFile('../../components/am/AmNavDrawer.vue');

    // StageView 通过 bootStageSession 分流，不在未登录时直接调用 ensureSession
    expect(stage).toContain('bootStageSession({');
    expect(stage).toContain('isLoggedIn: auth.isLoggedIn');
    expect(stage).toContain('const booting = ref(auth.isLoggedIn)');

    // 访客字幕走本地 ref，不写进 chat.messages
    expect(stage).toContain('const guestSubtitle = ref(\'\')');
    expect(stage).toContain('isGuest.value ? guestSubtitle.value : (chat.lastAssistant?.text || \'\')');
    expect(stage).not.toContain('chat.messages.push');
    expect(stage).not.toContain('chat.pushAssistant');

    // AmDialog 登录弹窗：标题、确认去登录（带 redirect）、取消关闭
    expect(stage).toContain('<AmDialog');
    expect(stage).toContain(':open="guestLoginOpen"');
    expect(stage).toContain('title="登录后开始对话"');
    expect(stage).toContain('confirm-text="去登录"');
    expect(stage).toContain('cancel-text="取消"');
    expect(stage).toContain('@confirm="confirmGuestLogin"');
    expect(stage).toContain('@cancel="closeGuestLogin"');
    expect(stage).toContain('router.push(buildLoginRedirectTarget(route.fullPath))');

    // 全部交互栅栏：输入区栅栏、粘贴、发送、聆听、长按独处、历史对话、实时通话
    expect(stage).toContain('class="stage__input-gate"');
    expect(stage).toContain('@paste="onStagePaste"');
    expect(stage).toMatch(/async function toggleListen\(\)\s*\{\s*if \(isGuest\.value\)\s*\{\s*promptLogin\(\);\s*return;\s*\}/);
    expect(stage).toMatch(/function send\(\)\s*\{\s*if \(isGuest\.value\)\s*\{\s*promptLogin\(\);\s*return;\s*\}/);
    expect(stage).toContain('@click="isGuest ? promptLogin() : router.push({ name: \'history\' })"');
    expect(stage).toContain('@click="isGuest && promptLogin()"');
    expect(stage).toContain('if (isGuest.value) promptLogin();\n    else chat.toggleLoner();');

    // 抽屉导航到其他页时先关抽屉并弹登录，不直接裸跳 login
    expect(drawer).toContain('openGuestLogin');
    expect(drawer).toContain("if (!auth.isLoggedIn && name !== 'chat') return handleGuestTab();");
  });
});
