import { describe, expect, it } from 'vitest';
import {
  permissionLabel,
  permissionNameLabel,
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
  });
});
