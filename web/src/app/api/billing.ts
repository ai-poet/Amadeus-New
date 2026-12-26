import type { CheckoutResult, CreditInfo, CreditTransaction, Order, OrderDetail, Paged, Product, Subscription } from '@/app/types/domain';
import { http } from '@/app/platform/http';

export const billingApi = {
  creditInfo: () => http.get<CreditInfo>('/credit/info', { silent: true }),

  creditTransactions: (page = 1, limit = 20, type?: string) =>
    http.get<Paged<CreditTransaction>>('/credit/transactions', { params: { page, limit, type }, silent: true }),

  products: (type?: 'credits' | 'subscription') =>
    type
      ? http.get<Product[]>(`/product/type/${type}`, { ignoreAuth: true, silent: true })
      : http.get<Product[]>('/product/list', { ignoreAuth: true, silent: true }),

  checkout: (productId: string, productType: string, extra: Record<string, unknown> = {}) =>
    http.post<CheckoutResult>('/payment/checkout', { productId, productType, ...extra }),

  orderStatus: (orderId: string) =>
    http.get<{ status: 'pending' | 'completed' | 'failed'; orderId: string; amount?: number }>(
      '/payment/order/status',
      { params: { orderId }, silent: true },
    ),

  myOrders: (page = 1, limit = 20) =>
    http.get<Paged<Order>>('/order/my-orders', { params: { page, limit }, silent: true }),

  orderDetail: (id: string) =>
    http.get<OrderDetail>(`/order/${encodeURIComponent(id)}`, { silent: true }),

  // 无订阅的用户拿到的是 code:0 + data:null（实测），不是错误。
  // 类型必须带 null，否则 TS 会放行 s.active 这种写法，编译过、线上崩。
  //
  // 后端返回 { status, plan, currentPeriodEnd, cancelAtPeriodEnd }，没有
  // active / planName 时按 status + 到期时间归一化，
  // 否则「我的」「订阅」两屏会显示未订阅。
  // TODO(backend): 后端若在 /subscription/info 补 productId，SubscriptionView 的
  // isCurrent() 可精确标出「当前套餐」。
  subscriptionInfo: async (): Promise<Subscription | null> => {
    const raw = await http.get<Subscription | null>('/subscription/info', { silent: true });
    if (!raw) return null;
    const end = raw.currentPeriodEnd ? Date.parse(raw.currentPeriodEnd.replace(' ', 'T')) : Number.NaN;
    const notExpired = !Number.isFinite(end) || end > Date.now();
    return {
      ...raw,
      planName: raw.planName ?? raw.plan ?? null,
      active: raw.active ?? (raw.status === 'active' && notExpired),
    };
  },
  subscriptionStatus: () => http.get<boolean>('/subscription/status', { silent: true }),
  cancelSubscription: () => http.post<string>('/subscription/cancel', {}),

  /** 兑换码预校验：H5 兑换页用它做输入即时反馈，新 App 暂未接（兑换本身会报原因） */
  validateRedeemCode: (code: string) =>
    http.get<{ available: boolean; unavailableReason?: string; type?: string; value?: number; productName?: string }>(
      '/redeem-code/validate',
      { params: { code }, silent: true },
    ),

  /** 兑换码兑换：`success=false` 同样是业务失败，调用方必须看 describeRedeemResult */
  redeemCode: (code: string) =>
    http.post<{ success: boolean; message?: string }>('/redeem-code/redeem', { code }),
};
