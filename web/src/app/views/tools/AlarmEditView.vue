<script setup lang="ts">
import { appointmentHint, NativeAlarm, newAppointment, syncAppointment, tomorrowAt, type AlarmCapabilities, type AlarmMethod, type Appointment } from '@/app/platform/nativeAlarm';
import { hasNsgoAndroidHost } from '@/app/platform/nsgoCore';
import { syncNativeAlarms } from '@/app/services/syncNativeAlarms';
import { Minus, Plus } from 'lucide-vue-next';
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { ALARM_IMPROV_MESSAGE, alarmApi, buildAlarmPayload } from '@/app/api';
import { AmButton, AmCard, AmDialog, AmListRow, AmStatusBar } from '@/app/components/am';
import { getPrefs } from '@/app/platform/prefs';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';

/**
 * 闹钟编辑。字段与固件 self.alarm.add_alarm 完全对齐，
 * 这样用户手动建的和她自己建的落到同一张表、同一套语义。
 */
const route = useRoute();
const router = useRouter();
const device = useAmDeviceStore();

const id = String(route.params.id ?? '');
const isNew = !id;
const local = ref(isNew && hasNsgoAndroidHost());
const caps = ref<AlarmCapabilities | null>(null);
const method = ref<AlarmMethod>('notification');
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
let pending: Appointment | undefined;

const hour = ref(7);
const minute = ref(0);
const days = ref<number[]>([1, 2, 3, 4, 5]);
const message = ref('');
const enabled = ref(true);
const saving = ref(false);
const error = ref('');
const tomorrow = computed(() => tomorrowAt(hour.value, minute.value));

const WEEK = ['一', '二', '三', '四', '五', '六', '日'];

const timeText = computed(() => ({
  h: String(hour.value).padStart(2, '0'),
  m: String(minute.value).padStart(2, '0'),
}));

// 编辑始终用 24 小时步进（stepper 做 12 小时制只会更绕）；
// 开了 12 小时制时在旁边补一个上午/下午提示，别让用户心算
const periodHint = computed(() =>
  getPrefs().hour12 ? (hour.value < 12 ? '上午' : '下午') : '',
);

onMounted(async () => {
  if (isNew) {
    if (local.value) {
      caps.value = await NativeAlarm.getCapabilities().catch(() => null);
      if (!caps.value?.localAppointments) error.value = appointmentHint(caps.value, method.value);
    }
    return;
  }
  try {
    const list = await alarmApi.byDevice(device.activeMac);
    const a = list.find((x) => String(x.id) === id);
    if (!a) { error.value = '找不到这个闹钟'; return; }
    hour.value = a.hour;
    minute.value = a.minute;
    days.value = (a.repeatDays ?? '').split(',').filter(Boolean).map(Number);
    // 哨兵内容在界面上还原成「留空」，用户看到的是自己的输入而不是内部指令
    message.value = a.message === ALARM_IMPROV_MESSAGE ? '' : a.message;
    enabled.value = a.enabled !== false;
  } catch (e) {
    error.value = e instanceof Error ? e.message : '加载失败';
  }
});

function toggleDay(n: number) {
  days.value = days.value.includes(n) ? days.value.filter((d) => d !== n) : [...days.value, n].sort();
}

function bump(field: 'h' | 'm', delta: number) {
  if (field === 'h') hour.value = (hour.value + delta + 24) % 24;
  else minute.value = (minute.value + delta + 60) % 60;
}

async function save() {
  if (saving.value) return;
  saving.value = true;
  error.value = '';
  try {
    if (local.value) {
      const at = tomorrow.value;
      if (!at || tomorrowAt(hour.value, minute.value)?.getTime() !== at.getTime() ||
          zone !== Intl.DateTimeFormat().resolvedOptions().timeZone) throw new Error('日期或时区已变化，请重新确认时间');
      if (!pending || pending.triggerAt !== at.getTime() || pending.method !== method.value) {
        pending = newAppointment(at, method.value);
      }
      const chat = useAmChatStore();
      await syncAppointment('book', pending, chat.chatAgentId === device.activeAgentId ? chat.sessionId : '');
      router.back();
      return;
    }
    if (!device.activeMac) throw new Error('尚未绑定设备');
    // 留空 = 交给她发挥：builder 会把空 message 换成哨兵指令，
    // 触发时进 LLM prompt，由她临场生成真正说出口的话
    const payload = buildAlarmPayload({
      deviceId: device.activeMac,
      agentId: device.activeAgentId,
      hour: hour.value,
      minute: minute.value,
      message: message.value,
      repeatDays: days.value.join(','),
      enabled: enabled.value,
    });
    if (isNew) await alarmApi.create(payload);
    else await alarmApi.update(id, payload);
    void syncNativeAlarms();
    router.back();
  } catch (e) {
    error.value = e instanceof Error ? e.message : '保存失败';
  } finally {
    saving.value = false;
  }
}

const confirmingDelete = ref(false);
const deleting = ref(false);

/** 删除不可撤销，先问一句。误触一下闹钟就没了 */
function askRemove() {
  if (isNew) return;
  confirmingDelete.value = true;
}

async function remove() {
  if (isNew) return;
  deleting.value = true;
  try {
    await alarmApi.remove(id);
    void syncNativeAlarms();
    confirmingDelete.value = false;
    router.back();
  } catch (e) {
    error.value = e instanceof Error ? e.message : '删除失败';
    // 失败时关掉弹窗，让用户能看到上面的错误提示
    confirmingDelete.value = false;
  } finally {
    deleting.value = false;
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__nav">
      <button class="page__cancel" @click="router.back()">取消</button>
      <span class="page__title">{{ isNew ? '新建闹钟' : '编辑闹钟' }}</span>
      <button class="page__save" :disabled="saving || (local && (!tomorrow || !caps?.localAppointments || caps.notifications === false))" @click="save">{{ local ? '确认预约' : '保存' }}</button>
    </div>

    <div class="page__body">
      <div class="time">
        <button class="time__step" aria-label="小时加一" @click="bump('h', 1)">
          <Plus :size="14" aria-hidden="true" />
        </button>
        <span class="time__h num">{{ timeText.h }}</span>
        <span class="time__sep">:</span>
        <span class="time__m num">{{ timeText.m }}</span>
        <span v-if="periodHint" class="time__period">{{ periodHint }}</span>
        <button class="time__step" aria-label="分钟加五" @click="bump('m', 5)">
          <Plus :size="14" aria-hidden="true" />
        </button>
      </div>
      <div class="time__down">
        <button aria-label="小时减一" @click="bump('h', -1)">
          <Minus :size="12" aria-hidden="true" />时
        </button>
        <button aria-label="分钟减五" @click="bump('m', -5)">
          <Minus :size="12" aria-hidden="true" />分
        </button>
      </div>

      <div v-if="isNew && hasNsgoAndroidHost()" class="week">
        <button :aria-pressed="local" @click="local = true">明天 · 仅本机</button>
        <button :aria-pressed="!local" @click="local = false">设备同步闹钟</button>
      </div>
      <p v-if="isNew && !hasNsgoAndroidHost()">本机锁屏预约仅在 Android 客户端提供。</p>
      <AmCard v-if="local" class="booking">
        <label><input v-model="method" type="radio" value="notification" /> 通知</label>
        <label><input v-model="method" type="radio" value="call" /> 锁屏来电</label>
        <p v-if="tomorrow">明天 {{ tomorrow.toLocaleDateString() }} {{ timeText.h }}:{{ timeText.m }}（{{ zone }}）仅提醒一次。</p>
        <p v-else>夏令时切换会跳过这个时间，请换个时间。</p>
        <p role="status">{{ appointmentHint(caps, method) }}</p>
      </AmCard>
      <template v-else>
      <div class="week">
        <button
          v-for="(w, i) in WEEK"
          :key="w"
          class="week__d"
          :class="{ 'week__d--on': days.includes(i + 1) }"
          @click="toggleDay(i + 1)"
        >
          {{ w }}
        </button>
      </div>

      <AmCard class="group">
        <AmListRow title="她要说的话" :value="message ? '已自定义' : '交给她发挥'" />
      </AmCard>
      <textarea
        v-model="message"
        class="msg"
        rows="3"
        placeholder="留空则由她在提醒时说一句"
      />

      <AmCard variant="hint">
        字段与固件 self.alarm.add_alarm 完全一致，所以你手动建的和她自己建的，
        在手机与桌面终端上是同一条闹钟。
      </AmCard>

      </template>
      <p v-if="error" class="page__err">{{ error }}</p>

      <AmButton
        v-if="!isNew"
        variant="danger"
        block
        class="page__del"
        :loading="deleting"
        @click="askRemove"
      >
        删除闹钟
      </AmButton>
    </div>

    <AmDialog
      :open="confirmingDelete"
      danger
      title="删除这条闹钟？"
      message="删除后手机与桌面终端上都不再提醒，且无法撤销。"
      confirm-text="删除"
      :loading="deleting"
      @confirm="remove"
      @cancel="confirmingDelete = false"
    />
  </div>
</template>

<style scoped>
.booking { padding: 16px; line-height: 1.65; }
.booking label, .week button[aria-pressed] { padding: 12px; }
.week button[aria-pressed=true] { text-decoration: underline; font-weight: bold; }
.page__nav {
  display: flex; align-items: center; justify-content: space-between;
  padding: 14px 18px 12px;
  font-family: var(--font-mono); font-size: 11px; letter-spacing: 0.14em;
}
.page__cancel { color: var(--text-2); }
.page__title { color: var(--text); letter-spacing: 0.2em; }
.page__save { color: var(--gold); }
.page__save:disabled { opacity: 0.5; }

.page__body { padding: 10px 20px 24px; display: flex; flex-direction: column; }

.time { display: flex; align-items: center; justify-content: center; gap: 10px; margin: 14px 0 4px; }
.time__h { font-size: 46px; letter-spacing: -0.02em; color: var(--amber); }
.time__sep { font-size: 46px; color: var(--text-3); }
.time__period { align-self: flex-end; margin-bottom: 10px; font-size: 12px; color: var(--text-2); }
.time__m { font-size: 46px; letter-spacing: -0.02em; color: var(--text); }
/* 图标要在圆形按钮里居中，靠 line-height 对不齐 */
.time__step {
  position: relative;
  width: 28px; height: 28px;
  display: inline-flex; align-items: center; justify-content: center;
  border: 1px solid var(--line); border-radius: 50%; color: var(--text-2);
}
/* 调时间靠高频连点，28px 的靶心太小：伪元素把触达区扩到 44px，视觉不变 */
.time__step::before {
  content: '';
  position: absolute;
  inset: -8px;
}
.time__step:active { background: rgba(255, 255, 255, 0.06); }

.time__down { display: flex; justify-content: center; gap: 10px; margin-bottom: 18px; }
.time__down button {
  display: inline-flex; align-items: center; gap: 3px;
  padding: 4px 10px; border: 1px solid var(--line); border-radius: var(--r-chip);
  font-family: var(--font-mono); font-size: 10px; color: var(--text-2);
}
.time__down button:active { background: rgba(255, 255, 255, 0.06); }

.week { display: grid; grid-template-columns: repeat(7, 1fr); gap: 7px; margin-bottom: 18px; }
.week__d {
  height: 34px; border: 1px solid var(--line); border-radius: var(--r-badge);
  font-size: 12px; color: var(--text-2);
}
.week__d--on { border-color: var(--gold); color: var(--gold); background: rgba(255, 215, 0, 0.1); }

.group { margin-bottom: 8px; }
.group :deep(.card__body) { padding: 0; }

.msg {
  width: 100%; padding: 11px 13px; margin-bottom: 14px;
  border: 1px solid var(--line); border-radius: var(--r-card);
  background: var(--surface); color: var(--text);
  font: inherit; font-size: 13px; line-height: 1.7; resize: none; outline: none;
}
.msg:focus { border-color: var(--gold-dim); }
.msg::placeholder { color: var(--text-3); }

.page__del { margin-top: auto; }
</style>
