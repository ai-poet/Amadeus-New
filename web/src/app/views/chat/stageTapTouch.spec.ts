import { readFileSync } from 'node:fs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  createStageTapTouchController,
  getNextScenePlace,
  isInteractiveTapTarget,
  resolveStageTapHotzone,
  STAGE_LONER_HOLD_MS,
  STAGE_MOBILE_TAP_COUNT,
  STAGE_MOBILE_TAP_WINDOW_MS,
  STAGE_TAP_COOLDOWN_MS,
  STAGE_TAP_MAX_DISTANCE_PX,
  STAGE_TAP_MAX_DURATION_MS,
  stageScenePlaceLabel,
  type StageTapEvent,
  type StageTapRect,
} from './stageTapTouch';

const DESKTOP_RECT: StageTapRect = { left: 0, top: 0, width: 1280, height: 720 };
const MOBILE_RECT: StageTapRect = { left: 0, top: 0, width: 390, height: 844 };

describe('全端立绘轻点热区与场景快切（stageTapTouch）', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date(2026, 11, 30, 12, 0, 0, 0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('热区命中：桌面与手机视口下点头部命中 pet，点脸颊/肩部命中 poke，点边缘/空白不误触', () => {
    // 桌面 1280x720
    const deskHead = resolveStageTapHotzone(640, 140, DESKTOP_RECT);
    expect(deskHead?.gesture).toBe('pet');
    expect(deskHead?.zone).toBe('head');

    const deskCheek = resolveStageTapHotzone(600, 340, DESKTOP_RECT);
    expect(deskCheek?.gesture).toBe('poke');
    expect(deskCheek?.zone).toBe('cheek');

    // 桌面左侧空白背景（远离开中央立绘）不命中
    expect(resolveStageTapHotzone(100, 300, DESKTOP_RECT)).toBeNull();
    // 顶部 HUD / 底部输入区不命中
    expect(resolveStageTapHotzone(640, 20, DESKTOP_RECT)).toBeNull();
    expect(resolveStageTapHotzone(640, 680, DESKTOP_RECT)).toBeNull();

    // 手机 390x844
    const mobHead = resolveStageTapHotzone(195, 160, MOBILE_RECT);
    expect(mobHead?.gesture).toBe('pet');
    expect(mobHead?.zone).toBe('head');

    const mobCheek = resolveStageTapHotzone(150, 420, MOBILE_RECT);
    expect(mobCheek?.gesture).toBe('poke');
    expect(mobCheek?.zone).toBe('cheek');
  });

  it('轻点（<250ms、位移 <10px）与长按（600ms 独处）互斥，鼠标与触摸均生效', () => {
    const hits: StageTapEvent[] = [];
    const onLongPress = vi.fn();
    let enabled = true;

    const ctrl = createStageTapTouchController({
      getRect: () => MOBILE_RECT,
      isTapEnabled: () => enabled,
      onHotzoneHit: (hit) => hits.push(hit),
      onLongPress,
      now: () => Date.now(),
    });

    // 1. 手机触摸轻点头顶（100ms, 3px 位移）→ pet，绝不触发独处
    ctrl.onPointerDown({ pointerId: 1, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    vi.advanceTimersByTime(100);
    ctrl.onPointerMove({ pointerId: 1, clientX: 197, clientY: 162 });
    const h1 = ctrl.onPointerUp({ pointerId: 1, clientX: 197, clientY: 162, pointerType: 'touch' });
    expect(h1?.gesture).toBe('pet');
    expect(h1?.pointerType).toBe('touch');
    expect(onLongPress).not.toHaveBeenCalled();

    // 2. 越过冷却后，桌面鼠标轻点脸颊 → poke
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 20);
    ctrl.onPointerDown({ pointerId: 2, button: 0, clientX: 195, clientY: 420, pointerType: 'mouse' });
    vi.advanceTimersByTime(80);
    const h2 = ctrl.onPointerUp({ pointerId: 2, clientX: 195, clientY: 420, pointerType: 'mouse' });
    expect(h2?.gesture).toBe('poke');
    expect(h2?.pointerType).toBe('mouse');

    // 3. 中等按压（300ms >= 250ms 但 < 600ms）→ 既不是轻点也不触发长按
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 20);
    ctrl.onPointerDown({ pointerId: 3, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    vi.advanceTimersByTime(STAGE_TAP_MAX_DURATION_MS + 50);
    const h3 = ctrl.onPointerUp({ pointerId: 3, clientX: 195, clientY: 160, pointerType: 'touch' });
    expect(h3).toBeNull();
    expect(onLongPress).not.toHaveBeenCalled();

    // 4. 长按 600ms → 触发独处，松手后不再补发轻点
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 20);
    ctrl.onPointerDown({ pointerId: 4, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    vi.advanceTimersByTime(STAGE_LONER_HOLD_MS);
    expect(onLongPress).toHaveBeenCalledTimes(1);
    const h4 = ctrl.onPointerUp({ pointerId: 4, clientX: 195, clientY: 160, pointerType: 'touch' });
    expect(h4).toBeNull();
    expect(hits).toHaveLength(2);

    // 5. 设置关闭轻点后：轻点静默跳过，但长按独处仍正常
    enabled = false;
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 20);
    ctrl.onPointerDown({ pointerId: 5, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    vi.advanceTimersByTime(60);
    expect(ctrl.onPointerUp({ pointerId: 5, clientX: 195, clientY: 160, pointerType: 'touch' })).toBeNull();

    ctrl.onPointerDown({ pointerId: 6, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    vi.advanceTimersByTime(STAGE_LONER_HOLD_MS);
    expect(onLongPress).toHaveBeenCalledTimes(2);

    ctrl.dispose();
  });

  it('按钮、输入框与滚动/拖拽隔离：位移 >=10px、右键、多指或命中交互控件均不触发', () => {
    const onHotzoneHit = vi.fn();
    const onLongPress = vi.fn();
    const ctrl = createStageTapTouchController({
      getRect: () => MOBILE_RECT,
      isTapEnabled: () => true,
      onHotzoneHit,
      onLongPress,
      now: () => Date.now(),
    });

    // 1. 滚动/拖拽位移 >= 10px → 取消轻点与长按
    ctrl.onPointerDown({ pointerId: 10, button: 0, clientX: 195, clientY: 400, pointerType: 'touch' });
    ctrl.onPointerMove({ pointerId: 10, clientX: 195, clientY: 400 + STAGE_TAP_MAX_DISTANCE_PX + 2 });
    vi.advanceTimersByTime(STAGE_LONER_HOLD_MS + 100);
    ctrl.onPointerUp({ pointerId: 10, clientX: 195, clientY: 412, pointerType: 'touch' });
    expect(onHotzoneHit).not.toHaveBeenCalled();
    expect(onLongPress).not.toHaveBeenCalled();

    // 2. 右键不触发
    expect(ctrl.onPointerDown({ pointerId: 11, button: 2, clientX: 195, clientY: 160, pointerType: 'mouse' })).toBe(false);

    // 3. 命中按钮/输入框等交互控件不触发
    const fakeBtn = { closest: (sel: string) => (sel.includes('button') ? {} : null) } as unknown as EventTarget;
    expect(isInteractiveTapTarget(fakeBtn)).toBe(true);
    expect(
      ctrl.onPointerDown({ pointerId: 12, button: 0, clientX: 195, clientY: 160, target: fakeBtn }),
    ).toBe(false);

    // 4. 多指触控取消手势
    ctrl.onPointerDown({ pointerId: 13, button: 0, clientX: 195, clientY: 160, pointerType: 'touch' });
    ctrl.onPointerDown({ pointerId: 14, button: 0, clientX: 220, clientY: 180, pointerType: 'touch' });
    vi.advanceTimersByTime(50);
    ctrl.onPointerUp({ pointerId: 13, clientX: 195, clientY: 160, pointerType: 'touch' });
    expect(onHotzoneHit).not.toHaveBeenCalled();
    expect(onLongPress).not.toHaveBeenCalled();

    ctrl.dispose();
  });

  it('移动端需要短时间连续轻点两次才触发反应，拖动不计入，超时重置；桌面保持单击', () => {
    const hits: StageTapEvent[] = [];
    const ctrl = createStageTapTouchController({
      getRect: () => MOBILE_RECT,
      isTapEnabled: () => true,
      onHotzoneHit: (hit) => hits.push(hit),
      onLongPress: () => {},
      requireMultiTap: () => true,
      now: () => Date.now(),
    });
    const tapAt = (id: number, x: number, y: number, advance = 60) => {
      ctrl.onPointerDown({ pointerId: id, button: 0, clientX: x, clientY: y, pointerType: 'touch' });
      vi.advanceTimersByTime(advance);
      return ctrl.onPointerUp({ pointerId: id, clientX: x, clientY: y, pointerType: 'touch' });
    };

    // 1. 单击不触发
    expect(tapAt(1, 195, 160)).toBeNull();
    expect(hits).toHaveLength(0);

    // 2. 窗口内第二次轻点触发一次
    vi.advanceTimersByTime(100);
    expect(tapAt(2, 195, 160)?.gesture).toBe('pet');
    expect(hits).toHaveLength(1);

    // 3. 触发后计数清空，下一次单击又不触发
    vi.advanceTimersByTime(100);
    expect(tapAt(3, 195, 420)).toBeNull();
    expect(hits).toHaveLength(1);

    // 4. 超过窗口的两下不触发
    vi.advanceTimersByTime(STAGE_MOBILE_TAP_WINDOW_MS + 50);
    expect(tapAt(4, 195, 420)).toBeNull();
    vi.advanceTimersByTime(STAGE_MOBILE_TAP_WINDOW_MS + 50);
    expect(tapAt(5, 195, 420)).toBeNull();
    expect(hits).toHaveLength(1);

    // 5. 拖动会清空已累计的点击数
    vi.advanceTimersByTime(STAGE_MOBILE_TAP_WINDOW_MS + 50);
    expect(tapAt(6, 195, 420)).toBeNull();
    ctrl.onPointerDown({ pointerId: 7, button: 0, clientX: 195, clientY: 420, pointerType: 'touch' });
    ctrl.onPointerMove({ pointerId: 7, clientX: 195, clientY: 420 + STAGE_TAP_MAX_DISTANCE_PX + 4 });
    ctrl.onPointerUp({ pointerId: 7, clientX: 195, clientY: 420 + STAGE_TAP_MAX_DISTANCE_PX + 4, pointerType: 'touch' });
    vi.advanceTimersByTime(60);
    expect(tapAt(8, 195, 420)).toBeNull();
    expect(hits).toHaveLength(1);

    // 6. 桌面（不要求多点）保持单击触发
    const desktopHits: StageTapEvent[] = [];
    const desktop = createStageTapTouchController({
      getRect: () => DESKTOP_RECT,
      isTapEnabled: () => true,
      onHotzoneHit: (hit) => desktopHits.push(hit),
      onLongPress: () => {},
      now: () => Date.now(),
    });
    desktop.onPointerDown({ pointerId: 1, button: 0, clientX: 640, clientY: 140, pointerType: 'mouse' });
    vi.advanceTimersByTime(50);
    expect(desktop.onPointerUp({ pointerId: 1, clientX: 640, clientY: 140, pointerType: 'mouse' })?.gesture).toBe('pet');
    expect(desktopHits).toHaveLength(1);
    expect(STAGE_MOBILE_TAP_COUNT).toBeGreaterThanOrEqual(2);
    ctrl.dispose();
    desktop.dispose();
  });

  it('快速连点全部参与聚合，切换主体重置冷却，移动端跨区轻点不能凑成双击', () => {
    const onHotzoneHit = vi.fn();
    const onHotzoneAggregate = vi.fn();
    let mobile = false;
    const ctrl = createStageTapTouchController({
      getRect: () => MOBILE_RECT, isTapEnabled: () => true, enableTouchAggregation: true,
      requireMultiTap: () => mobile, onHotzoneHit, onHotzoneAggregate, onLongPress: vi.fn(),
    });
    function tap(y: number) {
      const pointer = { pointerId: 1, clientX: 195, clientY: y };
      ctrl.onPointerDown(pointer);
      vi.advanceTimersByTime(50);
      ctrl.onPointerUp(pointer);
    }
    for (let i = 0; i < 5; i++) tap(160);
    vi.advanceTimersByTime(1500);
    expect(onHotzoneHit).toHaveBeenCalledOnce();
    expect(onHotzoneAggregate).toHaveBeenCalledWith(expect.objectContaining({ count: 5 }));
    ctrl.reset();
    tap(160);
    expect(onHotzoneHit).toHaveBeenCalledTimes(2);
    mobile = true;
    tap(160);
    tap(420);
    expect(onHotzoneHit).toHaveBeenCalledTimes(2);
    tap(420);
    expect(onHotzoneHit).toHaveBeenCalledTimes(3);
    ctrl.dispose();
  });

  it('场景快切逻辑：书桌 ↔ 休息角互切，且 StageView 与 StageSettingsView 正确接线', () => {
    expect(getNextScenePlace('desk')).toBe('lounge');
    expect(getNextScenePlace('lounge')).toBe('desk');
    expect(stageScenePlaceLabel('desk')).toBe('书桌');
    expect(stageScenePlaceLabel('lounge')).toBe('休息角');

    const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
    const settingsSfc = readFileSync(new URL('../tools/StageSettingsView.vue', import.meta.url), 'utf8');
    expect(stageSfc).toContain('createStageTapTouchController');
    expect(stageSfc).toContain('requireMultiTap');
    expect(stageSfc).toContain('data-testid="stage-scene-toggle"');
    expect(stageSfc).toContain('stageBus.setScene(nextPlace, scene.value.time)');
    expect(stageSfc).toContain('tapFeedback');
    expect(stageSfc).toContain('confirmFeedback');
    expect(settingsSfc).toContain('轻点立绘互动');
    expect(settingsSfc).toContain('tapTouch');
  });

  it('开启触摸聚合后：第一下即时响应，连点不刷屏并在静默 1.5s 后补一次汇总，拖拽不计入', () => {
    const hits: StageTapEvent[] = [];
    const summaries: Array<{ zone: string; count: number }> = [];
    const ctrl = createStageTapTouchController({
      getRect: () => DESKTOP_RECT,
      isTapEnabled: () => true,
      enableTouchAggregation: true,
      onHotzoneHit: (hit) => hits.push(hit),
      onHotzoneAggregate: (summary) => summaries.push({ zone: summary.zone, count: summary.count }),
      onLongPress: () => {},
      now: () => Date.now(),
    });

    const tapHead = (id: number) => {
      ctrl.onPointerDown({ pointerId: id, button: 0, clientX: 640, clientY: 140, pointerType: 'mouse' });
      vi.advanceTimersByTime(50);
      return ctrl.onPointerUp({ pointerId: id, clientX: 640, clientY: 140, pointerType: 'mouse' });
    };

    // 第 1 下即时响应
    expect(tapHead(1)?.gesture).toBe('pet');
    expect(hits).toHaveLength(1);

    // 越过 260ms 单击冷却再连点 2 下：聚合抑制刷屏
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 40);
    expect(tapHead(2)).toBeNull();
    vi.advanceTimersByTime(STAGE_TAP_COOLDOWN_MS + 40);
    expect(tapHead(3)).toBeNull();
    expect(hits).toHaveLength(1);

    // 静默 1.5s 后只触发一次汇总（count=3）
    vi.advanceTimersByTime(1_600);
    expect(summaries).toEqual([{ zone: 'head', count: 3 }]);

    // 拖拽位移 >= 10px 绝不计入聚合
    vi.advanceTimersByTime(20_500);
    ctrl.onPointerDown({ pointerId: 9, button: 0, clientX: 640, clientY: 140, pointerType: 'mouse' });
    ctrl.onPointerMove({ pointerId: 9, clientX: 640, clientY: 140 + STAGE_TAP_MAX_DISTANCE_PX + 5 });
    ctrl.onPointerUp({ pointerId: 9, clientX: 640, clientY: 155, pointerType: 'mouse' });
    expect(hits).toHaveLength(1);

    ctrl.dispose();
  });

  it('三连戳计数不丢，正常释放捕获保留汇总，取消、松手拖动和关闭均丢弃汇总', () => {
    const hit = vi.fn(), summary = vi.fn(), count = vi.fn();
    let enabled = true;
    const ctrl = createStageTapTouchController({
      getRect: () => DESKTOP_RECT, isTapEnabled: () => enabled, enableTouchAggregation: true,
      onHotzoneHit: hit, onHotzoneAggregate: summary, onSuppressedPoke: count, onLongPress: vi.fn(),
    });
    const e = { pointerId: 1, clientX: 640, clientY: 350 };
    function tap() {
      ctrl.onPointerDown(e);
      ctrl.onPointerUp(e);
      ctrl.cancel(e);
      vi.advanceTimersByTime(300);
    }
    tap(); tap(); tap();
    vi.advanceTimersByTime(1500);
    expect(hit).toHaveBeenCalledOnce();
    expect(count).toHaveBeenCalledTimes(2);
    expect(summary).toHaveBeenCalledWith(expect.objectContaining({ count: 3, emotion: 'angry' }));
    for (const mode of ['cancel', 'drag', 'off']) {
      ctrl.reset();
      tap(); tap();
      if (mode === 'off') enabled = false;
      else {
        ctrl.onPointerDown(e);
        if (mode === 'cancel') ctrl.cancel(e);
        else ctrl.onPointerUp({ ...e, clientX: e.clientX + 50 });
      }
      vi.advanceTimersByTime(1500);
    }
    expect(summary).toHaveBeenCalledOnce();
    ctrl.dispose();
  });
});

it('不足 10px 的跨区、离区折返和失焦不补点，头部往复轻抚只结算一次', () => {
  let time = 0;
  const hit = vi.fn();
  const ctrl = createStageTapTouchController({ getRect: () => DESKTOP_RECT, isTapEnabled: () => true,
    now: () => time, onHotzoneHit: hit, onLongPress: vi.fn() });
  const head = { pointerId: 1, clientX: 640, clientY: 244 };
  const body = { ...head, clientY: 246 };
  ctrl.onPointerDown(head);
  ctrl.onPointerUp(body);
  ctrl.onPointerDown(body);
  ctrl.onPointerMove(head);
  ctrl.onPointerUp(body);
  ctrl.onPointerDown(head);
  ctrl.cancel();
  ctrl.onPointerUp(head);
  expect(hit).not.toHaveBeenCalled();
  ctrl.onPointerDown(head);
  ctrl.onPointerMove({ ...head, clientX: 645 });
  time += 400;
  ctrl.onPointerUp(head);
  ctrl.onPointerUp(head);
  expect(hit).toHaveBeenCalledOnce();
  expect(hit).toHaveBeenCalledWith(expect.objectContaining({ gesture: 'pet' }));
  ctrl.dispose();
});
