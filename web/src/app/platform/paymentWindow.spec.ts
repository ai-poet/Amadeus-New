import { describe, expect, it } from 'vitest';
import { openPaymentWindow } from './paymentWindow';

describe('openPaymentWindow', () => {
  it('下单成功只返回原生链接地址，去掉首尾空白并保留支付参数', async () => {
    const url = 'https://pay.example/x?order=123&token=a%2Bb';
    const outcome = await openPaymentWindow(async () => ` ${url} `);

    expect(outcome).toEqual({ mode: 'link', url });
  });

  it.each([
    [new Error('商品已下架'), '商品已下架'],
    ['余额不足', '余额不足'],
    [null, '下单失败'],
  ])('下单异常时返回失败原因：%s', async (reason, error) => {
    const outcome = await openPaymentWindow(() => Promise.reject(reason));

    expect(outcome).toEqual({ mode: 'failed', error });
  });

  it.each(['', '  '])('支付地址为空或空白时提示缺少地址：%j', async (url) => {
    const outcome = await openPaymentWindow(async () => url);

    expect(outcome).toEqual({ mode: 'failed', error: '下单未返回支付地址' });
  });
});
