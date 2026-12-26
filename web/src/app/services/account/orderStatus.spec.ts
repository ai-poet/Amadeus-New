import { describe, expect, it } from 'vitest';
import { normalizeOrderStatus } from './orderStatus';

describe('normalizeOrderStatus', () => {
  it('三种已支付变体都归到 completed', () => {
    for (const raw of ['completed', 'paid', 'SUCCESS', ' succeeded ']) {
      expect(normalizeOrderStatus(raw).kind).toBe('completed');
    }
  });

  it('待支付、失败、关闭各有明确归类', () => {
    expect(normalizeOrderStatus('pending').kind).toBe('pending');
    expect(normalizeOrderStatus('PENDING_PAYMENT').kind).toBe('pending');
    expect(normalizeOrderStatus('failed').kind).toBe('failed');
    expect(normalizeOrderStatus('closed').kind).toBe('closed');
    expect(normalizeOrderStatus('cancelled').kind).toBe('closed');
    expect(normalizeOrderStatus('expired').kind).toBe('closed');
  });

  it('空值与未知状态不谎报为处理中', () => {
    expect(normalizeOrderStatus(null)).toEqual({ kind: 'unknown', label: '未知', tone: 'neutral' });
    expect(normalizeOrderStatus('  ')).toEqual({ kind: 'unknown', label: '未知', tone: 'neutral' });
    const custom = normalizeOrderStatus('channel_x');
    expect(custom.kind).toBe('unknown');
    expect(custom.label).toBe('channel_x');
  });
});
