<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue';
import { quote, quoteRoute, clearQuotes } from '@/app/platform/quoteProjection';
import { useRouter } from 'vue-router';
import { AmCard, AmStatusDot } from '@/app/components/am';

/**
 * 锁屏常驻形态。
 *
 * 老版那枚 XP 图标的现代版：前台服务的常驻通知既是情怀复刻，
 * 也是 Android 保活的必要手段——两件事正好是同一件事。
 *
 * 真机上这一屏由系统绘制，这里是形态预览与交互设计的落点。
 */
const router = useRouter();


const now = ref(new Date());
const timer = setInterval(() => { now.value = new Date(); }, 10_000);
onUnmounted(() => clearInterval(timer));

const clock = computed(() =>
  `${String(now.value.getHours()).padStart(2, '0')}:${String(now.value.getMinutes()).padStart(2, '0')}`,
);
const dateText = computed(() => {
  const d = now.value;
  const week = ['日', '一', '二', '三', '四', '五', '六'][d.getDay()];
  return `${d.getMonth() + 1}月${d.getDate()}日 星期${week}`;
});

function reply() {
  const target = quoteRoute(quote.value);
  if (target) void router.replace(target);
}
</script>

<template>
  <div class="lock">
    <div class="lock__clock">
      <div class="lock__time num">{{ clock }}</div>
      <div class="lock__date">{{ dateText }}</div>
    </div>

    <div class="lock__cards">
      <!-- 忽略之后这条通知就该消失，否则「忽略」两个字毫无意义 -->
      <AmCard v-if="quote" accent="gold">
        <div class="note">
          <div class="note__head">
            <span class="note__app">Amadeus</span>
            <span class="note__when">现在</span>
          </div>
          <p class="note__text">{{ quote.text }}</p>
          <div class="note__actions">
            <button class="note__btn note__btn--gold" @click="reply">回她</button>
            <button class="note__btn" @click="clearQuotes()">忽略</button>
          </div>
        </div>
      </AmCard>

      <AmCard variant="hint">
        <div class="svc">
          <div class="svc__head">
            <AmStatusDot tone="gold" />
            <span>Amadeus 运行中</span>
            <span class="svc__tag">常驻</span>
          </div>
          <p class="svc__hint">轻触说话 · 长按静音两小时</p>
        </div>
      </AmCard>
    </div>

    <p class="lock__swipe">上滑解锁</p>
  </div>
</template>

<style scoped>
.lock {
  height: 100%;
  display: flex;
  flex-direction: column;
  background: radial-gradient(140% 70% at 50% 0%, var(--bg-warm) 0%, #000 62%);
  padding: 34px 20px 22px;
}

.lock__clock { text-align: center; }
.lock__time { font-size: 44px; font-weight: 300; letter-spacing: -0.01em; color: var(--text-hi); }
.lock__date { margin-top: 2px; font-size: 11px; color: var(--text-2); }

.lock__cards { display: flex; flex-direction: column; gap: 10px; margin-top: 26px; }

.note__head { display: flex; justify-content: space-between; }
.note__app { font-family: var(--font-mono); font-size: 9px; letter-spacing: 0.16em; color: var(--gold); }
.note__when { font-family: var(--font-mono); font-size: 9px; color: var(--text-3); }
.note__text { margin: 6px 0 0; font-size: 12px; line-height: 1.6; color: var(--text); text-wrap: pretty; }
.note__actions { display: flex; gap: 8px; margin-top: 10px; }
.note__btn {
  padding: 4px 9px;
  border: 1px solid var(--line);
  border-radius: var(--r-chip);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.14em;
  color: var(--text-2);
}
.note__btn--gold { border-color: var(--gold); color: var(--gold); }

.svc__head {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 11px;
  color: var(--text);
}
.svc__tag {
  margin-left: auto;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.14em;
  color: var(--text-3);
}
.svc__hint { margin: 4px 0 0; font-size: 10px; color: var(--text-2); }

.lock__swipe {
  margin-top: auto;
  text-align: center;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.18em;
  color: var(--text-3);
  opacity: 0.5;
}
</style>
