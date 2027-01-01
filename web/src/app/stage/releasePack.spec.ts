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
