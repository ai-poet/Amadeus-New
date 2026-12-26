import { describe, expect, it } from 'vitest';
import { buildImagePayload, splitDataUrl } from './imagePayload';

describe('splitDataUrl / buildImagePayload', () => {
  it('剥离 JPEG 前缀并保留用户提示', () => {
    expect(buildImagePayload('data:image/jpeg;base64,/9j/', '  这是什么？  ')).toEqual({
      type: 'image', image_format: 'jpeg', image_data: '/9j/', text: '这是什么？',
    });
  });
  it('统一 JPG 名称，空提示使用默认描述请求', () => {
    const payload = buildImagePayload('data:image/jpg;base64,YQ==', '  ');
    expect(payload.image_format).toBe('jpeg');
    expect(payload.text).toBe('请描述这张图片');
  });
  it('保留 PNG、WebP 和 GIF 格式', () => {
    for (const format of ['png', 'webp', 'gif']) {
      expect(splitDataUrl(`data:image/${format};base64,YQ==`)).toEqual({ format, base64: 'YQ==' });
    }
  });
  it('拒绝缺少图片前缀、编码标记或数据的输入', () => {
    for (const value of ['x', 'data:text/html;base64,YQ==', 'data:image/png,aa', 'data:image/jpeg;base64,']) {
      expect(() => splitDataUrl(value)).toThrow('图片数据格式错误');
    }
  });
});
