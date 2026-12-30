import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import type { ClipEndReason, PlayClipOptions } from '@/app/stage';
import {
  createStageVoicePresenceController,
  VOICE_LISTEN_TILT_CLIP,
  VOICE_THINKING_DEBOUNCE_MS,
  VOICE_THINKING_LOOP_CLIP,
  type StageVoicePresenceEngine,
} from './stageVoicePresence';

function makeVoiceEngine(availableClips: string[] = [VOICE_LISTEN_TILT_CLIP, VOICE_THINKING_LOOP_CLIP]) {
  const clipSet = new Set(availableClips);
  let currentClip: string | null = null;
  let onComplete: ((reason: ClipEndReason) => void) | undefined;

  const stopClip = vi.fn(() => {
    if (!currentClip) return;
    const cb = onComplete;
    currentClip = null;
    onComplete = undefined;
    cb?.('stopped');
  });

  const playClip = vi.fn(async (id: string, opts?: PlayClipOptions) => {
    if (!clipSet.has(id)) return false;
    currentClip = id;
    onComplete = opts?.onComplete;
    return true;
  });

  const engine: StageVoicePresenceEngine & {
    playClip: typeof playClip;
    stopClip: typeof stopClip;
    setExternalClip: (id: string | null) => void;
  } = {
    get currentClip() {
      return currentClip;
    },
    hasClip: (id: string) => clipSet.has(id),
    isPlayingClip: () => currentClip !== null,
    playClip,
    stopClip,
    setExternalClip(id: string | null) {
      currentClip = id;
      onComplete = undefined;
    },
  };
  return engine;
}

describe('stageVoicePresence 对话/通话体态控制器（listen_tilt / thinking_loop）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it('awaitingReply 超过 400ms 防抖后播 thinking_loop；400ms 内秒回不闪烁；开口说话瞬间退让', async () => {
    const engine = makeVoiceEngine();
    let recording = false;
    let speaking = false;
    let awaitingReply = false;

    const ctrl = createStageVoicePresenceController({
      getEngine: () => engine,
      isRecording: () => recording,
      isSpeaking: () => speaking,
      isAwaitingReply: () => awaitingReply,
      isReducedMotion: () => false,
      isVisible: () => true,
    });

    // 1. 秒回场景（< 400ms 开口说话）：绝不播 thinking_loop
    awaitingReply = true;
    ctrl.sync();
    vi.advanceTimersByTime(VOICE_THINKING_DEBOUNCE_MS - 50);
    expect(engine.playClip).not.toHaveBeenCalled();

    awaitingReply = false;
    speaking = true;
    ctrl.sync();
    vi.advanceTimersByTime(500);
    expect(engine.playClip).not.toHaveBeenCalled();

    // 2. 等待回复满 400ms：启动 thinking_loop（loop + interruptOnSpeech）
    speaking = false;
    awaitingReply = true;
    ctrl.sync();
    vi.advanceTimersByTime(VOICE_THINKING_DEBOUNCE_MS);
    await Promise.resolve();
    expect(engine.playClip).toHaveBeenCalledTimes(1);
    expect(engine.playClip).toHaveBeenLastCalledWith(
      VOICE_THINKING_LOOP_CLIP,
      expect.objectContaining({ loop: true, interruptOnSpeech: true }),
    );
    expect(ctrl.mode).toBe('thinking');
    expect(ctrl.activeClipId).toBe(VOICE_THINKING_LOOP_CLIP);

    // 3. 首字开口说话：立即 stopClip 让位口型
    speaking = true;
    awaitingReply = false;
    ctrl.sync();
    expect(engine.stopClip).toHaveBeenCalledTimes(1);
    expect(ctrl.mode).toBe('idle');
    expect(ctrl.activeClipId).toBeNull();

    ctrl.dispose();
  });

  it('录音且未静音、未说话、未等回复时播 listen_tilt；静音或说话立即停止；与 thinking_loop 平滑切换', async () => {
    const engine = makeVoiceEngine();
    let recording = false;
    let muted = false;
    let speaking = false;
    let awaitingReply = false;

    const ctrl = createStageVoicePresenceController({
      getEngine: () => engine,
      isRecording: () => recording,
      isMuted: () => muted,
      isSpeaking: () => speaking,
      isAwaitingReply: () => awaitingReply,
      isReducedMotion: () => false,
      isVisible: () => true,
    });

    // 开始录音（未静音）→ 立即播 listen_tilt
    recording = true;
    ctrl.sync();
    await Promise.resolve();
    expect(engine.playClip).toHaveBeenCalledWith(
      VOICE_LISTEN_TILT_CLIP,
      expect.objectContaining({ loop: true, interruptOnSpeech: true }),
    );
    expect(ctrl.mode).toBe('listening');

    // 点静音 → 立即停止 listen_tilt
    muted = true;
    ctrl.sync();
    expect(engine.stopClip).toHaveBeenCalledTimes(1);
    expect(ctrl.mode).toBe('idle');

    // 取消静音 → 恢复 listen_tilt
    muted = false;
    ctrl.sync();
    await Promise.resolve();
    expect(ctrl.mode).toBe('listening');

    // 结束录音进入等待回复 → 停止 listen_tilt，400ms 后进 thinking_loop
    recording = false;
    awaitingReply = true;
    ctrl.sync();
    expect(engine.stopClip).toHaveBeenCalledTimes(2);
    vi.advanceTimersByTime(VOICE_THINKING_DEBOUNCE_MS);
    await Promise.resolve();
    expect(ctrl.mode).toBe('thinking');
    expect(ctrl.activeClipId).toBe(VOICE_THINKING_LOOP_CLIP);

    ctrl.dispose();
  });

  it('manifest 缺 listen_tilt / thinking_loop 时静默降级；专注/唱歌/减动效/外部播片时绝不抢占', async () => {
    const emptyEngine = makeVoiceEngine([]);
    let recording = true;
    let awaitingReply = false;
    const ctrlEmpty = createStageVoicePresenceController({
      getEngine: () => emptyEngine,
      isRecording: () => recording,
      isSpeaking: () => false,
      isAwaitingReply: () => awaitingReply,
      isReducedMotion: () => false,
      isVisible: () => true,
    });

    ctrlEmpty.sync();
    await Promise.resolve();
    expect(emptyEngine.playClip).not.toHaveBeenCalled();
    expect(ctrlEmpty.mode).toBe('idle');

    recording = false;
    awaitingReply = true;
    ctrlEmpty.sync();
    vi.advanceTimersByTime(1000);
    await Promise.resolve();
    expect(emptyEngine.playClip).not.toHaveBeenCalled();
    expect(ctrlEmpty.mode).toBe('idle');
    ctrlEmpty.dispose();

    // 专注、唱歌、减动效、外部 clip 播放中均不触发
    const fullEngine = makeVoiceEngine();
    let focusing = true;
    let emotion: Emotion = 'neutral';
    let reduced = false;
    const ctrlGuarded = createStageVoicePresenceController({
      getEngine: () => fullEngine,
      isRecording: () => true,
      isSpeaking: () => false,
      isAwaitingReply: () => false,
      isFocusing: () => focusing,
      getEmotion: () => emotion,
      isReducedMotion: () => reduced,
      isVisible: () => true,
    });

    ctrlGuarded.sync();
    expect(fullEngine.playClip).not.toHaveBeenCalled();

    focusing = false;
    emotion = 'sing';
    ctrlGuarded.sync();
    expect(fullEngine.playClip).not.toHaveBeenCalled();

    emotion = 'neutral';
    reduced = true;
    ctrlGuarded.sync();
    expect(fullEngine.playClip).not.toHaveBeenCalled();

    reduced = false;
    fullEngine.setExternalClip('pet_react');
    ctrlGuarded.sync();
    expect(fullEngine.playClip).not.toHaveBeenCalled();
    expect(fullEngine.stopClip).not.toHaveBeenCalled();

    ctrlGuarded.dispose();
  });

  it('TogetherView 与 StageView 均已接入 stageVoicePresence（含 TogetherView :emotion-seq 与 @ready）', () => {
    const togetherSfc = readFileSync(new URL('./TogetherView.vue', import.meta.url), 'utf8');
    const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');

    expect(togetherSfc).toContain(':emotion-seq="chat.emotionSeq"');
    expect(togetherSfc).toContain('@ready="onEngineReady"');
    expect(togetherSfc).toContain('createStageVoicePresenceController');
    expect(togetherSfc).toContain('voicePresence.sync()');
    expect(togetherSfc).toContain('voicePresence.dispose()');

    expect(stageSfc).toContain('createStageVoicePresenceController');
    expect(stageSfc).toContain('voicePresence.sync()');
    expect(stageSfc).toContain('voicePresence.dispose()');
  });
});
