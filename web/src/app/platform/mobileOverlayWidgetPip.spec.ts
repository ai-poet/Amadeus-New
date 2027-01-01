import { readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  controlDesktopPet,
  getOverlayPermission,
  getPipStatus,
  getWidgetStatus,
  nsgoNative,
  isNsgoAndroid,
  onPipModeChanged,
  openOverlaySettings,
  pinAppWidget,
  refreshAppWidget,
  requestOverlayPermission,
  setCallPipState,
} from './nsgo';
import { getPrefs, setPrefs } from './prefs';
import { resetFocusRuntimeForTests, useAmFocusStore } from '@/app/stores/focus';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

describe('移动端悬浮窗 + 桌面小组件 + 通话 PiP 桥接与界面', () => {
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
          appWidgets: true,
          callPip: true,
        },
        call: vi.fn(async (op: string, args?: Record<string, unknown>) => {
          calls.push({ op, args });
          if (op === 'overlay.permission') return { status: 'denied', supported: true };
          if (op === 'overlay.requestPermission') return { status: 'granted', supported: true, opened: true };
          if (op === 'overlay.openSettings') return { opened: true };
          if (op === 'widget.status') return { available: true, canPin: true, kind: 'companion' };
          if (op === 'widget.refresh') return { ok: true, updated: true, kind: 'companion' };
          if (op === 'widget.pin') return { supported: true, requested: true, kind: 'companion' };
          if (op === 'pip.status') return { ok: true, supported: true, enabled: true, inCall: false, active: false };
          if (op === 'pip.setState') return { ok: true, supported: true, enabled: true, inCall: true, active: false };
          if (op === 'pet.control') {
            return {
              supported: true,
              visible: args?.action !== 'hide',
              enabled: args?.action !== 'hide',
              alwaysOnTop: true,
              allWorkspaces: true,
              clickThroughLocked: Boolean(args?.passive),
              passive: Boolean(args?.passive),
              mode: 'overlay',
              style: (args?.style as string) || 'phone',
              muted: Boolean(args?.muted),
              permission: 'granted',
              skin: (args?.skin as string) || 'default',
              scale: 1,
            };
          }
          return { ok: true };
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
    resetFocusRuntimeForTests();
    if (originalWindow === undefined) {
      delete (globalThis as Record<string, unknown>).window;
    } else {
      (globalThis as Record<string, unknown>).window = originalWindow;
    }
  });

  it('组件刷新失败保留宿主的上次成功时间，同一份内容仍可重试', async () => {
    const call = vi.mocked(nsgoNative()!.call!);
    const previous = { available: true, lastUpdatedAt: '2027-01-01T00:00:00Z' };
    call.mockResolvedValueOnce(previous)
      .mockResolvedValueOnce({ ok: false, updated: false })
      .mockResolvedValueOnce(previous);
    const before = await getWidgetStatus();
    expect(await refreshAppWidget()).toMatchObject({ ok: false, updated: false });
    expect((await getWidgetStatus()).lastUpdatedAt).toBe(before.lastUpdatedAt);
    expect((await refreshAppWidget()).updated).toBe(true);
    expect(call.mock.calls.filter(([op]) => op === 'widget.refresh')).toEqual([
      ['widget.refresh', {}], ['widget.refresh', {}],
    ]);
  });

  it('桥接封装正确转发 overlay / widget / pip / pet.control 移动参数', async () => {
    expect(isNsgoAndroid()).toBe(true);

    const perm = await getOverlayPermission();
    expect(perm).toEqual({ status: 'denied', supported: true });

    const reqPerm = await requestOverlayPermission();
    expect(reqPerm.status).toBe('granted');

    const opened = await openOverlaySettings(false);
    expect(opened).toEqual({ opened: true });

    const ov = await controlDesktopPet({ action: 'show', style: 'phone', muted: true, passive: true });
    expect(ov.mode).toBe('overlay');
    expect(ov.style).toBe('phone');
    expect(ov.muted).toBe(true);
    expect(ov.passive).toBe(true);

    const ws = await getWidgetStatus();
    expect(ws.available).toBe(true);
    expect(ws.kind).toBe('companion');

    const wr = await refreshAppWidget();
    expect(wr.updated).toBe(true);

    const wp = await pinAppWidget('companion');
    expect(wp.requested).toBe(true);

    const ps = await getPipStatus();
    expect(ps.supported).toBe(true);

    const pSet = await setCallPipState({ inCall: true, enabled: true, enter: false });
    expect(pSet.inCall).toBe(true);

    const pipEvents: boolean[] = [];
    const off = onPipModeChanged((active) => pipEvents.push(active));
    for (const fn of messageListeners) {
      fn({ data: JSON.stringify({ event: 'pip.modeChanged', data: { active: true } }) });
    }
    off();
    expect(pipEvents).toEqual([true]);

    expect(calls.map((c) => c.op)).toEqual([
      'overlay.permission',
      'overlay.requestPermission',
      'overlay.openSettings',
      'pet.control',
      'widget.status',
      'widget.refresh',
      'widget.pin',
      'pip.status',
      'pip.setState',
    ]);
  });

  it('专注模式同步 focusMinutes / focusSessions / focusPhase 供小组件与悬浮窗使用', () => {
    setActivePinia(createPinia());
    resetFocusRuntimeForTests();
    const store = useAmFocusStore();
    store.start({ focusMinutes: 25, breakMinutes: 5, now: 1_700_000_000_000 });

    const syncCalls = calls.filter((c) => c.op === 'stage.syncState');
    expect(syncCalls.length).toBeGreaterThan(0);
    const last = syncCalls[syncCalls.length - 1].args;
    expect(last).toMatchObject({
      focus: true,
      focusMinutes: 0,
      focusSessions: 0,
      focusPhase: 'focus',
    });
  });

  it('prefs 默认开启 Android 通话切后台画中画并可持久化关闭', () => {
    expect(getPrefs().callPip).toBe(true);
    setPrefs({ callPip: false });
    expect(getPrefs().callPip).toBe(false);
    setPrefs({ callPip: true });
  });

  it('SystemView 手机端提供悬浮窗形象卡（唯一红手机框/权限引导/穿透/静音）、桌面小组件卡与 PiP 开关', () => {
    const sfc = read('../views/tools/SystemView.vue');
    expect(sfc).toContain('data-testid="mobile-overlay-card"');
    expect(sfc).toContain('data-testid="mobile-overlay-perm-guide"');
    expect(sfc).toContain('data-testid="mobile-overlay-perm-btn"');
    expect(sfc).not.toContain('无框立绘');
    expect(sfc).not.toContain('MOBILE_OVERLAY_STYLE_PRESETS');
    expect(sfc).toContain('红手机框');
    expect(sfc).toContain('data-testid="mobile-overlay-style-phone"');
    expect(sfc).toContain('触摸穿透（Passive）');
    expect(sfc).toContain('data-testid="mobile-widget-card"');
    expect(sfc).toContain('data-testid="mobile-widget-pin-btn"');
    expect(sfc).toContain('添加桌面小组件');
    expect(sfc).toContain('通话切后台画中画（PiP）');
    expect(sfc).toContain("onNsgoEvent<{ reason?: string; message?: string }>('pet.overlayEnded'");
  });

  it('TogetherView 通话屏接入 pip.setState / pip.modeChanged 与 .tg--pip 紧凑画中画态，且挂断不覆盖 pipEnabled（C6）', () => {
    const sfc = read('../views/chat/TogetherView.vue');
    expect(sfc).toContain('setCallPipState');
    expect(sfc).toContain('onPipModeChanged');
    expect(sfc).toContain("data-testid=\"call-pip-btn\"");
    expect(sfc).toContain("'tg--pip': inPip");
    expect(sfc).toContain('.tg--pip .tg__hud');
    // C6: hangup only sends { inCall: false } without overwriting enabled: false.
    expect(sfc).toContain('{ inCall: false }');
    expect(sfc).not.toContain('enabled: on ? getPrefs().callPip : false');
  });

  it('C5：SystemView 与 PermissionsView 监听 app.stateChange 回前台刷新悬浮窗/使用情况/权限状态，不死循环', () => {
    const sys = read('../views/tools/SystemView.vue');
    expect(sys).toContain('onAppStateChange');
    expect(sys).toContain('handleReturnToForeground');
    expect(sys).toContain('pendingAutoShowOverlay');
    expect(sys).toContain('await getOverlayPermission()');

    const perms = read('../views/auth/PermissionsView.vue');
    expect(perms).toContain('onAppStateChange');
    expect(perms).toContain('visibilitychange');
  });
});
