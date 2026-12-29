import type { OrderDetail } from '@/app/types/domain';

/** 老订单的 JSON 字段可能还没解码。只读取已知字段，不把整段 metadata 展示给用户。 */
function asRecord(raw: unknown): Record<string, unknown> | null {
  if (typeof raw === 'string') {
    try {
      raw = JSON.parse(raw);
    } catch {
      return null;
    }
  }
  return raw && typeof raw === 'object' && !Array.isArray(raw) ? raw as Record<string, unknown> : null;
}

function text(value: unknown): string {
  if (typeof value === 'string') return value.trim();
  return typeof value === 'number' && Number.isFinite(value) ? String(value) : '';
}

export function parseOrderMetadata(order: Pick<OrderDetail, 'metadata' | 'productId' | 'productType'>) {
  const data = asRecord(order.metadata);
  const productId = text(data?.productId) || text(order.productId);
  const productType = text(data?.productType) || text(order.productType);
  return {
    credits: text(data?.credits),
    bonusCredits: text(data?.bonusCredits),
    checkout: productId && productType ? { productId, productType } : null,
  };
}

/** 纯数字/虚拟商品类型：积分、订阅等，不涉及物流，详情页不该显示收货信息（P3） */
const DIGITAL_PRODUCT_TYPES = new Set(['credits', 'credit', 'points', 'subscription', 'plan', 'vip', 'membership']);

/**
 * 判断订单是否为虚拟（数字）商品：虚拟商品没有收货地址与物流。
 * 后端对数字订单也会写 shippingStatus: 'pending'（从未发货的默认值），
 * 所以不能只看 shippingStatus —— 先看商品类型（metadata 优先，其次顶层
 * productType）；类型不明时再看是否根本没有任何收货/物流信息。
 */
export function isDigitalOrder(
  order: Pick<OrderDetail, 'productType' | 'metadata' | 'shippingAddress' | 'trackingNumber' | 'shippedAt' | 'deliveredAt'>,
): boolean {
  const data = asRecord(order.metadata);
  const productType = text(data?.productType) || text(order.productType);
  if (productType) return DIGITAL_PRODUCT_TYPES.has(productType.toLowerCase());
  const hasShipping = Boolean(
    formatShippingAddress(order.shippingAddress) ||
      text(order.trackingNumber) ||
      text(order.shippedAt) ||
      text(order.deliveredAt),
  );
  return !hasShipping;
}

export function formatShippingAddress(raw: OrderDetail['shippingAddress']): string {
  const data = asRecord(raw);
  if (!data) return text(raw);
  return [
    data.recipient ?? data.name ?? data.receiverName,
    data.phone ?? data.mobile,
    data.province, data.city, data.district,
    data.address ?? data.detailAddress ?? data.detail,
  ].map(text).filter(Boolean).join(' ');
}
