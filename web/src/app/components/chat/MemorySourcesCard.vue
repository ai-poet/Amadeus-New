<script setup lang="ts">
import { computed, ref } from 'vue';
import { toast } from '@/app/platform/feedback';
import { setPrefs } from '@/app/platform/prefs';
import {
  correctRecallSource,
  forgetRecallSource,
  formatRecallTime,
  latestAttachedRecall,
  type RecallSource,
} from '@/app/services/memory/recallSources';

/**
 * 「她想起了…」记忆来源小卡（A4）：
 * - 默认折叠，只显示条数、人类可读来源类型与真实时间；
 * - 展开后正文已脱敏，绝不暴露系统提示词或 `memories/...` 原始路径；
 * - 「记错了」行内编辑校验后保存，「忘掉这条」必须二次确认；
 * - 提供「关闭来源提示」开关入口，关闭后完全不渲染。
 */
const props = withDefaults(
  defineProps<{
    sources: RecallSource[];
    enabled?: boolean;
  }>(),
  { enabled: true },
);

const emit = defineEmits<{
  'open-memory': [];
  disable: [];
}>();

const expanded = ref(false);
const editingId = ref<string | null>(null);
const editDraft = ref('');
const confirmingDeleteId = ref<string | null>(null);
const busyId = ref<string | null>(null);
const redirectSourceId = ref<string | null>(null);

const summaryMeta = computed(() => {
  const labels = [...new Set(props.sources.map((s) => s.label))];
  const firstTime = props.sources
    .map((s) => formatRecallTime(s.recordedAt))
    .find((t) => Boolean(t));
  return [labels.join(' / '), firstTime].filter(Boolean).join(' · ');
});

function toggleExpand() {
  expanded.value = !expanded.value;
  if (!expanded.value) {
    editingId.value = null;
    confirmingDeleteId.value = null;
  }
}

function startEdit(source: RecallSource) {
  confirmingDeleteId.value = null;
  redirectSourceId.value = null;
  editingId.value = source.id;
  // 敏感行不把原始敏感文本预填回输入框，防止用户无意再保存或屏幕暴露
  editDraft.value = source.sensitive ? '' : source.displaySnippet.replace(/^- /, '');
}

function cancelEdit() {
  editingId.value = null;
  editDraft.value = '';
}

function freshestSource(source: RecallSource): RecallSource {
  return latestAttachedRecall.value?.sources.find((s) => s.id === source.id) ?? source;
}

async function submitEdit(source: RecallSource) {
  if (busyId.value) return;
  busyId.value = source.id;
  try {
    const res = await correctRecallSource(freshestSource(source), editDraft.value);
    toast(res.message, res.ok ? 'success' : 'error');
    if (res.ok) {
      editingId.value = null;
      editDraft.value = '';
      redirectSourceId.value = null;
    } else if (res.redirectToMemory) {
      cancelEdit();
      redirectSourceId.value = source.id;
    }
  } finally {
    busyId.value = null;
  }
}

function askForget(source: RecallSource) {
  editingId.value = null;
  redirectSourceId.value = null;
  confirmingDeleteId.value = source.id;
}

async function confirmForget(source: RecallSource) {
  if (busyId.value) return;
  busyId.value = source.id;
  try {
    const res = await forgetRecallSource(freshestSource(source));
    toast(res.message, res.ok ? 'success' : 'error');
    confirmingDeleteId.value = null;
    if (!res.ok && res.redirectToMemory) {
      redirectSourceId.value = source.id;
    }
  } finally {
    busyId.value = null;
  }
}

function disableHints() {
  setPrefs({ memorySources: false });
  toast('已关闭记忆来源提示，可在设置中重新开启');
  emit('disable');
}
</script>

<template>
  <section
    v-if="enabled && sources.length > 0"
    class="recall-card"
    aria-label="记忆来源提示"
    data-testid="memory-sources-card"
  >
    <button
      type="button"
      class="recall-card__toggle"
      :aria-expanded="expanded"
      data-testid="memory-sources-toggle"
      @click="toggleExpand"
    >
      <span class="recall-card__title">她想起了 {{ sources.length }} 条记忆</span>
      <span v-if="summaryMeta" class="recall-card__meta">{{ summaryMeta }}</span>
      <span class="recall-card__chevron">{{ expanded ? '收起' : '查看' }}</span>
    </button>

    <div v-if="expanded" class="recall-card__body" data-testid="memory-sources-list">
      <div
        v-for="item in sources"
        :key="item.id"
        class="recall-card__item"
        data-testid="memory-source-item"
      >
        <div class="recall-card__item-head">
          <span class="recall-card__label">{{ item.label }}</span>
          <span v-if="formatRecallTime(item.recordedAt)" class="recall-card__time">
            {{ formatRecallTime(item.recordedAt) }}
          </span>
        </div>

        <p
          class="recall-card__snippet"
          :class="{ 'recall-card__snippet--sensitive': item.sensitive }"
          data-testid="memory-source-snippet"
        >
          {{ item.displaySnippet }}
        </p>

        <div v-if="editingId === item.id" class="recall-card__edit">
          <input
            v-model="editDraft"
            type="text"
            class="recall-card__input"
            aria-label="更正记忆内容"
            placeholder="输入更正后的内容（不含隐私凭证）"
            data-testid="memory-source-edit-input"
            @keydown.enter.prevent="!$event.isComposing && submitEdit(item)"
          />
          <div class="recall-card__acts">
            <button
              type="button"
              class="recall-card__btn recall-card__btn--primary"
              :disabled="busyId === item.id"
              data-testid="memory-source-edit-save"
              @click="submitEdit(item)"
            >保存更正</button>
            <button
              type="button"
              class="recall-card__btn"
              :disabled="busyId === item.id"
              @click="cancelEdit"
            >取消</button>
          </div>
        </div>

        <div v-else-if="confirmingDeleteId === item.id" class="recall-card__confirm">
          <span class="recall-card__confirm-text">确认忘掉这条记忆？操作会修改本机档案。</span>
          <div class="recall-card__acts">
            <button
              type="button"
              class="recall-card__btn recall-card__btn--danger"
              :disabled="busyId === item.id"
              data-testid="memory-source-forget-confirm"
              @click="confirmForget(item)"
            >确认忘掉</button>
            <button
              type="button"
              class="recall-card__btn"
              :disabled="busyId === item.id"
              @click="confirmingDeleteId = null"
            >取消</button>
          </div>
        </div>

        <div v-else class="recall-card__acts">
          <button
            type="button"
            class="recall-card__btn"
            data-testid="memory-source-edit-btn"
            @click="startEdit(item)"
          >记错了</button>
          <button
            type="button"
            class="recall-card__btn recall-card__btn--danger"
            data-testid="memory-source-forget-btn"
            @click="askForget(item)"
          >忘掉这条</button>
          <button
            v-if="redirectSourceId === item.id"
            type="button"
            class="recall-card__btn recall-card__btn--primary"
            data-testid="memory-source-open-page"
            @click="emit('open-memory')"
          >去记忆页维护</button>
        </div>
      </div>

      <div class="recall-card__footer">
        <button
          type="button"
          class="recall-card__close-pref"
          data-testid="memory-sources-disable"
          @click="disableHints"
        >关闭来源提示</button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.recall-card {
  align-self: flex-start;
  margin-left: 36px;
  max-width: min(84%, 420px);
  border: 1px solid rgba(255, 215, 0, 0.24);
  border-radius: 6px;
  background: rgba(20, 18, 26, 0.88);
  font-size: 11.5px;
  color: var(--text-2);
}

.recall-card__toggle {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  text-align: left;
  cursor: pointer;
  color: var(--gold-dim);
}
.recall-card__toggle:hover {
  color: var(--gold);
}
.recall-card__title {
  font-weight: 500;
  color: var(--gold);
}
.recall-card__meta {
  font-family: var(--font-mono);
  font-size: 10px;
  color: var(--text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.recall-card__chevron {
  margin-left: auto;
  flex: none;
  font-family: var(--font-mono);
  font-size: 10px;
}

.recall-card__body {
  padding: 6px 10px 8px;
  border-top: 1px solid rgba(255, 215, 0, 0.14);
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.recall-card__item {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-bottom: 6px;
  border-bottom: 1px dashed rgba(255, 255, 255, 0.08);
}
.recall-card__item:last-of-type {
  padding-bottom: 0;
  border-bottom: 0;
}

.recall-card__item-head {
  display: flex;
  align-items: center;
  gap: 8px;
  font-family: var(--font-mono);
  font-size: 10px;
}
.recall-card__label {
  color: var(--amber);
}
.recall-card__time {
  color: var(--text-3);
}

.recall-card__snippet {
  margin: 0;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text);
  word-break: break-word;
}
.recall-card__snippet--sensitive {
  color: var(--text-3);
  font-style: italic;
}

.recall-card__edit {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 2px;
}
.recall-card__input {
  width: 100%;
  min-width: 0;
  box-sizing: border-box;
  height: 30px;
  padding: 0 8px;
  border: 1px solid var(--line);
  border-radius: 4px;
  background: var(--surface);
  color: var(--text);
  font-size: 12px;
}
.recall-card__input:focus {
  outline: none;
  border-color: var(--gold-dim);
}

.recall-card__confirm {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.recall-card__confirm-text {
  font-size: 11px;
  color: var(--crimson);
}

.recall-card__acts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 2px;
}
.recall-card__btn {
  padding: 2px 8px;
  border: 1px solid var(--line);
  border-radius: 4px;
  font-size: 10.5px;
  color: var(--text-2);
  cursor: pointer;
}
.recall-card__btn:hover {
  border-color: var(--gold-dim);
  color: var(--gold);
}
.recall-card__btn--primary {
  border-color: var(--gold-dim);
  color: var(--gold);
}
.recall-card__btn--danger {
  border-color: rgba(220, 20, 60, 0.4);
  color: var(--crimson);
}
.recall-card__btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.recall-card__footer {
  display: flex;
  justify-content: flex-end;
  padding-top: 2px;
}
.recall-card__close-pref {
  font-size: 10px;
  color: var(--text-3);
  cursor: pointer;
}
.recall-card__close-pref:hover {
  color: var(--text-2);
}
</style>
