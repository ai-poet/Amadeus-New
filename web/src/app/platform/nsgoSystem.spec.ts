import { describe, expect, it, vi } from 'vitest';
import {
  getScreenCaptureGateState,
  lookAtScreenOnce,
  permissionLabel,
  permissionNameLabel,
  PET_TOUCH_PRIVACY_NOTE,
  SCREEN_AWARE_PRIVACY_NOTE,
  SCREEN_CAPTURE_LOOK_PROMPT,
  SCREEN_CAPTURE_PRIVACY_NOTE,
  toggleCapabilityPatch,
} from './nsgoSystem';

describe('platform/nsgoSystem', () => {
  it('maps permission statuses and names to Chinese labels', () => {
    expect(permissionLabel('granted')).toBe('已授权');
    expect(permissionLabel('denied')).toBe('已拒绝');
    expect(permissionLabel('not-asked')).toBe('未询问');
    expect(permissionLabel('not-gated')).toBe('无需授权');
    expect(permissionLabel('unavailable')).toBe('不可用');
    expect(permissionLabel('something-else')).toBe('未知');

    expect(permissionNameLabel('notifications')).toBe('系统通知');
    expect(permissionNameLabel('screenRecording')).toBe('屏幕录制');
    expect(permissionNameLabel('accessibility')).toBe('辅助功能');
  });

  it('builds whitelisted PUT /api/system/capabilities patches', () => {
    expect(toggleCapabilityPatch('reminders.enabled', false)).toEqual({
      reminders: { enabled: false },
    });
    expect(toggleCapabilityPatch('mcp.enabled', true)).toEqual({
      mcp: { enabled: true },
    });
    expect(toggleCapabilityPatch('inputControl.enabled', false)).toEqual({
      inputControl: { enabled: false },
    });
    expect(toggleCapabilityPatch('fun.petBubbles.enabled', false)).toEqual({
      fun: { petBubbles: { enabled: false } },
    });
    expect(toggleCapabilityPatch('fun.notifyVoice.enabled', true)).toEqual({
      fun: { notifyVoice: { enabled: true } },
    });
    expect(toggleCapabilityPatch('fun.petGestures.enabled', false)).toEqual({
      fun: { petGestures: { enabled: false } },
    });
    expect(toggleCapabilityPatch('fun.callMe.enabled', true)).toEqual({
      fun: { callMe: { enabled: true } },
    });
    expect(toggleCapabilityPatch('fun.screenAware.enabled', true)).toEqual({
      fun: { screenAware: { enabled: true } },
    });
    expect(toggleCapabilityPatch('fun.petTouch.enabled', true)).toEqual({
      fun: { petTouch: { enabled: true } },
    });
    expect(toggleCapabilityPatch('fun.petTouch.enabled', false)).toEqual({
      fun: { petTouch: { enabled: false } },
    });
  });

  it('看屏轻量版与摄像头摸立绘与看屏隐私文案照抄产品口径', () => {
    expect(SCREEN_AWARE_PRIVACY_NOTE).toBe('只读应用名 + 是否全屏 + 空闲时长；不截屏、不读窗口标题');
    expect(PET_TOUCH_PRIVACY_NOTE).toBe('摄像头画面只在本机识别手势，不保存、不上传');
    expect(SCREEN_CAPTURE_PRIVACY_NOTE).toBe('每次确认后仅截取一帧，发往当前视觉服务。请先隐藏敏感信息');
    expect(SCREEN_CAPTURE_LOOK_PROMPT).toBe('（看看我的屏幕）');
  });

  it('E4 看屏门控状态：unsupported / disabled / enabled / denied 均给出准确状态与原因', () => {
    const unsup = getScreenCaptureGateState({
      supported: false,
      enabled: false,
      reason: '当前 Linux 会话缺少 portal',
    });
    expect(unsup.canToggleOn).toBe(false);
    expect(unsup.canLookOnce).toBe(false);
    expect(unsup.disabledReason).toContain('portal');

    const off = getScreenCaptureGateState({
      supported: true,
      enabled: false,
      modes: ['pick', 'stream'],
    });
    expect(off.canToggleOn).toBe(true);
    expect(off.canLookOnce).toBe(false);
    expect(off.disabledReason).toContain('开启');

    const on = getScreenCaptureGateState({
      supported: true,
      enabled: true,
      modes: ['pick', 'stream'],
      permission: 'granted',
    });
    expect(on.canToggleOn).toBe(true);
    expect(on.canLookOnce).toBe(true);
    expect(on.disabledReason).toBe('');
    expect(on.badgeText).toBe('已就绪');

    const pickOnly = getScreenCaptureGateState({
      supported: true,
      enabled: true,
      modes: ['pick'],
      permission: 'not-gated',
    });
    expect(pickOnly.canLookOnce).toBe(true);
    expect(pickOnly.desc).toContain('系统窗口');

    const denied = getScreenCaptureGateState({
      supported: true,
      enabled: true,
      permission: 'denied',
      reason: '未授予屏幕录制权限',
    });
    expect(denied.permissionDenied).toBe(true);
    expect(denied.canLookOnce).toBe(false);
    expect(denied.disabledReason).toBe('未授予屏幕录制权限');
    expect(denied.badgeText).toBe('未授权');
  });

  it('E4 lookAtScreenOnce：关闭/不支持时拦截不发请求；开启时截屏并通过聊天发图发送；失败抛清晰错误', async () => {
    const capture = vi.fn(async () => ({
      ok: true,
      imageBase64: 'AAAA',
      mime: 'image/jpeg',
      width: 1280,
      height: 720,
      bytes: 1024,
      capturedAt: '2026-12-29T12:00:00Z',
    }));
    const sendImage = vi.fn();
    const abort = vi.fn();
    const onSent = vi.fn();

    // Disabled -> rejected before calling capture.
    await expect(
      lookAtScreenOnce({
        cap: { supported: true, enabled: false },
        capture,
        chat: { isConnected: true, speaking: false, awaitingReply: false, abort, sendImage },
      }),
    ).rejects.toThrow('开启');
    expect(capture).not.toHaveBeenCalled();

    // Unsupported -> rejected with platform reason.
    await expect(
      lookAtScreenOnce({
        cap: { supported: false, enabled: false, reason: '无 portal' },
        capture,
        chat: { isConnected: true, speaking: false, awaitingReply: false, abort, sendImage },
      }),
    ).rejects.toThrow('无 portal');
    expect(capture).not.toHaveBeenCalled();

    // Enabled + supported -> captures, aborts active speaking turn, sends dataUrl + prompt.
    const out = await lookAtScreenOnce({
      cap: { supported: true, enabled: true },
      capture,
      chat: { isConnected: true, speaking: true, awaitingReply: false, abort, sendImage },
      onSent,
    });
    expect(capture).toHaveBeenCalledTimes(1);
    expect(abort).toHaveBeenCalledTimes(1);
    expect(sendImage).toHaveBeenCalledWith('data:image/jpeg;base64,AAAA', SCREEN_CAPTURE_LOOK_PROMPT, { screenLook: true });
    expect(onSent).toHaveBeenCalledTimes(1);
    expect(out.width).toBe(1280);
    expect(out.dataUrl).toBe('data:image/jpeg;base64,AAAA');

    // Capture failure -> surfaces reason and never calls sendImage.
    sendImage.mockClear();
    const failingCapture = vi.fn(async () => {
      throw new Error('屏幕录制权限被拒绝');
    });
    await expect(
      lookAtScreenOnce({
        cap: { supported: true, enabled: true },
        capture: failingCapture,
        chat: { isConnected: true, speaking: false, awaitingReply: false, abort, sendImage },
      }),
    ).rejects.toThrow('屏幕录制权限被拒绝');
    expect(sendImage).not.toHaveBeenCalled();

    // Chat disconnected and ensureSession does not connect -> clear error.
    await expect(
      lookAtScreenOnce({
        cap: { supported: true, enabled: true },
        capture,
        chat: {
          isConnected: false,
          speaking: false,
          awaitingReply: false,
          ensureSession: async () => {},
          abort,
          sendImage,
        },
      }),
    ).rejects.toThrow('尚未连接');
    expect(sendImage).not.toHaveBeenCalled();
  });
});
