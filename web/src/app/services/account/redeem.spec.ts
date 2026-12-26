import { describe, expect, it } from 'vitest';
import { describeRedeemResult, normalizeRedeemCode } from './redeem';

describe('normalizeRedeemCode', () => {
  it('去掉首尾空白、换行与零宽字符', () => {
    expect(normalizeRedeemCode('  ABC-123 \n')).toBe('ABC-123');
    expect(normalizeRedeemCode('\ufeffABC\u200b123')).toBe('ABC123');
  });

  it('大小写与连字符原样保留', () => {
    expect(normalizeRedeemCode('ab-Cd_9')).toBe('ab-Cd_9');
  });

  it('空输入与超长输入在本地就拒绝', () => {
    expect(() => normalizeRedeemCode('   ')).toThrow('请输入兑换码');
    expect(() => normalizeRedeemCode('X'.repeat(65))).toThrow('兑换码过长');
    expect(normalizeRedeemCode('X'.repeat(64))).toHaveLength(64);
  });
});

describe('describeRedeemResult', () => {
  it('成功时透传服务端文案，缺省给到账提示', () => {
    expect(describeRedeemResult({ success: true, message: '已兑换 100 积分' })).toEqual({ ok: true, message: '已兑换 100 积分' });
    expect(describeRedeemResult({ success: true })).toEqual({ ok: true, message: '兑换成功，积分已到账' });
  });

  it('success=false 与空响应都算失败', () => {
    expect(describeRedeemResult({ success: false, message: '兑换码已过期' })).toEqual({ ok: false, message: '兑换码已过期' });
    expect(describeRedeemResult({ success: false })).toEqual({ ok: false, message: '兑换码无效或已被使用' });
    expect(describeRedeemResult(null).ok).toBe(false);
  });
});
