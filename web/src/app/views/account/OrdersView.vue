<script setup lang="ts">
import { ref } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import {
  AmBadge,
  AmCard,
  AmEmpty,
  AmFooterNote,
  AmPageHeader,
  AmPullRefresh,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { formatOrderAmount } from '@/app/services/account/format';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { localDateTimeMinuteOf } from '@/app/platform/format';
import { unwrapPaged } from '@/app/platform/http';
import { normalizeOrderStatus } from '@/app/services/account/orderStatus';
import type { Order } from '@/app/types/domain';

const router = useRouter();

const orders = ref<Order[]>([]);

function statusOf(o: Order) {
  return normalizeOrderStatus(o.status);
}

// 云端 createDate 是 UTC 串，按本地时区显示（DEF-06）
function fmt(d?: string | null): string {
  return d ? localDateTimeMinuteOf(d) : '';
}

const { loading, error, load, refresh } = useAsyncResource(async () => {
  const page = await billingApi.myOrders(1, 50);
  orders.value = unwrapPaged(page);
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPullRefresh :on-refresh="refresh">
      <AmPageHeader title="订单" eyebrow="Account · Orders">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>
      <!-- 做旧金色 hairline：账务屏没有插画和大数字，全靠这一条把「素」提起来 -->
      <div class="page__hairline" aria-hidden="true" />

      <AmSkeleton v-if="loading" :rows="3" :height="64" />
      <AmEmpty
        v-else-if="error"
        variant="error"
        :title="error"
        @retry="load"
      />
      <AmEmpty v-else-if="!orders.length" title="还没有订单" />

      <div class="list">
        <RouterLink
          v-for="(o, i) in orders"
          :key="o.id"
          :to="{ name: 'order-detail', params: { id: o.id } }"
          class="stagger"
          :style="{ '--i': Math.min(i, 8) }"
        >
          <AmCard :variant="statusOf(o).tone === 'neutral' || statusOf(o).tone === 'danger' ? 'dimmed' : 'base'">
            <div class="od">
              <div class="od__main">
                <div class="od__name">{{ o.productName || o.productType || '订单' }}</div>
                <div class="od__time num">{{ fmt(o.createDate) }}</div>
                <div class="od__no num">No. {{ o.orderNo || o.id }}</div>
              </div>
              <div class="od__side">
                <div class="od__amount num">{{ formatOrderAmount(o.amount, o.currency) }}</div>
                <AmBadge :tone="statusOf(o).tone">{{ statusOf(o).label }}</AmBadge>
              </div>
            </div>
          </AmCard>
        </RouterLink>
      </div>
      </AmPullRefresh>
    </div>
    <AmFooterNote>点击订单查看详情，下拉刷新订单状态</AmFooterNote>
  </div>
</template>

<style scoped>
/* 做旧金色 hairline：金→透明的 1px 渐变，压在头部下面。
   header 自带 20px 下边距，负 margin 把线提上去再留 16px 给正文 */
.page__hairline {
  height: 1px;
  margin: -10px 0 16px;
  background: linear-gradient(90deg, rgba(255, 215, 0, 0.5), rgba(255, 215, 0, 0.12) 55%, transparent);
}

.list { display: flex; flex-direction: column; gap: 8px; }
.stagger { text-decoration: none; }
.od { display: flex; justify-content: space-between; gap: 12px; }
.od__main { min-width: 0; }
.od__name { font-size: 12px; color: var(--text); }
.od__time { margin-top: 4px; font-size: 10px; color: var(--text-2); }
.od__no { margin-top: 2px; font-size: 10px; color: var(--text-3); word-break: break-all; }
.od__side { display: flex; flex-direction: column; align-items: flex-end; gap: 6px; flex: 0 0 auto; }
/* 金额归 --amber（数值专用色）并放大：整屏最该被看到的就是这几个数 */
.od__amount { font-size: 15px; color: var(--amber); }

/* 列表进场：逐条 40ms 错峰淡入，第 8 条起齐发 —— 长列表尾部没人等它慢慢来 */
@media (prefers-reduced-motion: no-preference) {
  .stagger {
    animation: stagger-in 220ms ease both;
    animation-delay: calc(var(--i, 0) * 40ms);
  }
}
@keyframes stagger-in {
  from { opacity: 0; transform: translateY(4px); }
}
</style>
