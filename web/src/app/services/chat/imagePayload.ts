export interface ImagePayload {
  type: 'image';
  image_data: string;
  image_format: string;
  text: string;
}

export function splitDataUrl(dataUrl: string): { format: string; base64: string } {
  const match = /^data:image\/(jpe?g|png|webp|gif);base64,([a-z0-9+/]+={0,2})$/i.exec(dataUrl);
  if (!match) throw new Error('图片数据格式错误');
  const format = match[1].toLowerCase();
  return { format: format === 'jpg' ? 'jpeg' : format, base64: match[2] };
}

export function buildImagePayload(dataUrl: string, prompt: string): ImagePayload {
  const { format, base64 } = splitDataUrl(dataUrl);
  return {
    type: 'image',
    image_data: base64,
    image_format: format,
    text: prompt.trim() || '请描述这张图片',
  };
}
