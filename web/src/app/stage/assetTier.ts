import type { SpriteManifest } from './types';
export { parseVariantIndex } from './variantIndex.mjs';

type Publication = { testOnly?: boolean; autoLoad?: boolean; productionReady?: boolean };
export const offlineOnly = (p: Publication) =>
  Boolean(p.testOnly || p.autoLoad === false || p.productionReady === false);
export type Tier = Publication & {
  group: 'rig' | 'gaze' | 'clips' | 'background' | 'transition';
  skin: string;
  manifest: string;
  packWidth: number;
  bytes: number;
  sha256: string;
  assetRevision: string;
  source: 'original' | 'restored' | 'redrawn';
};
export type VariantIndex = Publication & { sample?: boolean; version: 1; logicalWidth: 1024 | 2048; tiers: Tier[] };
export type VerifiedPack = {
  index: VariantIndex;
  // Only complete, verified groups under immutable revision-specific roots.
  groups: Map<string, SpriteManifest>;
  skin: string;
  budget: number;
};
export const tierKey = (t: Tier, path: string) =>
  [t.skin, t.group, t.packWidth, t.assetRevision, path].join('/');
export const effectiveDpr = (dpr = globalThis.devicePixelRatio) => Math.min(3, Math.max(1, dpr || 1));
export const layerScale = (logicalWidth: number, packWidth = 768) => logicalWidth / packWidth;

type Demand = {
  group: Tier['group']; skin: string; cssWidth: number; dpr: number;
  budget: number; baseWidth: number; now: number; playing?: boolean; pressure?: boolean; mobile?: boolean;
  allowMobileHd?: boolean; clarityFirst?: boolean;
};

// Budget is the available share for this group, after reserving the other groups.
export function textureCost(t: Pick<Tier, 'group' | 'packWidth'>) {
  return 4 * t.packWidth ** 2 * (t.group === 'rig' || t.group === 'clips' ? 4 : 1);
}

export class TierSelector {
  private selected?: Tier;
  private pending?: string;
  private since = 0;

  select(index: VariantIndex, d: Demand): Tier | undefined {
    const pixels = d.cssWidth * effectiveDpr(d.dpr);
    const allowMobile2048 = Boolean(d.group === 'clips' && d.allowMobileHd);
    const tiers = index.tiers.filter(t => !offlineOnly(index) && !offlineOnly(t) && t.skin === d.skin && t.group === d.group &&
      (!d.mobile || allowMobile2048 || t.packWidth < 2048) && textureCost(t) <= d.budget).sort((a, b) => a.packWidth - b.packWidth);
    const prev = this.selected;
    if (d.pressure || (prev && !tiers.includes(prev))) {
      this.pending = undefined;
      this.selected = undefined;
      return;
    }
    const current = prev?.packWidth ?? d.baseWidth;
    const needed = (width: number) => pixels > width * (width < current ? 1 : 1.2);
    const options = [...new Set([d.baseWidth, ...tiers.map(t => t.packWidth)])].sort((a,b) => a-b);
    let width = options.find(w => !needed(w)) ?? options[options.length - 1];
    if (!d.clarityFirst && width >= 2048 && pixels <= (current >= 2048 ? 1024 : 1280)) {
      width = options.filter(w => w < 2048).pop() ?? d.baseWidth;
    }
    if (width < current && pixels > width * 0.8) width = current;
    const next = tiers.find(t => t.packWidth === width);
    const key = next ? tierKey(next, next.manifest) : 'base';
    if (prev === next || d.playing) this.pending = undefined;
    else if (key !== this.pending) {
      this.since = d.now;
      this.pending = key;
    } else if (d.now - this.since >= 2000) {
      this.selected = next;
      this.pending = undefined;
    }
    return this.selected;
  }
}
