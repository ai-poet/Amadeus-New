import { describe, expect, it, vi } from 'vitest';
import { effectiveDpr, layerScale, parseVariantIndex, tierKey, TierSelector, type Tier } from './assetTier';
import { installPack, type PackStore } from './hdPack';
import { normalizeSpriteManifest, verifiedGroups } from './manifest';

const tier: Tier = { group:'rig',skin:'default',manifest:'rig.json',packWidth:2048,bytes:300,
  sha256:'0'.repeat(64),assetRevision:'r1',source:'restored' };
const index = parseVariantIndex({version:1,logicalWidth:1024,tiers:[tier]});
const demand = { group:'rig' as const,skin:'default',cssWidth:700,dpr:2,budget:80<<20,baseWidth:1024,now:0 };

describe('分档与独立包', () => {
  it('像素比例、旧清单和缓存隔离', () => {
    expect([0.5,2,4].map(effectiveDpr)).toEqual([1,2,3]);
    expect(layerScale(1024,2048)).toBe(.5);
    expect(layerScale(1024,960)).toBeCloseTo(1.06667);
    expect(normalizeSpriteManifest({version:3}).packWidth).toBe(768);
    expect(tierKey(tier,'a.webp')).toBe('default/rig/2048/r1/a.webp');
    for (const bad of [{manifest:'../a.json'},{sha256:'xyz'},{source:'upscale'},{packWidth:-1}]) {
      expect(() => parseVariantIndex({...index,tiers:[{...tier,...bad}]})).toThrow();
    }
    expect(() => parseVariantIndex({...index,tiers:[tier,tier]})).toThrow();
  });
  it('稳态两秒、20% 滞回、播放锁定与紧急退档', () => {
    const s = new TierSelector();
    const choose = (now: number, extra = {}) => s.select(index,{...demand,now,...extra});
    expect(choose(0)).toBeUndefined();
    expect(choose(1999)).toBeUndefined();
    expect(choose(2000)).toBe(tier);
    expect(choose(6000,{cssWidth:490})).toBe(tier);
    expect(choose(9000,{cssWidth:490})).toBe(tier);
    expect(choose(10000,{cssWidth:200,playing:true})).toBe(tier);
    expect(choose(13000,{cssWidth:200,playing:true})).toBe(tier);
    expect(choose(14000,{playing:true,budget:16<<20})).toBeUndefined();
    expect(choose(17000,{skin:'christmas'})).toBeUndefined();
  });
  it('缺清单、错误逻辑画布、测试专用档不装载', () => {
    const m = normalizeSpriteManifest({version:3,packWidth:2048});
    const base = new Map([[tier.manifest,m]]);
    expect(verifiedGroups(index,'/hd',base,'default',1).groups.get('rig.json')?.baseUrl).toBe('/hd/default/rig/2048/r1');
    expect(verifiedGroups({...index,logicalWidth:2048},'/hd',base,'default',1).groups.size).toBe(0);
    expect(verifiedGroups({...index,tiers:[{...tier,testOnly:true}]},'/hd',base,'default',1).groups.size).toBe(0);
    for (const flag of [{testOnly:true}, {autoLoad:false}, {productionReady:false}]) {
      expect(verifiedGroups({...index,...flag},'/hd',base,'default',1).groups.size).toBe(0);
    }
    expect(verifiedGroups(index,'/hd',new Map(),'default',1).groups.size).toBe(0);
  });
  it('无适配、验签错误、断网、无空间及摘要错误均不切指针', async () => {
    const raw = new TextEncoder().encode(JSON.stringify(index));
    const commitPointer = vi.fn();
    const discard = vi.fn();
    const store: PackStore = {
      verifySignature: async () => true, freeBytes: async () => 10<<20,
      stage: async () => ({read:async () => new ArrayBuffer(1),commitPointer,discard,validateGroups:async () => true}),
    };
    for (const s of [undefined, {...store,verifySignature:async () => false},
      {...store,stage:async () => { throw Error('offline'); }}, {...store,freeBytes:async () => 0},store]) {
      expect(await installPack(s,raw,new Uint8Array())).toBe(false);
    }
    expect(discard).toHaveBeenCalledOnce();
    expect(commitPointer).not.toHaveBeenCalled();
  });
});

it('960 基包按实际像素严格越过 1280，播放中重计稳态，拔屏和预算压力回基包', () => {
  const selector = new TierSelector();
  const choose = (now: number, cssWidth: number, extra = {}) =>
    selector.select(index, { ...demand, baseWidth: 960, now, cssWidth, ...extra });
  expect(choose(0, 640)).toBeUndefined();
  expect(choose(2400, 640)).toBeUndefined();
  expect(choose(2600, 641)).toBeUndefined();
  expect(choose(5000, 641, { playing: true })).toBeUndefined();
  expect(choose(5100, 641)).toBeUndefined();
  expect(choose(7099, 641)).toBeUndefined();
  expect(choose(7100, 641)).toBe(tier);
  expect(choose(7200, 350, { dpr: 1 })).toBe(tier);
  expect(choose(9200, 350, { dpr: 1 })).toBeUndefined();
  expect(choose(9400, 900)).toBeUndefined();
  expect(choose(11400, 900)).toBe(tier);
  expect(choose(11401, 900, { pressure: true, playing: true })).toBeUndefined();
  for (const extra of [{ mobile: true }, { budget: (64 << 20) - 1 }]) {
    expect(choose(12000, 900, extra)).toBeUndefined();
    expect(choose(15000, 900, extra)).toBeUndefined();
  }
});
