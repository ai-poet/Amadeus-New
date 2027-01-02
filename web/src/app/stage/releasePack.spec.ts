import { createHash } from 'node:crypto';
import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it } from 'vitest';
import {
  DESKTOP_TEXTURE_BUDGET,
  MOBILE_TEXTURE_BUDGET,
  loadReleasePack,
  resetReleasePackCache,
  stageTextureBudget,
} from './releasePack';
import { TierSelector } from './assetTier';

const root = fileURLToPath(new URL('../../../public/sprites-hd', import.meta.url));

function responseFor(data?: Buffer): Response {
  if (!data) {
    return { ok: false, status: 404, arrayBuffer: async () => new ArrayBuffer(0) } as Response;
  }
  return {
    ok: true,
    status: 200,
    arrayBuffer: async () => data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer,
  } as Response;
}

function builtinFetch(mutate?: (rel: string, data: Buffer) => Buffer | undefined): typeof fetch {
  return (async (input: RequestInfo | URL) => {
    const url = String(input);
    if (!url.startsWith('/sprites-hd/')) return responseFor();
    const rel = url.slice('/sprites-hd/'.length);
    const full = path.join(root, rel);
    if (!existsSync(full)) return responseFor();
    const raw = readFileSync(full);
    return responseFor(mutate ? mutate(rel, raw) ?? raw : raw);
  }) as typeof fetch;
}

afterEach(() => resetReleasePackCache());

describe('内置 release 高清档加载与回退', () => {
  it('默认皮肤加载 512/2048 rig+gaze 并校验清单摘要', async () => {
    const pack = await loadReleasePack('default', {
      budget: DESKTOP_TEXTURE_BUDGET,
      fetchImpl: builtinFetch(),
    });
    expect(pack).toBeDefined();
    expect(pack!.index.tiers.map((t) => `${t.skin}/${t.group}/${t.packWidth}`).sort()).toEqual([
      'default/gaze/2048',
      'default/gaze/512',
      'default/rig/2048',
      'default/rig/512',
    ]);
    expect(pack!.groups.size).toBe(4);
    expect(pack!.groups.get('default/rig/2048/a6-default-restored-01/rig.json')?.baseUrl)
      .toBe('/sprites-hd/default/rig/2048/a6-default-restored-01');
    expect(pack!.groups.get('default/rig/512/a6-default-restored-01/rig.json')?.packWidth).toBe(512);
    expect(pack!.groups.get('default/gaze/2048/a6-default-restored-01/gaze.json')?.gaze?.packWidth).toBe(2048);
  });

  it('圣诞皮肤只加载自有 rig 档，不加载或回退默认皮肤资源', async () => {
    const pack = await loadReleasePack('christmas', {
      budget: DESKTOP_TEXTURE_BUDGET,
      fetchImpl: builtinFetch(),
    });
    expect(pack).toBeDefined();
    expect(pack!.skin).toBe('christmas');
    expect(pack!.index.tiers.map((t) => `${t.skin}/${t.group}/${t.packWidth}`).sort()).toEqual([
      'christmas/rig/2048',
      'christmas/rig/512',
    ]);
    expect(pack!.groups.size).toBe(2);
    expect(pack!.index.tiers.some((t) => t.skin === 'default')).toBe(false);
    expect(pack!.groups.get('christmas/rig/2048/a6-christmas-restored-01/rig.json')?.gaze).toBeUndefined();
  });

  it('缺索引、网络失败、清单摘要或结构不符时跳过该档并回退基包', async () => {
    expect(await loadReleasePack('default', { fetchImpl: builtinFetch() ? (async () => responseFor()) as typeof fetch : builtinFetch() }))
      .toBeUndefined();
    resetReleasePackCache();
    expect(await loadReleasePack('default', {
      fetchImpl: (async () => { throw new Error('offline'); }) as typeof fetch,
    })).toBeUndefined();
    resetReleasePackCache();
    const tampered = await loadReleasePack('default', {
      fetchImpl: builtinFetch((rel, data) => (rel.endsWith('default/rig/2048/a6-default-restored-01/rig.json')
        ? Buffer.concat([data, Buffer.from(' ')]) : data)),
    });
    expect(tampered).toBeDefined();
    expect(tampered!.index.tiers.map((t) => `${t.skin}/${t.group}/${t.packWidth}`)).not.toContain('default/rig/2048');
    expect(tampered!.groups.size).toBe(3);
    resetReleasePackCache();
    const badJson = await loadReleasePack('christmas', {
      fetchImpl: builtinFetch((rel, data) => (rel.endsWith('christmas/rig/512/a6-christmas-restored-01/rig.json')
        ? Buffer.from('{bad') : data)),
    });
    expect(badJson!.index.tiers.map((t) => `${t.skin}/${t.group}/${t.packWidth}`)).toEqual(['christmas/rig/2048']);
  });

  it('按像素需求与内存预算选档：桌面可选 2048，移动预算只到 512', async () => {
    const pack = await loadReleasePack('default', {
      budget: DESKTOP_TEXTURE_BUDGET,
      fetchImpl: builtinFetch(),
    });
    const desktop = new TierSelector();
    const desktopBudget = pack!.budget * 0.44;
    const demand = {
      group: 'rig' as const, skin: 'default', cssWidth: 700, dpr: 2,
      budget: desktopBudget, baseWidth: 960, now: 0,
    };
    expect(desktop.select(pack!.index, demand)).toBeUndefined();
    expect(desktop.select(pack!.index, { ...demand, now: 2000 })?.packWidth).toBe(2048);

    const mobile = new TierSelector();
    const mobileBudget = MOBILE_TEXTURE_BUDGET * 0.44;
    expect(mobile.select(pack!.index, {
      ...demand, budget: mobileBudget, cssWidth: 112, dpr: 3,
    })).toBeUndefined();
    expect(mobile.select(pack!.index, {
      ...demand, budget: mobileBudget, cssWidth: 112, dpr: 3, now: 2000,
    })?.packWidth).toBe(512);
    const mobileLarge = new TierSelector();
    expect(mobileLarge.select(pack!.index, {
      ...demand, budget: mobileBudget, cssWidth: 390, dpr: 3,
    })).toBeUndefined();
    expect(mobileLarge.select(pack!.index, {
      ...demand, budget: mobileBudget, cssWidth: 390, dpr: 3, now: 2000,
    })).toBeUndefined();
    expect(mobileLarge.select(pack!.index, {
      ...demand, budget: mobileBudget, cssWidth: 390, dpr: 3, now: 6000,
    })).toBeUndefined();
  });

  it('运行期预算区分手机与桌面', () => {
    expect(stageTextureBudget()).toBe(DESKTOP_TEXTURE_BUDGET);
  });
});

it('清单摘要正确但组内一张 WebP 损坏，丢弃整档并保留健康组', async () => {
  const pack = await loadReleasePack('christmas', { fetchImpl: builtinFetch((rel, bytes) => {
    if (rel.includes('/512/') && rel.endsWith('xmas_normal/body.webp')) bytes[bytes.length-1] ^= 1;
    return bytes;
  }) });
  expect(pack?.index.tiers.map(t => t.packWidth)).toEqual([2048]);
});

it('未来 2048 clips 分档清单可通过校验并装载，结构不合法的 clips 分档被拒绝', async () => {
  const makeWebp2048 = (tag: number): Buffer => {
    const buf = Buffer.alloc(32, 0);
    buf.write('RIFF', 0, 'ascii');
    buf.writeUInt32LE(24, 4);
    buf.write('WEBP', 8, 'ascii');
    buf.write('VP8X', 12, 'ascii');
    buf.writeUInt32LE(10, 16);
    buf[20] = 0x10;
    const dim = 2048 - 1;
    buf[24] = dim & 0xff;
    buf[25] = (dim >> 8) & 0xff;
    buf[26] = (dim >> 16) & 0xff;
    buf[27] = dim & 0xff;
    buf[28] = (dim >> 8) & 0xff;
    buf[29] = (dim >> 16) & 0xff;
    buf[30] = tag;
    return buf;
  };
  const sha = (buf: Buffer) => createHash('sha256').update(buf).digest('hex');

  const revision = 'a6-default-restored-01';
  const manifestRel = `default/clips/2048/${revision}/clips.json`;
  const media = new Map<string, Buffer>();
  const frames: string[] = [];
  const files: Record<string, { width: number; height: number; bytes: number; sha256: string }> = {};
  let totalBytes = 0;
  for (let i = 0; i < 24; i++) {
    const rel = `clips/window_idle/f${String(i).padStart(2, '0')}.webp`;
    const buf = makeWebp2048(i);
    frames.push(rel);
    media.set(`default/clips/2048/${revision}/${rel}`, buf);
    files[rel] = { width: 2048, height: 2048, bytes: buf.length, sha256: sha(buf) };
    totalBytes += buf.length;
  }

  const buildFetch = (manifestPatch?: Record<string, unknown>): typeof fetch => {
    const groupManifest = {
      version: 3,
      skin: 'default',
      group: 'clips',
      source: 'restored',
      assetRevision: revision,
      logicalWidth: 1024,
      canvas: { width: 1024, height: 1024 },
      packWidth: 2048,
      bytes: totalBytes,
      fileCount: Object.keys(files).length,
      files,
      clips: {
        window_idle: {
          kind: 'frames',
          frames,
          fps: 8,
          loop: true,
          packWidth: 2048,
          source: 'generated',
          fullFrame: true,
        },
      },
      ...manifestPatch,
    };
    const manifestBuf = Buffer.from(JSON.stringify(groupManifest));
    const variantsBuf = Buffer.from(JSON.stringify({
      version: 1,
      logicalWidth: 1024,
      tiers: [{
        group: 'clips',
        skin: 'default',
        manifest: manifestRel,
        packWidth: 2048,
        bytes: totalBytes,
        sha256: sha(manifestBuf),
        assetRevision: revision,
        source: 'restored',
      }],
    }));
    const table = new Map<string, Buffer>([
      ['variants.v1.json', variantsBuf],
      [manifestRel, manifestBuf],
      ...media.entries(),
    ]);
    return (async (input: RequestInfo | URL) => {
      const url = String(input);
      const key = url.startsWith('/sprites-hd-clips/') ? url.slice('/sprites-hd-clips/'.length) : '';
      return responseFor(table.get(key));
    }) as typeof fetch;
  };

  const okPack = await loadReleasePack('default', {
    basePath: '/sprites-hd-clips',
    budget: DESKTOP_TEXTURE_BUDGET,
    fetchImpl: buildFetch(),
  });
  expect(okPack).toBeDefined();
  expect(okPack!.index.tiers.map(t => `${t.skin}/${t.group}/${t.packWidth}`)).toEqual(['default/clips/2048']);
  expect(okPack!.groups.get(manifestRel)?.clips?.window_idle.packWidth).toBe(2048);

  // 帧路径未在 files 中声明 → 拒绝
  resetReleasePackCache();
  const badFramePack = await loadReleasePack('default', {
    basePath: '/sprites-hd-clips',
    budget: DESKTOP_TEXTURE_BUDGET,
    fetchImpl: buildFetch({
      clips: {
        window_idle: {
          kind: 'frames',
          frames: [...frames.slice(0, 23), 'clips/window_idle/missing.webp'],
          fps: 8,
          packWidth: 2048,
        },
      },
    }),
  });
  expect(badFramePack).toBeUndefined();

  // 跨皮肤 clip → 拒绝
  resetReleasePackCache();
  const badSkinPack = await loadReleasePack('default', {
    basePath: '/sprites-hd-clips',
    budget: DESKTOP_TEXTURE_BUDGET,
    fetchImpl: buildFetch({
      clips: {
        window_idle: {
          skin: 'christmas',
          kind: 'frames',
          frames,
          fps: 8,
          packWidth: 2048,
        },
      },
    }),
  });
  expect(badSkinPack).toBeUndefined();
});
