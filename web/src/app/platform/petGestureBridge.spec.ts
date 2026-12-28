import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { isMotionAction, MOTION_ACTIONS } from '@/app/stage/types';
import { stageBus } from '@/app/stage/bus';
import { onNsgoEvent } from './nsgo';
import {
  PET_GESTURE_MOTION,
  playPetGestureMotion,
  type PetQuickActionPayload,
} from './nsgoDesktopBridge';

const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

describe('2-3 桌宠手势 pet.quickAction(gesture)', () => {
  afterEach(() => {
    stageBus.engine = null;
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
});
