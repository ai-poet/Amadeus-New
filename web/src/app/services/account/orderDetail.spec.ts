import { describe, expect, it } from 'vitest';
import { formatShippingAddress, isDigitalOrder, parseOrderMetadata } from './orderDetail';

describe('parseOrderMetadata', () => {
  it('优先使用 metadata 的商品信息，兼容字符串和数字积分', () => {
    const metadata = { productId: 'p1', productType: 'credits', credits: '120', bonusCredits: 10 };
    expect(parseOrderMetadata({ metadata, productType: 'other' })).toEqual({
      credits: '120', bonusCredits: '10', checkout: { productId: 'p1', productType: 'credits' },
    });
  });

  it('兼容 JSON 字符串、数字 id 和订单顶层商品类型', () => {
    const metadata = '{"productId":123}';
    expect(parseOrderMetadata({ metadata, productType: 'subscription' }).checkout)
      .toEqual({ productId: '123', productType: 'subscription' });
  });

  it('缺少商品标识或类型时不能下单，不把对象当作 id', () => {
    for (const metadata of [null, '{', { productId: '  ' }, { productId: {} }]) {
      expect(parseOrderMetadata({ metadata, productType: 'credits' }).checkout).toBeNull();
    }
    expect(parseOrderMetadata({ productId: 'p1' }).checkout).toBeNull();
  });
});

it('收货地址兼容纯文本和结构化数据', () => {
  expect(formatShippingAddress(null)).toBe('');
  expect(formatShippingAddress('收货地址')).toBe('收货地址');
  expect(formatShippingAddress({ name: '小明', city: '上海市', address: '示例路' })).toBe('小明 上海市 示例路');
});

describe('isDigitalOrder（P3 虚拟商品隐藏收货信息）', () => {
  it('积分/订阅类商品即使带 shippingStatus pending 也判为数字商品', () => {
    expect(isDigitalOrder({ productType: 'credits', shippingStatus: 'pending' } as never)).toBe(true);
    expect(isDigitalOrder({ productType: 'subscription', shippingStatus: 'pending' } as never)).toBe(true);
    expect(isDigitalOrder({ productType: 'other', metadata: { productType: 'credits' } } as never)).toBe(true);
  });

  it('实物商品（有地址/运单/发货时间）不是数字商品', () => {
    expect(isDigitalOrder({ productType: 'goods', trackingNumber: 'SF123' } as never)).toBe(false);
    expect(isDigitalOrder({ productType: 'physical', shippingAddress: '北京市 示例路' } as never)).toBe(false);
    expect(isDigitalOrder({ productType: 'physical' } as never)).toBe(false);
  });

  it('类型缺失时：无任何收货/物流信息才判数字商品', () => {
    expect(isDigitalOrder({ shippingStatus: 'pending' } as never)).toBe(true);
    expect(isDigitalOrder({ trackingNumber: 'SF1' } as never)).toBe(false);
  });
});
