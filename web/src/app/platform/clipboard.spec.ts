import { describe, expect, it, vi } from 'vitest';
import { firstPastedImage, type ClipboardItemLike } from './clipboard';

function item(kind: string, type: string, file: File | null): ClipboardItemLike {
  return { kind, type, getAsFile: () => file };
}

const shot = { type: 'image/png' } as File;

describe('firstPastedImage', () => {
  it('返回第一张图片，跳过文本与字符串项', () => {
    const items = [item('string', 'text/plain', null), item('file', 'text/plain', shot), item('file', 'image/png', shot)];
    expect(firstPastedImage(items)).toBe(shot);
  });

  it('图片项存在但拿不到文件时继续找下一张', () => {
    expect(firstPastedImage([item('file', 'image/png', null), item('file', 'image/jpeg', shot)])).toBe(shot);
  });

  it('没有图片、空列表与 null 都返回 null', () => {
    expect(firstPastedImage([item('string', 'text/plain', null)])).toBeNull();
    expect(firstPastedImage([])).toBeNull();
    expect(firstPastedImage(null)).toBeNull();
    expect(firstPastedImage(undefined)).toBeNull();
  });

  it('只读一次 getAsFile，避免重复解码大图', () => {
    const getAsFile = vi.fn(() => shot);
    expect(firstPastedImage([{ kind: 'file', type: 'image/webp', getAsFile }])).toBe(shot);
    expect(getAsFile).toHaveBeenCalledTimes(1);
  });
});
