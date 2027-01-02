import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { setPrefs } from '@/app/platform/prefs';
import { removeStorage } from '@/app/platform/storage';
import type { Emotion } from '@/app/services/websocket/types';
import { runSessionResets } from '@/app/stores/sessionReset';
import { useListenAlongStore } from '@/app/stores/listenAlong';
import {
  computeListenBeatIntervalMs,
  createListenAlongState,
  createStageListenAlongVisualHandler,
  LISTEN_ALONG_ACTIVE_HINT,
  LISTEN_BEAT_DEFAULT_INTERVAL_MS,
  LISTEN_BEAT_MAX_INTERVAL_MS,
  LISTEN_BEAT_MIN_INTERVAL_MS,
  LISTEN_LINE_COOLDOWN_MS,
  markBeat,
  pauseSession,
  planListenBeat,
  resumeSession,
  startSession,
  stopSession,
  type ListenBeatClip,
} from './listenAlong';

describe('B1 陪听纯逻辑与状态仓库（listenAlong）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2027, 0, 2, 20, 0, 0, 0));
    removeStorage('appPrefs');
    setActivePinia(createPinia());
  });

  afterEach(() => {
    useListenAlongStore().reset();
    vi.unstubAllGlobals();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('节拍间隔：有曲目时长时映射到 6–10 秒区间，无时长元数据时采用固定低速间隔', () => {
    expect(computeListenBeatIntervalMs(undefined)).toBe(LISTEN_BEAT_DEFAULT_INTERVAL_MS);
    expect(computeListenBeatIntervalMs(null)).toBe(LISTEN_BEAT_DEFAULT_INTERVAL_MS);
    expect(computeListenBeatIntervalMs(0)).toBe(LISTEN_BEAT_DEFAULT_INTERVAL_MS);

    for (const durSec of [30, 90, 180, 240, 360, 600]) {
      const iv = computeListenBeatIntervalMs(durSec * 1000);
      expect(iv).toBeGreaterThanOrEqual(LISTEN_BEAT_MIN_INTERVAL_MS);
      expect(iv).toBeLessThanOrEqual(LISTEN_BEAT_MAX_INTERVAL_MS);
    }
    expect(LISTEN_ALONG_ACTIVE_HINT).toContain('不会太吵');
  });

  it('开关关闭时 startSession 不生效、完全安静且不产生节拍与 timer', () => {
    const s0 = createListenAlongState();
    const sOff = startSession(s0, {
      trackId: 't1',
      trackName: 'Gate of Steiner',
      durationMs: 210_000,
      now: 1000,
      enabled: false,
    });
    expect(sOff.active).toBe(false);
    expect(sOff.nextBeatAt).toBeNull();
    expect(planListenBeat(sOff, 9000, { enabled: false }).due).toBe(false);

    // Store 层：偏好关闭时 startSession 返回 false，零 timer
    setPrefs({ listenAlong: false });
    const store = useListenAlongStore();
    expect(store.startSession({ trackId: 't1', trackName: 'Gate of Steiner', now: 1000 })).toBe(false);
    expect(store.active).toBe(false);
    expect(store.hasPendingTimer()).toBe(false);
    expect(vi.getTimerCount()).toBe(0);
  });

  it('假钟推进：连续两次不重复同动作、台词冷却 ≥50s 不刷屏且不重复同句', () => {
    let seq = 0;
    const deterministicRandom = () => {
      seq = (seq + 1) % 7;
      return seq / 7;
    };

    let state = startSession(createListenAlongState(), {
      trackId: 't-lofi',
      trackName: 'Lab Night Lo-Fi',
      durationMs: 224_000, // 224000 / 28 = 8000ms
      now: 0,
    });
    expect(state.active).toBe(true);
    expect(state.beatIndex).toBe(0);
    expect(state.nextBeatAt).toBe(8_000);

    const clips: Array<ListenBeatClip | null> = [];
    const lines: Array<{ at: number; text: string }> = [];

    // 模拟 3 分钟连续听歌（每 8s 一拍）
    for (let t = 8_000; t <= 184_000; t += 8_000) {
      const res = markBeat(state, t, { random: deterministicRandom });
      state = res.state;
      expect(res.plan.due).toBe(true);
      expect(res.plan.intervalMs).toBe(8_000);
      expect(res.plan.nextAt).toBe(t + 8_000);

      if (clips.length > 0 && res.plan.clip && clips.at(-1)) {
        expect(res.plan.clip).not.toBe(clips.at(-1));
      }
      clips.push(res.plan.clip);

      if (res.plan.line) {
        if (lines.length > 0) {
          const prev = lines.at(-1)!;
          expect(t - prev.at).toBeGreaterThanOrEqual(LISTEN_LINE_COOLDOWN_MS);
          expect(res.plan.line).not.toBe(prev.text);
        }
        lines.push({ at: t, text: res.plan.line });
      }
    }

    // 3 分钟内台词最多 4 句（每 ≥50s 至多一句），绝不刷屏
    expect(lines.length).toBeGreaterThanOrEqual(2);
    expect(lines.length).toBeLessThanOrEqual(4);
    expect(state.beatIndex).toBe(23);

    // 节拍防连播：距离上一拍不足 8s 时拒绝触发
    const tooSoon = planListenBeat(state, 184_000 + 3_000, { random: deterministicRandom });
    expect(tooSoon.due).toBe(false);
    expect(tooSoon.blockedBy).toBe('cooldown');
    expect(tooSoon.nextAt).toBe(184_000 + 8_000);
  });

  it('正在说话 / 通话 / 录音 / 专注 / 静音时绝不打断；缺失片段与 reducedMotion 回退表情与视线', () => {
    const active = startSession(createListenAlongState(), {
      trackId: 't2',
      trackName: 'Hacking to the Gate',
      now: 10_000,
    });

    for (const [flag, expectedReason] of [
      [{ speaking: true }, 'speaking'],
      [{ inCall: true }, 'in_call'],
      [{ recording: true }, 'recording'],
      [{ focusing: true }, 'focusing'],
      [{ muted: true }, 'muted'],
    ] as const) {
      const p = planListenBeat(active, 18_000, flag);
      expect(p.due).toBe(false);
      expect(p.blockedBy).toBe(expectedReason);
      expect(p.clip).toBeNull();
      expect(p.line).toBeUndefined();
    }

    // 圣诞皮肤等无片段场景（hasClip 全 false）回退 clip=null + 表情/视线
    const noClip = planListenBeat(active, 18_000, {
      hasClip: () => false,
      random: () => 0.1,
    });
    expect(noClip.due).toBe(true);
    expect(noClip.clip).toBeNull();
    expect(['happy', 'normal', 'blush']).toContain(noClip.emotion);
    expect(['left', 'center', 'right']).toContain(noClip.fallbackGaze);

    // reducedMotion 同样不播片段，优雅回退表情/视线
    const reduced = planListenBeat(active, 18_000, {
      reducedMotion: true,
      random: () => 0.5,
    });
    expect(reduced.due).toBe(true);
    expect(reduced.clip).toBeNull();
  });

  it('状态流转：开始 / 暂停 / 恢复 / 切歌 / 离页 / 锁屏 / 来电 / 专注 / 静音 / 关闭开关 / 登出，停止与暂停后零残留 timer', () => {
    let now = 1_000;
    const store = useListenAlongStore();
    store.configureClock({ now: () => now, random: () => 0.25 });

    // 1. 开始陪听 -> 建立单一定时器，假钟推进触发一拍
    expect(store.startSession({ trackId: 'a', trackName: 'Song A', durationMs: 224_000, now })).toBe(true);
    expect(store.active).toBe(true);
    expect(store.paused).toBe(false);
    expect(store.hasPendingTimer()).toBe(true);

    now += 8_000;
    vi.advanceTimersByTime(8_000);
    expect(store.beatIndex).toBe(1);
    expect(store.latestPlan?.due).toBe(true);
    expect(store.hasPendingTimer()).toBe(true);

    // 2. 锁屏/来电/专注/静音暂停 -> 立刻清 timer，假钟推进不再触发
    for (const reason of ['lock-screen', 'incoming-call', 'focus', 'muted'] as const) {
      store.pauseSession(reason, now);
      expect(store.paused).toBe(true);
      expect(store.state.pauseReason).toBe(reason);
      expect(store.hasPendingTimer()).toBe(false);
      expect(vi.getTimerCount()).toBe(0);

      const beatsBefore = store.beatIndex;
      now += 20_000;
      vi.advanceTimersByTime(20_000);
      expect(store.beatIndex).toBe(beatsBefore);

      store.resumeSession(now);
      expect(store.paused).toBe(false);
      expect(store.hasPendingTimer()).toBe(true);
    }

    // 3. 切歌 -> 更新 trackId、beatIndex 归零并保持不刷屏
    expect(store.startSession({ trackId: 'b', trackName: 'Song B', now })).toBe(true);
    expect(store.trackId).toBe('b');
    expect(store.beatIndex).toBe(0);

    // 4. 离页停止 -> active=false, endedAt 记录, 零 timer 残留
    store.stopSession('leave-page', now);
    expect(store.active).toBe(false);
    expect(store.endedAt).toBe(now);
    expect(store.state.stopReason).toBe('leave-page');
    expect(store.hasPendingTimer()).toBe(false);
    expect(vi.getTimerCount()).toBe(0);

    now += 60_000;
    vi.advanceTimersByTime(60_000);
    expect(store.beatIndex).toBe(0);

    // 5. 关闭偏好开关 -> 运行中会话自动停止且零 timer
    expect(store.startSession({ trackId: 'c', trackName: 'Song C', now })).toBe(true);
    expect(store.hasPendingTimer()).toBe(true);
    setPrefs({ listenAlong: false });
    expect(store.active).toBe(false);
    expect(store.state.stopReason).toBe('prefs-disabled');
    expect(store.hasPendingTimer()).toBe(false);
    expect(vi.getTimerCount()).toBe(0);

    // 6. 恢复开关后登出/换号 -> runSessionResets 自动停止并清 timer
    setPrefs({ listenAlong: true });
    expect(store.startSession({ trackId: 'd', trackName: 'Song D', now })).toBe(true);
    runSessionResets();
    expect(store.active).toBe(false);
    expect(store.state.stopReason).toBe('logout');
    expect(store.hasPendingTimer()).toBe(false);
    expect(vi.getTimerCount()).toBe(0);

    // 纯函数 pause/resume/stop 边界验证
    const pureActive = startSession(createListenAlongState(), { trackId: 'p', trackName: 'Pure', now: 100 });
    const purePaused = pauseSession(pureActive, 'focus', 200);
    expect(purePaused.paused).toBe(true);
    expect(purePaused.nextBeatAt).toBeNull();
    const pureResumed = resumeSession(purePaused, 300, true);
    expect(pureResumed.paused).toBe(false);
    expect(pureResumed.nextBeatAt).toBe(300 + LISTEN_BEAT_DEFAULT_INTERVAL_MS);
    const pureStopped = stopSession(pureResumed, 'manual', 400);
    expect(pureStopped.active).toBe(false);
    expect(pureStopped.endedAt).toBe(400);
  });

  it('严守边界：整个陪听过程不发起网络请求、不调 TTS、不访问麦克风与 Web Audio', () => {
    const fetchSpy = vi.fn();
    const getUserMediaSpy = vi.fn();
    const audioContextSpy = vi.fn();
    const speechSpeakSpy = vi.fn();

    vi.stubGlobal('fetch', fetchSpy);
    vi.stubGlobal('AudioContext', audioContextSpy);
    vi.stubGlobal('speechSynthesis', { speak: speechSpeakSpy, cancel: vi.fn() });
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: getUserMediaSpy },
    });

    let now = 0;
    const store = useListenAlongStore();
    store.configureClock({ now: () => now, random: () => 0.3 });

    store.startSession({ trackId: 'safe-1', trackName: 'Silent Beat', now });
    for (let i = 0; i < 8; i += 1) {
      now += 8_000;
      vi.advanceTimersByTime(8_000);
    }
    store.stopSession('manual', now);

    expect(store.beatIndex).toBe(8);
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(getUserMediaSpy).not.toHaveBeenCalled();
    expect(audioContextSpy).not.toHaveBeenCalled();
    expect(speechSpeakSpy).not.toHaveBeenCalled();
  });

  it('舞台端视觉控制器：有片段播片段、缺片段回退表情/视线、偶发台词仅走字幕且 dispose 清空 timer', async () => {
    const playClip = vi.fn(async (id: string) => id === 'idle_hum');
    const playMotion = vi.fn(async () => '');
    const setAmbientGaze = vi.fn(() => true);
    let emotion: Emotion = 'neutral';
    const setEmotion = vi.fn((e: Emotion) => {
      emotion = e;
    });
    const subtitles: Array<{ text: string; fading: boolean }> = [];

    const visual = createStageListenAlongVisualHandler({
      getEngine: () => ({
        playClip,
        playMotion,
        hasClip: (id) => id === 'idle_hum',
        isPlayingClip: () => false,
      }),
      getGazeController: () => ({ setAmbientGaze }),
      getEmotion: () => emotion,
      setEmotion,
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: (text, fading) => subtitles.push({ text, fading }),
      reducedMotion: () => false,
      subtitleDurationMs: 4_000,
    });

    // 1. 片段存在 -> 播放 idle_hum + 字幕淡出
    visual.applyBeat({
      due: true,
      clip: 'idle_hum',
      fallbackGaze: 'left',
      emotion: 'normal',
      line: '这首的节拍挺舒服的。',
      nextAt: 16_000,
      intervalMs: 8_000,
    });
    expect(playClip).toHaveBeenCalledWith('idle_hum');
    expect(subtitles.at(-1)).toEqual({ text: '这首的节拍挺舒服的。', fading: false });
    vi.advanceTimersByTime(4_000);
    expect(subtitles.at(-1)).toEqual({ text: '', fading: false });

    // 2. winking 片段缺失 -> 回退 playMotion('wink') + 表情 winking + 视线
    visual.applyBeat({
      due: true,
      clip: 'winking',
      fallbackGaze: 'right',
      emotion: 'blush',
      nextAt: 24_000,
      intervalMs: 8_000,
    });
    expect(playMotion).toHaveBeenCalledWith('wink');
    expect(emotion).toBe('winking');
    expect(setAmbientGaze).toHaveBeenCalledWith('right');

    // 3. dispose 立刻清掉字幕与恢复原表情，零 timer 残留
    visual.dispose();
    expect(emotion).toBe('neutral');
    expect(vi.getTimerCount()).toBe(0);
  });
});
