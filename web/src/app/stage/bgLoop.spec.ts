import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';
import { shouldShowBgLoop } from '@/app/composables/useStageEngine';
import {
  normalizeBgLoop,
  normalizeBgLoops,
  normalizeSpriteManifest,
  type BgLoopEntry,
  type SpriteManifest,
} from '@/app/stage';
import { checkManifestFile } from '../../../scripts/build-sprites.mjs';

const baseManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/manifest.json', import.meta.url), 'utf8'),
);
const christmasManifest: SpriteManifest = JSON.parse(
  readFileSync(new URL('../../../public/sprites/christmas/manifest.json', import.meta.url), 'utf8'),
);

const BG_LOOP_ENTRY: BgLoopEntry = {
  kind: 'video',
  src: 'transition/bg_loop.webm',
  width: 2560,
  height: 1440,
  fps: 8,
  durationMs: 3000,
  frames: 24,
  loop: true,
  loopMode: 'seamless',
  alpha: false,
  scene: 'desk-night',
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

afterEach(() => {
  while (tempDirs.length) {
    rmSync(tempDirs.pop()!, { recursive: true, force: true });
  }
});

describe('C4 bgLoop manifest 归一与 build-sprites 校验', () => {
  it('默认 manifest 已声明 bgLoop，圣诞 manifest 缺省为 undefined，且 bg_loop.webm 落盘存在', () => {
    const def = normalizeSpriteManifest(baseManifest, '/sprites');
    const xmas = normalizeSpriteManifest(christmasManifest, '/sprites/christmas');

    expect(def.bgLoop).toEqual(BG_LOOP_ENTRY);
    expect(xmas.bgLoop).toBeUndefined();

    const spritesRoot = fileURLToPath(new URL('../../../public/sprites', import.meta.url));
    expect(existsSync(path.join(spritesRoot, 'transition/bg_loop.webm'))).toBe(true);

    const defCheck = checkManifestFile(path.join(spritesRoot, 'manifest.json'));
    expect(defCheck.ok, defCheck.errors.join('\n')).toBe(true);
    expect(defCheck.stats.bgLoop).toBe(1);

    const xmasCheck = checkManifestFile(path.join(spritesRoot, 'christmas/manifest.json'));
    expect(xmasCheck.ok, xmasCheck.errors.join('\n')).toBe(true);
    expect(xmasCheck.stats.bgLoop).toBe(0);
  });

  it('normalizeBgLoop 缺省/非法返回 undefined，并清洗合法条目中的可选字段', () => {
    expect(normalizeBgLoop(undefined)).toBeUndefined();
    expect(normalizeBgLoop(null)).toBeUndefined();
    expect(normalizeBgLoop([])).toBeUndefined();
    expect(normalizeBgLoop({})).toBeUndefined();
    expect(normalizeBgLoop({ kind: 'gif', src: 'transition/bg_loop.gif' })).toBeUndefined();
    expect(normalizeBgLoop({ kind: 'video', src: '   ' })).toBeUndefined();
    expect(normalizeBgLoop({ kind: 'video' })).toBeUndefined();

    expect(
      normalizeBgLoop({
        kind: 'video',
        src: '  transition/bg_loop.webm  ',
        width: 2560,
        height: 1440,
        fps: 8,
        durationMs: 3000,
        frames: 24,
        loop: true,
        loopMode: 'seamless',
        alpha: false,
        scene: ' desk-night ',
      }),
    ).toEqual(BG_LOOP_ENTRY);

    expect(
      normalizeBgLoop({
        kind: 'video',
        src: 'transition/bg_loop.webm',
        width: 0,
        height: -1,
        fps: Number.NaN,
        durationMs: -100,
        frames: 0,
        loop: 'yes',
        loopMode: 'bounce',
        alpha: 0,
        scene: '   ',
      }),
    ).toEqual({
      kind: 'video',
      src: 'transition/bg_loop.webm',
    });
  });

  it('build-sprites.mjs --check 校验 bgLoop.src 存在性、非法路径及字段合法性', () => {
    function makeTempSkin(mutator?: (dir: string, m: Record<string, unknown>) => void) {
      const dir = mkdtempSync(path.join(tmpdir(), 'amadeus-bgloop-check-'));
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
        backgrounds: { desk: { night: 'backgrounds/desk-night.webp' } },
      };
      const exprDir = path.join(dir, 'sprites', 'normal');
      mkdirSync(exprDir, { recursive: true });
      for (const f of ['body.webp', 'headOpen.webp', 'headClosed.webp', 'mouthClosed.webp', 'mouthSmall.webp', 'mouthOpen.webp']) {
        writeFileSync(path.join(exprDir, f), makeFakeWebp(768, 768));
      }
      mkdirSync(path.join(dir, 'backgrounds'), { recursive: true });
      writeFileSync(path.join(dir, 'backgrounds', 'desk-night.webp'), makeFakeWebp(1080, 1935));
      mutator?.(dir, manifest);
      const manifestPath = path.join(dir, 'manifest.json');
      writeFileSync(manifestPath, JSON.stringify(manifest, null, 2));
      return { dir, manifestPath };
    }

    // 1. 合法 bgLoop 通过（含 CLI 退出码 0 与 bgLoop=1 日志）
    const valid = makeTempSkin((dir, m) => {
      mkdirSync(path.join(dir, 'transition'), { recursive: true });
      writeFileSync(path.join(dir, 'transition', 'bg_loop.webm'), Buffer.from([0x1a, 0x45, 0xdf, 0xa3]));
      m.bgLoop = BG_LOOP_ENTRY;
    });
    const okRes = checkManifestFile(valid.manifestPath);
    expect(okRes.ok, okRes.errors.join('\n')).toBe(true);
    expect(okRes.stats.bgLoop).toBe(1);

    const scriptPath = fileURLToPath(new URL('../../../scripts/build-sprites.mjs', import.meta.url));
    const stdout = execFileSync(process.execPath, [scriptPath, '--check', '--manifest', valid.manifestPath], {
      encoding: 'utf8',
    });
    expect(stdout).toContain('[OK]');
    expect(stdout).toContain('bgLoop=1');

    // 2. 缺失文件被拦截
    const missing = makeTempSkin((_dir, m) => {
      m.bgLoop = { ...BG_LOOP_ENTRY, src: 'transition/missing_bg_loop.webm' };
    });
    const missingRes = checkManifestFile(missing.manifestPath);
    expect(missingRes.ok).toBe(false);
    expect(missingRes.errors.some((e) => e.includes('bgLoop.src: 文件不存在'))).toBe(true);

    // 3. 空文件被拦截
    const emptyFile = makeTempSkin((dir, m) => {
      mkdirSync(path.join(dir, 'transition'), { recursive: true });
      writeFileSync(path.join(dir, 'transition', 'bg_loop.webm'), Buffer.alloc(0));
      m.bgLoop = BG_LOOP_ENTRY;
    });
    const emptyRes = checkManifestFile(emptyFile.manifestPath);
    expect(emptyRes.ok).toBe(false);
    expect(emptyRes.errors.some((e) => e.includes('bgLoop.src: 文件为空或不是普通文件'))).toBe(true);

    // 4. 非法路径/字段被拦截
    const invalid = makeTempSkin((_dir, m) => {
      m.bgLoop = {
        kind: 'gif',
        src: '../escape.webm',
        durationMs: 0,
        fps: -12,
        frames: 0,
      };
    });
    const invalidRes = checkManifestFile(invalid.manifestPath);
    expect(invalidRes.ok).toBe(false);
    expect(invalidRes.errors.some((e) => e.includes('bgLoop: kind 无效'))).toBe(true);
    expect(invalidRes.errors.some((e) => e.includes('bgLoop: durationMs 必须是正数'))).toBe(true);
    expect(invalidRes.errors.some((e) => e.includes('bgLoop: fps 必须是正数'))).toBe(true);
    expect(invalidRes.errors.some((e) => e.includes('bgLoop: frames 必须是正整数'))).toBe(true);
    expect(invalidRes.errors.some((e) => e.includes('bgLoop.src: 非法相对路径'))).toBe(true);

    // 5. 多场景 bgLoops 归一与 build-sprites 校验
    expect(
      normalizeBgLoops(
        { 'lounge-night': { kind: 'video', src: 'transition/lounge_night.webm' } },
        BG_LOOP_ENTRY,
      ),
    ).toEqual({
      'desk-night': BG_LOOP_ENTRY,
      'lounge-night': {
        kind: 'video',
        src: 'transition/lounge_night.webm',
        scene: 'lounge-night',
      },
    });

    const multiLoops = makeTempSkin((dir, m) => {
      mkdirSync(path.join(dir, 'transition'), { recursive: true });
      writeFileSync(path.join(dir, 'transition', 'lounge_night.webm'), Buffer.from([0x1a, 0x45, 0xdf, 0xa3]));
      m.bgLoops = {
        'lounge-night': { kind: 'video', src: 'transition/lounge_night.webm', scene: 'lounge-night' },
      };
    });
    const multiOk = checkManifestFile(multiLoops.manifestPath);
    expect(multiOk.ok, multiOk.errors.join('\n')).toBe(true);
    expect(multiOk.stats.bgLoop).toBe(1);
  });
});

describe('shouldShowBgLoop 条件判定与 StageCanvas 模板契约', () => {
  it('仅 desk-night + default 皮肤 + 非 reducedMotion + 未出错 + 有配置时显示', () => {
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(true);

    // 缺省 scene 时默认匹配 desk-night
    expect(
      shouldShowBgLoop({
        bgLoop: { kind: 'video', src: 'transition/bg_loop.webm' },
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(true);

    // lounge 隐藏
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'lounge',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(false);

    // noon 隐藏
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'desk',
        time: 'noon',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(false);

    // christmas 皮肤隐藏
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'desk',
        time: 'night',
        skin: 'christmas',
        reducedMotion: false,
      }),
    ).toBe(false);

    // prefers-reduced-motion 隐藏
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: true,
      }),
    ).toBe(false);

    // error 回退隐藏
    expect(
      shouldShowBgLoop({
        bgLoop: BG_LOOP_ENTRY,
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
        failed: true,
      }),
    ).toBe(false);

    // 无配置 / 非 video 不显示
    expect(
      shouldShowBgLoop({
        bgLoop: undefined,
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(false);
    expect(
      shouldShowBgLoop({
        bgLoop: { kind: 'frames', src: 'transition/bg_loop/' },
        place: 'desk',
        time: 'night',
        skin: 'default',
        reducedMotion: false,
      }),
    ).toBe(false);
  });

  it('StageCanvas.vue 将 <video class="stagec__bgloop"> 置于静态 bg img 之后并配置正确属性与样式', () => {
    const sfc = readFileSync(
      new URL('../components/stage/StageCanvas.vue', import.meta.url),
      'utf8',
    );
    const imgIdx = sfc.indexOf('<img ref="bgEl"');
    const videoIdx = sfc.indexOf('class="stagec__bgloop"');
    expect(imgIdx).toBeGreaterThan(-1);
    expect(videoIdx).toBeGreaterThan(imgIdx);

    expect(sfc).toContain('v-if="bgLoopSrc"');
    expect(sfc).toContain('v-show="bgLoopVisible"');
    expect(sfc).toContain('ref="bgLoopEl"');
    expect(sfc).toContain(':src="bgLoopSrc"');
    expect(sfc).toContain('autoplay');
    expect(sfc).toContain('loop');
    expect(sfc).toContain('muted');
    expect(sfc).toContain('playsinline');
    expect(sfc).toContain('preload="auto"');
    expect(sfc).toContain('@error="onBgLoopError"');
    expect(sfc).toContain('@play="onBgLoopPlay"');

    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*position:\s*absolute;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*inset:\s*0;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*width:\s*100%;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*height:\s*100%;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*object-fit:\s*cover;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*opacity:\s*0\.88;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*pointer-events:\s*none;/);
    expect(sfc).toMatch(/\.stagec__bgloop\s*\{[\s\S]*z-index:\s*0;/);
  });
});
