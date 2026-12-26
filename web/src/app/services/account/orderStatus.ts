/**
 * 订单状态归一化。
 *
 * 后端历史渠道对订单状态写过 completed / paid / success 等同义词，统一归一化。
 * 多种「已支付」变体，关闭态也有 closed / cancelled / expired。
 * 列表页之前自己兜了 7 种映射，而轮询（useOrderWatch）只认 2 种 ——
 * 某个渠道写 paid 时，界面显示「已支付」，轮询却一直等到超时。
 * 这里收敛成唯一实现，两边共用。
 */
export type OrderStatusKind = 'completed' | 'pending' | 'failed' | 'closed' | 'unknown'

export type OrderTone = 'success' | 'neutral' | 'danger' | 'amber'

export interface OrderStatusView {
  kind: OrderStatusKind
  label: string
  tone: OrderTone
}

const MAP: Record<string, OrderStatusView> = {
  completed: { kind: 'completed', label: '已支付', tone: 'success' },
  paid: { kind: 'completed', label: '已支付', tone: 'success' },
  success: { kind: 'completed', label: '已支付', tone: 'success' },
  succeeded: { kind: 'completed', label: '已支付', tone: 'success' },
  pending: { kind: 'pending', label: '待支付', tone: 'amber' },
  pending_payment: { kind: 'pending', label: '待支付', tone: 'amber' },
  unpaid: { kind: 'pending', label: '待支付', tone: 'amber' },
  created: { kind: 'pending', label: '待支付', tone: 'amber' },
  waiting: { kind: 'pending', label: '待支付', tone: 'amber' },
  failed: { kind: 'failed', label: '支付失败', tone: 'danger' },
  error: { kind: 'failed', label: '支付失败', tone: 'danger' },
  declined: { kind: 'failed', label: '支付失败', tone: 'danger' },
  closed: { kind: 'closed', label: '已关闭', tone: 'neutral' },
  cancelled: { kind: 'closed', label: '已取消', tone: 'neutral' },
  canceled: { kind: 'closed', label: '已取消', tone: 'neutral' },
  expired: { kind: 'closed', label: '已过期', tone: 'neutral' },
  timeout: { kind: 'closed', label: '已超时', tone: 'neutral' },
}

/** 未知状态原样展示：宁可露出渠道私有状态，也不要谎称「处理中」 */
export function normalizeOrderStatus(raw: string | null | undefined): OrderStatusView {
  const key = (raw ?? '').trim().toLowerCase();
  if (!key) return { kind: 'unknown', label: '未知', tone: 'neutral' };
  return MAP[key] ?? { kind: 'unknown', label: raw!.trim(), tone: 'neutral' };
}
