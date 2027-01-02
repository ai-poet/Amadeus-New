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

  it('A3 日记、C3 小日报与 A8 语音胶囊开关默认开启并可持久化切换', () => {
    expect(getPrefs().diary).toBe(true);
    expect(getPrefs().dailyGazette).toBe(true);
    expect(getPrefs().voiceCapsule).toBe(true);

    setPrefs({ diary: false, dailyGazette: false, voiceCapsule: false });
    expect(getPrefs().diary).toBe(false);
    expect(getPrefs().dailyGazette).toBe(false);
    expect(getPrefs().voiceCapsule).toBe(false);
    expect(getPrefs().showSubtitles).toBe(true);

    setPrefs({ diary: true, dailyGazette: true, voiceCapsule: true });
    expect(getPrefs().diary).toBe(true);
    expect(getPrefs().dailyGazette).toBe(true);
    expect(getPrefs().voiceCapsule).toBe(true);
  });

  it('B3 留言条与 B4 纪念日轻提醒开关默认开启并可持久化切换', () => {
    expect(getPrefs().letters).toBe(true);
    expect(getPrefs().anniversaryReminders).toBe(true);

    setPrefs({ letters: false, anniversaryReminders: false });
    expect(getPrefs().letters).toBe(false);
    expect(getPrefs().anniversaryReminders).toBe(false);

    setPrefs({ letters: true, anniversaryReminders: true });
    expect(getPrefs().letters).toBe(true);
    expect(getPrefs().anniversaryReminders).toBe(true);
  });

  it('B1 陪听开关 listenAlong 默认开启、兼容旧存档并可持久化切换', async () => {
    await setStorage('appPrefs', JSON.stringify({ showSubtitles: true }));
    expect(getPrefs().listenAlong).toBe(true);

    setPrefs({ listenAlong: false });
    expect(getPrefs().listenAlong).toBe(false);

    setPrefs({ listenAlong: true });
    expect(getPrefs().listenAlong).toBe(true);
  });

  it('记忆回扣、小事与好感信任展示默认开启、兼容旧存档并可持久化切换', async () => {
    await setStorage('appPrefs', JSON.stringify({ showSubtitles: true }));
    expect(getPrefs().memoryCallback).toBe(true);
    expect(getPrefs().smallThings).toBe(true);
    expect(getPrefs().relationship).toBe(true);

    setPrefs({ memoryCallback: false, smallThings: false, relationship: false });
    expect(getPrefs().memoryCallback).toBe(false);
    expect(getPrefs().smallThings).toBe(false);
    expect(getPrefs().relationship).toBe(false);

    setPrefs({ memoryCallback: true, smallThings: true, relationship: true });
    expect(getPrefs().memoryCallback).toBe(true);
    expect(getPrefs().smallThings).toBe(true);
    expect(getPrefs().relationship).toBe(true);
  });
});
