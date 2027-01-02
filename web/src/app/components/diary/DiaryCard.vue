<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard, AmDialog } from '@/app/components/am';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import { toast } from '@/app/platform/feedback';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { useCompanionStore } from '@/app/stores/companion';
import {
  DIARY_MOOD_LABEL, diaryRevision,
  deleteDiary,
  editDiary,
  ensureRecentDiary,
  listDiaries,
  type DailyDiaryEntry,
} from '@/app/services/diary/dailyDiary';

/**
 * A3「她的今天」轻日记卡片：
 * - 展示最近一天轻日记（3–4 句 + 心情）；
 * - 支持「改一下」编辑保存、「删掉」二次确认、以及「今天先不写 / 关闭日记」开关；
 * - 开关关闭后隐藏自身并不再生成新日记；无日记时展示安静空态。
 */
const props = withDefaults(
  defineProps<{
    now?: Date;
    profile?: string;
    compact?: boolean;
  }>(),
  { now: undefined, profile: undefined, compact: false },
);

const emit = defineEmits<{
  changed: [];
  closed: [];
  'open-book': [];
}>();

const companion = useCompanionStore();
const clock = useLocalClock();
const enabled = ref(getPrefs().diary);
const diaries = ref<DailyDiaryEntry[]>([]);
const editing = ref(false);
const draftLines = ref('');
const confirmDeleteOpen = ref(false);

const latest = computed<DailyDiaryEntry | null>(() => diaries.value[0] ?? null);

function refresh() {
  enabled.value = getPrefs().diary;
  if (!enabled.value || companion.state.closed) {
    diaries.value = [];
    return;
  }
  const activities = companion.state.activities ?? [];
  if (!companion.state.paused && !companion.error && companion.state.revision) ensureRecentDiary({
    activities,
    now: props.now ?? clock.value,
    profile: props.profile,
    enabled: enabled.value,
  });
  diaries.value = listDiaries({ profile: props.profile });
}

let offPrefs: (() => void) | null = null;
onMounted(() => {
  refresh();
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.diary;
    refresh();
  });
});

onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

function cancelDraft() {
  editing.value = false;
  draftLines.value = '';
  confirmDeleteOpen.value = false;
}
watch([subjectGeneration, () => props.profile, () => latest.value?.day, enabled], cancelDraft, { flush: 'sync' });
watch(
  [() => companion.state, subjectGeneration, () => props.profile, () => props.now, clock, diaryRevision],
  () => {
    refresh();
  },
);

function startEdit() {
  if (!latest.value) return;
  draftLines.value = latest.value.lines.join('\n');
  editing.value = true;
}

function saveEdit() {
  if (!latest.value) return;
  const lines = draftLines.value
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean);
  if (!editDiary(latest.value.day, lines, { profile: props.profile })) {
    toast('日记未保存，请输入 1 到 4 行文字，并检查存储空间。', 'error');
    return;
  }
  editing.value = false;
  refresh();
  emit('changed');
}

function confirmDelete() {
  if (!latest.value) return;
  if (!deleteDiary(latest.value.day, { profile: props.profile })) toast('日记未能完整删除，请检查本机存储。', 'error');
  confirmDeleteOpen.value = false;
  editing.value = false;
  refresh();
  emit('changed');
}

function disableDiary() {
  setPrefs({ diary: false });
  enabled.value = false;
  editing.value = false;
  emit('closed');
}
</script>

<template>
  <AmCard v-if="enabled && !companion.state.closed" class="diary" :class="{ 'diary--compact': compact }" data-testid="diary-card">
    <div class="diary__head">
      <div>
        <h2 class="diary__title">她的今天</h2>
        <span v-if="latest" class="diary__day num">{{ latest.day }}</span>
      </div>
      <div class="diary__head-right">
        <AmBadge v-if="latest" tone="gold" data-testid="diary-mood">
          {{ DIARY_MOOD_LABEL[latest.mood] }}
        </AmBadge>
        <AmButton size="sm" variant="text" data-testid="diary-disable-btn" @click="disableDiary">
          关闭日记
        </AmButton>
      </div>
    </div>

    <div v-if="!latest" class="diary__empty" data-testid="diary-empty">
      <p>今天还静悄悄的。一起专注、听首歌或聊完一通电话后，我再把这一天记下来。</p>
      <AmButton size="sm" variant="ghost" @click="disableDiary">关闭日记</AmButton>
    </div>

    <template v-else>
      <div v-if="editing" class="diary__editor">
        <textarea
          v-model="draftLines"
          class="diary__textarea"
          rows="4" maxlength="1200" @keydown.esc.stop="cancelDraft"
          aria-label="编辑日记内容"
          data-testid="diary-edit-textarea"
        />
        <div class="diary__acts">
          <AmButton size="sm" variant="primary" data-testid="diary-edit-save" @click="saveEdit">保存</AmButton>
          <AmButton size="sm" variant="ghost" @click="editing = false">取消</AmButton>
        </div>
      </div>

      <div v-else class="diary__body" data-testid="diary-lines">
        <p v-for="(line, idx) in latest.lines" :key="idx" class="diary__line">{{ line }}</p>
        <p class="diary__note">仅根据本机陪伴档案整理，不会引用聊天原文，也绝不外发。</p>
        <div class="diary__acts">
          <AmButton size="sm" variant="ghost" data-testid="diary-edit-btn" @click="startEdit">改一下</AmButton>
          <AmButton
            size="sm"
            variant="danger"
            data-testid="diary-delete-btn"
            @click="confirmDeleteOpen = true"
          >
            删掉
          </AmButton>
          <AmButton
            v-if="compact"
            size="sm"
            variant="outline"
            data-testid="diary-open-book-btn"
            @click="emit('open-book')"
          >
            翻看回忆册
          </AmButton>
        </div>
      </div>
    </template>

    <AmDialog
      :open="confirmDeleteOpen"
      title="删掉这篇日记"
      :message="latest ? `确定删掉 ${latest.day} 的日记吗？删除后也会从回忆册消失，不会重新生成。` : ''"
      confirm-text="删掉"
      danger
      @confirm="confirmDelete"
      @cancel="confirmDeleteOpen = false"
    />
  </AmCard>
</template>

<style scoped>
.diary__head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 10px;
}
.diary__title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--text-hi);
}
.diary__day {
  display: inline-block;
  margin-top: 2px;
  font-size: 11px;
  color: var(--text-3);
}
.diary__head-right {
  display: flex;
  align-items: center;
  gap: 6px;
}
.diary__empty {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text-2);
}
.diary__empty p {
  margin: 0;
}
.diary__body {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.diary__line {
  margin: 0;
  font-size: 13px;
  line-height: 1.68;
  color: var(--text);
}
.diary__note {
  margin: 4px 0 2px;
  font-size: 11px;
  color: var(--text-3);
}
.diary__acts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 6px;
}
.diary__editor {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.diary__textarea {
  width: 100%;
  box-sizing: border-box;
  padding: 10px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-family: inherit;
  font-size: 13px;
  line-height: 1.6;
  resize: vertical;
}
</style>
