import { existsSync, readFileSync, statSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { EMOTIONS } from '@/app/services/websocket/types';
import { playSfxAudio, stopSfx } from '@/app/services/audio/sfx';
import {
  GREETING_IDS,
  GREETING_LINES,
  JAVA_MOOD_TO_EMOTION,
  VOICE_LINES,
  pickGreetingLine,
  playLine,
  resetGreetingState,
} from './guestGreeting';

const AUDIO_DIR = new URL('../assets/audio/', import.meta.url);
const AUDIO_MANIFEST = JSON.parse(readFileSync(new URL('manifest.json', AUDIO_DIR), 'utf8')) as {
  assets: Record<string, { file: string; bytes: number; note: string }>;
};
const SPRITE_MANIFEST = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
) as {
  emotionMap: Record<string, string | string[]>;
  expressions: Record<string, unknown>;
};

describe('guestGreeting 本地语音素材与问候逻辑', () => {
  beforeEach(() => {
    resetGreetingState();
  });

  afterEach(() => {
    stopSfx();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('包含完整的 45 条语音记录，ID 唯一，文案非空，文件名统一 kebab-case .ogg 且文件与 manifest 完整存在', () => {
    expect(VOICE_LINES).toHaveLength(45);

    const ids = new Set(VOICE_LINES.map((line) => line.id));
    expect(ids.size).toBe(45);

    const manifestByFile = new Map(
      Object.values(AUDIO_MANIFEST.assets).map((entry) => [entry.file, entry]),
    );

    for (const line of VOICE_LINES) {
      expect(line.text.trim().length, line.id).toBeGreaterThan(0);
      expect(line.file, line.id).toMatch(/^[a-z0-9]+(?:-[a-z0-9]+)*\.ogg$/);

      const fileUrl = new URL(line.file, AUDIO_DIR);
      expect(existsSync(fileUrl), `缺失音频文件 ${line.file}`).toBe(true);

      const manifestEntry = manifestByFile.get(line.file);
      expect(manifestEntry, `manifest 缺少 ${line.file}`).toBeDefined();
      expect(manifestEntry?.bytes).toBe(statSync(fileUrl).size);
    }
  });

  it('所有 Java Mood 映射与 45 条语音的 emotion 均为合法 Emotion 且可映射到立绘表情', () => {
    const emotionSet = new Set<string>(EMOTIONS);

    expect(JAVA_MOOD_TO_EMOTION).toEqual({
      HAPPY: 'happy',
      PISSED: 'angry',
      ANNOYED: 'silly',
      ANGRY: 'angry',
      BLUSH: 'embarrassed',
      SIDE: 'confident',
      SAD: 'sad',
      NORMAL: 'neutral',
      SLEEPY: 'sleepy',
      WINKING: 'winking',
      DISAPPOINTED: 'sad',
      INDIFFERENT: 'cool',
      SIDED_PLEASANT: 'relaxed',
      SIDED_WORRIED: 'confused',
    });

    for (const [mood, emotion] of Object.entries(JAVA_MOOD_TO_EMOTION)) {
      expect(emotionSet.has(emotion), mood).toBe(true);
      const raw = SPRITE_MANIFEST.emotionMap[emotion];
      const exprs = Array.isArray(raw) ? raw : [raw];
      expect(exprs.length, `${mood} -> ${emotion}`).toBeGreaterThan(0);
      for (const expr of exprs) {
        expect(SPRITE_MANIFEST.expressions[expr], `${emotion} -> ${expr}`).toBeDefined();
      }
    }

    for (const line of VOICE_LINES) {
      expect(emotionSet.has(line.emotion), line.id).toBe(true);
      const raw = SPRITE_MANIFEST.emotionMap[line.emotion];
      const exprs = Array.isArray(raw) ? raw : [raw];
      expect(exprs.length, `${line.id} -> ${line.emotion}`).toBeGreaterThan(0);
      for (const expr of exprs) {
        expect(SPRITE_MANIFEST.expressions[expr], `${line.id} -> ${expr}`).toBeDefined();
      }
    }
  });

  it('pickGreetingLine 每次都在 4 条问候类台词中随机选择（不再固定 HELLO）', () => {
    expect(GREETING_LINES.map((l) => l.id).sort()).toEqual([...GREETING_IDS].sort());

    const picks = [0, 0.25, 0.5, 0.75, 0.99].map((r) => pickGreetingLine(() => r));
    expect(picks[0]).toEqual({ id: 'HELLO', file: 'hello.ogg', text: '你好。', emotion: 'happy' });
    expect(picks[4]).toBe(GREETING_LINES[GREETING_LINES.length - 1]);
    for (const line of picks) {
      expect(GREETING_IDS).toContain(line.id);
    }
    expect(new Set(picks.map((l) => l.id)).size).toBe(4);
  });

  it('playLine 在音频自然播完、被 stopSfx 中断或自动播放被浏览器拦截时均正常 resolve', async () => {
    class MockAudio {
      static instances: MockAudio[] = [];
      loop = false;
      volume = 1;
      paused = false;
      private listeners = new Map<string, Set<() => void>>();
      playImpl: () => Promise<void> = () => Promise.resolve();

      constructor(public src: string) {
        MockAudio.instances.push(this);
      }

      addEventListener(type: string, fn: () => void) {
        const set = this.listeners.get(type) ?? new Set();
        set.add(fn);
        this.listeners.set(type, set);
      }

      removeEventListener(type: string, fn: () => void) {
        this.listeners.get(type)?.delete(fn);
      }

      emit(type: string) {
        for (const fn of [...(this.listeners.get(type) ?? [])]) fn();
      }

      play() {
        return this.playImpl();
      }

      pause() {
        this.paused = true;
      }
    }

    vi.stubGlobal('Audio', MockAudio);

    const hello = pickGreetingLine();

    // 1. 正常播放直至 ended
    const p1 = playLine(hello);
    expect(MockAudio.instances).toHaveLength(1);
    let done1 = false;
    void p1.then(() => { done1 = true; });
    await Promise.resolve();
    expect(done1).toBe(false);
    MockAudio.instances[0].emit('ended');
    await p1;
    expect(done1).toBe(true);

    // 2. 播放中被 stopSfx 中断
    const p2 = playLine(hello);
    expect(MockAudio.instances).toHaveLength(2);
    stopSfx();
    await p2;
    expect(MockAudio.instances[1].paused).toBe(true);

    // 3. 自动播放被浏览器策略拒绝（play() reject）时静默 resolve，不抛错
    class BlockedAudio extends MockAudio {
      override play() {
        return Promise.reject(new Error('NotAllowedError'));
      }
    }
    vi.stubGlobal('Audio', BlockedAudio);
    const p3 = playLine(hello);
    await expect(p3).resolves.toBeUndefined();

    // 4. 找不到文件时返回 null 并触发 onEnded
    const onEnded = vi.fn();
    expect(playSfxAudio('does-not-exist.ogg', { onEnded })).toBeNull();
    expect(onEnded).toHaveBeenCalledOnce();
  });
});
