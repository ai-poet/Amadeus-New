/**
 * 兑换码。
 *
 * 兑换码结果文案映射。
 *   `GET /redeem-code/validate?code=` → { available, unavailableReason, ... }
 *   `POST /redeem-code/redeem { code }` → { success, message }
 *
 * 新 App 只做「输入 → 兑换 → 刷新余额」，不做 H5 的预校验：
 * 预校验多一次往返，而兑换本身就会把无效原因说清楚；
 * 拿到的 message 直接透给用户，避免前端自己编一套错误话术。
 */

export const REDEEM_CODE_MAX = 64;

/** 归一输入；空串与超长直接抛可读错误，不发请求 */
export function normalizeRedeemCode(raw: string): string {
  // 从聊天/邮件里复制常带不可见字符与换行，先剔除再 trim
  const code = raw.replace(/[\s\u200b\u200c\u200d\ufeff]/g, '');
  if (!code) throw new Error('请输入兑换码');
  if (code.length > REDEEM_CODE_MAX) throw new Error('兑换码过长，请检查是否粘贴完整');
  return code;
}

export interface RedeemResult {
  success?: boolean;
  message?: string;
}

/** 服务端 success 为 false 时也必须当失败处理，不能只看 HTTP 200 */
export function describeRedeemResult(result: RedeemResult | null | undefined): { ok: boolean; message: string } {
  if (!result || result.success === false) {
    return { ok: false, message: result?.message?.trim() || '兑换码无效或已被使用' };
  }
  return { ok: true, message: result.message?.trim() || '兑换成功，积分已到账' };
}
