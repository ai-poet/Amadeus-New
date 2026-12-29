<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { agentApi } from '@/app/api';
import {
  AmEmpty,
  AmFooterNote,
  AmNavDrawer,
  AmPageHeader,
  AmPullRefresh,
  AmSectionTitle,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { parseServerTime, timeOf } from '@/app/platform/format';
import { unwrapPaged } from '@/app/platform/http';
import { listLocalSessions, type LocalSessionSummary } from '@/app/services/memory/sessionLog';
import { useAmDeviceStore } from '@/app/stores/device';
import type { ChatSession } from '@/app/types/domain';

/**
 * 会话档案 —— 服务端会话的分组列表（原「对话记录」页的列表形态整体迁来）。
 * 日常续聊走 RINE 聊天页的当前会话；这里是按会话切片的档案视角，
 * 点进去看服务端留存的完整 transcript。
 *
 * 行标题优先用本机 sessionLog 的首句用户消息当摘要 —— 用户没法从
 * 「会话 3f2a91b0」认出哪次对话是他要找的，但能认出「明天七点叫我」。
 * 本机没有记录（桌面端会话/清过数据）时回落显示 id 前 8 位。
 * ChatSession 没有来源字段，不放来源徽章 —— 不撒「手机」的谎。
 */
const router = useRouter();
const device = useAmDeviceStore();

const PAGE_SIZE = 50;

const sessions = ref<ChatSession[]>([]);
const summaries = ref(new Map<string, LocalSessionSummary>());
const pageNum = ref(1);
/** 服务端可能回数组（无 total），此时用「本页满 PAGE_SIZE 条」启发式判还有没有 */
const total = ref<number | null>(null);
const lastBatch = ref(0);

const { loading, error, load, refresh } = useAsyncResource(async () => {
  const agentId = await device.ensureAgent();
  const page = await agentApi.sessions(agentId, 1, PAGE_SIZE);
  const list = unwrapPaged(page);
  sessions.value = list;
  pageNum.value = 1;
  lastBatch.value = list.length;
  total.value = !page || Array.isArray(page) ? null : (page.total ?? null);
  // 日志按月全量扫描一次即可，后续翻页也能命中较早的会话。
  const local = await listLocalSessions(Infinity);
  summaries.value = new Map(local.map((s) => [s.sessionId, s]));
});

const hasMore = computed(() =>
  total.value != null ? sessions.value.length < total.value : lastBatch.value === PAGE_SIZE,
);

const loadingMore = ref(false);

async function loadMore() {
  if (loadingMore.value) return;
  loadingMore.value = true;
  try {
    const agentId = await device.ensureAgent();
    const page = await agentApi.sessions(agentId, pageNum.value + 1, PAGE_SIZE);
    const list = unwrapPaged(page);
    sessions.value = [...sessions.value, ...list];
    pageNum.value += 1;
    lastBatch.value = list.length;
    if (page && !Array.isArray(page)) total.value = page.total ?? total.value;
  } catch {
    // 追加失败不打断已有列表，按钮还在，用户可以重试
  } finally {
    loadingMore.value = false;
  }
}

function titleOf(s: ChatSession): string {
  return summaries.value.get(s.sessionId)?.title || `会话 ${s.sessionId.slice(0, 8)}`;
}

function dayLabel(d: string | null | undefined): string {
  // 服务端可能给 null：一条脏数据不能让整个 grouped computed 抛错白屏
  if (!d) return '未知时间';
  // 云端 createdAt 是 UTC 无时区串，按本地时区换算后再算「今天/昨天」（DEF-06）
  const t = parseServerTime(d);
  if (!t || Number.isNaN(t.getTime())) return '未知时间';
  const today = new Date();
  const diff = Math.floor((today.setHours(0, 0, 0, 0) - new Date(t).setHours(0, 0, 0, 0)) / 86_400_000);
  if (diff <= 0) return '今天';
  if (diff === 1) return '昨天';
  if (diff < 7) return `${diff} 天前`;
  return `${t.getMonth() + 1}月${t.getDate()}日`;
}

/** 按天分组，保持服务端的倒序 */
const grouped = computed(() => {
  const map = new Map<string, ChatSession[]>();
  for (const s of sessions.value) {
    const k = dayLabel(s.createdAt);
    if (!map.has(k)) map.set(k, []);
    map.get(k)!.push(s);
  }
  return [...map.entries()];
});

function open(s: ChatSession) {
  void router.push({ name: 'transcript', params: { sessionId: s.sessionId } });
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPullRefresh :on-refresh="refresh">
        <AmPageHeader title="会话档案" eyebrow="Dialogue · Archive">
          <template #action><button class="page__back" @click="router.back()">返回</button></template>
        </AmPageHeader>

        <AmSkeleton v-if="loading" :rows="4" :height="48" />
        <AmEmpty v-else-if="error" variant="error" :title="error" @retry="load" />
        <AmEmpty
          v-else-if="!sessions.length"
          title="还没有会话档案"
          hint="和她说上几句，这里就会有内容了。"
        />

        <template v-for="[day, list] in grouped" :key="day">
          <AmSectionTitle>{{ day }}</AmSectionTitle>
          <div class="list">
            <button
              v-for="(s, i) in list"
              :key="s.sessionId"
              class="row stagger"
              :style="{ '--i': Math.min(i, 8) }"
              @click="open(s)"
            >
              <span class="row__main">
                <span class="row__title">{{ titleOf(s) }}</span>
                <span class="row__meta num">{{ timeOf(s.createdAt) }} · {{ s.chatCount ?? summaries.get(s.sessionId)?.count ?? 0 }} 条</span>
                <span class="row__preview">{{ summaries.get(s.sessionId)?.preview || '本机无记录' }}</span>
              </span>
            </button>
          </div>
        </template>

        <button v-if="!loading && !error && hasMore" class="more" :disabled="loadingMore" @click="loadMore">
          {{ loadingMore ? '加载中…' : '加载更多' }}
        </button>
      </AmPullRefresh>
    </div>
    <AmFooterNote>两端共享同一份记忆</AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.list { display: flex; flex-direction: column; margin-bottom: 16px; }
.row {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 0;
  text-align: left;
  border-bottom: 1px solid var(--line);
}
.row:last-child { border-bottom: none; }
.row:active { opacity: 0.72; }
.row__main { display: flex; flex-direction: column; gap: 4px; min-width: 0; }
.row__title, .row__preview {
  font-size: 12px;
  color: var(--text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.row__meta, .row__preview { font-size: 11px; color: var(--text-2); }

.more {
  width: 100%;
  padding: 11px 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: var(--ls-hud);
  color: var(--gold-dim);
}
.more:disabled { opacity: 0.5; }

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
