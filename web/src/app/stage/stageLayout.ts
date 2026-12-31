/**
 * 自适应立绘布局常量与顶部安全区几何计算。
 */

export const HEIGHT_FILL_PORTRAIT = 1.00;
export const HEIGHT_FILL_LANDSCAPE = 0.97;
export const MAX_WIDTH_FILL_PORTRAIT = 1.10;
export const MAX_WIDTH_FILL_LANDSCAPE = 1.45;

/** 张嘴下沿距 bottomInset 上沿的最小余量：下巴就在嘴下面一点，这段要留够 */
export const FACE_CLEARANCE_PX = 24;
/** 脸部护栏放大人物时，最多允许裁掉视口高度这么多的头顶 */
export const MAX_TOP_CROP_RATIO = 0.08;

/** 顶部安全区余量：在顶部 HUD 下沿之外再留出呼吸起伏与 clip 帧头顶波动空间 */
export const TOP_SAFE_CLEARANCE_PX = 16;
/** 主舞台默认顶部安全高度（48px HUD + 16px 余量），供 DOM 尚未量取时的首帧兜底 */
export const DEFAULT_STAGE_TOP_INSET_PX = 64;

/** rig 模式下头部点动的轴心（占画布高的比例） */
export const FACE_PIVOT_Y_RATIO = 650 / 1024;

export function sanitizeInset(px: number | undefined): number {
  if (typeof px !== 'number' || !Number.isFinite(px) || px <= 0) return 0;
  return px;
}

export interface StageTopInsetMeasureInput {
  rootHeight: number;
  rootTop: number;
  hudBottom?: number | null;
  hudHeight?: number | null;
  hudHidden?: boolean;
  clearancePx?: number;
  fallbackPx?: number;
}

/**
 * 由舞台容器与顶部 HUD 实测几何计算传给 StageEngine.setTopInset 的安全高度：
 * - 容器尚未完成布局（rootHeight <= 0）：回退首帧兜底 DEFAULT_STAGE_TOP_INSET_PX
 * - HUD 隐藏/无高度（如全屏隐藏 HUD 态）：仅保留最小顶部余量 TOP_SAFE_CLEARANCE_PX，避免呼吸或 clip 顶边贴 0 被裁
 * - HUD 可见：HUD 底边相对舞台顶部的高度 + TOP_SAFE_CLEARANCE_PX（桌面 48 + 16 = 64px）
 */
export function computeStageTopInset(input: StageTopInsetMeasureInput): number {
  const clearance = sanitizeInset(input.clearancePx ?? TOP_SAFE_CLEARANCE_PX);
  const fallback = sanitizeInset(input.fallbackPx ?? DEFAULT_STAGE_TOP_INSET_PX);
  if (!Number.isFinite(input.rootHeight) || input.rootHeight <= 0) {
    return fallback;
  }
  const hudHeight = input.hudHeight ?? 0;
  if (input.hudHidden || !Number.isFinite(hudHeight) || hudHeight <= 0) {
    return clearance;
  }
  const hudBottom = (input.hudBottom ?? input.rootTop) - input.rootTop;
  const safeHudBottom = Number.isFinite(hudBottom) && hudBottom > 0 ? Math.ceil(hudBottom) : 0;
  return safeHudBottom + clearance;
}
