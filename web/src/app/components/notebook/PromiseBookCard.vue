<script setup lang="ts">
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { toast } from '@/app/platform/feedback';
import { computed, ref, watch, onUnmounted, onMounted } from 'vue';
import { AmBadge, AmButton, AmCard, AmDialog } from '@/app/components/am';
import {
  dueState,
  formatPromiseDue,
  usePromiseBook,
  type PromiseDueState,
  type PromiseItem,
  type PromiseKind,
} from '@/app/services/notebook/promiseBook';

/**
 * A2「她的小本本」卡片组件：
 * - 分两栏展示「她替你记着的」与「她要做的」；
 * - 支持手动新增、勾选完成、行内编辑、二次确认删除、到期轻问一次标记；
 * - 空态文案温和无施压。
 */
const props = withDefaults(
  defineProps<{
    now?: number;
  }>(),
  { now: undefined },
);

const book = usePromiseBook();
const clock = ref(Date.now());
const currentNow = computed(() => props.now ?? clock.value);
let timer: ReturnType<typeof setInterval>;
const askedHere = ref('');
let claiming = false;
let dismissed = '';
let failedAt = -1;
let mounted = false;
function tick() { clock.value = Date.now(); }
onMounted(() => {
  mounted = true;
  timer = setInterval(tick, 15000);
  document.addEventListener('visibilitychange', tick);
  clock.value = Math.max(clock.value + 1, Date.now());
});
onUnmounted(() => {
  mounted = false;
  clearInterval(timer);
  document.removeEventListener('visibilitychange', tick);
});
function report(error: unknown) { toast((error as Error).message, 'error'); }


const draftKind = ref<PromiseKind>('userPromise');
const draftText = ref('');
const draftDue = ref('');
const saving = ref(false);

const editingId = ref<string | null>(null);
const editText = ref('');
const editDue = ref('');

const pendingDelete = ref<PromiseItem | null>(null);
watch(subjectGeneration, () => {
  draftText.value = draftDue.value = askedHere.value = '';
  pendingDelete.value = null;
  dismissed = '';
  failedAt = -1;
  cancelEdit();
}, { flush: 'sync' });

// 仅在前台打开小本本时轻问。先领取当次提醒，再显示，重进或其他窗口不重复。
async function claimDue(item?: PromiseItem) {
  if (!mounted || document.hidden || claiming || askedHere.value || failedAt === clock.value) return;
  item ??= book.items.value.find(i => stateOf(i) === 'due' || stateOf(i) === 'overdue');
  if (!item) return;
  const owner = subjectGeneration.value;
  claiming = true;
  try {
    const claimed = await book.markAsked(item.id, currentNow.value);
    if (mounted && !document.hidden && claimed && dismissed !== claimed.id &&
        owner === subjectGeneration.value) askedHere.value = claimed.id;
  } catch (e) {
    failedAt = clock.value;
    if (mounted && owner === subjectGeneration.value) report(e);
  } finally { claiming = false; dismissed = ''; }
}
watch([book.items, currentNow, clock], () => {
  if (!book.items.value.some(i => i.id === askedHere.value)) askedHere.value = '';
  void claimDue();
}, { flush: 'post' });
function dismissDue(item: PromiseItem) {
  if (item.id === askedHere.value) { askedHere.value = ''; void claimDue(); }
  else { dismissed = item.id; void claimDue(item); }
}
async function toggle(item: PromiseItem, event: Event) {
  (event.target as HTMLInputElement).checked = item.done;
  try {
    await book.toggleDone(item.id);
    if (askedHere.value === item.id) askedHere.value = '';
  } catch (e) { report(e); }
}

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

function tsToInput(ts?: number | null): string {
  if (!ts || !Number.isFinite(ts)) return '';
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}T${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function inputToTs(val: string): number | null {
  const s = val.trim();
  if (!s) return null;
  const d = new Date(s);
  if (!Number.isFinite(d.getTime()) || tsToInput(d.getTime()) !== s) throw new Error('请核对到期时间。');
  return d.getTime();
}

function formatAbsolute(ts?: number | null): string {
  if (!ts || !Number.isFinite(ts)) return '';
  const d = new Date(ts);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

function stateOf(item: PromiseItem): PromiseDueState {
  return dueState(item, currentNow.value);
}

function isDueHighlight(item: PromiseItem): boolean {
  const state = stateOf(item);
  return state === 'due' || state === 'overdue' || (item.id === askedHere.value && !item.done);
}

async function submitNew() {
  const text = draftText.value.trim();
  if (!text || saving.value) return;
  saving.value = true;
  try {
    await book.add({
      kind: draftKind.value,
      text,
      dueAt: inputToTs(draftDue.value),
      source: 'manual',
      confirmation: 'confirmed',
    });
    draftText.value = '';
    draftDue.value = '';
  } catch (e) { report(e); } finally {
    saving.value = false;
  }
}

function startEdit(item: PromiseItem) {
  editingId.value = item.id;
  editText.value = item.text;
  editDue.value = tsToInput(item.dueAt);
}

function cancelEdit() {
  editingId.value = null;
  editText.value = '';
  editDue.value = '';
}

async function saveEdit(id: string) {
  const text = editText.value.trim();
  if (!text) return;
  try {
    await book.update(id, { text, dueAt: inputToTs(editDue.value) });
    if (askedHere.value === id) askedHere.value = '';
    cancelEdit();
  } catch (e) { report(e); }
}

async function confirmDelete() {
  if (!pendingDelete.value) return;
  const target = pendingDelete.value;
  pendingDelete.value = null;
  try {
    await book.remove(target.id);
    if (askedHere.value === target.id) askedHere.value = '';
  } catch (e) { report(e); }
}

const columns = computed(() => [
  {
    key: 'userPromise' as const,
    title: '她替你记着的',
    desc: '你说过要办的事，到点轻问一次，做完顺手勾掉。',
    items: book.userPromises.value,
  },
  {
    key: 'herTask' as const,
    title: '她要做的',
    desc: '你交代她提醒或留意的小事。',
    items: book.herTasks.value,
  },
]);
</script>

<template>
  <section class="pbook" data-testid="promise-book-card">
    <AmCard class="pbook__head-card">
      <div class="pbook__header">
        <div>
          <h2 class="pbook__title">她的小本本</h2>
          <p class="pbook__sub">只保存你确认的事项。有未来时间时尝试设置一次本机提醒，打开小本本可查看进度。</p>
        </div>
        <AmBadge tone="gold">待办 {{ book.pendingCount.value }}</AmBadge>
      </div>

      <form class="pbook__form" @submit.prevent="submitNew">
        <div class="pbook__form-row">
          <select v-model="draftKind" class="pbook__select" aria-label="归类" data-testid="promise-kind-select">
            <option value="userPromise">她替你记着的</option>
            <option value="herTask">她要做的</option>
          </select>
          <input
            v-model="draftText"
            type="text"
            class="pbook__input"
            maxlength="120"
            placeholder="记一件具体的事，比如：明天 9 点面试"
            aria-label="小本本内容"
            data-testid="promise-text-input"
          />
        </div>
        <div class="pbook__form-row">
          <input
            v-model="draftDue"
            type="datetime-local"
            class="pbook__datetime num"
            aria-label="到期时间（可选）"
            data-testid="promise-due-input"
          />
          <AmButton
            type="submit"
            variant="primary"
            size="sm"
            :disabled="!draftText.trim() || saving"
            :loading="saving"
            data-testid="promise-add-btn"
          >
            记下来
          </AmButton>
        </div>
      </form>
    </AmCard>

    <AmCard v-if="!book.items.value.length" variant="hint" data-testid="promise-empty">
      <p class="pbook__empty">还没记下什么，明天有事就告诉我</p>
    </AmCard>

    <div v-else class="pbook__cols am-grid-2">
      <AmCard v-for="col in columns" :key="col.key" :data-testid="`promise-col-${col.key}`">
        <div class="pbook__col-head">
          <h3 class="pbook__col-title">{{ col.title }}</h3>
          <AmBadge tone="neutral">{{ col.items.length }}</AmBadge>
        </div>
        <p class="pbook__col-desc">{{ col.desc }}</p>

        <p v-if="!col.items.length" class="pbook__col-empty">这一栏还空着，有需要随时添一条。</p>

        <ul v-else class="pbook__list">
          <li
            v-for="item in col.items"
            :key="item.id"
            class="pbook__item"
            :class="{
              'pbook__item--done': item.done,
              'pbook__item--due': isDueHighlight(item),
            }"
            :data-testid="`promise-item-${item.id}`"
          >
            <template v-if="editingId === item.id">
              <div class="pbook__edit" @keydown.esc.stop="cancelEdit">
                <input
                  v-model="editText"
                  type="text"
                  class="pbook__input"
                  maxlength="120"
                  aria-label="编辑承诺内容"
                  data-testid="promise-edit-input"
                />
                <input
                  v-model="editDue"
                  type="datetime-local"
                  class="pbook__datetime num"
                  aria-label="编辑到期时间"
                />
                <div class="pbook__item-acts">
                  <AmButton size="sm" variant="primary" data-testid="promise-edit-save" @click="saveEdit(item.id)">
                    保存
                  </AmButton>
                  <AmButton size="sm" variant="ghost" @click="cancelEdit">取消</AmButton>
                </div>
              </div>
            </template>

            <template v-else>
              <div class="pbook__row">
                <label class="pbook__check">
                  <input
                    type="checkbox"
                    :checked="item.done"
                    :aria-label="`标记完成 ${item.text}`"
                    data-testid="promise-done-checkbox"
                    @change="toggle(item, $event)"
                  />
                  <span class="pbook__text">{{ item.text }}</span>
                </label>
              </div>

              <div class="pbook__meta">
                <span v-if="item.dueAt" class="pbook__due num" :title="formatAbsolute(item.dueAt)">
                  {{ formatPromiseDue(item.dueAt, currentNow) }}
                  <span class="pbook__abs">（{{ formatAbsolute(item.dueAt) }}）</span>
                </span>
                <span v-else class="pbook__due">未设时间</span>

                <AmBadge v-if="isDueHighlight(item)" tone="gold" data-testid="promise-due-badge">
                  到点轻问一次<span v-if="item.id === askedHere" role="status"> · 这件事办好了吗？</span>
                </AmBadge>
                <AmBadge v-else-if="stateOf(item) === 'asked'" tone="neutral" data-testid="promise-asked-badge">
                  已轻问过一次
                </AmBadge>
                <AmBadge v-else-if="item.done" tone="success">已搞定</AmBadge>
              </div>

              <p v-if="item.reminderNote && !item.done" class="pbook__note">{{ item.reminderNote }}</p>

              <div class="pbook__item-acts">
                <AmButton
                  v-if="isDueHighlight(item)"
                  size="sm"
                  variant="outline"
                  data-testid="promise-ask-once-btn"
                  @click="dismissDue(item)"
                >
                  {{ item.id === askedHere ? '知道了' : '查看' }}
                </AmButton>
                <AmButton size="sm" variant="ghost" data-testid="promise-edit-btn" @click="startEdit(item)">
                  编辑
                </AmButton>
                <AmButton
                  size="sm"
                  variant="danger"
                  data-testid="promise-delete-btn"
                  @click="pendingDelete = item"
                >
                  删除
                </AmButton>
              </div>
            </template>
          </li>
        </ul>
      </AmCard>
    </div>

    <AmDialog
      :open="Boolean(pendingDelete)"
      title="删除这条记录"
      :message="pendingDelete ? `确定删掉「${pendingDelete.text}」吗？会先取消本条新建的提醒。原有的独立提醒会保留。` : ''"
      confirm-text="删除"
      danger
      @confirm="confirmDelete"
      @cancel="pendingDelete = null"
    />
  </section>
</template>

<style scoped>
.pbook {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.pbook__header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 14px;
}
.pbook__title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--text-hi);
}
.pbook__sub {
  margin: 4px 0 0;
  font-size: 12px;
  line-height: 1.55;
  color: var(--text-2);
}
.pbook__form {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.pbook__form-row {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  align-items: center;
}
.pbook__select,
.pbook__input,
.pbook__datetime {
  min-height: 44px;
  padding: 0 11px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  color-scheme: dark;
}
.pbook__input {
  flex: 1 1 200px;
  min-width: 0;
}
.pbook__datetime {
  flex: 1 1 180px;
  min-width: 0;
}
.pbook__empty {
  margin: 0;
  font-size: 13px;
  color: var(--text-2);
  text-align: center;
  padding: 8px 0;
}
.pbook__col-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.pbook__col-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 600;
  color: var(--text-hi);
}
.pbook__col-desc {
  margin: 4px 0 12px;
  font-size: 12px;
  color: var(--text-2);
}
.pbook__col-empty {
  margin: 8px 0 0;
  font-size: 12.5px;
  color: var(--text-3);
}
.pbook__list {
  list-style: none;
  padding: 0;
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.pbook__item {
  padding: 10px 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: rgba(255, 255, 255, 0.02);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.pbook__item--due {
  border-color: var(--gold);
  background: rgba(255, 215, 0, 0.06);
}
.pbook__item--done {
  opacity: 0.65;
}
.pbook__item--done .pbook__text {
  text-decoration: line-through;
  color: var(--text-3);
}
.pbook__row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
}
.pbook__check {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  cursor: pointer;
  flex: 1;
  min-width: 0;
}
.pbook__text {
  font-size: 13.5px;
  color: var(--text-hi);
  line-height: 1.5;
  word-break: break-word;
}
.pbook__meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  font-size: 11.5px;
  color: var(--text-2);
}
.pbook__abs {
  color: var(--text-3);
}
.pbook__note {
  margin: 0;
  font-size: 11.5px;
  color: var(--text-3);
}
.pbook__item-acts {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
}
.pbook__edit {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
</style>
