<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard, AmDialog } from '@/app/components/am';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { timelineRevision } from '@/app/services/diary/timelineVisibility';
import { useLocalClock } from '@/app/services/diary/useLocalClock';
import { toast } from '@/app/platform/feedback';
import { contactProfile, subjectGeneration } from '@/app/platform/quoteProjection';
import { localDay, useCompanionStore } from '@/app/stores/companion';
import {
  DIARY_MOOD_LABEL,
  DIARY_TAG_TYPE_LABEL,
  diaryRevision,
  deleteDiary,
  editDiary,
  ensureRecentDiary,
  excludeDiaryDay,
  isDiaryDayExcluded,
  listDiaries,
  resolveDiaryRememberedItems,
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
const clock = useLocalClock(() => companion.state);
const enabled = ref(getPrefs().diary);
const diaries = ref<DailyDiaryEntry[]>([]);
const editing = ref(false);
const draftLines = ref('');
const confirmDeleteOpen = ref(false);

const latest = computed<DailyDiaryEntry | null>(() => diaries.value[0] ?? null);
const todayKey = computed(() => localDay(props.now ?? clock.value));
const todayExcluded = computed(() => {
  void subjectGeneration.value;
  void diaryRevision.value;
  void timelineRevision.value;
  return isDiaryDayExcluded(todayKey.value, { profile: props.profile });
});
const rememberedItems = computed(() => {
  if (!latest.value) return [];
  return resolveDiaryRememberedItems(latest.value, companion.state.activities ?? [], +(props.now ?? clock.value));
});
const extraThought = computed(() => {
  const list = latest.value?.innerThoughts ?? [];
  const lineSet = new Set(latest.value?.lines ?? []);
  return list.find((t) => !lineSet.has(t)) ?? '';
});

function refresh() {
  enabled.value = getPrefs().diary;
  if (!enabled.value || companion.state.closed || (props.profile && contactProfile() && props.profile !== contactProfile())) {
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
  const now = props.now ?? clock.value;
  diaries.value = listDiaries({ profile: props.profile }).filter(d => d.day <= localDay(now) && d.generatedAt <= +now);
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
  [() => companion.state, subjectGeneration, () => props.profile, () => props.now, clock, diaryRevision, timelineRevision],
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

function excludeToday() {
  const targetDay = localDay(props.now ?? new Date());
  // 已有的正文可能经过手动编辑，按与删除单篇相同的流程确认。
  if (latest.value?.day === targetDay) {
    confirmDeleteOpen.value = true;
    return;
  }
  if (!excludeDiaryDay(targetDay, { profile: props.profile })) {
    toast('未能保存「今日不记」，请检查本机存储。', 'error');
    return;
  }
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
      <p v-if="todayExcluded">今天已设为「不记入日记」，不会自动生成或恢复今天的记录。</p>
      <p v-else>今天还静悄悄的。一起专注、听首歌或聊完一通电话后，我再把这一天记下来。</p>
      <div class="diary__acts">
        <AmButton
          v-if="!todayExcluded"
          size="sm"
          variant="ghost"
          data-testid="diary-exclude-day-btn"
          @click="excludeToday"
        >
          今日不记
        </AmButton>
      </div>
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
        <p v-if="extraThought" class="diary__thought" data-testid="diary-inner-thought">
          “{{ extraThought }}”
        </p>
        <div v-if="latest.tags?.length" class="diary__tags" data-testid="diary-tags">
          <span
            v-for="tag in latest.tags"
            :key="`${tag.type}:${tag.label}`"
            class="diary__tag"
            :title="DIARY_TAG_TYPE_LABEL[tag.type]"
          >
            #{{ tag.label }}
          </span>
        </div>
        <div v-if="rememberedItems.length" class="diary__remembered" data-testid="diary-remembered">
          <span class="diary__remembered-title">{{ latest.day === todayKey ? '她今天记住了什么' : '她那天记住了什么' }}</span>
          <ul class="diary__remembered-list">
            <li v-for="item in rememberedItems" :key="item.activityId">{{ item.label }}</li>
          </ul>
        </div>
        <p v-if="todayExcluded" class="diary__note">今天已设为不记入日记，仍可翻阅以前的记录。</p>
        <p class="diary__note">{{ latest.editedAt ? '这篇日记已在本机编辑。' : '根据本机陪伴档案整理。' }}</p>
        <div class="diary__acts">
          <AmButton size="sm" variant="ghost" data-testid="diary-edit-btn" @click="startEdit">改一下</AmButton>
          <AmButton
            v-if="!todayExcluded"
            size="sm"
            variant="ghost"
            data-testid="diary-exclude-day-btn"
            @click="excludeToday"
          >
            今日不记
          </AmButton>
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
  flex-wrap: wrap;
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
  overflow-wrap: anywhere;
  line-height: 1.68;
  color: var(--text);
}
.diary__thought {
  margin: 2px 0 0;
  padding: 6px 10px;
  border-left: 2px solid var(--gold-dim);
  background: rgba(255, 215, 0, 0.05);
  border-radius: 6px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--text-2);
}
.diary__tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
}
.diary__tag {
  padding: 2px 8px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  font-size: 11px;
  color: var(--gold-dim);
}
.diary__remembered {
  margin-top: 4px;
  padding: 8px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.diary__remembered-title {
  display: block;
  margin-bottom: 4px;
  font-size: 11.5px;
  font-weight: 600;
  color: var(--gold);
}
.diary__remembered-list {
  margin: 0;
  padding-left: 16px;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text-2);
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
