import { describe, expect, it } from 'vitest';
import { isStrongPassword, resolvePasswordChangeSession, validatePasswordChange } from './password';

const ok = { oldPassword: 'old-Pass1', newPassword: 'New-Pass1', confirm: 'New-Pass1' };

describe('isStrongPassword', () => {
  it('必须同时有数字、小写和大写', () => {
    expect(isStrongPassword('aA1')).toBe(true);
    expect(isStrongPassword('aA')).toBe(false);
    expect(isStrongPassword('a1')).toBe(false);
    expect(isStrongPassword('A1')).toBe(false);
    expect(isStrongPassword('123456')).toBe(false);
  });
});

describe('validatePasswordChange', () => {
  it('合法输入返回 null', () => {
    expect(validatePasswordChange(ok)).toBeNull();
  });

  it('首尾空白不参与判断', () => {
    expect(validatePasswordChange({ ...ok, newPassword: '  New-Pass1  ', confirm: 'New-Pass1' })).toBeNull();
  });

  it('空字段按顺序拦截', () => {
    expect(validatePasswordChange({ ...ok, oldPassword: ' ' })).toBe('请输入当前密码');
    expect(validatePasswordChange({ ...ok, newPassword: '' })).toBe('请输入新密码');
  });

  it('弱密码给出与后端一致的提示', () => {
    expect(validatePasswordChange({ ...ok, newPassword: '123456', confirm: '123456' })).toBe('新密码需同时包含数字和大小写字母');
    expect(validatePasswordChange({ ...ok, newPassword: 'abcdef', confirm: 'abcdef' })).toBe('新密码需同时包含数字和大小写字母');
    expect(validatePasswordChange({ ...ok, newPassword: 'ABCDEF', confirm: 'ABCDEF' })).toBe('新密码需同时包含数字和大小写字母');
  });

  it('超长、与旧密码相同、两次不一致都有明确文案', () => {
    const long = `A1${'a'.repeat(70)}`;
    expect(validatePasswordChange({ ...ok, newPassword: long, confirm: long })).toBe('新密码最多 64 位');
    expect(validatePasswordChange({ ...ok, newPassword: 'old-Pass1', confirm: 'old-Pass1' })).toBe('新密码不能与当前密码相同');
    expect(validatePasswordChange({ ...ok, confirm: 'other' })).toBe('两次输入的新密码不一致');
  });
});

describe('resolvePasswordChangeSession', () => {
  it('使用新 token、首选 expire 和响应中的用户', () => {
    const data = { token: 'new', refreshToken: 'other', expire: 60, expiresIn: 90, userId: 'id' };
    expect(resolvePasswordChangeSession(data, 'old')).toEqual({ token: 'new', expire: 60, userId: 'id' });
  });

  it('沿用本机用户，兼容 expiresIn 和默认的 30 天', () => {
    expect(resolvePasswordChangeSession({ token: 'new', expiresIn: 90 }, 'id'))
      .toEqual({ token: 'new', expire: 90, userId: 'id' });
    expect(resolvePasswordChangeSession({ token: 'new' }, 'id')?.expire).toBe(2592000);
  });

  it('空响应或只有 refreshToken 不足以建立会话', () => {
    expect(resolvePasswordChangeSession(null, 'id')).toBeNull();
    expect(resolvePasswordChangeSession({ refreshToken: 'other', token: '' }, 'id')).toBeNull();
  });
});
