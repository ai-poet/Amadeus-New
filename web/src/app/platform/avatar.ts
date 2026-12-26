/**
 * 头像上传链路与 MIME / 尺寸校验。
 *
 * H5 原链路：chooseImage（quality 85）→ 校验 2 MB / png|jpg|jpeg|webp|gif →
 * `POST /picture/upload`（multipart 字段 `file`，附 platform=app&type=avatar）
 * → 取响应里的 url / appUrl / app_url → `PUT /user/info { avatar }`。
 *
 * 两处与 H5 的差别，都有明确理由：
 *  1. H5 没有裁剪步骤，直接把原图上传；手机拍的 12MP 照片有 5-8 MB，
 *     弱网下这条链路几乎必然超时，而头像永远显示成小方图。这里在本地
 *     居中裁成正方形并缩到 512px、JPEG 质量沿用 H5 的 85。
 *  2. 不引交互式 cropper：仓库没有裁剪依赖，硬约束也不允许新增依赖。
 */

export const AVATAR_MAX_BYTES = 2 * 1024 * 1024;
/** 上传后的正方形边长：2 倍于高清屏上最大的头像展示尺寸 */
export const AVATAR_SIZE = 512;
export const AVATAR_ACCEPT = 'image/png,image/jpeg,image/webp,image/gif';

const MIME = /^image\/(?:png|jpe?g|webp|gif)$/i;
const EXT = /\.(png|jpe?g|webp|gif)$/i;

export function isAvatarFile(file: { type?: string; name?: string }): boolean {
  // 部分 Android 文件选择器不返回 MIME，这时只能靠扩展名判断
  return file.type ? MIME.test(file.type) : EXT.test(file.name ?? '');
}

/** 校验失败直接抛带用户可读文案的错误 —— 调用方只需 toast(e.message) */
export function assertAvatarFile(file: { type?: string; name?: string; size: number }): void {
  if (!isAvatarFile(file)) throw new Error('头像仅支持 png / jpg / jpeg / webp / gif');
  if (!Number.isFinite(file.size) || file.size <= 0) throw new Error('头像文件为空，请重新选择');
  if (file.size > AVATAR_MAX_BYTES) throw new Error('头像不能超过 2 MB');
}

/** 居中裁正方形：长边不变、短边居中截取自 middle */
export function centerSquare(width: number, height: number): { sx: number; sy: number; size: number } {
  if (![width, height].every((n) => Number.isFinite(n) && n >= 1)) {
    throw new Error('图片尺寸无效，请换一张');
  }
  const size = Math.min(width, height);
  return {
    sx: Math.floor((width - size) / 2),
    sy: Math.floor((height - size) / 2),
    size,
  };
}

/** 上传接口的返回值在历史上有三种形态（字符串 / url / appUrl / app_url） */
export function resolveAvatarUrl(data: unknown): string {
  if (typeof data === 'string') {
    const text = data.trim();
    return !text || text === '[object Object]' ? '' : text;
  }
  if (data && typeof data === 'object') {
    const rec = data as Record<string, unknown>;
    for (const key of ['url', 'appUrl', 'app_url', 'path']) {
      const v = rec[key];
      if (typeof v === 'string' && v.trim()) return v.trim();
    }
  }
  return '';
}

/**
 * 读图 → 居中裁方 → 缩到 512 → JPEG。
 * 返回 Blob 而不是 dataURL：上传走 multipart，dataURL 还要再解一次 base64。
 */
export async function prepareAvatar(file: File): Promise<Blob> {
  assertAvatarFile(file);
  const dataUrl = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = reader.onabort = () => reject(new Error('头像读取失败，请重新选择'));
    reader.onload = () => {
      if (typeof reader.result === 'string') resolve(reader.result);
      else reject(new Error('头像读取失败，请重新选择'));
    };
    try {
      reader.readAsDataURL(file);
    } catch {
      reject(new Error('头像读取失败，请重新选择'));
    }
  });

  const img = await new Promise<HTMLImageElement>((resolve, reject) => {
    const image = new Image();
    image.onerror = () => reject(new Error('头像无法解码，请换一张'));
    image.onload = () => resolve(image);
    image.src = dataUrl;
  });

  const { sx, sy, size } = centerSquare(img.naturalWidth, img.naturalHeight);
  const canvas = document.createElement('canvas');
  canvas.width = AVATAR_SIZE;
  canvas.height = AVATAR_SIZE;
  const ctx = canvas.getContext('2d');
  if (!ctx) throw new Error('当前设备无法处理头像');
  // 有透明通道的 PNG 直接转 JPEG 会变黑底；头像最终都显示在深色底上，先铺一层背景
  ctx.fillStyle = '#141414';
  ctx.fillRect(0, 0, AVATAR_SIZE, AVATAR_SIZE);
  try {
    ctx.drawImage(img, sx, sy, size, size, 0, 0, AVATAR_SIZE, AVATAR_SIZE);
  } catch {
    throw new Error('头像裁剪失败，请换一张');
  }
  const blob = await new Promise<Blob | null>((resolve) => {
    try {
      canvas.toBlob(resolve, 'image/jpeg', 0.85);
    } catch {
      resolve(null);
    }
  });
  if (!blob || !blob.size) throw new Error('头像处理失败，请换一张');
  return blob;
}
