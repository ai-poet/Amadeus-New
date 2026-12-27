import { describe, expect, it } from 'vitest';
import { isPickerUnavailableError } from '@/app/platform/filePicker';

/**
 * Linux 无 xdg-desktop-portal / GTK schema 时系统选择器弹不出来：
 * NSGo 的 pickImages/PickFiles 会报 `no file chooser...` / `* picker unavailable`
 * / `* timed out`（host.go 的 hostPickAnswerWait 超时）。这些要识别出来走降级，
 * 普通错误（读取失败/格式不支持）不能被吞。
 */
describe('isPickerUnavailableError', () => {
  it('recognises "no chooser on this session" errors', () => {
    expect(isPickerUnavailableError(new Error('no file chooser: no desktop portal and GTK\'s GSettings schemas are not installed'))).toBe(true);
    expect(isPickerUnavailableError(new Error("no file chooser: GTK's GSettings schemas are not installed and no desktop portal shows one"))).toBe(true);
    expect(isPickerUnavailableError(new Error('image picker unavailable'))).toBe(true);
    expect(isPickerUnavailableError('file picker unavailable')).toBe(true);
    expect(isPickerUnavailableError(new Error('pickImages timed out'))).toBe(true);
    expect(isPickerUnavailableError(new Error('pickFiles timed out'))).toBe(true);
    expect(isPickerUnavailableError(new Error('bridge timeout: file.pickImages'))).toBe(true);
  });

  it('does not swallow ordinary failures', () => {
    expect(isPickerUnavailableError(new Error('读取所选文件失败（HTTP 500）'))).toBe(false);
    expect(isPickerUnavailableError(new Error('unsupported image format'))).toBe(false);
    expect(isPickerUnavailableError(new Error('选图失败'))).toBe(false);
    expect(isPickerUnavailableError(null)).toBe(false);
    expect(isPickerUnavailableError('')).toBe(false);
  });
});
