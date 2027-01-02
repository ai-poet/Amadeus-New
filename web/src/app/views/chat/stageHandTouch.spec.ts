import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import { stageBus } from '@/app/stage/bus';
import { STAGE_PET_TOUCH_QUOTES } from '@/app/composables/useHandTracking';
import { createStageHandTouchHandler } from './stageHandTouch';

const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
const appShellSfc = readFileSync(new URL('../../AppShell.vue', import.meta.url), 'utf8');

describe('E2 舞台摄像头摸立绘（StageView 集成与触发映射）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    stageBus.engine = null;
    vi.unstubAllGlobals();
    vi.useRealTimers();
  });

  it('pet / stroke 触发 cheer + happy + 红莉栖台词 + 轻音效，4s 淡出并恢复原表情', () => {
    const playMotion = vi.fn(async () => '');
    const resetIdleTimer = vi.fn();
    stageBus.engine = { playMotion, resetIdleTimer } as unknown as NonNullable<typeof stageBus.engine>;

    let emotion: Emotion = 'neutral';
    const setEmotion = vi.fn((e: Emotion) => {
      emotion = e;
    });
    const subtitles: Array<{ text: string; fading: boolean }> = [];
    const ripples: Array<{ x: number; y: number; gesture: string }> = [];
    const playAudio = vi.fn();

    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion,
      setEmotion,
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: (text, fading) => subtitles.push({ text, fading }),
      onRipple: (r) => ripples.push(r),
      playAudio,
      random: () => 0,
      subtitleDurationMs: 4000,
    });

    const res = handler.trigger({ gesture: 'pet', x: 0.5, y: 0.62 });
    expect(res).not.toBeNull();
    expect(res!.motion).toBe('cheer');
    expect(res!.emotion).toBe('happy');
    expect(STAGE_PET_TOUCH_QUOTES.pet).toContain(res!.text);

    expect(playMotion).toHaveBeenCalledWith('cheer');
    expect(resetIdleTimer).toHaveBeenCalledTimes(1);
    expect(setEmotion).toHaveBeenCalledWith('happy');
    expect(emotion).toBe('happy');
    expect(playAudio).toHaveBeenCalledWith('heheh.ogg', { volume: 0.32 });
    expect(ripples).toEqual([{ x: 0.5, y: 0.62, gesture: 'pet' }]);
    expect(subtitles[0]).toEqual({ text: res!.text, fading: false });

    // ~3.55s 进入淡出态，4.0s 清空字幕并恢复原表情 neutral
    vi.advanceTimersByTime(3600);
    expect(subtitles.at(-1)).toEqual({ text: res!.text, fading: true });
    vi.advanceTimersByTime(450);
    expect(subtitles.at(-1)).toEqual({ text: '', fading: false });
    expect(emotion).toBe('neutral');

    // 连续 stroke 触发不重复上一句
    const s1 = handler.trigger({ gesture: 'stroke', x: 0.48, y: 0.6 });
    const s2 = handler.trigger({ gesture: 'stroke', x: 0.55, y: 0.6 });
    expect(s1!.motion).toBe('cheer');
    expect(s2!.motion).toBe('cheer');
    expect(s1!.text).not.toBe(s2!.text);

    handler.dispose();
  });

  it('poke 触发 surprise + angry + 戳一下台词；说话/录音中不覆盖表情也不抢播音效', () => {
    const playMotion = vi.fn(async () => '');
    stageBus.engine = { playMotion } as unknown as NonNullable<typeof stageBus.engine>;

    let emotion: Emotion = 'neutral';
    let speaking = false;
    let recording = false;
    const setEmotion = vi.fn((e: Emotion) => {
      emotion = e;
    });
    const playAudio = vi.fn();
    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion,
      setEmotion,
      isSpeaking: () => speaking,
      isRecording: () => recording,
      onSubtitle: () => {},
      playAudio,
      random: () => 0,
    });

    const hit = handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    expect(hit!.motion).toBe('surprise');
    expect(hit!.emotion).toBe('angry');
    expect(STAGE_PET_TOUCH_QUOTES.poke).toContain(hit!.text);
    expect(playMotion).toHaveBeenCalledWith('surprise');
    expect(playAudio).toHaveBeenCalledWith('what-is-it.ogg', { volume: 0.32 });

    // 正在说话时触发：不改表情、不播 sfx
    speaking = true;
    emotion = 'thinking';
    setEmotion.mockClear();
    playAudio.mockClear();
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    expect(setEmotion).not.toHaveBeenCalled();
    expect(playAudio).not.toHaveBeenCalled();

    // 录音中触发：不播 sfx 避免回声
    speaking = false;
    recording = true;
    handler.trigger({ gesture: 'pet', x: 0.5, y: 0.55 });
    expect(playAudio).not.toHaveBeenCalled();

    handler.dispose();
  });

  it('StageView 接入指尖光点覆盖层、摄像头指示器、bbox 常量与舞台字幕复用', () => {
    expect(stageSfc).toContain('STAGE_SPRITE_BBOX');
    expect(stageSfc).toContain('useHandTracking');
    expect(stageSfc).toContain('createStageHandTouchHandler');
    expect(stageSfc).toContain('stageBus.engine');
    expect(stageSfc).toContain('data-testid="stage-hand-layer"');
    expect(stageSfc).toContain('data-testid="stage-hand-dot"');
    expect(stageSfc).toContain('stage__hand-trail');
    expect(stageSfc).toContain('data-testid="stage-cam-indicator"');
    expect(stageSfc).toContain('摄像头使用中');
    expect(stageSfc).toContain('pointer-events: none');
    expect(stageSfc).toContain('petTouchSubtitle');
    expect(stageSfc).toContain('class="stage__say"');
  });

  it('AppShell 挂载单摄像头协调器并在路由变化时同步给 useHandTracking（含桌宠转发）', () => {
    expect(appShellSfc).toContain('attachHandTrackingCoordinator');
    expect(appShellSfc).toContain('setHandTrackingRoute');
  });

  it('pet/poke/stroke 优先播对应预制片段，连续戳播 arms_crossed，stroke 冷却内不重复 shy_react，缺素材与 reduced-motion 回落 playMotion', async () => {
    let nowMs = 100_000;
    const playClip = vi.fn(async () => true);
    const playMotion = vi.fn(async () => '');
    const resetIdleTimer = vi.fn();
    stageBus.engine = {
      playClip,
      playMotion,
      isPlayingClip: () => false,
      resetIdleTimer,
    } as unknown as NonNullable<typeof stageBus.engine>;

    let emotion: Emotion = 'neutral';
    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      random: () => 0,
      now: () => nowMs,
      pokeRepeatWindowMs: 20_000,
      strokeShyCooldownMs: 20_000,
    });

    // 1. pet → pet_react
    handler.trigger({ gesture: 'pet', x: 0.5, y: 0.62 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenLastCalledWith('pet_react');
    expect(playMotion).not.toHaveBeenCalled();
    expect(resetIdleTimer).toHaveBeenCalledTimes(1);

    // 2. 首次 poke → poke_react
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(2);
    expect(playClip).toHaveBeenLastCalledWith('poke_react');
    expect(playMotion).not.toHaveBeenCalled();

    // 3. 冷却/重复窗口内再次 poke（连续被戳）→ arms_crossed
    nowMs += 5_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(3);
    expect(playClip).toHaveBeenLastCalledWith('arms_crossed');

    // 4. 超过重复窗口后再次 poke → 回到 poke_react
    nowMs += 25_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(4);
    expect(playClip).toHaveBeenLastCalledWith('poke_react');

    // 5. stroke → shy_react；冷却内再次 stroke 不重复播 shy_react（回落 playMotion）
    handler.trigger({ gesture: 'stroke', x: 0.52, y: 0.6 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(5);
    expect(playClip).toHaveBeenLastCalledWith('shy_react');

    nowMs += 5_000;
    playMotion.mockClear();
    handler.trigger({ gesture: 'stroke', x: 0.54, y: 0.6 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(5);
    expect(playMotion).toHaveBeenCalledWith('cheer');

    // 6. 超过 stroke 冷却后可再次播 shy_react
    nowMs += 20_000;
    handler.trigger({ gesture: 'stroke', x: 0.54, y: 0.6 });
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(6);
    expect(playClip).toHaveBeenLastCalledWith('shy_react');

    // 7. prefersReducedMotion 时不调 playClip，全部回落 playMotion
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    playClip.mockClear();
    playMotion.mockClear();
    handler.trigger({ gesture: 'pet', x: 0.5, y: 0.62 });
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    expect(playClip).not.toHaveBeenCalled();
    expect(playMotion).toHaveBeenCalledWith('cheer');
    expect(playMotion).toHaveBeenCalledWith('surprise');

    // 8. 非 reduced-motion 且 playClip 返回 false（无素材/冷却）时回落 playMotion + 表情
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })));
    const playClipFalse = vi.fn(async () => false);
    const playMotionFb = vi.fn(async () => '');
    stageBus.engine = {
      playClip: playClipFalse,
      playMotion: playMotionFb,
      isPlayingClip: () => false,
    } as unknown as NonNullable<typeof stageBus.engine>;
    nowMs += 30_000;
    handler.trigger({ gesture: 'pet', x: 0.5, y: 0.62 });
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.55 });
    await Promise.resolve();
    await Promise.resolve();
    expect(playClipFalse).toHaveBeenCalledWith('pet_react');
    expect(playClipFalse).toHaveBeenCalledWith('poke_react');
    expect(playMotionFb).toHaveBeenCalledWith('cheer');
    expect(playMotionFb).toHaveBeenCalledWith('surprise');

    handler.dispose();
  });

  it('20s 连戳升级：第 1 次 poke_react → 第 2 次 arms_crossed → 第 3 次 angry_react；angry_react 缺失回退 arms_crossed', async () => {
    let nowMs = 200_000;
    const played: string[] = [];
    const playClip = vi.fn(async (id: string) => {
      played.push(id);
      return true;
    });
    const playMotion = vi.fn(async () => '');
    stageBus.engine = {
      playClip,
      playMotion,
      isPlayingClip: () => false,
      hasClip: () => true,
    } as unknown as NonNullable<typeof stageBus.engine>;

    let emotion: Emotion = 'neutral';
    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      random: () => 0,
      now: () => nowMs,
      pokeRepeatWindowMs: 20_000,
    });

    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    nowMs += 4_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    nowMs += 4_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    await Promise.resolve();
    expect(played).toEqual(['poke_react', 'arms_crossed', 'angry_react']);

    // 超过 20s 归零回到 poke_react
    nowMs += 25_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    await Promise.resolve();
    expect(played).toEqual(['poke_react', 'arms_crossed', 'angry_react', 'poke_react']);

    // manifest 缺失 angry_react 时，第 3 连戳静默回落 arms_crossed
    const playedFallback: string[] = [];
    stageBus.engine = {
      playClip: vi.fn(async (id: string) => {
        if (id === 'angry_react') return false;
        playedFallback.push(id);
        return true;
      }),
      playMotion,
      isPlayingClip: () => false,
      hasClip: (id: string) => id !== 'angry_react',
    } as unknown as NonNullable<typeof stageBus.engine>;
    nowMs += 30_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    nowMs += 3_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    nowMs += 3_000;
    handler.trigger({ gesture: 'poke', x: 0.5, y: 0.5 });
    await Promise.resolve();
    expect(playedFallback).toEqual(['poke_react', 'arms_crossed', 'arms_crossed']);

    handler.dispose();
  });

  it('StageView 右键互动菜单、enableWindowTransitions、call_ring CSS 扫光、圣诞飘雪与 StageSettingsView 闲时开关接线', () => {
    const settingsSfc = readFileSync(new URL('../tools/StageSettingsView.vue', import.meta.url), 'utf8');
    expect(stageSfc).toContain('@contextmenu.prevent="openStageContextMenu"');
    expect(stageSfc).toContain('data-testid="stage-context-menu"');
    expect(stageSfc).toContain('data-testid="stage-menu-pet"');
    expect(stageSfc).toContain('data-testid="stage-menu-poke"');
    expect(stageSfc).toContain(':enable-window-transitions="true"');
    expect(stageSfc).toContain('stage-call-ring-sweep');
    expect(stageSfc).toContain('data-testid="stage-christmas-snow"');
    expect(settingsSfc).toContain('闲时小动作');
    expect(settingsSfc).toContain('idleAmbient');
    expect(settingsSfc).not.toContain('enable-window-transitions');
  });

  it('汇总接管首击字幕计时器，不叠加音效，最后恢复原表情', () => {
    let emotion: Emotion = 'neutral';
    const onSubtitle = vi.fn();
    const playAudio = vi.fn();
    const handler = createStageHandTouchHandler({
      getEmotion: () => emotion, setEmotion: e => { emotion = e; },
      isSpeaking: () => false, isRecording: () => false, onSubtitle, playAudio,
    });
    handler.trigger({ gesture: 'pet', x: 0.5, y: 0.2 });
    vi.advanceTimersByTime(2000);
    handler.summarize({ gesture: 'pet', zone: 'head', count: 3, startedAt: 0, endedAt: 2000,
      emotion: 'embarrassed', motion: 'cheer', clip: 'shy_react', fallbackClips: [], text: '头发乱了啦' });
    vi.advanceTimersByTime(2000);
    expect(onSubtitle).toHaveBeenLastCalledWith('头发乱了啦', false);
    expect(emotion).toBe('embarrassed');
    expect(playAudio).toHaveBeenCalledOnce();
    vi.advanceTimersByTime(2000);
    expect(onSubtitle).toHaveBeenLastCalledWith('', false);
    expect(emotion).toBe('neutral');
    handler.dispose();
  });
});
