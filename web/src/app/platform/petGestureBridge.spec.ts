import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { isMotionAction, MOTION_ACTIONS } from '@/app/stage/types';
import { stageBus } from '@/app/stage/bus';
import { onNsgoEvent } from './nsgo';
import {
  PET_GESTURE_CLIP,
  PET_GESTURE_MOTION,
  playPetGestureMotion,
  resetPetGestureStreakForTests,
  type PetQuickActionPayload,
} from './nsgoDesktopBridge';

const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

describe('2-3 桌宠手势 pet.quickAction(gesture)', () => {
  afterEach(() => {
    stageBus.engine = null;
    resetPetGestureStreakForTests();
    delete (globalThis as Record<string, unknown>).__AMADEUS_NATIVE__;
    vi.unstubAllGlobals();
  });

  it('chosen motions are real functions of the 22-action stage vocabulary (pet -> cheer, poke -> surprise)', () => {
    expect(MOTION_ACTIONS).toHaveLength(22);
    expect(PET_GESTURE_MOTION.pet).toBe('cheer');
    expect(PET_GESTURE_MOTION.poke).toBe('surprise');
    for (const action of Object.values(PET_GESTURE_MOTION)) {
      expect(isMotionAction(action)).toBe(true);
    }
  });

  it('calls stage engine.playMotion when the stage is mounted', () => {
    const playMotion = vi.fn(async () => '');
    const engine = { playMotion } as unknown as NonNullable<typeof stageBus.engine>;
    stageBus.engine = engine;

    expect(playPetGestureMotion('pet')).toBe(true);
    expect(playMotion).toHaveBeenCalledWith('cheer');
    expect(playPetGestureMotion('poke')).toBe(true);
    expect(playMotion).toHaveBeenCalledWith('surprise');
  });

  it('silently ignores gestures when the stage is not mounted (main window closed / engine null)', () => {
    expect(stageBus.engine).toBeNull();
    expect(() => playPetGestureMotion('pet')).not.toThrow();
    expect(playPetGestureMotion('pet')).toBe(false);
    // 未知手势、空 gesture、engine 抛错都只忽略，不向外抛。
    expect(playPetGestureMotion('unknown')).toBe(false);
    expect(playPetGestureMotion(undefined)).toBe(false);
    const broken = { playMotion: vi.fn(() => { throw new Error('boom'); }) };
    expect(playPetGestureMotion('poke', broken)).toBe(false);
    const rejected = { playMotion: vi.fn(() => Promise.reject(new Error('nope'))) };
    expect(() => playPetGestureMotion('pet', rejected)).not.toThrow();
    expect(playPetGestureMotion('pet', rejected)).toBe(true);
  });

  it('AppShell listens to pet.quickAction gesture events and routes them to playPetGestureMotion', () => {
    const listeners = new Map<string, Set<(e: unknown) => void>>();
    const win = {
      addEventListener(type: string, fn: (e: unknown) => void) {
        if (!listeners.has(type)) listeners.set(type, new Set());
        listeners.get(type)!.add(fn);
      },
      removeEventListener(type: string, fn: (e: unknown) => void) {
        listeners.get(type)?.delete(fn);
      },
      dispatch(type: string, event: unknown) {
        for (const fn of listeners.get(type) ?? []) fn(event);
      },
    };
    vi.stubGlobal('window', win);

    // Same wiring AppShell uses: onNsgoEvent('pet.quickAction') -> action==='gesture' -> playPetGestureMotion.
    const received: PetQuickActionPayload[] = [];
    const playMotion = vi.fn(async () => '');
    stageBus.engine = { playMotion } as unknown as NonNullable<typeof stageBus.engine>;
    const off = onNsgoEvent<PetQuickActionPayload>('pet.quickAction', (ev) => {
      if (ev?.action === 'gesture') playPetGestureMotion(ev.gesture);
      received.push(ev);
    });
    win.dispatch('message', {
      data: JSON.stringify({ event: 'pet.quickAction', data: { action: 'gesture', gesture: 'pet' } }),
    });
    off();
    expect(received).toEqual([{ action: 'gesture', gesture: 'pet' }]);
    expect(playMotion).toHaveBeenCalledWith('cheer');

    // The real AppShell.vue carries the same branch.
    expect(appShell).toContain("ev.action === 'gesture'");
    expect(appShell).toContain('playPetGestureMotion(ev.gesture)');
  });

  it('pet 与 poke 手势在支持 playClip 的引擎上分别优先播 pet_react / poke_react 且不重复调 playMotion', async () => {
    expect(PET_GESTURE_CLIP.pet).toBe('pet_react');
    expect(PET_GESTURE_CLIP.poke).toBe('poke_react');
    const playClip = vi.fn(async () => true);
    const playMotion = vi.fn(async () => '');
    const engine = { playClip, playMotion, isPlayingClip: () => false } as unknown as NonNullable<
      typeof stageBus.engine
    >;
    stageBus.engine = engine;

    expect(playPetGestureMotion('pet')).toBe(true);
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(1);
    expect(playClip).toHaveBeenLastCalledWith('pet_react');
    expect(playMotion).not.toHaveBeenCalled();

    expect(playPetGestureMotion('poke')).toBe(true);
    await Promise.resolve();
    expect(playClip).toHaveBeenCalledTimes(2);
    expect(playClip).toHaveBeenLastCalledWith('poke_react');
    expect(playMotion).not.toHaveBeenCalled();
  });

  it('prefersReducedMotion 下 pet/poke 手势不播片段；playClip 返回 false 时回落 playMotion', async () => {
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    const playClip = vi.fn(async () => true);
    const playMotion = vi.fn(async () => '');
    const engine = { playClip, playMotion, isPlayingClip: () => false } as unknown as NonNullable<
      typeof stageBus.engine
    >;

    expect(playPetGestureMotion('pet', engine)).toBe(true);
    expect(playPetGestureMotion('poke', engine)).toBe(true);
    expect(playClip).not.toHaveBeenCalled();
    expect(playMotion).toHaveBeenCalledWith('cheer');
    expect(playMotion).toHaveBeenCalledWith('surprise');

    // 取消 reduced-motion，模拟 playClip 返回 false（无素材/冷却）→ 优雅回落 playMotion
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: false })));
    const playClipMiss = vi.fn(async () => false);
    const playMotionFallback = vi.fn(async () => '');
    expect(
      playPetGestureMotion('pet', {
        playClip: playClipMiss,
        playMotion: playMotionFallback,
        isPlayingClip: () => false,
      }),
    ).toBe(true);
    expect(
      playPetGestureMotion('poke', {
        playClip: playClipMiss,
        playMotion: playMotionFallback,
        isPlayingClip: () => false,
      }),
    ).toBe(true);
    await Promise.resolve();
    await Promise.resolve();
    expect(playClipMiss).toHaveBeenCalledWith('pet_react');
    expect(playClipMiss).toHaveBeenCalledWith('poke_react');
    expect(playMotionFallback).toHaveBeenCalledWith('cheer');
    expect(playMotionFallback).toHaveBeenCalledWith('surprise');
  });

  it('20s 窗口内桌宠连戳升级：1 次 poke_react → 2 次 arms_crossed → 3 次 angry_react；缺 angry_react 回退 arms_crossed', async () => {
    let nowMs = 500_000;
    const played: string[] = [];
    const engine = {
      playClip: vi.fn(async (id: string) => {
        played.push(id);
        return true;
      }),
      playMotion: vi.fn(async () => ''),
      isPlayingClip: () => false,
      hasClip: () => true,
    };

    playPetGestureMotion('poke', engine, { now: () => nowMs });
    nowMs += 4_000;
    playPetGestureMotion('poke', engine, { now: () => nowMs });
    nowMs += 4_000;
    playPetGestureMotion('poke', engine, { now: () => nowMs });
    await Promise.resolve();
    expect(played).toEqual(['poke_react', 'arms_crossed', 'angry_react']);

    // 超过 20s 窗口重置
    nowMs += 25_000;
    playPetGestureMotion('poke', engine, { now: () => nowMs });
    await Promise.resolve();
    expect(played).toEqual(['poke_react', 'arms_crossed', 'angry_react', 'poke_react']);

    // 无 angry_react 时第 3 连戳回退 arms_crossed
    const playedFallback: string[] = [];
    const engNoAngry = {
      playClip: vi.fn(async (id: string) => {
        playedFallback.push(id);
        return true;
      }),
      playMotion: vi.fn(async () => ''),
      isPlayingClip: () => false,
      hasClip: (id: string) => id !== 'angry_react',
    };
    playPetGestureMotion('poke', engNoAngry, { now: () => nowMs });
    nowMs += 3_000;
    playPetGestureMotion('poke', engNoAngry, { now: () => nowMs });
    nowMs += 3_000;
    playPetGestureMotion('poke', engNoAngry, { now: () => nowMs });
    await Promise.resolve();
    expect(playedFallback).toEqual(['poke_react', 'arms_crossed', 'arms_crossed']);
  });
});
