<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import {
  AmButton,
  AmCard,
  AmEmpty,
  AmFooterNote,
  AmPageHeader,
  AmSectionTitle,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { unwrapPaged } from '@/app/platform/http';
import { formatBalance, formatCreditMagnitude, formatSignedCredits } from '@/app/services/account/format';
import { hasMoreTransactions, mergeTransactions, PAGE_SIZE } from '@/app/services/account/usage';
import type { CreditTransaction } from '@/app/types/domain';

/**
 * 用量明细。
 *
 * 积分页只回答「还剩多少」，用户看到余额掉得快却不知道为什么 ——
 * 那是最容易流失的时刻。这一屏回答「花在哪了」。
 *
 * 数据源是积分流水而不是 /usage/logs：后者要求超级管理员
 * （usage-compat.controller 里 isSuperAdminUser 判定），普通用户拿不到。
 * 代价是看不到模型名与 token 数，只能到「哪类消费、多少积分」这一层。
 */
const router = useRouter();

const items = ref<CreditTransaction[]>([]);

const page = ref(0);
const total = ref<number | null>(null);
const lastBatch = ref(0);
const hasMore = computed(() => hasMoreTransactions(items.value.length, total.value, lastBatch.value));

// 只有请求成功才推进页码。追加失败时保留流水，重试仍取同一页。
const { loading, error, load } = useAsyncResource(async () => {
  const result = await billingApi.creditTransactions(page.value + 1, PAGE_SIZE);
  const batch = unwrapPaged(result);
  items.value = mergeTransactions(items.value, batch);
  page.value += 1;
  lastBatch.value = batch.length;
  total.value = result?.total ?? null;
});

/** 服务端的 type 是英文枚举，直接显示等于把实现细节丢给用户 */
const TYPE_LABELS: Record<string, string> = {
  consume: '消费',
  recharge: '充值',
  reward: '赠送',
  refund: '退款',
  subscription: '订阅',
  redeem: '兑换码',
};

function typeLabel(t?: string | null): string {
  if (!t) return '其它';
  return TYPE_LABELS[t] ?? t;
}

/** 负数是支出、正数是收入 */
const spent = computed(() =>
  items.value.filter((t) => Number(t.amount) < 0).reduce((s, t) => s + Math.abs(Number(t.amount)), 0),
);
const gained = computed(() =>
  items.value.filter((t) => Number(t.amount) > 0).reduce((s, t) => s + Number(t.amount), 0),
);

/** 按类型聚合，一眼看出积分主要去了哪 */
const byType = computed(() => {
  const map = new Map<string, { amount: number; count: number }>();
  for (const t of items.value) {
    if (Number(t.amount) >= 0) continue;
    const k = typeLabel(t.type);
    const cur = map.get(k) ?? { amount: 0, count: 0 };
    cur.amount += Math.abs(Number(t.amount));
    cur.count += 1;
    map.set(k, cur);
  }
  return [...map.entries()].sort((a, b) => b[1].amount - a[1].amount);
});

function fmtTime(d?: string | null): string {
  // 服务端给 'yyyy-MM-dd HH:mm:ss'，只留到分钟
  return d ? d.slice(5, 16) : '';
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="用量明细" eyebrow="Account · Usage">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>
      <!-- 做旧金色 hairline：账务屏没有插画和大数字，全靠这一条把「素」提起来 -->
      <div class="page__hairline" aria-hidden="true" />

      <AmSkeleton v-if="loading && !items.length" :rows="4" :height="56" />
      <AmEmpty v-else-if="error && !items.length" variant="error" :title="error" @retry="load" />
      <AmEmpty
        v-else-if="!items.length"
        title="还没有积分变动"
        hint="和她聊上几句，这里就会有记录了。"
      />

      <template v-else>
        <AmCard variant="emphasis">
          <div class="sum">
            <div class="sum__cell">
              <div class="sum__num num">{{ formatCreditMagnitude(spent) }}</div>
              <div class="sum__label">最近 {{ items.length }} 条支出</div>
            </div>
            <div class="sum__cell">
              <div class="sum__num num">{{ formatCreditMagnitude(gained) }}</div>
              <div class="sum__label">收入</div>
            </div>
          </div>
        </AmCard>

        <template v-if="byType.length">
          <AmSectionTitle>支出构成</AmSectionTitle>
          <div class="types">
            <div v-for="[name, v] in byType" :key="name" class="type">
              <span class="type__name">{{ name }}</span>
              <span class="type__count num">{{ v.count }} 次</span>
              <span class="type__amount num">{{ formatCreditMagnitude(v.amount) }}</span>
            </div>
          </div>
        </template>

        <AmSectionTitle>流水</AmSectionTitle>
        <div class="list">
          <AmCard v-for="t in items" :key="t.id">
            <div class="row">
              <div class="row__main">
                <div class="row__title">{{ t.description || typeLabel(t.type) }}</div>
                <div class="row__meta num">
                  {{ fmtTime(t.createDate) }} · 余额 {{ formatBalance(t.balanceAfter) }}
                </div>
              </div>
              <span class="row__amount num" :class="{ 'row__amount--out': Number(t.amount) < 0 }">
                {{ formatSignedCredits(t.amount) }}
              </span>
            </div>
          </AmCard>
        </div>

        <p v-if="error" class="page__err" role="alert">{{ error }}</p>
        <AmButton v-if="hasMore" block :loading="loading" @click="load">
          {{ loading ? '加载中…' : error ? '重试' : '加载更多' }}
        </AmButton>
        <p class="progress" role="status">
          已加载 {{ items.length }} 条<template v-if="total != null"> / 共 {{ total }} 条</template>
          <template v-if="!hasMore"> · 已全部加载</template>
        </p>
        <AmCard variant="hint">
          按模型拆分的 token 明细需要管理员权限，这里看不到 ——
          各模型单价见「模型计费」。
        </AmCard>
      </template>
    </div>
    <AmFooterNote>手机与桌面终端的消耗合并计入</AmFooterNote>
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

.progress { margin: 12px 0; text-align: center; font-size: 11px; color: var(--text-2); }
.sum { display: flex; flex-wrap: wrap; gap: 20px; }
.sum__cell { flex: 1; }
/* 数字一律 --amber（数值专用色）：收入支出靠符号与文案分，不靠颜色 */
.sum__num { font-size: 22px; color: var(--amber); }
.sum__label { margin-top: 3px; font-size: 11px; color: var(--text-2); }

.types { display: flex; flex-direction: column; gap: 2px; margin-bottom: 14px; }
.type {
  display: grid;
  grid-template-columns: 1fr auto auto;
  gap: 12px;
  align-items: baseline;
  padding: 9px 0;
  border-bottom: 1px solid var(--line);
}
.type:last-child { border-bottom: none; }
.type__name { font-size: 12px; color: var(--text); }
.type__count { font-size: 10px; color: var(--text-3); }
.type__amount { font-size: 15px; color: var(--amber); min-width: 56px; text-align: right; }

.list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 14px; }
.row { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.row__main { min-width: 0; }
.row__title { font-size: 12px; color: var(--text); text-wrap: pretty; }
.row__meta { margin-top: 3px; font-size: 10px; color: var(--text-3); }
/* 入账也用 --amber：青绿只表「在线/成功」语义，金额一律归数值色，正负靠符号分辨 */
.row__amount { flex: 0 0 auto; font-size: 15px; color: var(--amber); }
.row__amount--out { color: var(--amber); }
</style>
