export interface SelfcamPosition {
  x: number;
  y: number;
}

interface Size {
  width: number;
  height: number;
}

const MARGIN = 10;

/** 坐标相对通话容器。空间不足时优先让开底部操作栏，再尽量避开 HUD。 */
export function clampSelfcamPosition(
  position: SelfcamPosition | null,
  size: Size,
  viewport: Size & { hudBottom: number; actionsTop: number },
): SelfcamPosition {
  const maxX = viewport.width - size.width - MARGIN;
  const maxY = Math.min(viewport.height, viewport.actionsTop) - size.height - MARGIN;
  const top = viewport.hudBottom + MARGIN;
  const { x, y } = position ?? { x: viewport.width - size.width - 18, y: top };
  return {
    x: Math.max(MARGIN, Math.min(x, maxX)),
    y: Math.max(MARGIN, Math.min(Math.max(y, top), maxY)),
  };
}
