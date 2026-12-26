import { describe, expect, it } from 'vitest';
import { clampSelfcamPosition } from './selfcamPosition';

const viewport = { width: 390, height: 844, hudBottom: 70, actionsTop: 756 };
const size = { width: 108, height: 144 };

describe('通话浮窗位置', () => {
  it('默认在 HUD 下方，右侧对齐 18px 内边距', () => {
    expect(clampSelfcamPosition(null, size, viewport)).toEqual({ x: 264, y: 80 });
    expect(clampSelfcamPosition(null, size, { ...viewport, hudBottom: 44 })).toEqual({ x: 264, y: 54 });
  });

  it.each([
    [{ x: -90, y: 200 }, { x: 10, y: 200 }],
    [{ x: 500, y: 200 }, { x: 272, y: 200 }],
    [{ x: 150, y: -1 }, { x: 150, y: 80 }],
    [{ x: 150, y: 844 }, { x: 150, y: 602 }],
    [{ x: 150, y: 232.5 }, { x: 150, y: 232.5 }],
  ])('拖动至 %o 时保留安全边距、避开 HUD 和挂断区', (position, expected) => {
    expect(clampSelfcamPosition(position, size, viewport)).toEqual(expected);
  });

  it('缩小视口时按浮窗的实际宽高重新约束右下角', () => {
    const smaller = { width: 320, height: 568, hudBottom: 70, actionsTop: 480 };
    const position = { x: 272, y: 602 };
    expect(clampSelfcamPosition(position, size, smaller)).toEqual({ x: 202, y: 326 });
    expect(clampSelfcamPosition(position, { width: 93, height: 124 }, smaller)).toEqual({ x: 217, y: 346 });
  });

  it('空间不足时优先保留挂断区，极小视口也不出现负坐标', () => {
    const short = { ...viewport, height: 298, actionsTop: 210 };
    expect(clampSelfcamPosition(null, size, short)).toEqual({ x: 264, y: 56 });
    expect(clampSelfcamPosition(null, size, { ...short, width: 120, height: 150 })).toEqual({ x: 10, y: 10 });
  });
});
