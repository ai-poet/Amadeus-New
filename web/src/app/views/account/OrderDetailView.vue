<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import {
  AmBadge, AmButton, AmCard, AmEmpty, AmPageHeader, AmPayLink, AmSectionTitle, AmSkeleton, AmStatusBar,
} from '@/app/components/am';
import { useOrderWatch } from '@/app/composables/useOrderWatch';
import { toast } from '@/app/platform/feedback';
import { localDateTimeOf } from '@/app/platform/format';
import { openPaymentWindow } from '@/app/platform/paymentWindow';
import { formatCreditMagnitude, formatOrderAmount } from '@/app/services/account/format';
import { formatShippingAddress, isDigitalOrder, parseOrderMetadata } from '@/app/services/account/orderDetail';
import { normalizeOrderStatus } from '@/app/services/account/orderStatus';
import type { OrderDetail } from '@/app/types/domain';

const props = defineProps<{ id: string }>();
const router = useRouter();
const payLink = ref('');
const detail = ref<OrderDetail | null>(null);
const loading = ref(true);
const error = ref('');
const retries = ref(0);
const paying = ref(false);
const paymentError = ref('');
let newOrderId = '';

// TODO(backend): 超时关单应由服务端处理，不根据创建时间推断已关闭。
const status = computed(() => normalizeOrderStatus(detail.value?.status));
const metadata = computed(() => parseOrderMetadata(detail.value ?? {}));
const address = computed(() => formatShippingAddress(detail.value?.shippingAddress));
/** 数字商品（积分/订阅等）没有物流，隐藏「收货信息」栏（含 shippingStatus: pending） */
const digital = computed(() => (detail.value ? isDigitalOrder(detail.value) : false));

// 云端时间是 UTC 串，按本地时区显示（DEF-06）
function dateText(date?: string | null) {
  return date ? localDateTimeOf(date) : '—';
}

const payment = useOrderWatch((outcome) => {
  payLink.value = '';
  if (outcome === 'completed') {
    toast('新订单已支付', 'success');
    // 原订单状态未变，转到新订单确认结果。
    void router.replace({ name: 'order-detail', params: { id: newOrderId } });
  } else if (outcome === 'failed') {
    paymentError.value = '新订单支付未完成';
  } else {
    paymentError.value = '未收到支付回执，请先在订单记录里确认，避免重复支付。';
  }
});

// 同一路由切换订单时会复用组件，忽略前一笔订单迟到的响应。
watch([() => props.id, retries], async ([id], _, onCleanup) => {
  let active = true;
  onCleanup(() => {
    active = false;
    payLink.value = '';
    detail.value = null;
    payment.stop();
  });
  loading.value = true;
  error.value = '';
  paymentError.value = '';
  newOrderId = '';
  try {
    const data = await billingApi.orderDetail(id);
    if (!data?.id) throw new Error('未找到订单');
    if (active) detail.value = data;
  } catch (e) {
    if (active) error.value = e instanceof Error ? e.message : '订单加载失败';
  } finally {
    if (active) loading.value = false;
  }
}, { immediate: true });

async function pay() {
  const product = metadata.value.checkout;
  const original = detail.value;
  if (!product || status.value.kind !== 'pending' || paying.value || payment.watching.value) return;
  paying.value = true;
  payLink.value = '';
  paymentError.value = '';
  try {
    // 后端没有续付现有订单的接口。checkout 创建新订单，回执只查新订单号。
    const result = await openPaymentWindow(async () => {
      const checkout = await billingApi.checkout(product.productId, product.productType);
      if (detail.value !== original) return '';
      if (!checkout.orderId) throw new Error('下单未返回订单号，请在订单记录里确认');
      newOrderId = checkout.orderId;
      return checkout.url;
    });
    if (detail.value !== original) return;
    if (result.mode === 'failed') {
      paymentError.value = result.error;
      return;
    }
    payLink.value = result.url;
    payment.watch(newOrderId);
  } finally {
    paying.value = false;
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="订单详情" eyebrow="Account · Order">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>

      <AmSkeleton v-if="loading" :rows="3" :height="64" />
      <AmEmpty v-else-if="error" variant="error" :title="error" @retry="retries++" />
      <template v-else-if="detail">
        <AmCard variant="emphasis">
          <div class="product">
            <h2>{{ detail.productName || detail.productType || '订单' }}</h2>
            <AmBadge :tone="status.tone">{{ status.label }}</AmBadge>
          </div>
          <div class="amount num">{{ formatOrderAmount(detail.amount, detail.currency) }}</div>
          <p v-if="metadata.credits || Number(metadata.bonusCredits) > 0" class="credits">
            <span v-if="metadata.credits">{{ formatCreditMagnitude(metadata.credits) }} 积分</span>
            <span v-if="Number(metadata.bonusCredits) > 0">赠送 {{ formatCreditMagnitude(metadata.bonusCredits) }} 积分</span>
          </p>
        </AmCard>

        <AmSectionTitle>订单信息</AmSectionTitle>
        <AmCard>
          <dl>
            <dt>订单号</dt><dd class="num">{{ detail.orderNo || detail.id }}</dd>
            <dt>创建时间</dt><dd class="num">{{ dateText(detail.createDate) }}</dd>
            <dt>更新时间</dt><dd class="num">{{ dateText(detail.updateDate) }}</dd>
            <dt>支付方式</dt><dd>{{ detail.paymentMethod || '—' }}</dd>
            <template v-if="detail.paymentId">
              <dt>支付流水号</dt><dd class="num">{{ detail.paymentId }}</dd>
            </template>
          </dl>
        </AmCard>

        <template v-if="!digital && (address || detail.shippingStatus || detail.trackingNumber || detail.shippedAt || detail.deliveredAt)">
          <AmSectionTitle>收货信息</AmSectionTitle>
          <AmCard>
            <dl>
              <template v-if="address"><dt>收货地址</dt><dd>{{ address }}</dd></template>
              <template v-if="detail.shippingStatus"><dt>物流状态</dt><dd>{{ detail.shippingStatus }}</dd></template>
              <template v-if="detail.trackingNumber"><dt>运单号</dt><dd class="num">{{ detail.trackingNumber }}</dd></template>
              <template v-if="detail.shippedAt"><dt>发货时间</dt><dd class="num">{{ dateText(detail.shippedAt) }}</dd></template>
              <template v-if="detail.deliveredAt"><dt>签收时间</dt><dd class="num">{{ dateText(detail.deliveredAt) }}</dd></template>
            </dl>
          </AmCard>
        </template>

        <div v-if="status.kind === 'pending'" class="actions">
          <AmPayLink v-if="payLink" :url="payLink" />
          <p v-else-if="metadata.checkout">去支付会为同一商品创建新订单，原订单仍为待支付。请在支付页核对金额。</p>
          <p v-else>缺少商品编号或类型，无法发起支付。</p>
          <p v-if="payment.watching.value" role="status">正在等待新订单支付确认…</p>
          <p v-if="paymentError" class="page__err" role="alert">{{ paymentError }}</p>
          <AmButton variant="primary" block :loading="paying" :disabled="!metadata.checkout || !!payment.watching.value" @click="pay">
            去支付
          </AmButton>
          <!-- TODO(backend): 提供取消订单接口后再开放操作。 -->
          <AmButton block disabled>取消订单</AmButton>
          <p>后端暂未提供取消订单接口</p>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.card { margin-bottom: 20px; }
.product, .credits { display: flex; align-items: center; gap: 12px; }
.product { justify-content: space-between; }
.product h2 { margin: 0; font-size: 15px; font-weight: 500; overflow-wrap: anywhere; }
.amount { margin-top: 8px; font-size: 24px; color: var(--amber); }
.credits { margin: 6px 0 0; flex-wrap: wrap; font-size: 12px; color: var(--text-2); }
dl { margin: 0; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 12px; font-size: 12px; }
dt { color: var(--text-2); }
dd { margin: 0; text-align: end; overflow-wrap: anywhere; }
.actions { display: flex; flex-direction: column; gap: 12px; color: var(--text-2); font-size: 12px; line-height: 1.7; }
.actions p { margin: 0; }
.actions p:last-child { text-align: center; }
</style>
