<script setup lang="ts">
import { ref } from 'vue';
import { useRouter } from 'vue-router';
import { modelApi, MODEL_TYPES, type ModelPricing } from '@/app/api';
import {
  AmCard,
  AmEmpty,
  AmFooterNote,
  AmPageHeader,
  AmSectionTitle,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { formatModelPrice } from '@/app/services/account/format';
import { useAsyncResource } from '@/app/composables/useAsyncResource';

const router = useRouter();
const groups = ref<Array<{ type: string; items: ModelPricing[] }>>([]);

/**
 * 服务端返回每百万 token 的积分价，前端按每千展示。
 * 「每百万 token」对用户太抽象，一次对话通常只有几千 token。
 */
function perThousand(v?: number | null): number | undefined {
  return v === undefined || v === null ? undefined : Number(v) / 1000;
}

/** 100 积分 = 1 元。给出人民币等价，用户才有实感 */
function yuan(credits?: number | null): string {
  const n = Number(credits ?? 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  return `≈ ${formatModelPrice(n / 100)} 元`;
}

interface PriceRow {
  label: string;
  value: string;
  unit: string;
  equiv: string;
}

/** 一个模型可能按 token、按字符或按次计费，三种都要能展示 */
function priceRows(m: ModelPricing): PriceRow[] {
  const rows: PriceRow[] = [];

  const pushToken = (label: string, credit?: number | null) => {
    const per = perThousand(credit);
    if (per === undefined || per <= 0) return;
    rows.push({ label, value: formatModelPrice(per), unit: '积分/千 tokens', equiv: '' });
  };

  pushToken('输入', m.inputTokenCreditPrice);
  pushToken('输出', m.outputTokenCreditPrice);

  const chars = perThousand(m.creditPerMillionChars);
  if (chars !== undefined && chars > 0) {
    rows.push({ label: '合成', value: formatModelPrice(chars), unit: '积分/千字符', equiv: '' });
  }

  // 按次计费的（图片、视频等）只有 creditCost，这时给出人民币等价
  if (!rows.length && Number(m.creditCost ?? 0) > 0) {
    rows.push({
      label: '每次调用',
      value: formatModelPrice(Number(m.creditCost)),
      unit: '积分',
      equiv: yuan(m.creditCost),
    });
  }

  return rows;
}

const { loading, error, load } = useAsyncResource(async () => {
  const results = await Promise.all(
    MODEL_TYPES.map(async (t) => ({
      type: t,
      items: await modelApi.pricing(t).catch(() => [] as ModelPricing[]),
    })),
  );
  groups.value = results.filter((g) => g.items.length > 0);

  if (!groups.value.length) return '暂时拿不到定价数据';
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="模型计费" eyebrow="Account · Pricing">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>
      <!-- 做旧金色 hairline：账务屏没有插画和大数字，全靠这一条把「素」提起来 -->
      <div class="page__hairline" aria-hidden="true" />

      <AmSkeleton v-if="loading" :rows="5" :height="52" />
      <AmEmpty v-else-if="error" variant="error" :title="error" @retry="load" />

      <template v-else>
        <AmCard variant="hint">
          价格按每千 token（或千字符）计，100 积分约合 1 元。
        </AmCard>

        <template v-for="g in groups" :key="g.type">
          <AmSectionTitle>{{ g.type }}</AmSectionTitle>
          <div class="list">
            <AmCard v-for="m in g.items" :key="m.id">
              <div class="m">
                <div class="m__head">
                  <span class="m__name">{{ m.modelName }}</span>
                  <span v-if="m.providerName" class="m__provider">{{ m.providerName }}</span>
                </div>
                <div class="m__prices">
                  <span v-for="r in priceRows(m)" :key="r.label" class="m__price">
                    {{ r.label }}
                    <b class="num">{{ r.value }}</b>
                    <small>{{ r.unit }}</small>
                    <em v-if="r.equiv" class="num">{{ r.equiv }}</em>
                  </span>
                  <span v-if="!priceRows(m).length" class="m__price m__price--none">未配置价格</span>
                </div>
                <div v-if="m.description" class="m__remark">{{ m.description }}</div>
              </div>
            </AmCard>
          </div>
        </template>
      </template>
    </div>
    <AmFooterNote>实际消耗见「用量明细」</AmFooterNote>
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

.list { display: flex; flex-direction: column; gap: 8px; margin-bottom: 14px; }

.m__head { display: flex; align-items: baseline; gap: 8px; flex-wrap: wrap; }
.m__name { font-size: 13px; color: var(--text); word-break: break-all; }
.m__provider {
  font-family: var(--font-mono); font-size: 9px;
  letter-spacing: var(--ls-hud); text-transform: uppercase; color: var(--text-3);
}
.m__price--none { color: var(--text-3); }
.m__prices { display: flex; flex-wrap: wrap; gap: 6px 16px; margin-top: 7px; }
.m__price { display: inline-flex; align-items: baseline; gap: 4px; font-size: 11px; color: var(--text-2); }
/* 单价是这屏的主角，抬到 15px 让人一眼扫到数，其余全是注脚 */
.m__price b { color: var(--amber); font-weight: 500; font-size: 15px; }
.m__price small { font-size: 10px; color: var(--text-3); }
.m__price em { font-style: normal; font-size: 10px; color: var(--text-3); }
.m__remark { margin-top: 5px; font-size: 11px; line-height: 1.6; color: var(--text-3); text-wrap: pretty; }
</style>
