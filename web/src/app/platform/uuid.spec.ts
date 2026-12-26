import { randomFillSync } from 'node:crypto';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { generateVirtualMac } from '@/app/stores/device';
import { randomId } from './uuid';

const UUID_V4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('randomId', () => {
  it('优先调用原生 randomUUID', () => {
    const id = '01234567-89ab-4def-8123-456789abcdef';
    vi.stubGlobal('crypto', { randomUUID: () => id });
    expect(randomId()).toBe(id);
  });

  it('公网 HTTP 下使用 getRandomValues，保留随机位并设置版本和变体', () => {
    const getRandomValues = vi.fn((bytes: Uint8Array) => bytes.fill(0xff));
    vi.stubGlobal('crypto', { randomUUID: undefined, getRandomValues });
    expect(randomId()).toBe('ffffffff-ffff-4fff-bfff-ffffffffffff');
    expect(getRandomValues).toHaveBeenCalledOnce();
  });

  it.each([
    ['缺少 randomUUID', { randomUUID: undefined, getRandomValues: randomFillSync }],
    ['没有 crypto', undefined],
    ['接口调用抛错', {
      randomUUID() { throw new Error('不可用'); },
      getRandomValues() { throw new Error('不可用'); },
    }],
  ])('%s 时连续生成的 UUID v4 合法且不重复', (_, crypto) => {
    vi.stubGlobal('crypto', crypto);
    const ids = Array.from({ length: 100 }, randomId);
    for (const id of ids) expect(id).toMatch(UUID_V4);
    expect(new Set(ids).size).toBe(ids.length);
  });
});

it('没有 crypto 时仍能生成本地管理的单播 MAC', () => {
  vi.stubGlobal('crypto', undefined);
  expect(generateVirtualMac()).toMatch(/^[0-9A-F][26AE](:[0-9A-F]{2}){5}$/);
});
