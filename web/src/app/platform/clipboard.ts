/**
 * 粘贴板取图。
 *
 * 聊天里发图最常见的动作是「截图 → Ctrl+V」，只做文件选择器会让这一步
 * 变成「先把截图存成文件再选」。ClipboardEvent 里图片藏在 items 中，
 * 只认 kind=file 且 type=image/*，文本粘贴必须原样放行给输入框。
 *
 * 抽成纯函数：node 环境可直接测，不必伪造整个 ClipboardEvent。
 */
export interface ClipboardItemLike {
  kind: string;
  type: string;
  getAsFile(): File | null;
}

/** 返回第一张图片文件；没有图片返回 null（调用方据此决定要不要 preventDefault） */
export function firstPastedImage(items: ArrayLike<ClipboardItemLike> | null | undefined): File | null {
  if (!items) return null;
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    if (!item || item.kind !== 'file' || !item.type.startsWith('image/')) continue;
    const file = item.getAsFile();
    if (file) return file;
  }
  return null;
}
