import { describe, expect, it } from 'vitest';
import { formatBalance, formatCnyPrice, formatCreditMagnitude, formatModelPrice, formatOrderAmount, formatSignedCredits } from './format';

describe('积分流水', () => {
  it('保留正负号和小额消费，零不加符号', () => {
    expect(formatSignedCredits(-0.000001)).toBe('-0.000001');
    expect(formatSignedCredits('-0.053000')).toBe('-0.053');
    expect(formatSignedCredits(10000)).toBe('+10000');
    expect(formatSignedCredits(0)).toBe('0');
    expect(formatSignedCredits(-0)).toBe('0');
    expect(formatCreditMagnitude(-0)).toBe('0');
  });

  it('按指定小数位收敛，非零极小值不舍入为零', () => {
    expect(formatCreditMagnitude(-12.3456, 2)).toBe('12.35');
    expect(formatCreditMagnitude(0.1 + 0.2)).toBe('0.3');
    expect(Number(formatSignedCredits(-0.0000004))).toBe(-0.0000004);
    expect(Number(formatCreditMagnitude(-1e-16))).toBe(1e-16);
  });
});

it('余额最多四位，人民币最多两位，不补零也不显示负零', () => {
  expect(formatBalance(9999.669101)).toBe('9999.6691');
  expect(formatBalance(-1.2)).toBe('-1.2');
  expect(formatBalance(-0.000001)).toBe('0');
  expect(formatCnyPrice('9.90')).toBe('9.9');
  expect(formatCnyPrice(29.9)).toBe('29.9');
  expect(formatCnyPrice(10)).toBe('10');
  expect(formatCnyPrice(2.345)).toBe('2.35');
});

it('订单默认以人民币展示，保留其他币种的标识', () => {
  expect(formatOrderAmount('9.90')).toBe('¥9.9');
  expect(formatOrderAmount(29.9, 'CNY')).toBe('¥29.9');
  expect(formatOrderAmount('10.50', 'EUR')).toBe('EUR 10.5');
});

it('模型价格保留微小非零单价和整数末尾的零', () => {
  expect(formatModelPrice(0.0138889 / 1000)).toBe('0.00001389');
  expect(formatModelPrice(1e-10)).not.toBe('0');
  expect(formatModelPrice(0)).toBe('0');
  expect(formatModelPrice(100)).toBe('100');
});
