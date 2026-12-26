/**
 * 后端返回的领域模型。字段名与 manager-api 的真实响应对齐，
 * 已在 test 环境实测过的接口标注了来源。
 */

/** POST /user/login | /user/register */
export interface LoginResponse {
  token: string;
  /** 值等于 token 本身，不是独立刷新令牌 */
  refreshToken: string;
  /** 秒。实测 2592000 = 30 天 */
  expire: number;
  expiresIn: number;
  userId: string;
  clientHash?: string;
}

/** GET /user/info */
export interface UserInfo {
  id: string | number;
  username: string;
  email?: string | null;
  nickname?: string | null;
  avatar?: string | null;
  birthday?: string | null;
  bio?: string | null;
  superAdmin?: number;
  adminLevel?: number;
  status?: number;
}

/** GET /user/pub-config —— 实测 test 环境 enableMobileRegister=false / enableEmailRegister=true */
export interface PublicConfig {
  enableMobileRegister: boolean;
  enableEmailRegister: boolean;
  allowUserRegister: boolean;
  version: string;
  year: string;
  name?: string;
  mobileAreaList: Array<{ name: string; key: string }>;
  beianIcpNum?: string;
  beianGaNum?: string;
}

/** GET /device/list 的列表项 */
export interface Device {
  id: string;
  macAddress: string;
  board?: string | null;
  alias?: string | null;
  lastConnectedAt?: string | null;
  autoUpdate?: number;
  appVersion?: string | null;
  currentAgentId?: string | null;
  currentAgentName?: string | null;
  defaultAgentId?: string | null;
  defaultAgentName?: string | null;
  lastConversationAt?: string | null;
  ownerId?: string | null;
}

/** GET /agent/list 的列表项 */
export interface Agent {
  id: string;
  agentName: string;
  systemPrompt?: string | null;
  summaryMemory?: string | null;
  isPublic?: number | boolean;
  roleType?: string | null;
  createdBy?: string | number | null;
  ttsModelName?: string | null;
  llmModelName?: string | null;
  ttsVoiceName?: string | null;
  avatarUrl?: string | null;
  deviceCount?: number;
  unreadCount?: string | number;
  latestMessage?: string | null;
  latestMessageTime?: string | null;
  lastConnectedAt?: string | null;
}

/** GET /agent/:id/sessions */
export interface ChatSession {
  sessionId: string;
  createdAt: string;
  chatCount: number;
}

/** GET /agent/:id/chat-history/:sessionId —— chatType 1=用户 2=助手 */
export interface ChatHistoryItem {
  id?: number | string;
  createdAt: string;
  chatType: 1 | 2;
  content: string;
  contentType?: string | null;
  extra?: string | null;
  audioId?: string | null;
  macAddress?: string | null;
}

/** GET /credit/info */
export interface CreditInfo {
  userId: string | number;
  totalCredits: number;
  usedCredits: number;
  availableCredits: number;
}

/** GET /credit/transactions */
export interface CreditTransaction {
  id: string;
  userId: string | number;
  type: string;
  amount: number;
  balanceAfter: number;
  description?: string | null;
  relatedOrderId?: string | null;
  createDate: string;
}

/** GET /product/list —— 实测 test 环境：基础积分套餐 ¥9.9→120 积分；个人版月订阅 ¥29.9 */
export interface Product {
  id: string;
  name: string;
  type: 'credits' | 'subscription' | string;
  price: number;
  credits?: string | null;
  bonusCredits?: string | null;
  currency: string;
  displayCurrency?: string | null;
  displayPrice?: number | null;
  paymentChannel?: string | null;
  description?: string | null;
  sort?: number;
}

/** GET /subscription/info */
export interface Subscription {
  active?: boolean;
  /** 后端返回的套餐代号（如 personal），没有 planName 时用它兜底展示 */
  plan?: string | null;
  planName?: string | null;
  productId?: string | null;
  status?: string | null;
  currentPeriodEnd?: string | null;
  cancelAtPeriodEnd?: boolean;
}

/** GET /order/my-orders */
export interface Order {
  id: string;
  orderNo?: string | null;
  productId?: string | null;
  productName?: string | null;
  productType?: string | null;
  amount: number;
  currency?: string | null;
  status: string;
  paymentMethod?: string | null;
  paymentId?: string | null;
  metadata?: Record<string, unknown> | string | null;
  shippingStatus?: string | null;
  shippingAddress?: Record<string, unknown> | string | null;
  trackingNumber?: string | null;
  shippedAt?: string | null;
  deliveredAt?: string | null;
  createDate: string;
  updateDate?: string | null;
  completedAt?: string | null;
}

/** GET /order/:id 与订单列表共用字段，历史订单可能缺少部分信息。 */
export type OrderDetail = Order;

/** POST /payment/checkout */
export interface CheckoutResult {
  url: string;
  checkoutId?: string;
  orderId: string;
  paymentChannel?: string;
  amount: number;
}

/** GET /alarm/* */
export interface Alarm {
  id: string;
  deviceId: string;
  agentId?: string | null;
  hour: number;
  minute: number;
  /** "1,2,3" 表示周一到周三；空串表示每天 */
  repeatDays?: string | null;
  message: string;
  enabled?: boolean;
  source?: string | null;
}

// 版本检查的响应模型在 platform/ota.ts（NativeVersion / WebBundleUpdate）——
// 那里是唯一消费方，契约随实现放在一起

export interface Paged<T> {
  total: number;
  list: T[];
}
