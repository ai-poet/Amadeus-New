import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  ackMobileScreenLook,
  consumePendingLookFrame,
  getMobileScreenStatus,
  getSensitiveBlacklist,
  getVideoWatchStatus,
  onMobileLookFrame,
  onMobileLookResult,
  onMobileScreenSessionEnded,
  onVideoWatchThreshold,
  onVideoWatchUpdate,
  openUsageStatsSettings,
  setMobileScreenSessionPrefs,
  stopMobileScreenSession,
  triggerMobileLookOnce,
} from './nsgo';
import {
  createMobileLookFrameDeduper,
  describeMobileLookOutcome,
  formatWatchDuration,
  groupSensitiveBlacklist,
  parseVideoWatchThresholds,
  runMobileLookFrameInChat,
} from './mobileVideoWatch';
import { SCREEN_PLAY_UNTRUSTED_NOTICE } from '@/app/views/chat/stageScreenPlay';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

describe('Android 一起刷视频 L0（UsageStats）+ L1（看看这条）前端桥接、重试与设置卡', () => {
  const originalWindow = (globalThis as Record<string, unknown>).window;
  let calls: Array<{ op: string; args?: Record<string, unknown> }> = [];
  const messageListeners: Array<(e: { data?: unknown }) => void> = [];

  beforeEach(() => {
    calls = [];
    messageListeners.length = 0;
    (globalThis as Record<string, unknown>).window = {
      __AMADEUS_NATIVE__: {
        version: 1,
        host: 'nsgo',
        platform: 'android',
        capabilities: {
          androidHost: true,
          mobileOverlay: true,
          videoWatch: true,
          screenCapture: true,
        },
        call: vi.fn(async (op: string, args?: Record<string, unknown>) => {
          calls.push({ op, args });
          switch (op) {
            case 'videoWatch.status':
              return {
                supported: true,
                enabled: true,
                permission: 'granted',
                running: true,
                currentPackage: 'com.ss.android.ugc.aweme',
                currentAppName: '抖音',
                isVideoApp: true,
                continuousSeconds: 600,
                todayVideoSeconds: 1800,
                thresholds: [5, 15, 30],
              };
            case 'videoWatch.openUsageSettings':
              return { opened: true };
            case 'videoWatch.blacklist':
              return {
                message: '这个页面不方便看哦',
                total: 2,
                entries: [
                  { packageName: 'com.tencent.mm', category: 'payment_im', label: '微信' },
                  { packageName: 'com.android.settings', category: 'system_settings', label: '系统设置' },
                ],
              };
            case 'screen.mobileStatus':
              return { supported: true, enabled: true, busy: false, sessionActive: false, keepSession: false, sessionTtlSec: 180, hasPendingFrame: false };
            case 'screen.lookOnce':
              return { status: 'ok', commentary: '这条视频剪辑节奏挺快嘛。', mode: 'direct-go', ttsPlayed: true };
            case 'screen.stopSession':
              return { supported: true, enabled: true, busy: false, sessionActive: false, keepSession: false, sessionTtlSec: 180, hasPendingFrame: false };
            case 'screen.setSessionPrefs':
              return { supported: true, enabled: true, busy: false, sessionActive: false, keepSession: Boolean(args?.keepSession), sessionTtlSec: Number(args?.sessionTtlSec ?? 180), hasPendingFrame: false };
            case 'screen.lookAck':
              return { ok: true };
            case 'screen.consumePendingLook':
              return { pending: true, requestId: 'req-1', imageBase64: 'RkFLRQ==', mime: 'image/jpeg' };
            default:
              return { ok: true };
          }
        }),
      },
      addEventListener: (type: string, fn: (e: { data?: unknown }) => void) => {
        if (type === 'message') messageListeners.push(fn);
      },
      removeEventListener: (type: string, fn: (e: { data?: unknown }) => void) => {
        if (type === 'message') {
          const i = messageListeners.indexOf(fn);
          if (i >= 0) messageListeners.splice(i, 1);
        }
      },
    };
  });

  afterEach(() => {
    if (originalWindow === undefined) {
      delete (globalThis as Record<string, unknown>).window;
    } else {
      (globalThis as Record<string, unknown>).window = originalWindow;
    }
    vi.restoreAllMocks();
  });

  it('桥接封装正确转发 L0/L1 ops 与事件订阅', async () => {
    const vw = await getVideoWatchStatus();
    expect(vw.supported).toBe(true);
    expect(vw.currentAppName).toBe('抖音');

    expect(await openUsageStatsSettings()).toEqual({ opened: true });

    const bl = await getSensitiveBlacklist();
    expect(bl.message).toBe('这个页面不方便看哦');
    expect(bl.total).toBe(2);

    const ms = await getMobileScreenStatus();
    expect(ms.supported).toBe(true);

    const look = await triggerMobileLookOnce({ source: 'system' });
    expect(look.status).toBe('ok');
    expect(look.ttsPlayed).toBe(true);

    await stopMobileScreenSession();
    const prefs = await setMobileScreenSessionPrefs({ keepSession: true, sessionTtlSec: 180 });
    expect(prefs.keepSession).toBe(true);

    await ackMobileScreenLook({ requestId: 'req-1', status: 'accepted' });
    const pending = await consumePendingLookFrame();
    expect(pending.pending).toBe(true);

    const seenEvents: string[] = [];
    const offs = [
      onVideoWatchUpdate(() => seenEvents.push('vw.update')),
      onVideoWatchThreshold(() => seenEvents.push('vw.threshold')),
      onMobileLookFrame(() => seenEvents.push('sc.frame')),
      onMobileLookResult(() => seenEvents.push('sc.result')),
      onMobileScreenSessionEnded(() => seenEvents.push('sc.ended')),
    ];
    for (const ev of ['videoWatch.update', 'videoWatch.threshold', 'screen.lookFrame', 'screen.lookResult', 'screen.sessionEnded']) {
      for (const fn of messageListeners) {
        fn({ data: JSON.stringify({ event: ev, data: { ok: true, reason: 'stopped' } }) });
      }
    }
    offs.forEach((off) => off());
    expect(seenEvents).toEqual(['vw.update', 'vw.threshold', 'sc.frame', 'sc.result', 'sc.ended']);

    expect(calls.map((c) => c.op)).toEqual([
      'videoWatch.status',
      'videoWatch.openUsageSettings',
      'videoWatch.blacklist',
      'screen.mobileStatus',
      'screen.lookOnce',
      'screen.stopSession',
      'screen.setSessionPrefs',
      'screen.lookAck',
      'screen.consumePendingLook',
    ]);
  });

  it('时长格式化、阈值解析、黑名单分组与结果文案映射准确', () => {
    expect(formatWatchDuration(0)).toBe('0 分钟');
    expect(formatWatchDuration(45)).toBe('45 秒');
    expect(formatWatchDuration(900)).toBe('15 分钟');
    expect(formatWatchDuration(5100)).toBe('1 小时 25 分钟');

    expect(parseVideoWatchThresholds('30, 5, 15, 5')).toEqual([5, 15, 30]);
    expect(parseVideoWatchThresholds('3/10/20')).toEqual([3, 10, 20]);
    expect(parseVideoWatchThresholds('0, 5')).toBeNull();
    expect(parseVideoWatchThresholds('abc')).toBeNull();

    const groups = groupSensitiveBlacklist([
      { packageName: 'com.android.settings', category: 'system_settings', label: '系统设置' },
      { packageName: 'com.tencent.mm', category: 'payment_im', label: '微信' },
      { packageName: 'com.x8bit.bitwarden', category: 'password_2fa', label: 'Bitwarden' },
    ]);
    expect(groups.map((g) => g.category)).toEqual(['payment_im', 'password_2fa', 'system_settings']);

    expect(describeMobileLookOutcome({ status: 'blocked_sensitive' }).detail).toContain('这个页面不方便看哦');
    expect(describeMobileLookOutcome({ status: 'black_screen' }).label).toBe('黑屏保护');
    expect(describeMobileLookOutcome({ status: 'pending_foreground' }).label).toBe('待回主窗完成');
    expect(describeMobileLookOutcome({ status: 'ok', mode: 'direct-go', commentary: '不错' })).toEqual({
      tone: 'success',
      label: '已点评（本机直连）',
      detail: '不错',
    });
  });

  it('runMobileLookFrameInChat：自动重连一次、强加防注入声明、发图后等待回复并回推悬浮窗', async () => {
    let connected = false;
    let ensureCalls = 0;
    let lastAssistant: { id: string; text: string } | null = { id: 'a0', text: '旧消息' };
    let awaitingReply = false;
    const acks: Array<{ requestId: string; status: string; text?: string }> = [];
    const sendImage = vi.fn((_dataUrl: string, _prompt: string) => {
      awaitingReply = true;
      setTimeout(() => {
        lastAssistant = { id: 'a1', text: '喂喂，这条美食视频看饿了吧？' };
        awaitingReply = false;
      }, 60);
    });
    const showPetBubble = vi.fn(async () => ({}));

    const out = await runMobileLookFrameInChat(
      {
        pending: true,
        requestId: 'mlook-42',
        imageBase64: 'RkFLRV9KUEVH',
        mime: 'image/jpeg',
        prompt: '（看看这条视频）',
      },
      {
        isLoggedIn: () => true,
        isConnected: () => connected,
        ensureSession: async () => {
          ensureCalls += 1;
          if (ensureCalls === 1) throw new Error('transient disconnect');
          connected = true;
        },
        isSpeaking: () => false,
        isAwaitingReply: () => awaitingReply,
        abort: vi.fn(),
        sendImage,
        getLastAssistant: () => lastAssistant,
        getEmotion: () => 'happy',
        ack: async (a) => {
          acks.push(a);
        },
        showPetBubble,
        replyTimeoutMs: 2_000,
        pollIntervalMs: 50,
      },
    );

    expect(out).toEqual({ ok: true, replyText: '喂喂，这条美食视频看饿了吧？' });
    expect(ensureCalls).toBe(2);
    expect(sendImage).toHaveBeenCalledTimes(1);
    expect(sendImage.mock.calls[0][0]).toBe('data:image/jpeg;base64,RkFLRV9KUEVH');
    expect(sendImage.mock.calls[0][1]).toContain(SCREEN_PLAY_UNTRUSTED_NOTICE);
    expect(acks.map((a) => a.status)).toEqual(['accepted', 'reply']);
    expect(showPetBubble).toHaveBeenCalledWith(
      '喂喂，这条美食视频看饿了吧？',
      expect.objectContaining({ emotion: 'happy' }),
    );
  });

  it.each(['stop', 'switch', 'missing'])('C8：连接就绪后必须取得同轮发送许可，%s 时不上行', async mode => {
    const sendImage = vi.fn();
    let active = true;
    const result = await runMobileLookFrameInChat(
      { pending: true, requestId: 'look-once', imageBase64: 'AA==' },
      {
        isLoggedIn: () => true, isConnected: () => true, isCurrent: () => active,
        ensureSession: async () => {}, isSpeaking: () => false, isAwaitingReply: () => false,
        abort: vi.fn(), sendImage, getLastAssistant: () => null, getEmotion: () => '',
        ack: async () => {},
        claimSend: async id => {
          expect(id).toBe('look-once');
          if (mode === 'missing') throw new Error('timeout');
          if (mode === 'switch') active = false;
          return mode !== 'stop';
        },
      },
    );
    expect(result.ok).toBe(false);
    expect(sendImage).not.toHaveBeenCalled();
  });

  it('runMobileLookFrameInChat：未登录或重试后仍断连时诚实回报 error ack', async () => {
    const acks: Array<{ requestId: string; status: string; message?: string }> = [];
    const notify = vi.fn();

    const guestOut = await runMobileLookFrameInChat(
      { pending: true, requestId: 'r-guest', imageBase64: 'AA==' },
      {
        isLoggedIn: () => false,
        isConnected: () => false,
        ensureSession: async () => {},
        isSpeaking: () => false,
        isAwaitingReply: () => false,
        abort: vi.fn(),
        sendImage: vi.fn(),
        getLastAssistant: () => null,
        getEmotion: () => 'neutral',
        ack: async (a) => { acks.push(a); },
        notify,
      },
    );
    expect(guestOut.ok).toBe(false);
    expect(acks[0]?.status).toBe('error');

    acks.length = 0;
    const offlineOut = await runMobileLookFrameInChat(
      { pending: true, requestId: 'r-off', imageBase64: 'AA==' },
      {
        isLoggedIn: () => true,
        isConnected: () => false,
        ensureSession: async () => { throw new Error('offline'); },
        isSpeaking: () => false,
        isAwaitingReply: () => false,
        abort: vi.fn(),
        sendImage: vi.fn(),
        getLastAssistant: () => null,
        getEmotion: () => 'neutral',
        ack: async (a) => { acks.push(a); },
        notify,
      },
    );
    expect(offlineOut.ok).toBe(false);
    expect(acks.map((a) => a.status)).toEqual(['accepted', 'error']);
  });

  it('SystemView / PermissionsView / AppShell / StageView 完整接入 L0+L1 卡与隐私边界且不引入无障碍', () => {
    const sys = read('../views/tools/SystemView.vue');
    expect(sys).toContain('data-testid="mobile-video-watch-card"');
    expect(sys).toContain('data-testid="mobile-usage-perm-guide"');
    expect(sys).toContain('data-testid="mobile-usage-perm-btn"');
    expect(sys).toContain('data-testid="mobile-video-watch-stats"');
    expect(sys).toContain("toggle('fun.videoWatch.enabled', true)");
    expect(sys).toContain("nsgoCall<NsgoVideoWatchStatus>('videoWatch.lease',{minutes})");
    expect(sys).not.toContain('刷视频提醒开关');
    expect(sys).toContain('data-testid="mobile-screen-look-card"');
    expect(sys).toContain('data-testid="mobile-screen-look-btn"');
    expect(sys).toContain('data-testid="mobile-screen-stop-btn"');
    expect(sys).toContain('data-testid="mobile-blacklist-toggle"');
    expect(sys).toContain('data-testid="mobile-blacklist-panel"');
    expect(sys).toContain('data-testid="mobile-screen-last-result"');
    expect(sys).toContain('VIDEO_WATCH_PRIVACY_NOTE');
    expect(sys).toContain('MOBILE_SCREEN_LOOK_PRIVACY_NOTE');

    const perms = read('../views/auth/PermissionsView.vue');
    expect(perms).toContain("key: 'usage-stats'");
    expect(perms).toContain('openUsageStatsSettings');

    const shell = read('../AppShell.vue');
    expect(shell).toContain('onVideoWatchThreshold');
    expect(shell).toContain('onMobileLookFrame');
    expect(shell).toContain('consumePendingLookFrame');

    const stage = read('../views/chat/StageView.vue');
    expect(stage).toContain('data-testid="stage-mobile-look-btn"');
    expect(stage).toContain('triggerAndroidStageLookOnce');
    // C10: Monitor icon imported & desktop contextmenu isolated from Android/touch long-press.
    expect(stage).toMatch(/\bMonitor\b[\s\S]*from 'lucide-vue-next'/);
    expect(stage).toContain('canOpenDesktopContextMenu');
    // C13: christmas skin strong-emotion relax pushes xmas_normal.
    expect(stage).toContain("skin.effectiveSkin === 'christmas' ? 'xmas_normal' : 'normal'");
  });

  it('C8：runMobileLookFrameInChat 等待 !latest.pending 完整回复，不截断首句并直报 chat.error', async () => {
    let lastAssistant: { id: string; text: string; pending?: boolean } | null = { id: 'a0', text: '旧消息', pending: false };
    let awaitingReply = false;
    let speaking = false;
    const acks: Array<{ requestId: string; status: string; text?: string; message?: string }> = [];

    const sendImage = vi.fn(() => {
      awaitingReply = true;
      // 40ms: first streaming sentence arrives while pending=true (must NOT truncate here!).
      setTimeout(() => {
        awaitingReply = false;
        speaking = true;
        lastAssistant = { id: 'a-stream', text: '第一句还在说…', pending: true };
      }, 40);
      // 140ms: second sentence completes & pending flips to false.
      setTimeout(() => {
        speaking = false;
        lastAssistant = { id: 'a-stream', text: '第一句还在说…第二句吐槽完整结束！', pending: false };
      }, 140);
    });

    const okOut = await runMobileLookFrameInChat(
      { pending: true, requestId: 'mlook-stream-1', imageBase64: 'RkFLRQ==' },
      {
        isLoggedIn: () => true,
        isConnected: () => true,
        ensureSession: async () => {},
        isSpeaking: () => speaking,
        isAwaitingReply: () => awaitingReply,
        abort: vi.fn(),
        sendImage,
        getLastAssistant: () => lastAssistant,
        getEmotion: () => 'happy',
        getError: () => '',
        ack: async (a) => { acks.push(a); },
        showPetBubble: vi.fn(async () => ({})),
        replyTimeoutMs: 2_000,
        pollIntervalMs: 30,
      },
    );
    expect(okOut).toEqual({ ok: true, replyText: '第一句还在说…第二句吐槽完整结束！' });
    expect(acks).toEqual([
      { requestId: 'mlook-stream-1', status: 'accepted' },
      { requestId: 'mlook-stream-1', status: 'reply', text: '第一句还在说…第二句吐槽完整结束！', emotion: 'happy' },
    ]);

    // Chat error fails fast without waiting full timeout.
    acks.length = 0;
    let chatError = '';
    const errOut = await runMobileLookFrameInChat(
      { pending: true, requestId: 'mlook-err-1', imageBase64: 'RkFLRQ==' },
      {
        isLoggedIn: () => true,
        isConnected: () => true,
        ensureSession: async () => {},
        isSpeaking: () => false,
        isAwaitingReply: () => false,
        abort: vi.fn(),
        sendImage: () => {
          setTimeout(() => { chatError = '模型不支持图片输入'; }, 35);
        },
        getLastAssistant: () => lastAssistant,
        getEmotion: () => 'sad',
        getError: () => chatError,
        ack: async (a) => { acks.push(a); },
        showPetBubble: vi.fn(async () => ({})),
        replyTimeoutMs: 3_000,
        pollIntervalMs: 30,
      },
    );
    expect(errOut).toEqual({ ok: false, error: '模型不支持图片输入' });
    expect(acks[acks.length - 1]).toEqual({
      requestId: 'mlook-err-1',
      status: 'error',
      message: '模型不支持图片输入',
    });
  });

  it('C8：createMobileLookFrameDeduper 幂等去重 requestId 且 AppShell 回前台不双发互掐', () => {
    const deduper = createMobileLookFrameDeduper(4);
    expect(deduper.tryAcquire('req-100')).toBe(true);
    // Same requestId replayed while in-flight is rejected.
    expect(deduper.tryAcquire('req-100')).toBe(false);
    deduper.markDone('req-100');
    // Same requestId replayed after completion is still rejected.
    expect(deduper.tryAcquire('req-100')).toBe(false);
    // Different requestId succeeds.
    expect(deduper.tryAcquire('req-101')).toBe(true);
    deduper.markDone('req-101');

    const shell = read('../AppShell.vue');
    expect(shell).toContain('createMobileLookFrameDeduper');
    expect(shell).toContain('getError: () => chat.error');
    expect(describeMobileLookOutcome({ status: 'usage_permission_required' }).label).toBe('需先授使用情况权限');
  });
});
