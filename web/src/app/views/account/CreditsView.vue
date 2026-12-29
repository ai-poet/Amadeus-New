<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import { AmButton, AmCard, AmFooterNote, AmPageHeader, AmSectionTitle, AmStatusBar, AmPayLink } from '@/app/components/am';
import { formatBalance, formatCnyPrice, formatCreditMagnitude } from '@/app/services/account/format';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { useOrderWatch } from '@/app/composables/useOrderWatch';
import type { CreditInfo, CreditTransaction, Product } from '@/app/types/domain';
import { toast } from '@/app/platform/feedback';
import { openPaymentWindow } from '@/app/platform/paymentWindow';
import { describeRedeemResult, normalizeRedeemCode } from '@/app/services/account/redeem';

/**
 * 积分中心。
 *
 * 消耗明细按用途分组：LLM、TTS、视觉、ASR。这几类的单价差一个数量级，
 * 合在一起看等于没看。
 */
const router = useRouter();
const payLink = ref('');

const credit = ref<CreditInfo | null>(null);
const tx = ref<CreditTransaction[]>([]);
const packages = ref<Product[]>([]);

const USAGE_GROUPS = [
  { key: 'llm', label: '对话 LLM', match: /llm|chat|对话/i },
  { key: 'tts', label: '语音合成 TTS', match: /tts|合成/i },
  { key: 'vision', label: '视觉理解', match: /vision|vllm|视觉|图/i },
  { key: 'asr', label: '语音识别 ASR', match: /asr|识别/i },
];

/** 近 7 天，按用途归并 */
const usage = computed(() => {
  const since = Date.now() - 7 * 86_400_000;
  const recent = tx.value.filter((t) => t.amount < 0 && new Date(t.createDate).getTime() >= since);
  const rows = USAGE_GROUPS.map((g) => ({
    label: g.label,
    amount: recent
      .filter((t) => g.match.test(t.description ?? '') || g.match.test(t.type ?? ''))
      .reduce((s, t) => s + Math.abs(t.amount), 0),
  }));
  const max = Math.max(1, ...rows.map((r) => r.amount));
  return rows.map((r) => ({ ...r, pct: Math.round((r.amount / max) * 100) }));
});

const { loading, error } = useAsyncResource(async () => {
  const [c, t, p] = await Promise.all([
    billingApi.creditInfo(),
    billingApi.creditTransactions(1, 100).catch(() => ({ total: 0, list: [] })),
    billingApi.products('credits').catch(() => []),
  ]);
  credit.value = c;
  tx.value = Array.isArray(t) ? t : (t.list ?? []);
  packages.value = [...p].sort((a, b) => a.price - b.price);
});

const buying = ref('');

/** 付款回执：完成后刷新余额，失败/超时如实说 */
const order = useOrderWatch(async (outcome) => {
  payLink.value = '';
  if (outcome === 'completed') {
    credit.value = await billingApi.creditInfo().catch(() => credit.value);
    toast('支付成功，积分已到账', 'success');
  } else if (outcome === 'failed') {
    toast('支付未完成', 'error');
  } else {
    toast('未收到支付回执，稍后可在订单记录里确认', 'info', 4000);
  }
});

async function buy(p: Product) {
  if (buying.value) return;
  buying.value = p.id;
  order.stop();
  payLink.value = '';
  error.value = '';
  let orderId = '';
  const outcome = await openPaymentWindow(async () => {
    const r = await billingApi.checkout(p.id, 'credits');
    orderId = r.orderId;
    return r.url;
  });
  buying.value = '';
  if (outcome.mode === 'failed') {
    error.value = outcome.error;
    return;
  }
  payLink.value = outcome.url;
  order.watch(orderId);
}

// ---------------------------------------------------------------- 兑换码

/**
 * 兑换码接口：`POST /redeem-code/redeem`。
 *
 * 成功后必须自己重新拉一次余额 —— 兑换接口只回一句 message，不回新余额；
 * 不刷新的话用户看到兑换成功、数字却还是旧的，会以为没到账。
 */
const redeemCode = ref('');
const redeeming = ref(false);
const redeemError = ref('');

async function redeem() {
  if (redeeming.value) return;
  let code = '';
  try {
    code = normalizeRedeemCode(redeemCode.value);
  } catch (e) {
    redeemError.value = e instanceof Error ? e.message : '请输入兑换码';
    toast(redeemError.value, 'error');
    return;
  }
  redeeming.value = true;
  redeemError.value = '';
  try {
    const outcome = describeRedeemResult(await billingApi.redeemCode(code));
    if (!outcome.ok) {
      redeemError.value = outcome.message;
      toast(outcome.message, 'error');
      return;
    }
    redeemCode.value = '';
    credit.value = await billingApi.creditInfo().catch(() => credit.value);
    toast(outcome.message, 'success');
  } catch (e) {
    // ApiError 的 message 已是可直接展示的中文（code≠0 的业务文案）
    redeemError.value = e instanceof Error ? e.message : '兑换失败，请稍后重试';
    toast(redeemError.value, 'error');
  } finally {
    redeeming.value = false;
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="积分" eyebrow="Account · Credits">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>

      <AmCard variant="emphasis">
        <div class="bal">
          <!-- 电路纹样装饰（amadeus_ui 管线），纯叠加不承载布局 -->
          <img class="bal__deco" src="@/app/assets/ui/card-deco.webp" alt="" aria-hidden="true" />
          <div class="bal__num num">{{ credit ? formatBalance(credit.availableCredits) : '—' }}</div>
          <div class="bal__label">可用积分</div>
        </div>
      </AmCard>

      <p v-if="error" class="page__err" role="alert">{{ error }}</p>
      <AmPayLink v-if="payLink" :url="payLink" />
      <p v-if="order.watching.value" class="page__waiting" role="status">等待支付确认…</p>

      <AmSectionTitle>充值</AmSectionTitle>
      <div class="pkgs">
        <AmCard v-for="p in packages" :key="p.id">
          <div class="pkg">
            <div class="pkg__main">
              <div class="pkg__name">{{ p.name }}</div>
              <div class="pkg__credits num">
                {{ p.credits }} 积分<span v-if="Number(p.bonusCredits) > 0"> + {{ p.bonusCredits }} 赠送</span>
              </div>
            </div>
            <AmButton variant="primary" size="sm" :loading="buying === p.id" @click="buy(p)">
              充值 ¥{{ formatCnyPrice(p.price) }}
            </AmButton>
          </div>
        </AmCard>
        <p v-if="!packages.length && !loading" class="page__hint">暂无可购买的积分包</p>
      </div>

      <AmSectionTitle>兑换码</AmSectionTitle>
      <AmCard class="redeem">
        <div class="redeem__row">
          <input
            v-model="redeemCode"
            class="redeem__input num"
            type="text"
            inputmode="text"
            autocomplete="off"
            autocapitalize="characters"
            spellcheck="false"
            placeholder="输入兑换码"
            aria-label="兑换码"
            :disabled="redeeming"
            @keydown.enter="redeem"
          />
          <AmButton
            variant="primary"
            size="sm"
            :loading="redeeming"
            :disabled="redeeming || !redeemCode.trim()"
            @click="redeem"
          >{{ redeeming ? '兑换中…' : '兑换' }}</AmButton>
        </div>
        <p v-if="redeemError" class="redeem__error" role="alert">{{ redeemError }}</p>
        <p v-else class="redeem__hint">兑换成功积分立即到账；粘贴兑换码时会自动去掉空格和换行</p>
      </AmCard>

      <AmSectionTitle>近 7 天消耗</AmSectionTitle>
      <div class="usage">
        <div v-for="u in usage" :key="u.label" class="usage__row">
          <div class="usage__head">
            <span class="usage__label">{{ u.label }}</span>
            <span class="usage__num num">{{ formatCreditMagnitude(u.amount) }}</span>
          </div>
          <div class="usage__bar"><i :style="{ width: `${u.pct}%` }" /></div>
        </div>
      </div>
    </div>
    <AmFooterNote>订阅期内对话不消耗积分</AmFooterNote>
  </div>
</template>

<style scoped>
.page__waiting { margin: 12px 0 0; font-size: 11px; color: var(--amber); }
.page__hint { margin: 0; font-size: 11px; color: var(--text-3); }

.bal { position: relative; text-align: center; }
.bal__deco {
  position: absolute;
  top: -14px;
  right: -14px;
  width: 96px;
  height: 90px;
  object-fit: contain;
  object-position: top right;
  opacity: 0.5;
  pointer-events: none;
}
.bal__num { font-size: 34px; font-weight: 700; color: var(--amber); letter-spacing: -0.01em; }
.bal__label {
  margin-top: 2px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: var(--ls-hud);
  text-transform: uppercase;
  color: var(--text-3);
}

.pkgs { display: flex; flex-direction: column; gap: 8px; margin-bottom: 20px; }

.redeem { margin-bottom: 20px; }
.redeem__row { display: flex; align-items: center; gap: 10px; }
.redeem__input {
  flex: 1;
  min-width: 0;
  height: 36px;
  padding: 0 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  letter-spacing: 0.06em;
}
.redeem__input:focus { border-color: var(--gold-dim); outline: none; }
.redeem__hint { margin: 8px 0 0; font-size: 10px; color: var(--text-3); }
.redeem__error { margin: 8px 0 0; font-size: 11px; color: var(--crimson); }
.pkg { display: flex; align-items: center; justify-content: space-between; gap: 12px; }
.pkg__name { font-size: 12px; color: var(--text); }
.pkg__credits { margin-top: 4px; font-size: 11px; color: var(--text-2); }

.usage { display: flex; flex-direction: column; gap: 10px; }
.usage__head { display: flex; justify-content: space-between; }
.usage__label { font-size: 11px; color: var(--text-2); }
.usage__num { font-size: 11px; color: var(--text-2); }
.usage__bar { height: 3px; margin-top: 4px; background: var(--surface-card); border-radius: 2px; overflow: hidden; }
.usage__bar i { display: block; height: 100%; background: var(--amber); }
</style>
