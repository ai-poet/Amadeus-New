import { describe, expect, it } from 'vitest';
import {
  assertAvatarFile,
  AVATAR_MAX_BYTES,
  centerSquare,
  isAvatarFile,
  prepareAvatar,
  resolveAvatarUrl,
} from './avatar';

describe('isAvatarFile / assertAvatarFile', () => {
  it('接受允许的四种图片格式', () => {
    for (const ext of ['png', 'jpg', 'jpeg', 'webp', 'gif']) {
      expect(isAvatarFile({ type: `image/${ext}` })).toBe(true);
      expect(isAvatarFile({ name: `a.${ext.toUpperCase()}` })).toBe(true);
    }
  });

  it('MIME 优先：伪装扩展名的文本文件不能过', () => {
    expect(isAvatarFile({ type: 'text/plain', name: 'a.png' })).toBe(false);
    expect(isAvatarFile({ name: 'a.png.exe' })).toBe(false);
  });

  it('超限、空文件与非法类型给出中文提示', () => {
    expect(() => assertAvatarFile({ type: 'image/png', size: AVATAR_MAX_BYTES })).not.toThrow();
    expect(() => assertAvatarFile({ type: 'image/png', size: AVATAR_MAX_BYTES + 1 })).toThrow('头像不能超过 2 MB');
    expect(() => assertAvatarFile({ type: 'image/png', size: 0 })).toThrow('头像文件为空');
    expect(() => assertAvatarFile({ type: 'application/pdf', size: 100 })).toThrow('仅支持');
  });

  it('校验失败在 prepareAvatar 入口就拦住，不读文件', async () => {
    await expect(prepareAvatar({ type: 'text/plain', size: 1 } as File)).rejects.toThrow('仅支持');
  });
});

describe('centerSquare', () => {
  it('横图按高裁、竖图按宽裁，且都居中', () => {
    expect(centerSquare(1000, 600)).toEqual({ sx: 200, sy: 0, size: 600 });
    expect(centerSquare(600, 1000)).toEqual({ sx: 0, sy: 200, size: 600 });
    expect(centerSquare(512, 512)).toEqual({ sx: 0, sy: 0, size: 512 });
  });

  it('奇数边长向下取整，裁切框不越界', () => {
    expect(centerSquare(1001, 600)).toEqual({ sx: 200, sy: 0, size: 600 });
  });

  it('非法尺寸抛可读错误', () => {
    expect(() => centerSquare(0, 100)).toThrow('图片尺寸无效');
    expect(() => centerSquare(Number.NaN, 100)).toThrow('图片尺寸无效');
  });
});

describe('resolveAvatarUrl', () => {
  it('兼容字符串与三种对象字段', () => {
    expect(resolveAvatarUrl('https://e.com/a.jpg')).toBe('https://e.com/a.jpg');
    expect(resolveAvatarUrl({ url: 'https://e.com/u.jpg' })).toBe('https://e.com/u.jpg');
    expect(resolveAvatarUrl({ appUrl: 'https://e.com/app.jpg' })).toBe('https://e.com/app.jpg');
    expect(resolveAvatarUrl({ app_url: 'https://e.com/app2.jpg' })).toBe('https://e.com/app2.jpg');
    expect(resolveAvatarUrl({ url: '  https://e.com/sp.jpg  ' })).toBe('https://e.com/sp.jpg');
  });

  it('空响应与坏响应返回空串，交给调用方报错', () => {
    for (const data of [null, undefined, '', '  ', '[object Object]', {}, { url: 1 }, []]) {
      expect(resolveAvatarUrl(data)).toBe('');
    }
  });
});
