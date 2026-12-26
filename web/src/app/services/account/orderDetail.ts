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
