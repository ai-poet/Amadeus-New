import { randomFillSync } from 'node:crypto';
import { afterEach, expect, it, vi } from 'vitest';
import { authApi } from '@/app/api';
import { useEmailCaptcha } from './useEmailCaptcha';

vi.mock('vue', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue')>(),
  onUnmounted: vi.fn(),
}));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('没有 randomUUID 时仍能换图，图片请求携带新 captchaId', () => {
  vi.stubGlobal('crypto', { randomUUID: undefined, getRandomValues: randomFillSync });
  const { captcha, captchaId, captchaSrc, refreshCaptcha } = useEmailCaptcha();
  refreshCaptcha();
  const firstId = captchaId.value;
  captcha.value = 'abcde';
  refreshCaptcha();

  expect(captcha.value).toBe('');
  expect(captchaId.value).not.toBe(firstId);
  expect(captchaId.value).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  const url = new URL(captchaSrc.value, 'http://localhost');
  expect(url.pathname).toBe('/xiaozhi/user/captcha');
  expect(url.searchParams.get('uuid')).toBe(captchaId.value);
});

it('构造图片地址异常时不抛错，也不保留已失效的验证码', () => {
  const { captchaId, captchaSrc, refreshCaptcha } = useEmailCaptcha();
  refreshCaptcha();
  vi.spyOn(authApi, 'captchaUrl').mockImplementationOnce(() => { throw new Error('URL 错误'); });
  expect(refreshCaptcha).not.toThrow();
  expect(captchaId.value).toBe('');
  expect(captchaSrc.value).toBe('');
});
