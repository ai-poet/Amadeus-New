import type { LoginResponse } from '@/app/types/domain';

/** 改密会使旧凭据失效。新凭据可能省略 userId；旧版服务端可能不返回凭据。 */
export function resolvePasswordChangeSession(data: Partial<LoginResponse> | null | undefined, fallbackUserId: string) {
  if (!data?.token) return null;
  return {
    token: data.token,
    expire: data.expire ?? data.expiresIn ?? 2592000,
    userId: data.userId ?? fallbackUserId,
  };
}

export interface PasswordChangeInput {
  oldPassword: string;
  newPassword: string;
  confirm: string;
}

/** 与后端保持一致的密码上限，防止超长串做无谓的哈希 */
export const PASSWORD_MAX = 64;

/** 与服务端 isStrongPassword 同口径：数字 + 小写 + 大写 */
export function isStrongPassword(password: string): boolean {
  return /[0-9]/.test(password) && /[a-z]/.test(password) && /[A-Z]/.test(password);
}

/** 返回第一条错误文案；全部通过返回 null */
export function validatePasswordChange(input: PasswordChangeInput): string | null {
  const oldPassword = input.oldPassword.trim();
  const newPassword = input.newPassword.trim();
  const confirm = input.confirm.trim();

  if (!oldPassword) return '请输入当前密码';
  if (!newPassword) return '请输入新密码';
  if (newPassword.length > PASSWORD_MAX) return `新密码最多 ${PASSWORD_MAX} 位`;
  if (!isStrongPassword(newPassword)) return '新密码需同时包含数字和大小写字母';
  if (newPassword === oldPassword) return '新密码不能与当前密码相同';
  if (confirm !== newPassword) return '两次输入的新密码不一致';
  return null;
}
