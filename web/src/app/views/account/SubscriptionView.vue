<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmFooterNote,
  AmPageHeader,
  AmPayLink,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { formatCnyPrice } from '@/app/services/account/format';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { useOrderWatch } from '@/app/composables/useOrderWatch';
import { toast } from '@/app/platform/feedback';
import { openPaymentWindow } from '@/app/platform/paymentWindow';
import type { Product, Subscription } from '@/app/types/domain';

/**
 * 会员订阅。
 *
 * 套餐与定价一律从服务端 /product/type/subscription 拉，不在前端写死 ——
 * 之前 UI 稿里的 ¥19/¥168 是占位数字，真实商品是「个人版月付 ¥29.9」。
 */
const router = useRouter();
const payLink = ref('');

const plans = ref<Product[]>([]);
const current = ref<Subscription | null>(null);
const busy = ref('');

const { loading, error } = useAsyncResource(async () => {
  const [p, s] = await Promise.all([
    billingApi.products('subscription'),
    billingApi.subscriptionInfo().catch(() => null),
  ]);
  plans.value = [...p].sort((a, b) => a.price - b.price);
  current.value = s;
});

const endText = computed(() => {
  const end = current.value?.currentPeriodEnd;
  if (!end) return '';
  const d = new Date(end);
  return `${d.getMonth() + 1}月${d.getDate()}日到期`;
});

/** 剩余天数。服务端给的是 'yyyy-MM-dd HH:mm:ss'，Safari 不认空格分隔，要转成 T */
const daysLeft = computed(() => {
  const end = current.value?.currentPeriodEnd;
  if (!end) return null;
  const t = new Date(end.replace(' ', 'T')).getTime();
  if (!Number.isFinite(t)) return null;
  return Math.ceil((t - Date.now()) / 86_400_000);
});

/**
 * 续费提醒。
 *
 * 三种要提醒的情况，措辞不同：
 *   已退订但还在有效期 —— 到期就断，不会自动续
 *   七天内到期        —— 会自动续，提前说一声免得被莫名扣款
 *   已过期            —— 明确告诉他已经没了，而不是让他猜
 */
const notice = computed(() => {
  const s = current.value;
  if (!s?.active) return null;
  const d = daysLeft.value;

  if (s.cancelAtPeriodEnd) {
    return d !== null && d >= 0
      ? { tone: 'warn' as const, text: `已取消自动续费，${d} 天后到期，之后不再扣款。` }
      : { tone: 'warn' as const, text: '已取消自动续费。' };
  }
  if (d !== null && d < 0) {
    return { tone: 'warn' as const, text: '订阅已过期，续订后恢复权益。' };
  }
  if (d !== null && d <= 7) {
    return { tone: 'info' as const, text: `${d} 天后自动续费，如需取消请在到期前操作。` };
  }
  return null;
});

function isCurrent(p: Product): boolean {
  return current.value?.active === true && current.value.productId === p.id;
}

/** 付款回执：完成后刷新订阅状态 */
const order = useOrderWatch(async (outcome) => {
  payLink.value = '';
  if (outcome === 'completed') {
    current.value = await billingApi.subscriptionInfo().catch(() => current.value);
    toast('支付成功，订阅已生效', 'success');
  } else if (outcome === 'failed') {
    toast('支付未完成', 'error');
  } else {
    toast('未收到支付回执，稍后可在订单记录里确认', 'info', 4000);
  }
});

async function subscribe(p: Product) {
  if (busy.value) return;
  busy.value = p.id;
  order.stop();
  payLink.value = '';
  error.value = '';
  let orderId = '';
  const outcome = await openPaymentWindow(async () => {
    const r = await billingApi.checkout(p.id, 'subscription');
    orderId = r.orderId;
    return r.url;
  });
  busy.value = '';
  if (outcome.mode === 'failed') {
    error.value = outcome.error;
    return;
  }
  payLink.value = outcome.url;
  order.watch(orderId);
}

async function cancel() {
  busy.value = 'cancel';
  try {
    const msg = await billingApi.cancelSubscription();
    error.value = typeof msg === 'string' ? msg : '订阅将在当前周期结束时取消';
    current.value = await billingApi.subscriptionInfo().catch(() => current.value);
  } catch (e) {
    error.value = e instanceof Error ? e.message : '取消失败';
  } finally {
    busy.value = '';
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="会员" eyebrow="Account · Membership">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>
      <!-- 做旧金色 hairline：账务屏没有插画和大数字，全靠这一条把「素」提起来 -->
      <div class="page__hairline" aria-hidden="true" />

      <p class="page__sub">
        {{ current?.active ? `当前：${current.planName ?? '已订阅'}，${endText}` : '当前未订阅' }}
        <template v-if="current?.active && daysLeft !== null && daysLeft >= 0">
          （剩 {{ daysLeft }} 天）
        </template>
      </p>

      <!-- 自动续费会扣款，临期不提醒等于让用户被莫名扣钱 -->
      <AmCard v-if="notice" :variant="notice.tone === 'warn' ? 'emphasis' : 'hint'">
        <p class="notice" :class="{ 'notice--warn': notice.tone === 'warn' }">{{ notice.text }}</p>
      </AmCard>

      <p v-if="error" class="page__err" role="alert">{{ error }}</p>
      <AmPayLink v-if="payLink" :url="payLink" />
      <AmSkeleton v-if="loading" :rows="3" :height="88" />

      <div class="plans">
        <AmCard
          v-for="(p, i) in plans"
          :key="p.id"
          :variant="isCurrent(p) ? 'emphasis' : i === plans.length - 1 && plans.length > 1 ? 'emphasis' : 'base'"
        >
          <img
            v-if="isCurrent(p) || (i === plans.length - 1 && plans.length > 1)"
            class="plan__deco"
            src="@/app/assets/ui/card-deco.webp"
            alt=""
            aria-hidden="true"
          />
          <div class="plan">
            <div class="plan__main">
              <div class="plan__head">
                <span class="plan__name">{{ p.name }}</span>
                <AmBadge v-if="isCurrent(p)" tone="success">生效中</AmBadge>
                <AmBadge v-else-if="i === plans.length - 1 && plans.length > 1" tone="gold">推荐</AmBadge>
              </div>
              <div class="plan__desc">{{ p.description || '无限对话 · 全部表情与场景' }}</div>
            </div>
            <div class="plan__price">
              <div class="plan__amount num">¥{{ formatCnyPrice(p.price) }}</div>
            </div>
          </div>
          <AmButton
            v-if="!isCurrent(p)"
            variant="primary"
            size="md"
            block
            class="plan__cta"
            :loading="busy === p.id"
            @click="subscribe(p)"
          >
            订阅
          </AmButton>
          <AmButton
            v-else
            variant="danger"
            size="md"
            block
            class="plan__cta"
            :loading="busy === 'cancel'"
            @click="cancel"
          >
            取消续费
          </AmButton>
        </AmCard>
        <p v-if="!plans.length && !loading" class="page__hint">暂无可订阅的套餐</p>
      </div>
    </div>
    <AmFooterNote>订阅可随时取消，已付费时长不受影响</AmFooterNote>
  </div>
</template>

<style scoped>
/* 做旧金色 hairline：金→透明的 1px 渐变，压在头部下面。
   下方副标题带 -12px 上提边距，两者外边距折叠后实际留 12px */
.page__hairline {
  height: 1px;
  margin: -10px 0 24px;
  background: linear-gradient(90deg, rgba(255, 215, 0, 0.5), rgba(255, 215, 0, 0.12) 55%, transparent);
}

.page__sub { margin: -12px 0 18px; font-size: 12px; color: var(--text-2); }
.page__err { margin: 0 0 12px; font-size: 11px; color: var(--crimson); }
.page__hint { margin: 0; font-size: 11px; color: var(--text-3); }

.notice { margin: 0; font-size: 12px; line-height: 1.7; color: var(--text-2); text-wrap: pretty; }
.notice--warn { color: var(--amber); }

.plans { display: flex; flex-direction: column; gap: 8px; }
.plans :deep(.card) { position: relative; }
.plan__deco {
  position: absolute;
  top: 0;
  right: 0;
  width: 92px;
  height: 86px;
  object-fit: contain;
  object-position: top right;
  opacity: 0.4;
  pointer-events: none;
}
.plan { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.plan__head { display: flex; align-items: center; gap: 6px; }
.plan__name { font-size: 15px; color: var(--text); }
.plan__desc { margin-top: 4px; font-size: 11px; line-height: 1.6; color: var(--text-2); }
.plan__price { text-align: right; flex: 0 0 auto; }
.plan__amount { font-size: 17px; font-weight: 700; color: var(--amber); }
.plan__cta { margin-top: 10px; }
</style>
