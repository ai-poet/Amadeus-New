<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { AmBadge, AmButton, AmCard, AmDialog, AmEmpty } from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import { getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { addEntry } from '@/app/services/memory/localMemory';
import {
  archiveLetterToMemoryAsync,
  clearAllLetters,
  deleteLetter,
  leaveLetter,
  letterBoxRevision,
  revealDueLetters,
  type LetterEntry,
  type LetterKind,
} from '@/app/services/letters/letterBox';
import { useCompanionStore } from '@/app/stores/companion';

/**
 * B3「她的信 / 留言条」本机组件：
 * - 默认手动，无后台定时器与轮询；
 * - 支持「先记下，我晚点看」与「给她留一段话」；
 * - 回来查看时按本机时间自然展露已到时间的 2–3 句小纸条；
 * - 纳入长期记忆与一键清空均需二次确认；开关关闭不生成。
 */
const props = withDefaults(
  defineProps<{
    profile?: string;
    compact?: boolean;
  }>(),
  { profile: undefined, compact: false },
);

const companion = useCompanionStore();
const enabled = ref(getPrefs().letters);
const draft = ref('');
const kind = ref<LetterKind>('user-letter');
const entries = ref<LetterEntry[]>([]);
const confirmClearOpen = ref(false);
const pendingArchive = ref<LetterEntry | null>(null);

function refresh() {
  enabled.value = getPrefs().letters;
  const res = revealDueLetters(
    { activities: companion.state.activities ?? [] },
    { profile: props.profile, enabled: enabled.value },
  );
  entries.value = res.letters;
}

let offPrefs: (() => void) | null = null;
onMounted(() => {
  refresh();
  offPrefs = onPrefsChange((p) => {
    enabled.value = p.letters;
    refresh();
  });
});

onBeforeUnmount(() => {
  offPrefs?.();
  offPrefs = null;
});

watch([subjectGeneration, () => props.profile, letterBoxRevision], () => {
  pendingArchive.value = null;
  confirmClearOpen.value = false;
  refresh();
});

const revealedCount = computed(() => entries.value.filter((e) => Boolean(e.reply)).length);

function submitLetter(overrideKind?: LetterKind) {
  if (!enabled.value) return;
  const text = draft.value.trim();
  if (!text) return;
  const created = leaveLetter(
    { content: text, kind: overrideKind ?? kind.value },
    { profile: props.profile, enabled: enabled.value },
  );
  if (!created) {
    toast('留言未能保存，请检查本机存储空间。', 'error');
    return;
  }
  draft.value = '';
  refresh();
  toast(
    (overrideKind ?? kind.value) === 'save-for-later'
      ? '已经帮你收好了，晚点有空再翻看。'
      : '留言已经放进本机信盒，她会挑合适的时候留下小纸条。',
    'success',
  );
}

function removeOne(id: string) {
  deleteLetter(id, { profile: props.profile });
  refresh();
}

function confirmClearAll() {
  confirmClearOpen.value = false;
  clearAllLetters({ profile: props.profile });
  refresh();
}

async function confirmArchiveToMemory() {
  const item = pendingArchive.value;
  pendingArchive.value = null;
  if (!item) return;
  const res = await archiveLetterToMemoryAsync(
    item.id,
    {
      confirmed: true,
      writeMemory: (content) => addEntry('notes', content),
    },
    { profile: props.profile },
  );
  if (res.ok) {
    toast('已把这条留言收进本机长期记忆笔记。', 'success');
    refresh();
  } else {
    toast('暂时无法写入长期记忆，原留言仍保留在留言盒里。', 'error');
  }
}

function toggleEnabled(next: boolean) {
  setPrefs({ letters: next });
  enabled.value = next;
  refresh();
}
</script>

<template>
  <AmCard class="lbox" :class="{ 'lbox--compact': compact }" data-testid="letter-box">
    <div class="lbox__head">
      <div>
        <h2 class="lbox__title">她的信 / 留言条</h2>
        <p class="lbox__sub">
          忙时先记下，或给她留一句话；不秒回催促，仅存本机。
          <span v-if="revealedCount" class="num">（已展露 {{ revealedCount }} 张小纸条）</span>
        </p>
      </div>
      <div class="lbox__head-acts">
        <AmBadge tone="neutral">仅存本机</AmBadge>
        <AmButton
          v-if="enabled"
          size="sm"
          variant="text"
          data-testid="letter-disable-btn"
          @click="toggleEnabled(false)"
        >
          停用
        </AmButton>
        <AmButton
          v-else
          size="sm"
          variant="outline"
          data-testid="letter-enable-btn"
          @click="toggleEnabled(true)"
        >
          重新开启
        </AmButton>
      </div>
    </div>

    <p v-if="!enabled" class="lbox__off" data-testid="letter-disabled-hint">
      留言条功能已关闭，不会生成新的小纸条。已有本机留言仍可随时删除或清空。
    </p>

    <div v-else class="lbox__composer">
      <textarea
        v-model="draft"
        class="lbox__input"
        rows="2"
        maxlength="240"
        placeholder="写一段想留下的话，或记一件晚点再看的小事…"
        aria-label="留言条内容"
        data-testid="letter-draft-input"
      />
      <div class="lbox__actions">
        <AmButton
          size="sm"
          variant="primary"
          :disabled="!draft.trim()"
          data-testid="letter-submit-btn"
          @click="submitLetter('user-letter')"
        >
          留给她，合适时再回
        </AmButton>
        <AmButton
          size="sm"
          variant="outline"
          :disabled="!draft.trim()"
          data-testid="letter-save-later-btn"
          @click="submitLetter('save-for-later')"
        >
          先记下，我晚点看
        </AmButton>
        <AmButton
          v-if="entries.length"
          size="sm"
          variant="danger"
          data-testid="letter-clear-btn"
          @click="confirmClearOpen = true"
        >
          一键清空
        </AmButton>
      </div>
    </div>

    <AmEmpty
      v-if="!entries.length"
      title="留言盒还空着"
      hint="不想立刻聊天时，可以把想法或想记住的小事随手放在这里。"
    />

    <ul v-else class="lbox__list" data-testid="letter-list">
      <li v-for="item in entries" :key="item.id" class="lbox__item" :data-testid="`letter-item-${item.id}`">
        <div class="lbox__meta">
          <AmBadge :tone="item.kind === 'save-for-later' ? 'neutral' : 'gold'">
            {{ item.kind === 'save-for-later' ? '先记下晚点看' : '留给她的信' }}
          </AmBadge>
          <span class="lbox__day num">{{ item.createdDay }}</span>
          <span v-if="item.archivedToMemory" class="lbox__tag">已入长期记忆</span>
        </div>

        <p class="lbox__user-text">{{ item.content }}</p>

        <div v-if="item.reply" class="lbox__reply" data-testid="letter-reply-note">
          <p v-for="(line, idx) in item.reply.lines" :key="idx">{{ line }}</p>
        </div>
        <p v-else class="lbox__pending">
          已替你收好，等合适的时候（不催促）再展露她的小纸条。
        </p>

        <div class="lbox__item-acts">
          <AmButton
            v-if="!item.archivedToMemory"
            size="sm"
            variant="ghost"
            data-testid="letter-archive-btn"
            @click="pendingArchive = item"
          >
            存入长期记忆
          </AmButton>
          <AmButton
            size="sm"
            variant="text"
            data-testid="letter-delete-btn"
            @click="removeOne(item.id)"
          >
            删除
          </AmButton>
        </div>
      </li>
    </ul>

    <AmDialog
      :open="confirmClearOpen"
      title="清空留言条"
      message="确定清空本机保存的全部留言与小纸条吗？此操作不会影响你的对话记录和长期记忆。"
      confirm-text="清空"
      danger
      @confirm="confirmClearAll"
      @cancel="confirmClearOpen = false"
    />

    <AmDialog
      :open="Boolean(pendingArchive)"
      title="纳入长期记忆"
      :message="pendingArchive ? `确认将这条留言「${pendingArchive.content.slice(0, 60)}」写入本机长期记忆笔记吗？` : ''"
      confirm-text="确认存入"
      @confirm="confirmArchiveToMemory"
      @cancel="pendingArchive = null"
    />
  </AmCard>
</template>

<style scoped>
.lbox__head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 12px;
}
.lbox__title {
  margin: 0;
  font-size: 15.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.lbox__sub {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--text-2);
}
.lbox__head-acts {
  display: flex;
  align-items: center;
  gap: 6px;
}
.lbox__off {
  margin: 0 0 12px;
  font-size: 12.5px;
  color: var(--text-2);
}
.lbox__composer {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-bottom: 14px;
}
.lbox__input {
  width: 100%;
  box-sizing: border-box;
  padding: 10px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: var(--surface, var(--bg));
  color: var(--text-hi);
  font-family: inherit;
  font-size: 13px;
  line-height: 1.6;
  resize: vertical;
}
.lbox__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.lbox__list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.lbox__item {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
}
.lbox__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.lbox__day {
  font-size: 11px;
  color: var(--text-3);
}
.lbox__tag {
  font-size: 11px;
  color: var(--gold);
}
.lbox__user-text {
  margin: 8px 0 6px;
  font-size: 13px;
  line-height: 1.6;
  color: var(--text-hi);
  word-break: break-word;
}
.lbox__reply {
  padding: 8px 10px;
  border-left: 2px solid var(--gold);
  background: rgba(255, 215, 0, 0.05);
  border-radius: 6px;
}
.lbox__reply p {
  margin: 0 0 4px;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text);
}
.lbox__reply p:last-child {
  margin-bottom: 0;
}
.lbox__pending {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--text-3);
}
.lbox__item-acts {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 8px;
}
</style>
