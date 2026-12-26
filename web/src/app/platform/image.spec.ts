import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { estimateDataUrlBytes, fitWithin, isImageFile, prepareChatImage } from './image';

describe('fitWithin', () => {
  it('横图等比缩放并取整', () => {
    expect(fitWithin(3000, 2000, 1600)).toEqual({ width: 1600, height: 1067 });
  });
  it('竖图按高缩放且短边至少一个像素', () => {
    expect(fitWithin(1080, 1920, 1600)).toEqual({ width: 900, height: 1600 });
    expect(fitWithin(1, 5000, 1024)).toEqual({ width: 1, height: 1024 });
  });
  it('小图不放大', () => {
    expect(fitWithin(100, 200, 1600)).toEqual({ width: 100, height: 200 });
  });
  it('非法尺寸回落到一个像素', () => {
    expect(fitWithin(0, 200, 1600)).toEqual({ width: 1, height: 1 });
    expect(fitWithin(200, 100, 0)).toEqual({ width: 1, height: 1 });
  });
});

describe('estimateDataUrlBytes', () => {
  it('忽略前缀和补位，按解码长度计数', () => {
    expect(estimateDataUrlBytes('data:image/jpeg;base64,')).toBe(0);
    expect(estimateDataUrlBytes('data:image/jpeg;base64,YQ==')).toBe(1);
    expect(estimateDataUrlBytes('data:image/png;base64,YWI=')).toBe(2);
    expect(estimateDataUrlBytes('data:image/png;base64,YWJj')).toBe(3);
  });
});

describe('isImageFile', () => {
  it('支持常见图片 MIME 与无类型文件的扩展名', () => {
    for (const ext of ['png', 'jpg', 'jpeg', 'gif', 'webp']) {
      expect(isImageFile({ type: `image/${ext}` })).toBe(true);
      expect(isImageFile({ name: `图片.${ext.toUpperCase()}` })).toBe(true);
    }
  });
  it('拒绝非图片文件及伪装的扩展名', async () => {
    expect(isImageFile({ name: 'image.png.exe' })).toBe(false);
    expect(isImageFile({ type: 'text/plain', name: 'a.jpg' })).toBe(false);
    await expect(prepareChatImage({ type: 'text/plain' } as File)).rejects.toThrow('仅支持图片文件');
  });
});

describe('prepareChatImage', () => {
  const file = { type: 'image/png', size: 100 } as File;
  const huge = 'data:image/jpeg;base64,' + 'A'.repeat(7_000_000);
  const toDataURL = vi.fn();
  const drawImage = vi.fn();
  beforeEach(() => {
    vi.stubGlobal('FileReader', class {
      result = 'data:image/png;base64,YQ==';
      onload = () => {};
      readAsDataURL() { this.onload(); }
    });
    vi.stubGlobal('Image', class {
      naturalWidth = 2400;
      naturalHeight = 1200;
      onload = () => {};
      set src(_value: string) { this.onload(); }
    });
    vi.stubGlobal('document', { createElement: () => ({ getContext: () => ({ drawImage }), toDataURL }) });
  });
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetAllMocks();
  });

  it('首轮超过 5 MB 时降到 1024 像素和 0.75 质量重试', async () => {
    toDataURL.mockReturnValueOnce(huge).mockReturnValueOnce('data:image/jpeg;base64,YWI=');
    await expect(prepareChatImage(file)).resolves.toMatchObject({
      mime: 'image/jpeg', bytes: 2, width: 1024, height: 512,
    });
    expect(drawImage.mock.calls.map((call) => call.slice(-2))).toEqual([[1600, 800], [1024, 512]]);
    expect(toDataURL.mock.calls).toEqual([['image/jpeg', 0.85], ['image/jpeg', 0.75]]);
  });
  it('两次压缩仍超限时拒绝发送', async () => {
    toDataURL.mockReturnValue(huge);
    await expect(prepareChatImage(file)).rejects.toThrow('图片过大，请换一张');
    expect(toDataURL).toHaveBeenCalledTimes(2);
  });
  it('缺少画布上下文时返回中文错误', async () => {
    vi.stubGlobal('document', { createElement: () => ({ getContext: () => null }) });
    await expect(prepareChatImage(file)).rejects.toThrow('当前设备无法处理图片');
  });
});
