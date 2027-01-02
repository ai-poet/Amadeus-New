import type { ClipEntry } from './types';

export type IdleRule = {
  id: string; family: string; weight: number; minIdleMs: number; cooldownMs: number;
  places: string[]; slots: string[]; cost: 'micro' | 'clip' | 'long'; frames: number;
  allowLoop?: boolean;
};
function rule(id: string, family: string, weight: number, seconds: number, minutes: number,
  frames: number, places: string[] = [], slots: string[] = [], allowLoop = false): IdleRule {
  return { id, family, weight, minIdleMs: seconds * 1000, cooldownMs: minutes * 60000,
    places, slots, frames, cost: frames > 24 ? 'long' : 'clip', ...(allowLoop ? { allowLoop: true } : {}) };
}
export const idleRules = [
  rule('idle_window','look',18,90,8,24),
  rule('window_idle','look',18,90,8,24,[],[],true),
  rule('idle_book','desk',12,240,15,32,['desk']),
  rule('idle_hair','hand',15,90,7,20),
  rule('hair_tidy','hand',15,90,7,20,[],[],true),
  rule('hair_tuck','hand',8,90,10,20,[],[],true),
  rule('idle_keys','desk',10,180,10,24,['desk']),
  rule('idle_cuff','hand',8,60,5,16),
  rule('idle_fingers','hand',8,60,5,16),
  rule('idle_light','look',6,300,20,24,[],['evening','late','dawn']),
];
const families: Record<string,string> = {
  idle_glance: 'look', idle_sigh: 'quiet', idle_hum: 'quiet', idle_fidget: 'hand',
  yawn_tired: 'stretch', stretch: 'stretch',
  window_idle: 'look', hair_tidy: 'hand', hair_tuck: 'hand',
};
export type IdleHistory = { recent: string[]; until: Record<string,number>; seed: number };
export type IdleScene = { window?: boolean; book?: boolean; lamp?: boolean; keyboard?: boolean };
type Context = {
  now: number; silenceMs: number; slot: string; place: string; scene: IdleScene;
  compat: 'full' | 'none' | 'sigh-only'; skin: string; pose?: string | null;
  visible: boolean; owner: boolean; busy: boolean; lowEnd?: boolean;
  available: (id: string) => (Partial<ClipEntry> & { skin?: string; backgrounds?: string[] }) | undefined;
  legacy: Record<string, number>;
};
export const frameDelay = (random: () => number) => Math.round(120 + random() * 130);

export class IdlePolicy {
  history: IdleHistory;
  constructor(seed = Math.floor(Math.random() * 0xffffffff)) {
    this.history = { recent: [], until: {}, seed };
  }
  random = () => {
    this.history.seed = (Math.imul(this.history.seed,1664525) + 1013904223) >>> 0;
    return this.history.seed / 4294967296;
  };
  candidates(c: Context) {
    if (!c.owner || !c.visible || c.busy || c.compat === 'none') return [];
    const { recent, until } = this.history;
    const legacy = Object.entries(c.legacy).map(([id,weight]) =>
      rule(id, families[id] ?? id, weight, id === 'yawn_tired' ? 180 : 0, 0, 0));
    const family = (id: string) => families[id] ?? idleRules.find(r => r.id === id)?.family;
    const pool = [];
    for (const r of [...legacy, ...idleRules]) {
      const { id } = r;
      if (!r.weight || c.silenceMs < r.minIdleMs || (until[id] ?? 0) > c.now ||
          recent.slice(-2).includes(id) || (c.compat === 'sigh-only' && id !== 'idle_sigh') ||
          (r.places.length && !r.places.includes(c.place)) || (r.slots.length && !r.slots.includes(c.slot))) continue;
      if (((id === 'idle_window' || id === 'window_idle') && !c.scene.window) ||
          (id === 'idle_book' && (!c.scene.book || c.lowEnd)) ||
          (id === 'idle_light' && !c.scene.lamp) || (id === 'idle_keys' && !c.scene.keyboard)) continue;
      const asset = c.available(id);
      const loopAllowed = Boolean(r.allowLoop && asset?.fullFrame === true && asset?.source === 'generated');
      const clipWidth = asset?.packWidth ?? 960;
      const widthAllowed = clipWidth <= 960 || (loopAllowed && clipWidth <= 2048);
      if (!asset || (asset.loop && !loopAllowed) || !widthAllowed ||
          (asset.frames && (!asset.frames.length || asset.frames.length > 32)) ||
          (asset.fps !== undefined && (asset.fps <= 0 || asset.fps > 8)) ||
          (asset.skin ?? 'default') !== c.skin ||
          (asset.backgrounds?.length && !asset.backgrounds.includes(c.place)) ||
          (asset.from?.pose !== undefined && asset.from.pose !== (c.pose ?? null)) ||
          (asset.from?.poses?.length && !asset.from.poses.includes(c.pose ?? '')) ||
          (r.frames && (asset.frames?.length !== r.frames || asset.fps !== 8 || (asset.loop && !loopAllowed)))) continue;
      // 旧站姿池不适用于坐姿。整理头发只接受显式声明该姿态的同皮肤片段。
      if ((c.pose === 'pose-sit' || c.pose === 'pose-sit-desk') &&
          (id !== 'idle_hair' || !(asset.from?.pose === c.pose || asset.from?.poses?.includes(c.pose)))) continue;
      const penalty = recent.slice(-3).some(prev => family(prev) === r.family) ? .25 : 1;
      pool.push({ item: id, weight: r.weight * penalty, cooldownMs: Math.max(r.cooldownMs, asset.cooldownMs ?? 0) });
    }
    return pool;
  }

  pick(c: Context, random = this.random) {
    const pool = this.candidates(c);
    const roll = random();
    if (roll >= .8) return;
    let x = roll / .8 * pool.reduce((sum,v) => sum + v.weight,0);
    return pool.find(v => (x -= v.weight) < 0);
  }

  settle(id: string, now: number, completed: boolean, cooldownMs: number) {
    if (completed) this.history.recent = [...this.history.recent.slice(-2),id];
    this.history.until[id] = now + (completed ? cooldownMs : 15000);
  }
}
