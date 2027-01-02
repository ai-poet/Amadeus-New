<script setup lang="ts">
import { ChevronRight } from 'lucide-vue-next';
import { ref } from 'vue';
import { useRouter } from 'vue-router';
import { billingApi } from '@/app/api';
import { AmAvatar, AmBadge, AmCard, AmListRow, AmNavDrawer, AmStatusBar } from '@/app/components/am';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { formatBalance } from '@/app/services/account/format';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import type { CreditInfo, Subscription } from '@/app/types/domain';
import { useAmAuthStore } from '@/app/stores/auth';

/**
 * 我的。
 *
 * 顶部三个数字是使用强度而不是虚荣指标 —— 积分、对话天数、订阅剩余天数，
 * 都是用户真会关心的东西。
 */
const router = useRouter();
const auth = useAmAuthStore();
const caps = usePlatformCapabilities();

const credit = ref<CreditInfo | null>(null);
const sub = ref<Subscription | null>(null);
const daysLeft = ref<number | null>(null);

// 与其余列表页统一走 useAsyncResource；积分/订阅各自 catch 掉 ——
// 单项失败只留 「—」占位，不该拖垮整个「我的」页
const { loading } = useAsyncResource(async () => {
  await Promise.all([
    billingApi.creditInfo().then((c) => { credit.value = c; }).catch(() => {}),
    billingApi.subscriptionInfo().then((s) => {
      sub.value = s;
      if (s?.currentPeriodEnd) {
        const ms = new Date(s.currentPeriodEnd).getTime() - Date.now();
        daysLeft.value = ms > 0 ? Math.ceil(ms / 86_400_000) : 0;
      }
    }).catch(() => {}),
    auth.fetchUser(),
  ]);
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <!-- 实验室夜景 banner 垫在头部背后——登录页那张图只有登录时能看到一次，
           放到天天打开的「我的」页才对得起它 -->
      <img class="page__banner" src="@/app/assets/ui/login-banner.webp" alt="" aria-hidden="true" />

      <!-- 整块可点进编辑：头像与昵称是用户最想改的东西，藏进设置里反而难找 -->
      <button class="me" @click="router.push({ name: 'profile-edit' })">
        <!-- 刻度环（amadeus_ui 管线）套住头像。此前这里只有环、没有头像本体，
             用户填了头像地址也看不到 -->
        <AmAvatar
          class="me__avatar"
          :src="auth.user?.avatar"
          :name="auth.displayName"
          :size="56"
          ring
        />
        <div class="me__main">
          <div class="me__name">{{ auth.displayName || '未登录' }}</div>
          <div class="me__uid num">UID {{ auth.userId || '—' }}</div>
          <div class="me__tags">
            <AmBadge v-if="sub?.active" tone="success">{{ sub.planName || '会员' }}</AmBadge>
          </div>
        </div>
        <ChevronRight :size="16" class="me__chev" aria-hidden="true" />
      </button>

      <div class="stat">
        <div class="stat__cell">
          <div class="stat__num num stat__num--amber">{{ credit ? formatBalance(credit.availableCredits) : '—' }}</div>
          <div class="stat__label">积分</div>
        </div>
        <div class="stat__cell">
          <div class="stat__num num">{{ credit ? Math.max(1, Math.round(credit.usedCredits / 20)) : '—' }}</div>
          <div class="stat__label">对话天数</div>
        </div>
        <div class="stat__cell">
          <div class="stat__num num">{{ daysLeft ?? '—' }}</div>
          <div class="stat__label">剩余天数</div>
        </div>
      </div>

      <!-- 与她相关 / 账户与计费：桌面宽屏自动双列并排 -->
      <div class="am-grid-2 profile-groups">
        <AmCard class="page__group">
          <AmListRow title="对话记录" chevron @click="router.push({ name: 'history' })" />
          <AmListRow title="回忆册与日记" chevron @click="router.push({ name: 'memory-book' })" />
          <AmListRow title="她的小本本" chevron @click="router.push({ name: 'notebook' })" />
          <AmListRow title="闹钟" chevron @click="router.push({ name: 'alarms' })" />
          <AmListRow title="她在哪里" chevron @click="router.push({ name: 'devices' })" />
          <AmListRow title="舞台设置" chevron @click="router.push({ name: 'stage-settings' })" />
          <AmListRow title="她的歌单" chevron @click="router.push({ name: 'music' })" />
          <AmListRow title="她能做的事" chevron @click="router.push({ name: 'tools' })" />
          <AmListRow
            v-if="caps.isMobile"
            title="手机功能与权限"
            desc="悬浮窗、截屏说话、实时通话、通知、使用情况与电池保活"
            chevron
            data-testid="profile-mobile-permissions-row"
            @click="router.push({ name: 'permissions' })"
          />
        </AmCard>

        <AmCard class="page__group">
          <AmListRow title="积分中心" :value="credit ? formatBalance(credit.availableCredits) : ''" chevron @click="router.push({ name: 'credits' })" />
          <AmListRow title="会员订阅" :value="sub?.active ? (sub.planName ?? '生效中') : '未订阅'" chevron @click="router.push({ name: 'subscription' })" />
          <AmListRow title="订单记录" chevron @click="router.push({ name: 'orders' })" />
          <AmListRow title="用量明细" chevron @click="router.push({ name: 'usage' })" />
          <AmListRow title="模型计费" chevron @click="router.push({ name: 'model-pricing' })" />
          <AmListRow title="设置" chevron @click="router.push({ name: 'settings' })" />
        </AmCard>
      </div>

      <p v-if="loading" class="page__hint">加载中…</p>
    </div>
    <AmNavDrawer />
  </div>
</template>

<style scoped>

.page__body { position: relative; }
.page__banner {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 190px;
  width: 100%;
  object-fit: cover;
  opacity: 0.55;
  pointer-events: none;
  /* 从 0% 就开始渐隐：头部文字（尤其 --text-3 的 UID）压在图上，
     图亮一分字就糊一分 */
  -webkit-mask-image: linear-gradient(180deg, #000 0%, transparent 100%);
  mask-image: linear-gradient(180deg, #000 0%, transparent 100%);
  /* 显式压到文字层之下 —— 只靠 DOM 顺序排层级太脆，谁挪一下模板就翻车 */
  z-index: 0;
}

.me {
  position: relative;
  z-index: 1;
  width: 100%;
  display: flex;
  align-items: center;
  gap: 15px;
  padding: 8px 10px;
  margin: -8px -10px 0;
  border-radius: var(--r-card);
  text-align: left;
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .me:hover { background: rgba(255, 215, 0, 0.05); }
}
.me:active { opacity: 0.72; }
.me__chev { flex: 0 0 auto; margin-left: auto; color: var(--text-3); stroke-width: 1.5; }
/* 尺寸与刻度环由 AmAvatar 自己管，这里只补一层微弱条纹当没有头像时的底纹 */
.me__avatar {
  background: radial-gradient(circle, var(--bg-warm) 0%, #0a0a0a 70%),
    repeating-linear-gradient(135deg, rgba(255,215,0,.06) 0 7px, rgba(255,215,0,.02) 7px 14px);
}
.me__main { min-width: 0; }
.me__name { font-size: 16px; font-weight: 600; color: var(--text-hi); }
.me__uid { margin-top: 3px; font-size: 11px; color: var(--text-2); }
.me__tags { display: flex; gap: 6px; margin-top: 6px; }

.stat {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  margin: 20px 0;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface-card);
  padding: 16px 0;
}
.stat__cell { text-align: center; border-right: 1px solid var(--line); min-width: 0; }
.stat__cell:last-child { border-right: none; }
.stat__num { font-size: 20px; font-weight: 700; color: var(--text-hi); }
.stat__num--amber { color: var(--amber); }
.stat__label {
  margin-top: 6px;
  font-family: var(--font-mono);
  font-size: 10.5px;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  color: var(--text-2);
}

.page__group { margin-bottom: 0; }
.page__group :deep(.card__body) { padding: 0; }
</style>
