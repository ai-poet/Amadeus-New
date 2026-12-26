/**
 * 临时禁用「闭眼」立绘状态（包含闭眼表情及自动眨眼 / 闭眼叠层）。
 *
 * 原因：当前闭眼图层效果不佳（脸部发白发平、眼线生硬），美工正在重做素材。
 *
 * 恢复步骤（闭眼素材重做并替换完成后）：
 * 1. 将下方的 `closedEyesEnabled` 改回 `true`；
 * 2. 在 `public/sprites/manifest.json` 按需恢复：
 *    - `fallback.expression`: `"normal"` → `"eyes_closed"`
 *    - `emotionMap.neutral`: `"normal"` → `"eyes_closed"`
 *    - `emotionMap.sleepy`: `"sided_pleasant"` → `"eyes_closed"`
 * 3. 运行 `pnpm typecheck && pnpm test && pnpm build` 确认全部通过。
 */
export const closedEyesEnabled: boolean = true;

/** 闭眼表情 → 对应睁眼回退表情 */
export const CLOSED_EYE_FALLBACK_MAP: Readonly<Record<string, string>> = {
  eyes_closed: 'normal',
  sided_eyes_closed: 'sided_pleasant',
};

/** 判断是否为闭眼专用表情（开启闭眼后均视为允许，返回 false） */
export function isClosedEyesExpression(name: string, enabled: boolean = closedEyesEnabled): boolean {
  if (enabled) return false;
  return Object.prototype.hasOwnProperty.call(CLOSED_EYE_FALLBACK_MAP, name);
}

/** 按闭眼开关归一化表情名：禁用时将闭眼表情回退为对应睁眼表情 */
export function resolveExpressionName(name: string, enabled: boolean = closedEyesEnabled): string {
  if (enabled) return name;
  return Object.prototype.hasOwnProperty.call(CLOSED_EYE_FALLBACK_MAP, name)
    ? CLOSED_EYE_FALLBACK_MAP[name]
    : name;
}

/** 结合临时开关计算某个表情当前是否实际支持眨眼 */
export function effectiveSupportsBlink(supportsBlink: boolean, enabled: boolean = closedEyesEnabled): boolean {
  return enabled && supportsBlink;
}

/** 过滤供 UI 展示的表情列表：禁用闭眼时隐藏闭眼表情，保留 manifest 数据以便恢复 */
export function visibleExpressionEntries<T>(
  expressions: Record<string, T>,
  enabled: boolean = closedEyesEnabled,
): Array<[string, T]> {
  return Object.entries(expressions).filter(([name]) => !isClosedEyesExpression(name, enabled));
}

/** 舞台设置页表情标签的眨眼提示文案 */
export function expressionBlinkTitle(supportsBlink: boolean, enabled: boolean = closedEyesEnabled): string {
  if (enabled) return supportsBlink ? '支持眨眼' : '该表情本身闭眼，只有一个眼态';
  return supportsBlink ? '闭眼素材重做中，眨眼暂时停用' : '该表情只有一个眼态';
}
