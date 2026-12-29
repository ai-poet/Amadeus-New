<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { agentApi } from '@/app/api';
import { AmEmpty, AmFooterNote, AmPageHeader, AmSkeleton, AmStatusBar } from '@/app/components/am';
import faceImg from '@/app/assets/ui/avatar-kurisu.webp';
import ImageLightbox from '@/app/components/chat/ImageLightbox.vue';
import RineBubble from '@/app/components/chat/RineBubble.vue';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { parseServerTime, timeOf } from '@/app/platform/format';
import { toHistoryMessages, type HistoryMessage } from '@/app/services/chat/historyMapping';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';
import type { ChatHistoryItem } from '@/app/types/domain';

/**
 * 单次会话详情。
 *
 * 服务端返回的是数组不是分页对象，chatType 1=用户 2=助手 —— 这两点
 * 文档里都没写，是实测出来的。
 */
const route = useRoute();
const router = useRouter();
const auth = useAmAuthStore();
const device = useAmDeviceStore();

const items = ref<ChatHistoryItem[]>([]);
const previewSrc = ref('');
const scroller = ref<HTMLElement | null>(null);

const sessionId = String(route.params.sessionId ?? '');

const { loading, error, load } = useAsyncResource(async () => {
  if (!sessionId) return '缺少会话标识';
  const agentId = await device.ensureAgent();
  items.value = await agentApi.history(agentId, sessionId);
});

// 最新消息在底部才符合聊天直觉：加载完成后直接落到底，
// 而不是让用户从几十条前的开头往下翻
watch(loading, async (v) => {
  if (v || error.value) return;
  await nextTick();
  scroller.value?.scrollTo({ top: scroller.value.scrollHeight });
});

/**
 * 消息的「天」（本地时区，DEF-06）。云端 createdAt 是 UTC，跨零点时必须先换算再分组，
 * 否则分隔行与气泡上的本地钟点对不上。防御坏数据：抽不出日期就归入前一段，不插分隔行。
 */
function localDayKey(d: string | null | undefined): string {
  const parsed = parseServerTime(d);
  if (parsed) {
    return `${parsed.getFullYear()}-${String(parsed.getMonth() + 1).padStart(2, '0')}-${String(parsed.getDate()).padStart(2, '0')}`;
  }
  return d?.match(/^\d{4}-\d{2}-\d{2}/)?.[0] ?? '';
}

function fmtDay(day: string): string {
  const [, m, dd] = day.split('-');
  return `${Number(m)}月${Number(dd)}日`;
}

type Row = { type: 'sep'; key: string; label: string } | { type: 'msg'; key: string; item: HistoryMessage; time: string };

/** 消息流 + 跨天分隔行：一次会话可能跨零点，没有日期标记会误读时间线 */
const rows = computed<Row[]>(() => {
  const out: Row[] = [];
  let prevDay = '';
  toHistoryMessages(items.value).forEach((item, i) => {
    // 日期分隔与钟点统一按本地时区换算（云端 UTC → 本地），与 /history 一致。
    const createdAt = items.value[i].createdAt;
    const day = localDayKey(createdAt);
    if (day && day !== prevDay) {
      out.push({ type: 'sep', key: `sep-${day}`, label: fmtDay(day) });
      prevDay = day;
    }
    out.push({ type: 'msg', key: item.id, item, time: timeOf(createdAt) });
  });
  return out;
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div ref="scroller" class="page__body">
      <AmPageHeader title="会话" :eyebrow="`Session · ${sessionId.slice(0, 8)}`">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>

      <AmSkeleton v-if="loading" :rows="5" :height="40" />
      <AmEmpty
        v-else-if="error"
        variant="error"
        :title="error"
        @retry="load"
      />
      <AmEmpty v-else-if="!items.length" title="这次会话没有留下内容" />

      <!-- 气泡与 RINE 聊天页共用同一套（方角+三角尾），两屏观感一致 -->
      <div class="thread">
        <template v-for="r in rows" :key="r.key">
          <div v-if="r.type === 'sep'" class="sep num">◆ {{ r.label }}</div>
          <RineBubble
            v-else
            :role="r.item.role"
            :text="r.item.text"
            :markdown="r.item.role === 'assistant'"
            :image="r.item.image"
            :time="r.time"
            @preview="previewSrc = $event"
            :user-avatar="auth.user?.avatar"
            :user-name="auth.displayName"
            :agent-avatar="faceImg"
            :agent-name="device.agentName"
          />
        </template>
      </div>
    </div>
    <AmFooterNote>已是全部内容</AmFooterNote>
    <ImageLightbox :open="!!previewSrc" :src="previewSrc" @close="previewSrc = ''" />
  </div>
</template>

<style scoped>
.thread { display: flex; flex-direction: column; gap: 10px; }

/* 跨天分隔行：居中 mono 小字，只标日期不抢戏 */
.sep {
  align-self: center;
  margin: 6px 0 2px;
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.24em;
  color: var(--gold-dim);
}
</style>
