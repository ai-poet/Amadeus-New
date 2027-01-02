import { describe, expect, it } from 'vitest';
import {
  analyzeHandPose,
  createHandGestureStateMachine,
  isTwoHandSymmetricHeart,
  pickPetTouchQuote,
  STAGE_PET_TOUCH_EMOTION,
  STAGE_PET_TOUCH_MOTION,
  STAGE_PET_TOUCH_QUOTES,
  type HandLandmark,
} from './handGestureMachine';

/**
 * 构造真实比例的 21 点手部关键点（原始摄像头未镜像坐标），支持张开手掌、握拳、食指指向、单手比心。
 */
function makeArticulatedHand(
  rawCenterX: number,
  rawCenterY: number,
  kind: 'open' | 'fist' | 'point' | 'heart',
  opts: { scale?: number; pinchDist?: number } = {},
): HandLandmark[] {
  const s = opts.scale ?? 0.12; // palmScale = dist(wrist #0, middle MCP #9)
  const wrist = { x: rawCenterX, y: rawCenterY + s * 0.7, z: 0 };
  const mcp5 = { x: rawCenterX - s * 0.35, y: rawCenterY - s * 0.25, z: 0 };
  const mcp9 = { x: rawCenterX, y: rawCenterY - s * 0.3, z: 0 };
  const mcp13 = { x: rawCenterX + s * 0.32, y: rawCenterY - s * 0.24, z: 0 };
  const mcp17 = { x: rawCenterX + s * 0.58, y: rawCenterY - s * 0.08, z: 0 };

  const finger = (
    mcp: HandLandmark,
    dx: number,
    extended: boolean,
  ): [HandLandmark, HandLandmark, HandLandmark] => {
    if (extended) {
      return [
        { x: mcp.x + dx * s * 0.15, y: mcp.y - s * 0.55, z: 0 }, // PIP
        { x: mcp.x + dx * s * 0.22, y: mcp.y - s * 0.95, z: 0 }, // DIP
        { x: mcp.x + dx * s * 0.28, y: mcp.y - s * 1.35, z: 0 }, // TIP
      ];
    }
    // 收拢：PIP 略向上，TIP 弯回掌心内侧（与 PIP 有明显距离，避免退化）
    return [
      { x: mcp.x + dx * s * 0.06, y: mcp.y - s * 0.3, z: 0 }, // PIP
      { x: mcp.x + dx * s * 0.03, y: mcp.y + s * 0.05, z: 0 }, // DIP
      { x: mcp.x, y: mcp.y + s * 0.26, z: 0 }, // TIP
    ];
  };

  const extIndex = kind === 'open' || kind === 'point';
  const extMiddle = kind === 'open';
  const extRing = kind === 'open';
  const extPinky = kind === 'open';

  const [p6, p7, p8] = finger(mcp5, -0.5, extIndex);
  const [p10, p11, p12] = finger(mcp9, 0, extMiddle);
  const [p14, p15, p16] = finger(mcp13, 0.45, extRing);
  const [p18, p19, p20] = finger(mcp17, 0.85, extPinky);

  // 拇指（1,2,3,4）
  let p1: HandLandmark = { x: wrist.x - s * 0.32, y: wrist.y - s * 0.2, z: 0 };
  let p2: HandLandmark = { x: wrist.x - s * 0.55, y: wrist.y - s * 0.5, z: 0 };
  let p3: HandLandmark = { x: wrist.x - s * 0.72, y: wrist.y - s * 0.75, z: 0 };
  let p4: HandLandmark = { x: wrist.x - s * 0.92, y: wrist.y - s * 0.98, z: 0 };

  if (kind === 'heart') {
    // 拇指与食指指尖在上方捏合成圈（距离 < 0.055），其余三指收拢
    const indexTip = { x: rawCenterX - s * 0.15, y: rawCenterY - s * 0.75, z: 0 };
    const pinch = opts.pinchDist ?? 0.024;
    p6.x = rawCenterX - s * 0.32;
    p6.y = rawCenterY - s * 0.55;
    p7.x = rawCenterX - s * 0.22;
    p7.y = rawCenterY - s * 0.68;
    p8.x = indexTip.x;
    p8.y = indexTip.y;
    p1 = { x: wrist.x - s * 0.28, y: wrist.y - s * 0.22, z: 0 };
    p2 = { x: wrist.x - s * 0.42, y: wrist.y - s * 0.52, z: 0 };
    p3 = { x: indexTip.x - s * 0.2, y: indexTip.y + s * 0.18, z: 0 };
    p4 = { x: indexTip.x - pinch, y: indexTip.y + 0.005, z: 0 };
  } else if (kind === 'fist' || kind === 'point') {
    p3 = { x: rawCenterX + s * 0.08, y: rawCenterY + s * 0.08, z: 0 };
    p4 = { x: rawCenterX + s * 0.25, y: rawCenterY + s * 0.12, z: 0 };
  }

  return [
    wrist,
    p1, p2, p3, p4,
    mcp5, p6, p7, p8,
    mcp9, p10, p11, p12,
    mcp13, p14, p15, p16,
    mcp17, p18, p19, p20,
  ];
}

describe('摄像头手势 2.0（纯几何规则：wave / heart / palm_stop / look_point）', () => {
  it('analyzeHandPose 准确识别张开手掌、食指指向、中上部单手比心与双手对称比心，握拳与退化点不误判', () => {
    const open = analyzeHandPose(makeArticulatedHand(0.5, 0.5, 'open'));
    expect(open).not.toBeNull();
    expect(open!.openPalm).toBe(true);
    expect(open!.uprightOpenPalm).toBe(true);
    expect(open!.extendedCount).toBeGreaterThanOrEqual(4);
    expect(open!.pointingIndex).toBe(false);
    expect(open!.singleHandHeart).toBe(false);

    const point = analyzeHandPose(makeArticulatedHand(0.5, 0.5, 'point'));
    expect(point).not.toBeNull();
    expect(point!.pointingIndex).toBe(true);
    expect(point!.openPalm).toBe(false);
    expect(point!.singleHandHeart).toBe(false);

    const upperHeart = analyzeHandPose(makeArticulatedHand(0.5, 0.34, 'heart'));
    expect(upperHeart).not.toBeNull();
    expect(upperHeart!.singleHandHeart).toBe(true);
    expect(upperHeart!.pointingIndex).toBe(false);

    // 位于下半屏的捏合不判为单手比心（避免与立绘内 poke 冲突）
    const lowerPinch = analyzeHandPose(makeArticulatedHand(0.5, 0.72, 'heart'));
    expect(lowerPinch).not.toBeNull();
    expect(lowerPinch!.singleHandHeart).toBe(false);

    const fist = analyzeHandPose(makeArticulatedHand(0.5, 0.5, 'fist'));
    expect(fist).not.toBeNull();
    expect(fist!.openPalm).toBe(false);
    expect(fist!.uprightOpenPalm).toBe(false);
    expect(fist!.pointingIndex).toBe(false);
    expect(fist!.singleHandHeart).toBe(false);

    // 双手对称比心：左右两只手食指与拇指在中间靠拢
    const leftHand = makeArticulatedHand(0.42, 0.45, 'heart');
    const rightHand = makeArticulatedHand(0.58, 0.45, 'heart');
    // 调整指尖在中央靠近
    leftHand[8] = { x: 0.48, y: 0.38, z: 0 };
    leftHand[4] = { x: 0.48, y: 0.44, z: 0 };
    rightHand[8] = { x: 0.52, y: 0.38, z: 0 };
    rightHand[4] = { x: 0.52, y: 0.44, z: 0 };
    const leftPose = analyzeHandPose(leftHand, { mirror: false });
    const rightPose = analyzeHandPose(rightHand, { mirror: false });
    expect(isTwoHandSymmetricHeart(leftPose, rightPose)).toBe(true);
  });

  it('挥手 wave：张开手掌 0.9s 内左右摆动 ≥2 次反转触发一次，幅度不足/握拳不误触，冷却 2s', () => {
    const sm = createHandGestureStateMachine({ mirror: false });

    // 1. 微小抖动（幅度 < 0.07）不触发 wave
    for (const [x, ts] of [
      [0.48, 0],
      [0.52, 120],
      [0.49, 240],
      [0.52, 360],
      [0.48, 480],
    ] as const) {
      expect(sm.update({ landmarks: makeArticulatedHand(x, 0.32, 'open'), ts }).gesture).toBeNull();
    }

    // 2. 握拳左右挥动不触发 wave（必须张开手掌）
    sm.reset();
    for (const [x, ts] of [
      [0.3, 0],
      [0.5, 150],
      [0.3, 300],
      [0.5, 450],
    ] as const) {
      expect(sm.update({ landmarks: makeArticulatedHand(x, 0.32, 'fist'), ts }).gesture).toBeNull();
    }

    // 3. 张开手掌 0.9s 内左→右→左→右（2 次反转，单段幅度 0.2）触发一次 wave
    sm.reset();
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 1180 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 1360 }).gesture).toBeNull();
    const hit = sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 1540 });
    expect(hit.gesture).toBe('wave');

    // 4. 2s 冷却期内继续挥手不重复触发
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 1800 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 2000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 2200 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 2400 }).gesture).toBeNull();

    // 5. 越过 2s 冷却后可再次挥手触发
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 3600 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 3750 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.3, 0.32, 'open'), ts: 3900 }).gesture).toBeNull();
    expect(sm.update({ landmarks: makeArticulatedHand(0.5, 0.32, 'open'), ts: 4050 }).gesture).toBe('wave');
  });

  it('比心 heart：中上部单手比心与双手对称比心均触发一次且遵守 2s 冷却', () => {
    const sm = createHandGestureStateMachine({ mirror: false });
    const heartLm = makeArticulatedHand(0.5, 0.34, 'heart');

    // 保持未满 350ms 不触发
    expect(sm.update({ landmarks: heartLm, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: heartLm, ts: 1250 }).gesture).toBeNull();
    // 满 350ms 触发一次 heart
    expect(sm.update({ landmarks: heartLm, ts: 1360 }).gesture).toBe('heart');
    // 一直举着不重复触发
    expect(sm.update({ landmarks: heartLm, ts: 4000 }).gesture).toBeNull();

    // 放下后在冷却内重新举起不触发，过 2s 冷却再举起触发
    const fistLm = makeArticulatedHand(0.5, 0.34, 'fist');
    sm.reset();
    const leftHand = makeArticulatedHand(0.42, 0.48, 'heart');
    const rightHand = makeArticulatedHand(0.58, 0.48, 'heart');
    leftHand[8] = { x: 0.48, y: 0.4, z: 0 };
    leftHand[4] = { x: 0.48, y: 0.46, z: 0 };
    rightHand[8] = { x: 0.52, y: 0.4, z: 0 };
    rightHand[4] = { x: 0.52, y: 0.46, z: 0 };

    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 1230 }).gesture).toBe('heart');
    // 放开后 1s 内（冷却中）再次比心不触发
    expect(sm.update({ landmarks: fistLm, ts: 1500 }).gesture).toBeNull();
    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 2000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 2300 }).gesture).toBeNull();
    // 冷却满 2s 后重新比心触发
    expect(sm.update({ landmarks: fistLm, ts: 3100 }).gesture).toBeNull();
    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 3250 }).gesture).toBeNull();
    expect(sm.update({ landmarks: leftHand, secondaryLandmarks: rightHand, ts: 3500 }).gesture).toBe('heart');
  });

  it('手掌向前=停下 palm_stop：直立张开手掌静止 ~700ms 触发一次，不误触 pet，冷却 2s', () => {
    const sm = createHandGestureStateMachine({ mirror: false });
    const palmLm = makeArticulatedHand(0.5, 0.55, 'open');

    // 即使在立绘包围盒内，举起直立停下手掌在 350ms 也不应误触发 pet
    expect(sm.update({ landmarks: palmLm, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 1360 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 1650 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 1710 }).gesture).toBe('palm_stop');

    // 一直静止不连发
    expect(sm.update({ landmarks: palmLm, ts: 4500 }).gesture).toBeNull();

    // 放下后在 2s 冷却期内再举起不触发，过冷却后触发
    const fistLm = makeArticulatedHand(0.5, 0.55, 'fist');
    expect(sm.update({ landmarks: fistLm, ts: 2000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 2500 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 3300 }).gesture).toBeNull(); // 3300 - 1710 = 1590 < 2000
    expect(sm.update({ landmarks: fistLm, ts: 3400 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 3500 }).gesture).toBeNull();
    expect(sm.update({ landmarks: palmLm, ts: 4220 }).gesture).toBe('palm_stop');
  });

  it('指向「看这个」look_point：仅食指伸展保持 ~600ms 触发一次，冷却 ≥3s，手移开不误触', () => {
    const sm = createHandGestureStateMachine({ mirror: false });
    const pointLm = makeArticulatedHand(0.5, 0.55, 'point');

    expect(sm.update({ landmarks: pointLm, ts: 1000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 1400 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 1580 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 1610 }).gesture).toBe('look_point');

    // 冷却 ≥3s（3200ms）：放下后再指向在 3s 内不重复触发
    const fistLm = makeArticulatedHand(0.5, 0.55, 'fist');
    expect(sm.update({ landmarks: fistLm, ts: 2000 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 2600 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 3300 }).gesture).toBeNull(); // 3300 - 1610 = 1690 < 3200
    expect(sm.update({ landmarks: fistLm, ts: 4200 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 4500 }).gesture).toBeNull();
    expect(sm.update({ landmarks: pointLm, ts: 5120 }).gesture).toBe('look_point');
  });

  it('新手势动作/表情/台词映射完整且不连续重复', () => {
    expect(STAGE_PET_TOUCH_MOTION.wave).toBe('wave');
    expect(STAGE_PET_TOUCH_MOTION.heart).toBe('shy');
    expect(STAGE_PET_TOUCH_MOTION.palm_stop).toBe('shake');
    expect(STAGE_PET_TOUCH_MOTION.look_point).toBe('think');

    expect(STAGE_PET_TOUCH_EMOTION.wave).toBe('happy');
    expect(STAGE_PET_TOUCH_EMOTION.heart).toBe('embarrassed');
    expect(STAGE_PET_TOUCH_EMOTION.palm_stop).toBe('silly');
    expect(STAGE_PET_TOUCH_EMOTION.look_point).toBe('thinking');

    for (const g of ['wave', 'heart', 'palm_stop', 'look_point'] as const) {
      const pool = STAGE_PET_TOUCH_QUOTES[g];
      expect(pool.length).toBeGreaterThanOrEqual(4);
      const first = pickPetTouchQuote(g, '', () => 0);
      const second = pickPetTouchQuote(g, first, () => 0);
      expect(second).not.toBe(first);
    }
    expect(STAGE_PET_TOUCH_QUOTES.palm_stop[0]).toContain('安静');
    expect(STAGE_PET_TOUCH_QUOTES.wave[0]).toContain('回来');
  });
});
