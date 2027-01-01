<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmEmpty,
  AmFooterNote,
  AmInput,
  AmNavDrawer,
  AmPageHeader,
  AmSkeleton,
  AmStatusBar,
  AmSwitch,
} from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import {
  createReminder,
  deleteReminder,
  fetchSystemCapabilities,
  listReminders,
  nsgoCall,
  onNsgoEvent,
  type ReminderRepeat,
  type SystemReminder,
  updateReminder,
} from '@/app/platform/nsgo';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import {
  defaultLocalDateTimeInput,
  formatNextAt,
  localInputToRFC3339,
  repeatLabel,
} from '@/app/platform/nsgoReminders';

const router = useRouter();
const caps = usePlatformCapabilities();
const supported = computed(() => caps.value.localReminders);
const cleanups: Array<() => void> = [];

// Server-side limits (core/host/system/reminder.go).
const MAX_TITLE_LEN = 80;
const MAX_BODY_LEN = 400;

const loading = ref(false);
const saving = ref(false);
const reminders = ref<SystemReminder[]>([]);
const notifPermission = ref<string>('unknown');
const remindersEnabled = ref(true);
const trayVisible = ref<boolean | undefined>(undefined);

const title = ref('');
const body = ref('');
const atInput = ref(defaultLocalDateTimeInput());
const repeat = ref<ReminderRepeat>('once');
const weekday = ref<number>(1);
// Reminders whose enable/delete request is in flight (prevents overlapping optimistic updates).
const busy = ref<Record<string, boolean>>({});

const titleLen = computed(() => [...title.value.trim()].length);
const bodyLen = computed(() => [...body.value.trim()].length);

const needsNotifPermission = computed(
  () =>
    supported.value &&
    notifPermission.value !== 'granted' &&
    notifPermission.value !== 'not-gated',
);
const notifUnavailable = computed(
  () => supported.value && notifPermission.value === 'unavailable',
);

/** A one-time reminder whose scheduled time has passed and is already consumed. */
function isFinishedOnce(r: SystemReminder): boolean {
  if (r.repeat !== 'once' || r.enabled) return false;
  const t = new Date(r.lastFiredAt || r.at).getTime();
  return Number.isFinite(t) && t <= Date.now();
}

/**
 * Delivery state of a one-time reminder that was consumed:
 *   - 'delivered': the notification was taken by the OS (lastFiredAt set).
 *   - 'failed': it fired/was skipped but the OS did not take the notification
 *     (or the catch-up window expired) — shown as "未送达" instead of "已完成".
 */
function onceOutcome(r: SystemReminder): 'delivered' | 'failed' | null {
  if (!isFinishedOnce(r)) return null;
  if (r.deliveryStatus === 'failed') return 'failed';
  return r.lastFiredAt ? 'delivered' : null;
}

let loadSeq = 0;
async function loadAll() {
  if (!supported.value) return;
  const seq = ++loadSeq;
  loading.value = true;
  try {
    const [items, caps] = await Promise.all([
      listReminders(),
      fetchSystemCapabilities().catch(() => null),
    ]);
    if (seq !== loadSeq) return;
    reminders.value = items;
    if (caps) {
      notifPermission.value = caps.capabilities.notification.permission;
      remindersEnabled.value = caps.capabilities.reminders.enabled;
      trayVisible.value = caps.capabilities.reminders.trayVisible;
    }
  } catch (e) {
    if (seq === loadSeq) toast(e instanceof Error ? e.message : '读取提醒失败', 'error');
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

/**
 * Supersedes any in-flight loadAll(): bumps the sequence and clears the loading
 * flag (the in-flight request's finally no longer matches, so it can no longer
 * clear loading itself — leaving it stuck would hide the list behind a
 * skeleton until the next poll).
 */
function cancelPendingLoads() {
  loadSeq += 1;
  loading.value = false;
  // Kick off a fresh load so the list, capabilities and loading flag settle
  // from the authoritative server state (coalesced with any scheduled reload).
  scheduleReload();
}

/**
 * Upserts one reminder returned by a mutation response into the list by id.
 * A native `reminder.changed` event may already have reloaded the list (and
 * included this item) while the POST was in flight; upserting by id keeps one
 * entry per reminder regardless of which response lands first. The upsert also
 * invalidates any in-flight GET so a stale snapshot cannot overwrite it.
 */
function upsertReminder(item: SystemReminder) {
  cancelPendingLoads();
  const idx = reminders.value.findIndex((r) => r.id === item.id);
  if (idx >= 0) {
    const next = reminders.value.slice();
    next[idx] = { ...next[idx], ...item };
    reminders.value = next;
  } else {
    reminders.value = [...reminders.value, item];
  }
}

// Native events pushed by the shell are content-free invalidation signals:
// the LLM (MCP) or a timer changed reminders, or capabilities changed. The
// shell does not push reminder data (no outbound origin boundary), so the page
// reloads the list over HTTP. Bursts within a short window are coalesced.
let offReminderEvent: (() => void) | null = null;
let offCapsEvent: (() => void) | null = null;
let unmounted = false;
let reloadTimer: ReturnType<typeof setTimeout> | null = null;

function scheduleReload() {
  if (unmounted || reloadTimer !== null) return;
  reloadTimer = setTimeout(() => {
    reloadTimer = null;
    if (!unmounted) void loadAll();
  }, 150);
}

function handleReminderChanged() {
  scheduleReload();
}

function handleCapsChanged() {
  scheduleReload();
}

async function requestNotificationPermission() {
  try {
    const res = await nsgoCall<{ status: string }>('notification.request');
    if (res?.status) {
      notifPermission.value = res.status;
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '请求通知权限失败', 'error');
  }
}

async function submitNew() {
  if (!supported.value) return;
  const trimmedBody = body.value.trim();
  if (!trimmedBody) {
    toast('请填写提醒内容', 'error');
    return;
  }
  if ([...trimmedBody].length > MAX_BODY_LEN) {
    toast(`提醒内容不能超过 ${MAX_BODY_LEN} 字`, 'error');
    return;
  }
  if (titleLen.value > MAX_TITLE_LEN) {
    toast(`标题不能超过 ${MAX_TITLE_LEN} 字`, 'error');
    return;
  }
  let atRFC3339: string;
  try {
    atRFC3339 = localInputToRFC3339(atInput.value);
  } catch (e) {
    toast(e instanceof Error ? e.message : '请选择有效的提醒时间', 'error');
    return;
  }

  saving.value = true;
  try {
    const created = await createReminder({
      title: title.value.trim() || undefined,
      body: trimmedBody,
      at: atRFC3339,
      repeat: repeat.value,
      weekday: repeat.value === 'weekly' ? weekday.value : undefined,
    });
    upsertReminder(created);
    title.value = '';
    body.value = '';
    atInput.value = defaultLocalDateTimeInput();
    toast('已创建提醒', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '创建提醒失败', 'error');
  } finally {
    saving.value = false;
  }
}

async function toggleEnabled(r: SystemReminder, next: boolean) {
  if (busy.value[r.id]) return;
  if (next && isFinishedOnce(r)) {
    toast('这条一次性提醒已完成，请重新设置时间后再启用', 'info');
    return;
  }
  const prev = r.enabled;
  busy.value = { ...busy.value, [r.id]: true };
  r.enabled = next;
  try {
    const updated = await updateReminder(r.id, { enabled: next });
    upsertReminder({ ...r, ...updated });
  } catch (e) {
    r.enabled = prev;
    toast(e instanceof Error ? e.message : '更新提醒状态失败', 'error');
  } finally {
    const nextBusy = { ...busy.value };
    delete nextBusy[r.id];
    busy.value = nextBusy;
  }
}

async function removeItem(id: string) {
  if (busy.value[id]) return;
  busy.value = { ...busy.value, [id]: true };
  try {
    await deleteReminder(id);
    cancelPendingLoads();
    reminders.value = reminders.value.filter((item) => item.id !== id);
  } catch (e) {
    toast(e instanceof Error ? e.message : '删除提醒失败', 'error');
  } finally {
    const nextBusy = { ...busy.value };
    delete nextBusy[id];
    busy.value = nextBusy;
  }
}

onMounted(() => {
  offReminderEvent = onNsgoEvent('reminder.changed', handleReminderChanged);
  offCapsEvent = onNsgoEvent('system.capabilities', handleCapsChanged);
  void loadAll();
  // Polling fallback: even if a native event is missed (e.g. page just mounted),
  // an open page refreshes within 30s while visible.
  const timer = setInterval(() => {
    if (!unmounted && document.visibilityState === 'visible') void loadAll();
  }, 30_000);
  cleanups.push(() => clearInterval(timer));
});

onUnmounted(() => {
  unmounted = true;
  if (reloadTimer !== null) {
    clearTimeout(reloadTimer);
    reloadTimer = null;
  }
  offReminderEvent?.();
  offCapsEvent?.();
  cleanups.forEach((fn) => fn());
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="定时提醒" :eyebrow="caps.isDesktop ? 'Desktop · Reminders' : 'Mobile · Reminders'">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!supported" variant="hint" class="banner">
        当前环境不支持本地提醒（仅 NSGo 客户端可用）。
      </AmCard>

      <AmCard v-if="needsNotifPermission" variant="hint" class="banner">
        <div class="perm-row">
          <span v-if="notifUnavailable">当前系统通知服务不可用（未安装/未运行通知守护），到点提醒可能无法弹出。</span>
          <span v-else>尚未授予系统通知权限，到点提醒可能无法弹出。</span>
          <AmButton
            v-if="!notifUnavailable"
            size="sm"
            variant="outline"
            @click="requestNotificationPermission"
          >
            授权通知
          </AmButton>
        </div>
      </AmCard>

      <AmCard v-if="supported && !remindersEnabled" variant="hint" class="banner">
        <div class="perm-row">
          <span>定时提醒功能当前已关闭，需在「系统能力」里重新开启。</span>
          <AmButton size="sm" variant="outline" @click="router.push({ name: 'system' })">
            去开启
          </AmButton>
        </div>
      </AmCard>

      <div class="rem-layout">
      <AmCard class="form-card">
        <h2 class="section__title">新建提醒</h2>
        <div class="form">
          <AmInput
            v-model="title"
            label="标题（可选）"
            placeholder="默认：提醒"
            :disabled="!supported || saving"
          />
          <div class="hint num" :class="{ 'hint--over': titleLen > MAX_TITLE_LEN }">
            {{ titleLen }}/{{ MAX_TITLE_LEN }}
          </div>
          <AmInput
            v-model="body"
            label="提醒内容"
            placeholder="例如：喝水、开会、关火"
            :disabled="!supported || saving"
          />
          <div class="hint num" :class="{ 'hint--over': bodyLen > MAX_BODY_LEN }">
            {{ bodyLen }}/{{ MAX_BODY_LEN }}
          </div>
          <label class="field">
            <span class="field__label">提醒时间</span>
            <input
              v-model="atInput"
              type="datetime-local"
              class="field__control num"
              :disabled="!supported || saving"
            />
          </label>
          <div class="field-row">
            <label class="field">
              <span class="field__label">重复</span>
              <select v-model="repeat" class="field__control" :disabled="!supported || saving">
                <option value="once">仅一次</option>
                <option value="daily">每天</option>
                <option value="weekly">每周</option>
              </select>
            </label>
            <label v-if="repeat === 'weekly'" class="field">
              <span class="field__label">星期</span>
              <select v-model.number="weekday" class="field__control" :disabled="!supported || saving">
                <option :value="1">周一</option>
                <option :value="2">周二</option>
                <option :value="3">周三</option>
                <option :value="4">周四</option>
                <option :value="5">周五</option>
                <option :value="6">周六</option>
                <option :value="7">周日</option>
              </select>
            </label>
          </div>
          <AmButton
            variant="primary"
            block
            :disabled="!supported"
            :loading="saving"
            @click="submitNew"
          >
            添加提醒
          </AmButton>
        </div>
      </AmCard>

      <div class="rem-list-col">
      <AmSkeleton v-if="loading" :rows="3" />
      <AmEmpty
        v-else-if="!reminders.length"
        art="alarm"
        title="还没有本地提醒"
        hint="新建一条，或直接跟她说「10 分钟后提醒我喝水」。"
      />

      <div v-else class="list">
        <AmCard
          v-for="r in reminders"
          :key="r.id"
          :variant="r.enabled ? 'base' : 'dimmed'"
        >
          <div class="item">
            <div class="item__main">
              <div class="item__head">
                <span class="item__title">{{ r.title || '提醒' }}</span>
                <AmBadge :tone="r.enabled ? 'gold' : 'neutral'">
                  {{ repeatLabel(r.repeat, r.weekday) }}
                </AmBadge>
                <AmBadge v-if="onceOutcome(r) === 'delivered'" tone="neutral">已完成</AmBadge>
                <AmBadge v-if="r.deliveryStatus === 'skipped'" tone="neutral">已跳过，不补发</AmBadge>
                <AmBadge v-if="r.deliveryStatus === 'failed'" tone="danger">{{ r.repeat === 'once' && isFinishedOnce(r) ? '未送达' : '通知未送达' }}</AmBadge>
              </div>
              <div class="item__body">{{ r.body }}</div>
              <div class="item__time num">{{ formatNextAt(r.nextAt || (r.enabled ? r.at : '')) }}</div>
              <div v-if="r.deliveryStatus === 'failed' && r.deliveryError" class="item__err">
                {{ r.deliveryError }}
              </div>
            </div>
            <div class="item__side">
              <AmSwitch
                :model-value="r.enabled"
                :label="`切换提醒 ${r.title || r.body}`"
                :disabled="!supported || !!busy[r.id] || isFinishedOnce(r)"
                @update:model-value="toggleEnabled(r, $event)"
              />
              <AmButton
                size="sm"
                variant="danger"
                :disabled="!supported || !!busy[r.id]"
                @click="removeItem(r.id)"
              >
                删除
              </AmButton>
            </div>
          </div>
        </AmCard>
      </div>
      </div>
      </div>
    </div>
    <AmFooterNote>
      <template v-if="caps.isDesktop">
        本地提醒由桌面端调度并持久化在本机；{{ trayVisible === false ? '当前未检测到系统托盘，关闭窗口会退出应用，退出期间提醒不会按时弹出。' : '关闭窗口后应用仍驻留托盘继续调度，请勿退出托盘。' }}
      </template>
      <template v-else>
        本地提醒保存在本机，到点以系统通知送达；请保持通知权限开启以确保准时提醒。
      </template>
    </AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.banner { margin-bottom: 16px; }
.perm-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  font-size: 12.5px;
  line-height: 1.5;
}
.rem-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 18px;
  align-items: start;
}
@media (min-width: 860px) {
  .rem-layout {
    grid-template-columns: 360px minmax(0, 1fr);
    gap: 20px;
  }
  .form-card { position: sticky; top: 0; }
}
.rem-list-col { min-width: 0; }
.section__title { margin: 0 0 14px; font-size: 15px; font-weight: 600; color: var(--text-hi); }
.form { display: flex; flex-direction: column; gap: 12px; }
.field { display: flex; flex-direction: column; gap: 6px; flex: 1; min-width: 0; }
.field-row { display: flex; gap: 10px; }
.field__label {
  font-family: var(--font-mono);
  font-size: 10.5px;
  font-weight: 500;
  letter-spacing: 0.08em;
  text-transform: uppercase;
  color: var(--text-2);
}
.field__control {
  height: var(--h-input);
  padding: 0 12px;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  background: var(--surface);
  color: var(--text);
  font-size: 13px;
  color-scheme: dark;
  transition: border-color var(--t-fast) ease-out, box-shadow var(--t-fast) ease-out;
}
.field__control:focus {
  outline: none;
  border-color: var(--gold);
  box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.14);
}
.list { display: flex; flex-direction: column; gap: 12px; }
.item { display: flex; justify-content: space-between; gap: 14px; }
.item__main { min-width: 0; flex: 1; }
.item__head { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.item__title { font-size: 14.5px; font-weight: 600; color: var(--text-hi); }
.item__body { margin-top: 6px; font-size: 13px; line-height: 1.5; color: var(--text-2); word-break: break-word; text-wrap: pretty; }
.item__time { margin-top: 6px; font-size: 11.5px; color: var(--text-3); }
.item__side { display: flex; flex-direction: column; align-items: flex-end; gap: 10px; flex: 0 0 auto; }
.item__err { margin-top: 4px; font-size: 11.5px; color: var(--crimson); word-break: break-word; }
.hint { align-self: flex-end; margin-top: -8px; font-size: 11px; color: var(--text-3); }
.hint--over { color: var(--crimson); }
</style>
