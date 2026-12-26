export const CHAT_IMAGE_MAX_BYTES = 5 * 1024 * 1024;

const imageMime = /^image\/(?:png|jpe?g|webp|gif)$/i;
const imageExtension = /\.(png|jpe?g|webp|gif)$/i;

export function isImageFile(file: { type?: string; name?: string }): boolean {
  // 部分移动端文件选择器没有返回 MIME，这时才能靠文件名判断。
  return file.type ? imageMime.test(file.type) : imageExtension.test(file.name ?? '');
}

export function fitWithin(w: number, h: number, max: number): { width: number; height: number } {
  if (![w, h, max].every((n) => Number.isFinite(n) && n >= 1)) return { width: 1, height: 1 };
  const scale = Math.min(1, Math.floor(max) / Math.max(w, h));
  return {
    width: Math.max(1, Math.round(w * scale)),
    height: Math.max(1, Math.round(h * scale)),
  };
}

export function estimateDataUrlBytes(dataUrl: string): number {
  const length = dataUrl.length - dataUrl.indexOf(',') - 1;
  const padding = dataUrl.endsWith('==') ? 2 : dataUrl.endsWith('=') ? 1 : 0;
  return Math.max(0, Math.floor(length * 3 / 4) - padding);
}

export interface PreparedImage {
  dataUrl: string;
  mime: string;
  bytes: number;
  width: number;
  height: number;
}

export async function prepareChatImage(file: File): Promise<PreparedImage> {
  if (!isImageFile(file)) throw new Error('仅支持图片文件');
  const mime = (file.type || `image/${file.name.match(imageExtension)?.[1]}`).toLowerCase().replace(/\/jpg$/, '/jpeg');
  const dataUrl = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = reader.onabort = () => reject(new Error('图片读取失败，请重新选择'));
    reader.onload = () => {
      if (typeof reader.result === 'string') resolve(reader.result);
      else reject(new Error('图片读取失败，请重新选择'));
    };
    try {
      reader.readAsDataURL(file.type === mime ? file : file.slice(0, file.size, mime));
    } catch {
      reject(new Error('图片读取失败，请重新选择'));
    }
  });
  const img = await new Promise<HTMLImageElement>((resolve, reject) => {
    const image = new Image();
    image.onerror = () => reject(new Error('图片无法解码，请换一张'));
    image.onload = () => resolve(image);
    image.src = dataUrl;
  });

  const { naturalWidth: width, naturalHeight: height } = img;
  const bytes = estimateDataUrlBytes(dataUrl);
  if (file.size <= 1.5 * 1024 * 1024 && Math.max(width, height) <= 1600 && bytes <= CHAT_IMAGE_MAX_BYTES) {
    return { dataUrl, mime, bytes, width, height };
  }

  // 两次都从原图绘制，避免第二次压缩叠加 JPEG 损失。
  const canvas = document.createElement('canvas');
  for (const [max, quality] of [[1600, 0.85], [1024, 0.75]]) {
    const size = fitWithin(width, height, max);
    canvas.width = size.width;
    canvas.height = size.height;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('当前设备无法处理图片');
    let encoded: string;
    try {
      ctx.drawImage(img, 0, 0, size.width, size.height);
      encoded = canvas.toDataURL('image/jpeg', quality);
    } catch {
      throw new Error('图片压缩失败，请换一张');
    }
    if (!encoded.startsWith('data:image/jpeg;base64,')) throw new Error('图片压缩失败，请换一张');
    const compressedBytes = estimateDataUrlBytes(encoded);
    if (compressedBytes <= CHAT_IMAGE_MAX_BYTES) {
      return { ...size, dataUrl: encoded, mime: 'image/jpeg', bytes: compressedBytes };
    }
  }
  throw new Error('图片过大，请换一张');
}
