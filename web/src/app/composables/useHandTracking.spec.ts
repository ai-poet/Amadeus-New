import { describe, expect, it } from 'vitest';
import {
  checkHandModelAvailable,
  computeMotionCentroid,
  createHandGestureStateMachine,
  extractHandFeatures,
  HAND_MODEL_ASSET_PATH,
  HAND_MODEL_UNAVAILABLE_REASON,
  HAND_MODEL_WASM_ROOT,
  isPointInRect,
  PET_SPRITE_BBOX,
  pickPetTouchQuote,
  STAGE_PET_TOUCH_QUOTES,
  STAGE_SPRITE_BBOX,
  type HandLandmark,
} from './useHandTracking';

/** 构造 21 点合成手部关键点（原始摄像头未镜像坐标系），支持自定义捏合距离 */
function makeSyntheticHand(
  rawX: number,
  rawY: number,
  opts: { pinchDist?: number } = {},
): HandLandmark[] {
  const pinch = opts.pinchDist ?? 0.14;
  const pts: HandLandmark[] = Array.from({ length: 21 }, () => ({ x: rawX, y: rawY, z: 0 }));
  // 掌心锚点：0(腕), 5(食指根), 9(中指根), 13(无名指根), 17(小指根)
  pts[0] = { x: rawX, y: rawY + 0.08, z: 0 };
  pts[5] = { x: rawX - 0.03, y: rawY + 0.02, z: 0 };
  pts[9] = { x: rawX, y: rawY + 0.02, z: 0 };
  pts[13] = { x: rawX + 0.03, y: rawY + 0.02, z: 0 };
  pts[17] = { x: rawX + 0.05, y: rawY + 0.04, z: 0 };
  // 食指指尖(#8) 与拇指指尖(#4)
  pts[8] = { x: rawX, y: rawY, z: 0 };
  pts[4] = { x: rawX + pinch, y: rawY, z: 0 };
  return pts;
}

describe('composables/useHandTracking', () => {
  it('模型与 wasm 路径均为同源离线路径，不走外网 CDN，且缺失模型时优雅降级', async () => {
    expect(HAND_MODEL_WASM_ROOT).toBe('/models/hand');
    expect(HAND_MODEL_ASSET_PATH).toBe('/models/hand/hand_landmarker.task');
    expect(HAND_MODEL_WASM_ROOT).not.toMatch(/^https?:\/\//);
    expect(HAND_MODEL_ASSET_PATH).not.toMatch(/^https?:\/\//);
    expect(HAND_MODEL_UNAVAILABLE_REASON).toContain('未内置离线手势模型');

    // 404 → 不可用
    expect(
      await checkHandModelAvailable((async () => ({
        ok: false,
        status: 404,
        headers: new Headers(),
      })) as unknown as typeof fetch),
    ).toBe(false);

    // 200 但被回落成 text/html → 不可用
    expect(
      await checkHandModelAvailable((async () => ({
        ok: true,
        status: 200,
        headers: new Headers({ 'content-type': 'text/html; charset=utf-8' }),
      })) as unknown as typeof fetch),
    ).toBe(false);

    // 200 二进制模型 → 可用
    expect(
      await checkHandModelAvailable((async () => ({
        ok: true,
        status: 200,
        headers: new Headers({ 'content-type': 'application/octet-stream' }),
      })) as unknown as typeof fetch),
    ).toBe(true);

    // 网络异常 → 不可用（不抛错）
    expect(
      await checkHandModelAvailable((async () => {
        throw new Error('offline');
      }) as unknown as typeof fetch),
    ).toBe(false);
  });

  it('bbox 常量与边界映射：舞台为宽 45% × 高 60% 底部对齐', () => {
    expect(STAGE_SPRITE_BBOX).toEqual({ x: 0.275, y: 0.4, width: 0.45, height: 0.6 });
    expect(STAGE_SPRITE_BBOX.x + STAGE_SPRITE_BBOX.width).toBeCloseTo(0.725, 5);
    expect(STAGE_SPRITE_BBOX.y + STAGE_SPRITE_BBOX.height).toBeCloseTo(1.0, 5);

    expect(isPointInRect({ x: 0.5, y: 0.7 }, STAGE_SPRITE_BBOX)).toBe(true);
    expect(isPointInRect({ x: 0.275, y: 0.4 }, STAGE_SPRITE_BBOX)).toBe(true);
    expect(isPointInRect({ x: 0.725, y: 1.0 }, STAGE_SPRITE_BBOX)).toBe(true);
    expect(isPointInRect({ x: 0.274, y: 0.7 }, STAGE_SPRITE_BBOX)).toBe(false);
    expect(isPointInRect({ x: 0.726, y: 0.7 }, STAGE_SPRITE_BBOX)).toBe(false);
    expect(isPointInRect({ x: 0.5, y: 0.39 }, STAGE_SPRITE_BBOX)).toBe(false);

    expect(isPointInRect({ x: 0.5, y: 0.7 }, PET_SPRITE_BBOX)).toBe(true);
    expect(isPointInRect({ x: 0.5, y: 0.2 }, PET_SPRITE_BBOX)).toBe(false);
  });

  it('extractHandFeatures 正确计算掌心均值、食指指尖、镜像与捏合', () => {
    const hand = makeSyntheticHand(0.2, 0.6, { pinchDist: 0.02 });
    const mirrored = extractHandFeatures(hand, { mirror: true });
    expect(mirrored).not.toBeNull();
    expect(mirrored!.x).toBeCloseTo(0.8, 5);
    expect(mirrored!.y).toBeCloseTo(0.6, 5);
    // 掌心 x 原始均值: (0.2 + 0.17 + 0.2 + 0.23 + 0.25) / 5 = 0.21 → 镜像后 0.79
    expect(mirrored!.palm.x).toBeCloseTo(0.79, 5);
    expect(mirrored!.pinchDistance).toBeCloseTo(0.02, 5);
    expect(mirrored!.pinching).toBe(true);

    const unmirrored = extractHandFeatures(hand, { mirror: false });
    expect(unmirrored!.x).toBeCloseTo(0.2, 5);
    expect(unmirrored!.palm.x).toBeCloseTo(0.21, 5);

    const openHand = extractHandFeatures(makeSyntheticHand(0.5, 0.6, { pinchDist: 0.15 }), { mirror: true });
    expect(openHand!.pinching).toBe(false);
  });

  it('镜像映射：默认 mirror=true 将 x 转为 1-x，mirror=false 保持原值', () => {
    const smMirror = createHandGestureStateMachine({ mirror: true });
    // 原始 x=0.8 → 镜像后 0.2（在 STAGE_SPRITE_BBOX [0.275, 0.725] 之外）
    const out1 = smMirror.update({ x: 0.8, y: 0.6, ts: 100 });
    expect(out1.x).toBeCloseTo(0.2, 5);
    expect(out1.inside).toBe(false);

    // 原始 x=0.7 → 镜像后 0.3（在 bbox 内）
    const in1 = smMirror.update({ x: 0.7, y: 0.6, ts: 200 });
    expect(in1.x).toBeCloseTo(0.3, 5);
    expect(in1.inside).toBe(true);

    const smRaw = createHandGestureStateMachine({ mirror: false });
    const rawOut = smRaw.update({ x: 0.8, y: 0.6, ts: 100 });
    expect(rawOut.x).toBeCloseTo(0.8, 5);
    expect(rawOut.inside).toBe(false);
    const rawIn = smRaw.update({ x: 0.3, y: 0.6, ts: 200 });
    expect(rawIn.x).toBeCloseTo(0.3, 5);
    expect(rawIn.inside).toBe(true);
  });

  it('停留 ≥350ms 触发摸摸（pet），且静置不重复刷屏', () => {
    const sm = createHandGestureStateMachine();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 1200 }).gesture).toBeNull();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 1349 }).gesture).toBeNull();

    const hit = sm.update({ x: 0.5, y: 0.6, ts: 1350 });
    expect(hit.gesture).toBe('pet');
    expect(hit.inside).toBe(true);

    // 一直静止不动即使过了冷却也不重复触发 pet
    expect(sm.update({ x: 0.5, y: 0.6, ts: 3200 }).gesture).toBeNull();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 5000 }).gesture).toBeNull();
  });

  it('快速进入立绘触发戳一下（poke）', () => {
    const sm = createHandGestureStateMachine();
    // 先在立绘外
    expect(sm.update({ x: 0.1, y: 0.6, ts: 1000 }).inside).toBe(false);
    // 100ms 内移动 0.4（speed = 4.0/s >> 1.2/s）快速进入
    const hit = sm.update({ x: 0.5, y: 0.6, ts: 1100 });
    expect(hit.inside).toBe(true);
    expect(hit.gesture).toBe('poke');
  });

  it('捏合（拇指-食指靠近）触发戳一下（poke），持续捏住不连发', () => {
    const sm = createHandGestureStateMachine();
    // 先在立绘内张开手停留一小会儿（< 350ms）
    expect(sm.update({ landmarks: makeSyntheticHand(0.5, 0.6, { pinchDist: 0.14 }), ts: 1000 }).gesture).toBeNull();
    // 捏合瞬间触发 poke
    const pinched = sm.update({ landmarks: makeSyntheticHand(0.5, 0.6, { pinchDist: 0.02 }), ts: 1100 });
    expect(pinched.gesture).toBe('poke');
    expect(pinched.pinching).toBe(true);
    // 一直保持捏合即使过了冷却也不会一直连发，必须先松开再捏合
    expect(sm.update({ landmarks: makeSyntheticHand(0.5, 0.6, { pinchDist: 0.02 }), ts: 3000 }).gesture).toBeNull();
    // 松开后再次捏合且冷却已过 → 再次触发 poke
    expect(sm.update({ landmarks: makeSyntheticHand(0.5, 0.6, { pinchDist: 0.14 }), ts: 3100 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeSyntheticHand(0.5, 0.6, { pinchDist: 0.02 }), ts: 3200 }).gesture).toBe('poke');
  });

  it('在立绘内持续滑动触发连摸（stroke），每 ~2s 一次', () => {
    const sm = createHandGestureStateMachine();
    // 0 -> 350ms：先触发 pet
    expect(sm.update({ x: 0.4, y: 0.6, ts: 0 }).gesture).toBeNull();
    expect(sm.update({ x: 0.4, y: 0.6, ts: 350 }).gesture).toBe('pet');

    // 在立绘内缓慢来回滑动（距离累计 >= 0.12），未满 2000ms 不触发
    expect(sm.update({ x: 0.48, y: 0.6, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ x: 0.56, y: 0.6, ts: 2200 }).gesture).toBeNull();

    // 达到 2350ms（距上次触发 2000ms）且累计滑动 >= 0.12 → stroke
    expect(sm.update({ x: 0.6, y: 0.6, ts: 2350 }).gesture).toBe('stroke');

    // 继续滑动，下一轮 2000ms 后再次 stroke
    expect(sm.update({ x: 0.5, y: 0.6, ts: 3300 }).gesture).toBeNull();
    expect(sm.update({ x: 0.4, y: 0.6, ts: 4350 }).gesture).toBe('stroke');
  });

  it('1.6s 冷却期内不重复触发，离开 ≥400ms 后复位可再次摸摸', () => {
    const sm = createHandGestureStateMachine();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 0 }).gesture).toBeNull();
    expect(sm.update({ x: 0.5, y: 0.6, ts: 350 }).gesture).toBe('pet');

    // 离开不足 400ms（短暂闪烁）不复位
    expect(sm.update({ x: 0.1, y: 0.2, ts: 500 }).inside).toBe(false);
    expect(sm.update({ x: 0.5, y: 0.6, ts: 700 }).gesture).toBeNull();

    // 真正离开 >= 400ms 后复位
    expect(sm.update({ x: 0.1, y: 0.2, ts: 800 }).inside).toBe(false);
    expect(sm.update({ x: 0.1, y: 0.2, ts: 1200 }).inside).toBe(false);

    // 冷却期（350 + 1600 = 1950ms）内快速进入也被冷却拦下
    expect(sm.update({ x: 0.5, y: 0.6, ts: 1300 }).gesture).toBeNull();

    // 离开复位并越过 1.6s 冷却后缓慢重新进入并停留 350ms → 再次触发 pet
    expect(sm.update({ x: 0.5, y: 0.35, ts: 1400 }).inside).toBe(false);
    expect(sm.update({ x: 0.5, y: 0.35, ts: 1850 }).inside).toBe(false);
    expect(sm.update({ x: 0.5, y: 0.5, ts: 2100 }).gesture).toBeNull();
    expect(sm.update({ x: 0.5, y: 0.5, ts: 2450 }).gesture).toBe('pet');
  });

  it('低置信度或手丢失 >=400ms 自动复位，且支持动态切换 bbox', () => {
    const sm = createHandGestureStateMachine({ bbox: STAGE_SPRITE_BBOX });
    expect(sm.update({ x: 0.5, y: 0.6, confidence: 0.2, ts: 0 }).visible).toBe(false);
    expect(sm.update({ x: 0.5, y: 0.6, confidence: 0.9, ts: 100 }).visible).toBe(true);
    expect(sm.update({ x: 0.5, y: 0.6, confidence: 0.9, ts: 450 }).gesture).toBe('pet');

    // 手从画面消失 450ms → 复位
    expect(sm.update({ landmarks: null, ts: 600 }).visible).toBe(false);
    expect(sm.update({ landmarks: null, ts: 1050 }).visible).toBe(false);

    // 切换为桌宠 bbox 后可命中更宽的 x 范围
    sm.setBbox(PET_SPRITE_BBOX);
    expect(sm.getBbox()).toEqual(PET_SPRITE_BBOX);
    // 原始 x=0.1 → 镜像后 0.9（在 PET_SPRITE_BBOX [0.05, 0.95] 内，但不在 STAGE_SPRITE_BBOX 内）
    const inPet = sm.update({ x: 0.1, y: 0.6, ts: 2100 });
    expect(inPet.inside).toBe(true);
    expect(sm.update({ x: 0.1, y: 0.6, ts: 2450 }).gesture).toBe('pet');
  });

  it('合成 21 点 landmark 全流程序列：进入→停留摸摸→滑动连摸→捏合戳→离开复位', () => {
    const sm = createHandGestureStateMachine();
    const events: Array<{ ts: number; gesture: string | null }> = [];
    const feed = (rawX: number, rawY: number, ts: number, pinchDist = 0.14) => {
      const s = sm.update({ landmarks: makeSyntheticHand(rawX, rawY, { pinchDist }), confidence: 0.95, ts });
      if (s.gesture) events.push({ ts, gesture: s.gesture });
      return s;
    };

    feed(0.5, 0.2, 0);      // 上方 bbox 外
    feed(0.5, 0.55, 500);   // 缓慢进入 bbox（speed=0.7 < 1.2）
    feed(0.5, 0.55, 850);   // 停留 350ms -> pet
    feed(0.42, 0.55, 1600); // 滑动
    feed(0.58, 0.55, 2900); // 累计滑动 + >=2000ms -> stroke
    feed(0.55, 0.55, 4600, 0.02); // 越过 1.6s 冷却后捏合 -> poke
    sm.update({ landmarks: null, ts: 4700 });
    sm.update({ landmarks: null, ts: 5200 }); // 消失 >=400ms 复位
    feed(0.5, 0.6, 6500);
    feed(0.5, 0.6, 6850);   // 再次停留 350ms -> pet

    expect(events).toEqual([
      { ts: 850, gesture: 'pet' },
      { ts: 2900, gesture: 'stroke' },
      { ts: 4600, gesture: 'poke' },
      { ts: 6850, gesture: 'pet' },
    ]);
  });

  it('帧差质心兜底 computeMotionCentroid 正确计算镜像运动中心', () => {
    const w = 64;
    const h = 48;
    const prev = new Uint8Array(w * h);
    const curr = new Uint8Array(w * h);
    // 在左侧 x in [10..20), y in [20..30) 制造明显亮度变化
    for (let y = 20; y < 30; y++) {
      for (let x = 10; x < 20; x++) {
        curr[y * w + x] = 120;
      }
    }
    const res = computeMotionCentroid(prev, curr, w, h, { mirror: true });
    expect(res).not.toBeNull();
    // 质心 rawX ≈ 14.5/63 ≈ 0.23 → 镜像后 ≈ 0.77
    expect(res!.x).toBeGreaterThan(0.7);
    expect(res!.x).toBeLessThan(0.82);
    expect(res!.y).toBeGreaterThan(0.45);
    expect(res!.y).toBeLessThan(0.58);
    expect(computeMotionCentroid(prev, prev, w, h)).toBeNull();
  });

  it('台词池每个动作 4–6 句且 pickPetTouchQuote 不连续重复', () => {
    for (const gesture of ['pet', 'poke', 'stroke'] as const) {
      const pool = STAGE_PET_TOUCH_QUOTES[gesture];
      expect(pool.length).toBeGreaterThanOrEqual(4);
      expect(pool.length).toBeLessThanOrEqual(6);
      expect(new Set(pool).size).toBe(pool.length);

      for (const last of pool) {
        const picked = pickPetTouchQuote(gesture, last, () => 0);
        expect(picked).not.toBe(last);
        expect(pool).toContain(picked);
      }
    }
  });
});
