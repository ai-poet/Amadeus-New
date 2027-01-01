import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Emotion } from '@/app/services/websocket/types';
import {
  normalizeSpriteManifest,
  normalizeWindowTransitions,
  type SpriteManifest,
  type WindowTransitionEntry,
} from '@/app/stage';
import {
  onFocusTransition,
  resetFocusRuntimeForTests,
  useAmFocusStore,
} from '@/app/stores/focus';
import { createStageFocusVisualHandler } from '@/app/views/chat/stageFocus';
import { checkManifestFile } from '../../../scripts/build-sprites.mjs';
import {
  completeWindowTransition,
  FALLBACK_FADE_DURATION_MS,
  hasWindowTransition,
  playWindowTransition,
  registerWindowTransitions,
  resetWindowTransitionForTests,
  skipWindowTransition,
  supportsWebmVp9Alpha,
  useWindowTransition,
  windowTransitionState,
} from './useWindowTransition';

const baseManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);
const christmasManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/christmas/manifest.json', import.meta.url), 'utf8'),
);

const SCENE_SWITCH_ENTRY: WindowTransitionEntry = {
  kind: 'video',
  src: 'transition/scene_switch.webm',
  width: 3840,
  height: 2160,
  fps: 8,
  durationMs: 1000,
  frames: 8,
  alpha: true,
  swapAtMs: 550,
};

const FOCUS_ENTER_ENTRY: WindowTransitionEntry = {
  kind: 'video',
  src: 'transition/focus_enter.webm',
  width: 3840,
  height: 2160,
  fps: 8,
  durationMs: 750,
  frames: 6,
  alpha: true,
};

function makeFakeWebp(width: number, height: number): Buffer {
  const riffSize = 4 + (8 + 10);
  const buf = Buffer.alloc(8 + riffSize, 0);
  buf.write('RIFF', 0, 'ascii');
  buf.writeUInt32LE(riffSize, 4);
  buf.write('WEBP', 8, 'ascii');
  buf.write('VP8X', 12, 'ascii');
  buf.writeUInt32LE(10, 16);
  buf[20] = 0x10;
  const wMinus1 = width - 1;
  const hMinus1 = height - 1;
  buf[24] = wMinus1 & 0xff;
  buf[25] = (wMinus1 >> 8) & 0xff;
  buf[26] = (wMinus1 >> 16) & 0xff;
  buf[27] = hMinus1 & 0xff;
  buf[28] = (hMinus1 >> 8) & 0xff;
  buf[29] = (hMinus1 >> 16) & 0xff;
  return buf;
}

const tempDirs: string[] = [];

beforeEach(() => {
  resetWindowTransitionForTests();
  resetFocusRuntimeForTests();
});

afterEach(() => {
  resetWindowTransitionForTests();
  resetFocusRuntimeForTests();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  while (tempDirs.length) {
    rmSync(tempDirs.pop()!, { recursive: true, force: true });
  }
});

describe('manifest windowTransitions 归一与 build-sprites 校验', () => {
  it('默认 manifest 已声明 scene_switch 与 focus_enter，圣诞 manifest 缺省为 undefined，且两份 webm 落盘存在', () => {
    const def = normalizeSpriteManifest(baseManifest, '/sprites');
    const xmas = normalizeSpriteManifest(christmasManifest, '/sprites/christmas');

    expect(def.windowTransitions).toEqual({
      scene_switch: SCENE_SWITCH_ENTRY,
      focus_enter: FOCUS_ENTER_ENTRY,
      day_night: {
        kind: 'video',
        src: 'transition/day_night.webm',
        width: 3840,
        height: 2160,
        fps: 8,
        durationMs: 875,
        frames: 7,
        alpha: true,
        swapAtMs: 450,
      },
      skin_switch: {
        kind: 'video',
        src: 'transition/skin_switch.webm',
        width: 3840,
        height: 2160,
        fps: 8,
        durationMs: 750,
        frames: 6,
        alpha: true,
        swapAtMs: 400,
      },
      focus_exit: {
        kind: 'video',
        src: 'transition/focus_exit.webm',
        width: 3840,
        height: 2160,
        fps: 8,
        durationMs: 750,
        frames: 6,
        alpha: true,
      },
    });
    expect(xmas.windowTransitions).toBeUndefined();

    const spritesRoot = fileURLToPath(new URL('../../../public/sprites', import.meta.url));
    expect(existsSync(path.join(spritesRoot, 'transition/scene_switch.webm'))).toBe(true);
    expect(existsSync(path.join(spritesRoot, 'transition/focus_enter.webm'))).toBe(true);

    const checkRes = checkManifestFile(path.join(spritesRoot, 'manifest.json'));
    expect(checkRes.ok, checkRes.errors.join('\n')).toBe(true);
    expect(checkRes.stats.windowTransitions).toBe(5);
  });

  it('normalizeWindowTransitions 缺省返回 undefined，并过滤非法 kind / src / durationMs 条目', () => {
    expect(normalizeWindowTransitions(undefined)).toBeUndefined();
    expect(normalizeWindowTransitions(null)).toBeUndefined();
    expect(normalizeWindowTransitions([])).toBeUndefined();
    expect(normalizeWindowTransitions({})).toBeUndefined();

    const res = normalizeWindowTransitions({
      ok_video: {
        kind: 'video',
        src: ' transition/scene_switch.webm ',
        width: 3840,
        height: 2160,
        fps: 8,
        durationMs: 1000,
        frames: 8,
        alpha: true,
        swapAtMs: 550,
      },
      clamped_swap: {
        kind: 'video',
        src: 'transition/focus_enter.webm',
        durationMs: 500,
        swapAtMs: 900,
      },
      bad_kind: { kind: 'gif', src: 'transition/a.gif', durationMs: 1000 },
      bad_src: { kind: 'video', src: '   ', durationMs: 1000 },
      bad_duration_zero: { kind: 'video', src: 'transition/a.webm', durationMs: 0 },
      bad_duration_neg: { kind: 'video', src: 'transition/a.webm', durationMs: -100 },
      bad_duration_nan: { kind: 'video', src: 'transition/a.webm', durationMs: Number.NaN },
      '   ': { kind: 'video', src: 'transition/a.webm', durationMs: 1000 },
    });

    expect(res).toEqual({
      ok_video: SCENE_SWITCH_ENTRY,
      clamped_swap: {
        kind: 'video',
        src: 'transition/focus_enter.webm',
        durationMs: 500,
        swapAtMs: 500,
      },
    });
  });

  it('build-sprites.mjs --check 校验 windowTransitions 文件存在性及字段合法性', () => {
    function makeTempSkin(mutator?: (dir: string, m: Record<string, unknown>) => void) {
      const dir = mkdtempSync(path.join(tmpdir(), 'amadeus-wtrans-check-'));
      tempDirs.push(dir);
      const manifest: Record<string, unknown> = {
        version: 2,
        canvas: { width: 1024, height: 1024 },
        packWidth: 768,
        layerOrder: ['underlay', 'body', 'head', 'mouth'],
        fallback: { expression: 'normal', eye: 'open', mouth: 'closed' },
        emotionMap: { neutral: ['normal'] },
        motionMap: {},
        expressions: {
          normal: {
            supportsBlink: true,
            underlay: null,
            rig: {
              body: 'body.webp',
              headOpen: 'headOpen.webp',
              headClosed: 'headClosed.webp',
              mouthClosed: 'mouthClosed.webp',
              mouthSmall: 'mouthSmall.webp',
              mouthOpen: 'mouthOpen.webp',
            },
            poses: {},
          },
        },
        backgrounds: { desk: { noon: 'backgrounds/desk-noon.webp' } },
      };
      const exprDir = path.join(dir, 'sprites', 'normal');
      mkdirSync(exprDir, { recursive: true });
      for (const f of ['body.webp', 'headOpen.webp', 'headClosed.webp', 'mouthClosed.webp', 'mouthSmall.webp', 'mouthOpen.webp']) {
        writeFileSync(path.join(exprDir, f), makeFakeWebp(768, 768));
      }
      mkdirSync(path.join(dir, 'backgrounds'), { recursive: true });
      writeFileSync(path.join(dir, 'backgrounds', 'desk-noon.webp'), makeFakeWebp(1080, 1935));
      mutator?.(dir, manifest);
      const manifestPath = path.join(dir, 'manifest.json');
      writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));
      return { dir, manifestPath };
    }

    // 1. 合法 windowTransitions 通过（含 CLI 退出码 0）
    const valid = makeTempSkin((dir, m) => {
      mkdirSync(path.join(dir, 'transition'), { recursive: true });
      writeFileSync(path.join(dir, 'transition', 'scene_switch.webm'), Buffer.from([0x1a, 0x45, 0xdf, 0xa3]));
      m.windowTransitions = { scene_switch: SCENE_SWITCH_ENTRY };
    });
    const okRes = checkManifestFile(valid.manifestPath);
    expect(okRes.ok, okRes.errors.join('\n')).toBe(true);
    expect(okRes.stats.windowTransitions).toBe(1);

    const scriptPath = fileURLToPath(new URL('../../../scripts/build-sprites.mjs', import.meta.url));
    const stdout = execFileSync(process.execPath, [scriptPath, '--check', '--manifest', valid.manifestPath], {
      encoding: 'utf8',
    });
    expect(stdout).toContain('[OK]');
    expect(stdout).toContain('windowTransitions=1');

    // 2. 缺文件 / 非法 kind / 非法 durationMs / 越界 swapAtMs 被拦截
    const invalid = makeTempSkin((_dir, m) => {
      m.windowTransitions = {
        missing_file: { kind: 'video', src: 'transition/nope.webm', durationMs: 1000 },
        bad_fields: { kind: 'invalid', src: '../escape.webm', durationMs: 0, swapAtMs: 200 },
      };
    });
    const failRes = checkManifestFile(invalid.manifestPath);
    expect(failRes.ok).toBe(false);
    expect(failRes.errors.some((e) => e.includes('windowTransitions.missing_file.src: 文件不存在'))).toBe(true);
    expect(failRes.errors.some((e) => e.includes('windowTransitions.bad_fields: kind 无效'))).toBe(true);
    expect(failRes.errors.some((e) => e.includes('windowTransitions.bad_fields: durationMs 必须是正数'))).toBe(true);
    expect(failRes.errors.some((e) => e.includes('windowTransitions.bad_fields.src: 非法相对路径'))).toBe(true);
  });
});

describe('useWindowTransition 全局转场状态机（纯状态 + fake timers，无 DOM 依赖）', () => {
  it('按 swapAtMs 调 onSwap，按 durationMs 清理 active 并 resolve Promise', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({ scene_switch: SCENE_SWITCH_ENTRY, focus_enter: FOCUS_ENTER_ENTRY });

    const { state, isActive } = useWindowTransition();
    expect(isActive.value).toBe(false);
    expect(hasWindowTransition('scene_switch')).toBe(true);

    const onSwap = vi.fn();
    const promise = playWindowTransition('scene_switch', { onSwap });

    expect(isActive.value).toBe(true);
    expect(state.activeId).toBe('scene_switch');
    expect(state.mode).toBe('video');
    expect(state.srcUrl).toBe('/sprites/transition/scene_switch.webm');
    expect(state.swapped).toBe(false);
    expect(onSwap).not.toHaveBeenCalled();

    // 549ms 时尚未切换
    vi.advanceTimersByTime(549);
    expect(onSwap).not.toHaveBeenCalled();
    expect(state.swapped).toBe(false);

    // 550ms 触发 onSwap
    vi.advanceTimersByTime(1);
    expect(onSwap).toHaveBeenCalledTimes(1);
    expect(state.swapped).toBe(true);
    expect(isActive.value).toBe(true);

    // 999ms 仍激活，1000ms 清空并完成 Promise
    vi.advanceTimersByTime(449);
    expect(isActive.value).toBe(true);
    vi.advanceTimersByTime(1);
    expect(isActive.value).toBe(false);
    expect(state.activeId).toBeNull();
    expect(state.activeEntry).toBeNull();
    expect(await promise).toBe('completed');
    expect(onSwap).toHaveBeenCalledTimes(1);
  });

  it('未配 swapAtMs 时默认按 durationMs * 0.55 触发 onSwap', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({ focus_enter: FOCUS_ENTER_ENTRY });

    const onSwap = vi.fn();
    const promise = playWindowTransition('focus_enter', { onSwap });
    const defaultSwap = Math.round(FOCUS_ENTER_ENTRY.durationMs * 0.55);

    vi.advanceTimersByTime(defaultSwap - 1);
    expect(onSwap).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onSwap).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(FOCUS_ENTER_ENTRY.durationMs - defaultSwap);
    expect(await promise).toBe('completed');
    expect(windowTransitionState.activeId).toBeNull();
  });

  it('skipWindowTransition 在 swap 前立即补执行 onSwap 并清空；在 swap 后不重复执行 onSwap', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({ scene_switch: SCENE_SWITCH_ENTRY });

    // 场景 1：swapAtMs 前跳过
    const swapBefore = vi.fn();
    const p1 = playWindowTransition('scene_switch', { onSwap: swapBefore });
    vi.advanceTimersByTime(200);
    expect(swapBefore).not.toHaveBeenCalled();

    expect(skipWindowTransition()).toBe(true);
    expect(swapBefore).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBeNull();
    expect(await p1).toBe('skipped');

    // 后续定时器已被清除，不会重复调用 onSwap
    vi.advanceTimersByTime(2000);
    expect(swapBefore).toHaveBeenCalledTimes(1);
    expect(skipWindowTransition()).toBe(false);

    // 场景 2：swapAtMs 后跳过
    const swapAfter = vi.fn();
    const p2 = playWindowTransition('scene_switch', { onSwap: swapAfter });
    vi.advanceTimersByTime(600);
    expect(swapAfter).toHaveBeenCalledTimes(1);

    expect(skipWindowTransition()).toBe(true);
    expect(swapAfter).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBeNull();
    expect(await p2).toBe('skipped');
  });

  it('completeWindowTransition（@ended）提前结束与 durationMs 定时器去重，并忽略过期 playSeq', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({ scene_switch: SCENE_SWITCH_ENTRY });

    const onSwap = vi.fn();
    const p = playWindowTransition('scene_switch', { onSwap });
    const seq = windowTransitionState.playSeq;

    // 过期 seq 忽略
    completeWindowTransition(seq - 1);
    expect(windowTransitionState.activeId).toBe('scene_switch');

    // 若视频早于 swapAtMs 触发 @ended，仍会先补跑 onSwap 再清理，且定时器不再重复触发
    vi.advanceTimersByTime(400);
    completeWindowTransition(seq);
    expect(onSwap).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBeNull();
    expect(await p).toBe('completed');

    vi.advanceTimersByTime(2000);
    expect(onSwap).toHaveBeenCalledTimes(1);
  });

  it('并发替换策略：新转场会补执行旧转场未跑的 onSwap、resolve 为 replaced 并递增 playSeq 启动新转场', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({
      scene_switch: SCENE_SWITCH_ENTRY,
      focus_enter: FOCUS_ENTER_ENTRY,
    });

    const firstSwap = vi.fn();
    const p1 = playWindowTransition('scene_switch', { onSwap: firstSwap });
    const seq1 = windowTransitionState.playSeq;

    vi.advanceTimersByTime(200);
    expect(firstSwap).not.toHaveBeenCalled();

    const p2 = playWindowTransition('focus_enter');
    expect(await p1).toBe('replaced');
    expect(firstSwap).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBe('focus_enter');
    expect(windowTransitionState.playSeq).toBe(seq1 + 1);

    vi.advanceTimersByTime(833);
    expect(await p2).toBe('completed');
    expect(windowTransitionState.activeId).toBeNull();
  });

  it('prefers-reduced-motion 下不激活 overlay，直接同步执行 onSwap', async () => {
    vi.useFakeTimers();
    vi.stubGlobal('matchMedia', vi.fn(() => ({ matches: true })));
    registerWindowTransitions({ scene_switch: SCENE_SWITCH_ENTRY });

    const onSwap = vi.fn();
    const res = await playWindowTransition('scene_switch', { onSwap });
    expect(res).toBe('reduced-motion');
    expect(onSwap).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBeNull();
    expect(windowTransitionState.activeEntry).toBeNull();
  });

  it('无 windowTransitions / 缺失条目时不激活 overlay，直接同步执行 onSwap', async () => {
    const onSwap = vi.fn();
    const res = await playWindowTransition('scene_switch', { onSwap });
    expect(res).toBe('missing');
    expect(onSwap).toHaveBeenCalledTimes(1);
    expect(windowTransitionState.activeId).toBeNull();
  });

  it('Safari 不支持 VP9 alpha 时走 200ms 轻量淡入兜底（不挂载 video srcUrl）', async () => {
    vi.useFakeTimers();
    registerWindowTransitions({ scene_switch: SCENE_SWITCH_ENTRY });

    // 验证 UA 探测对 Safari 返回 false、Chrome 返回 true
    vi.stubGlobal('navigator', {
      userAgent:
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.6 Safari/605.1.15',
    });
    expect(supportsWebmVp9Alpha()).toBe(false);

    const onSwap = vi.fn();
    const p = playWindowTransition('scene_switch', { onSwap });
    expect(windowTransitionState.activeId).toBe('scene_switch');
    expect(windowTransitionState.mode).toBe('fade');
    expect(windowTransitionState.srcUrl).toBeNull();
    expect(windowTransitionState.durationMs).toBe(FALLBACK_FADE_DURATION_MS);

    vi.advanceTimersByTime(99);
    expect(onSwap).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onSwap).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(100);
    expect(await p).toBe('completed');
    expect(windowTransitionState.activeId).toBeNull();

    vi.stubGlobal('navigator', {
      userAgent:
        'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    });
    expect(supportsWebmVp9Alpha()).toBe(true);
  });
});

describe('E3 专注进入触发 focus_enter 转场与 Overlay/AppShell 挂载契约', () => {
  it('专注开始（非专注 → 专注中）同时播 sit_down 与 focus_enter，休息/结束不播，reducedMotion 与无配置时不播', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 14, 0, 0, 0));
    setActivePinia(createPinia());

    registerWindowTransitions({
      scene_switch: SCENE_SWITCH_ENTRY,
      focus_enter: FOCUS_ENTER_ENTRY,
    });

    const playClip = vi.fn(async () => true);
    const stopClip = vi.fn();
    const playMotion = vi.fn(async () => '');
    let emotion: Emotion = 'neutral';

    const visual = createStageFocusVisualHandler({
      getEngine: () => ({ playClip, stopClip, playMotion, isPlayingClip: () => false }),
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => false,
    });

    const off = onFocusTransition((ev) => visual.handle(ev));
    const focus = useAmFocusStore();

    // 1. idle → focus：同时触发 sit_down 与 focus_enter（不 swap）
    focus.start({ focusMinutes: 25, breakMinutes: 5 });
    expect(playClip).toHaveBeenCalledWith('sit_down', expect.any(Object));
    expect(windowTransitionState.activeId).toBe('focus_enter');
    expect(windowTransitionState.srcUrl).toBe('/sprites/transition/focus_enter.webm');

    // 833ms 后 focus_enter 自动清理
    vi.advanceTimersByTime(833);
    expect(windowTransitionState.activeId).toBeNull();

    // 2. focus → break（完成一轮）：不触发 focus_enter
    focus.enterBreakFromFocus(Date.now());
    expect(windowTransitionState.activeId).toBeNull();

    // 3. break → focus（跳过休息回到专注）：再次触发 focus_enter
    focus.skipBreak(Date.now());
    expect(windowTransitionState.activeId).toBe('focus_enter');
    vi.advanceTimersByTime(833);
    expect(windowTransitionState.activeId).toBeNull();

    // 4. focus → idle（主动停止）：不触发 focus_enter
    focus.stop(Date.now());
    expect(windowTransitionState.activeId).toBeNull();

    off();
    visual.dispose();

    // 5. reducedMotion 下开始专注不触发 focus_enter
    const reducedVisual = createStageFocusVisualHandler({
      getEngine: () => ({ playClip, stopClip, playMotion, isPlayingClip: () => false }),
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => true,
    });
    const offReduced = onFocusTransition((ev) => reducedVisual.handle(ev));
    focus.start();
    expect(windowTransitionState.activeId).toBeNull();
    focus.stop();
    offReduced();
    reducedVisual.dispose();

    // 6. 无 windowTransitions 配置时开始专注不激活 overlay
    registerWindowTransitions(undefined);
    const plainVisual = createStageFocusVisualHandler({
      getEngine: () => ({ playClip, stopClip, playMotion, isPlayingClip: () => false }),
      getEmotion: () => emotion,
      setEmotion: (e) => { emotion = e; },
      isSpeaking: () => false,
      isRecording: () => false,
      onSubtitle: () => {},
      playAudio: vi.fn(),
      isReducedMotion: () => false,
    });
    const offPlain = onFocusTransition((ev) => plainVisual.handle(ev));
    focus.start();
    expect(windowTransitionState.activeId).toBeNull();
    focus.stop();
    offPlain();
    plainVisual.dispose();
  });

  it('WindowTransitionOverlay.vue 模板/样式契约与 AppShell.vue 单次挂载校验', () => {
    const overlay = readFileSync(
      new URL('../components/WindowTransitionOverlay.vue', import.meta.url),
      'utf8',
    );
    const appShell = readFileSync(new URL('../AppShell.vue', import.meta.url), 'utf8');

    expect(overlay).toContain('v-if="state.activeEntry"');
    expect(overlay).toContain('<video');
    expect(overlay).toContain('muted');
    expect(overlay).toContain('playsinline');
    expect(overlay).toContain('autoplay');
    expect(overlay).toContain('preload="auto"');
    expect(overlay).toContain('@ended="onVideoEnded"');
    expect(overlay).toContain('object-fit: cover');
    expect(overlay).toContain('pointer-events: none');
    expect(overlay).toContain("e.key === 'Escape'");
    expect(overlay).toContain('pointerdown');
    expect(overlay).toContain('skipWindowTransition');
    expect(overlay).toContain('completeWindowTransition');
    expect(overlay).toContain('.wtrans--day_night .wtrans__fade');
    expect(overlay).toContain('.wtrans--skin_switch .wtrans__fade');
    expect(overlay).toContain('.wtrans--focus_exit .wtrans__fade');

    const mountMatches = appShell.match(/<WindowTransitionOverlay\s*\/>/g) ?? [];
    expect(mountMatches).toHaveLength(1);
  });
});

it.each(['skin_switch','focus_enter','focus_exit'] as const)('%s 跳过并迟到结束只提交一次', async id => {
  vi.useFakeTimers();
  const onSwap = vi.fn();
  const p = playWindowTransition(id, { entry: FOCUS_ENTER_ENTRY, onSwap });
  expect(skipWindowTransition()).toBe(true);
  expect(skipWindowTransition()).toBe(false);
  await vi.advanceTimersByTimeAsync(3000);
  expect(await p).toBe('skipped');
  expect(onSwap).toHaveBeenCalledTimes(1);
});
