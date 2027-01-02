import { expect, it } from 'vitest';
import { IdlePolicy, idleRules } from './idlePolicy';
import { cueReason, newerCue, type PlayCue } from './stageOwner';
import { computeIdleClipWeights, resolveIdleTimeSlot } from '../views/chat/stageIdleAmbient';

const context = {
  now: 0, silenceMs: 900000, slot:'day',place:'desk',scene:{window:true,lamp:true,keyboard:true,book:true},
  visible:true,owner:true,compat:'full' as const,skin:'default',busy:false,
  legacy:{idle_glance:25,idle_sigh:15,idle_fidget:35,idle_hum:20},
  available: (id: string) => ({ frames:Array<string>(idleRules.find(r=>r.id===id)?.frames ?? 16).fill('f'),fps:8 }),
};

it('固定种子虚拟 24h，唯一 owner、可用性、冷却和近期排除', () => {
  const run = () => {
    const p = new IdlePolicy(451);
    const seen: string[] = [];
    const last = new Map<string,number>();
    const start = new Date(2026,11,28).getTime();
    for (let elapsed=0; elapsed<86400000; elapsed+=95000) {
      const now = start+elapsed;
      const slot = resolveIdleTimeSlot(now);
      const legacy = computeIdleClipWeights({ ...context, place:'desk', slot });
      const c = {...context, now, slot, legacy};
      expect(p.candidates({...c,owner:false})).toEqual([]);
      const choice = p.pick(c);
      if (!choice) continue;
      const id = choice.item;
      expect(seen.slice(-2)).not.toContain(id);
      expect(now).toBeGreaterThanOrEqual(last.get(id) ?? 0);
      if (id==='idle_light') expect(['late','dawn','evening']).toContain(slot);
      if (id==='yawn_tired') expect(['late','dawn']).toContain(slot);
      p.settle(id,now,true,choice.cooldownMs);
      seen.push(id);
      last.set(id,now+choice.cooldownMs);
    }
    expect(new Set(seen)).toContain('idle_hair');
    return seen;
  };
  expect(run()).toEqual(run());
});

it('场景、姿态、低落、强情绪、缺图、皮肤和打断是硬约束', () => {
  const p = new IdlePolicy(123);
  for (const extra of [{skin:'christmas'},{visible:false},{busy:true},{compat:'none' as const},
    {available:()=>undefined},{available:()=>({from:{pose:'sit'}})}]) {
    expect(p.candidates({...context,...extra})).toEqual([]);
  }
  expect(p.candidates({...context,compat:'sigh-only'}).map(x=>x.item)).toEqual(['idle_sigh']);
  expect(p.candidates({...context,scene:{}}).map(x=>x.item)).not.toContain('idle_window');
  expect(p.candidates({...context,lowEnd:true}).map(x=>x.item)).not.toContain('idle_book');
  const seated = {...context, pose: 'pose-sit'};
  expect(p.candidates(seated)).toEqual([]);
  expect(p.candidates({...seated, available: id =>
    ({...context.available(id), from: {poses: ['pose-sit']}})}).map(x => x.item)).toEqual(['idle_hair']);
  expect(p.pick(context,()=>.8)).toBeUndefined();
  p.settle('idle_hair',0,false,420000);
  expect(p.history.recent).toEqual([]);
  expect(p.history.until.idle_hair).toBe(15000);
  p.settle('idle_fidget',0,true,0);
  expect(p.candidates({...context,now:15000}).find(x=>x.item==='idle_hair')?.weight).toBe(3.75);
});

it('回推按 epoch 和 seq 去重，忽略远端墙钟', () => {
  const cue = {v:1,ownerEpoch:2,seq:7,issuedAtMs:1} as PlayCue;
  expect(newerCue(cue,1,88)).toBe(true);
  expect(newerCue(cue,2,7)).toBe(false);
  expect(newerCue(cue,3,1)).toBe(false);
});

it('闲动拒绝无限循环、超帧数、过快或高分辨率资源', () => {
  const p = new IdlePolicy();
  for (const patch of [{loop:true}, {frames:Array<string>(33).fill('frame')}, {fps:9}, {packWidth:2048}]) {
    expect(p.candidates({...context, available: id => ({...context.available(id), ...patch})})).toEqual([]);
  }
});

it('generated fullFrame 规则（window_idle / hair_tidy / hair_tuck）可达、场景门控、权重/冷却/防连播与 cueReason', () => {
  const generatedClips: Record<string, { frames: string[]; fps: number; loop: boolean; packWidth: number; source: string; fullFrame: boolean; cooldownMs: number; from: { expression: string } }> = {
    window_idle: {
      frames: Array<string>(24).fill('f'), fps: 8, loop: true, packWidth: 960,
      source: 'generated', fullFrame: true, cooldownMs: 480000, from: { expression: 'normal' },
    },
    hair_tidy: {
      frames: Array<string>(20).fill('f'), fps: 8, loop: true, packWidth: 960,
      source: 'generated', fullFrame: true, cooldownMs: 420000, from: { expression: 'normal' },
    },
    hair_tuck: {
      frames: Array<string>(20).fill('f'), fps: 8, loop: true, packWidth: 960,
      source: 'generated', fullFrame: true, cooldownMs: 600000, from: { expression: 'normal' },
    },
  };
  const baseCtx = {
    ...context,
    legacy: {},
    scene: { window: true, keyboard: true },
    available: (id: string) => generatedClips[id],
  };

  const p = new IdlePolicy(42);
  const cands = p.candidates(baseCtx);
  expect(cands.map(x => x.item).sort()).toEqual(['hair_tidy', 'hair_tuck', 'window_idle']);
  expect(cands.find(x => x.item === 'window_idle')).toMatchObject({ weight: 18, cooldownMs: 480000 });
  expect(cands.find(x => x.item === 'hair_tidy')).toMatchObject({ weight: 15, cooldownMs: 420000 });
  expect(cands.find(x => x.item === 'hair_tuck')).toMatchObject({ weight: 8, cooldownMs: 600000 });

  // scene.window 为 false 时拒绝 window_idle，保留 hair_tidy / hair_tuck
  const noWindow = p.candidates({ ...baseCtx, scene: { window: false } }).map(x => x.item).sort();
  expect(noWindow).toEqual(['hair_tidy', 'hair_tuck']);

  // 坐姿禁用新生成的站姿/侧身片段
  expect(p.candidates({ ...baseCtx, pose: 'pose-sit' })).toEqual([]);

  // 未来同源 generated fullFrame 2048 片段仍可被闲时策略接受；普通资源仍拒绝 >960
  expect(p.candidates({
    ...baseCtx,
    available: id => generatedClips[id] ? { ...generatedClips[id], packWidth: 2048 } : undefined,
  }).map(x => x.item).sort()).toEqual(['hair_tidy', 'hair_tuck', 'window_idle']);

  // 缺少 fullFrame 或 source!=='generated' 时 loop:true 仍被拒绝；旧资产 loop:true 仍被拒绝
  expect(p.candidates({
    ...baseCtx,
    available: id => generatedClips[id] ? { ...generatedClips[id], fullFrame: false } : undefined,
  })).toEqual([]);
  expect(p.candidates({
    ...baseCtx,
    available: id => generatedClips[id] ? { ...generatedClips[id], source: 'restored' } : undefined,
  })).toEqual([]);

  // 冷却与防连播 + 同族权重衰减
  p.settle('window_idle', 1000, true, 480000);
  expect(p.candidates({ ...baseCtx, now: 100000 }).map(x => x.item)).not.toContain('window_idle');
  p.settle('hair_tidy', 100000, true, 420000);
  const afterHand = p.candidates({ ...baseCtx, now: 200000 });
  expect(afterHand.map(x => x.item)).toEqual(['hair_tuck']);
  expect(afterHand[0].weight).toBe(2); // 8 * 0.25 同族 hand 衰减

  // stageOwner cueReason 归类为 idle
  expect(cueReason('window_idle')).toBe('idle');
  expect(cueReason('hair_tidy')).toBe('idle');
  expect(cueReason('hair_tuck')).toBe('idle');
});
