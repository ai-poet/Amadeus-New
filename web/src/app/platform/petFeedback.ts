import { toast } from './feedback';

/** 桌面透明桌宠不可用时的默认说明（无合成器 X11 等场景）。 */
export const DEFAULT_PET_RESTRICTED_REASON =
  '当前桌面会话不支持透明桌宠（如无合成器 X11）';

/** 统一弹出透明桌宠受限说明（5s info toast）。 */
export function notifyPetRestricted(reason?: string): void {
  const text = (reason ?? '').trim() || DEFAULT_PET_RESTRICTED_REASON;
  toast(`透明桌宠不可用：${text}`, 'info', 5000);
}
