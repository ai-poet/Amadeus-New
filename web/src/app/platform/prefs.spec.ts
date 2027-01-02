import { beforeEach, describe, expect, it } from 'vitest';
import { getPrefs, nextSwitchValue, setPrefs } from './prefs';
import { removeStorage, setStorage } from './storage';

describe('nextSwitchValue', () => {
  it('点击设置行按当前值切换，连续点击可恢复原值', () => {
    const enabled = nextSwitchValue(false);
    expect(enabled).toBe(true);
    expect(nextSwitchValue(enabled)).toBe(false);
  });

  it.each([true, false])('开关上报 %s 时直接采用，重复上报也不反转', (value) => {
    const updated = nextSwitchValue(!value, value);
    expect(updated).toBe(value);
    expect(nextSwitchValue(updated, value)).toBe(value);
  });
});

describe('旧版舞台偏好兼容', () => {
  beforeEach(() => {
    removeStorage('appPrefs');
  });

  it('读取旧版引导记录不影响字幕设置，保存字幕设置时保留旧字段', async () => {
    await setStorage('appPrefs', JSON.stringify({ showSubtitles: false, listenHintSeen: true }));
    expect(getPrefs().showSubtitles).toBe(false);

    setPrefs({ showSubtitles: true });
    expect(getPrefs().showSubtitles).toBe(true);
    expect(getPrefs().listenHintSeen).toBe(true);
  });

  it('内心 OS 与记忆来源提示开关默认开启并可持久化切换', () => {
    expect(getPrefs().innerOs).toBe(true);
    expect(getPrefs().memorySources).toBe(true);

    setPrefs({ innerOs: false, memorySources: false });
    expect(getPrefs().innerOs).toBe(false);
    expect(getPrefs().memorySources).toBe(false);
    expect(getPrefs().showSubtitles).toBe(true);

    setPrefs({ innerOs: true, memorySources: true });
    expect(getPrefs().innerOs).toBe(true);
    expect(getPrefs().memorySources).toBe(true);
  });
});
