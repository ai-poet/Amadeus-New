<script setup lang="ts">
import { syncNativeAlarms } from '@/app/services/syncNativeAlarms';
import { Plus } from 'lucide-vue-next';
import { NativeAlarm, syncAppointment, type Appointment } from '@/app/platform/nativeAlarm';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { computed, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { alarmApi, buildAlarmPayload } from '@/app/api';
import {
  AmBadge,
  AmCard,
  AmEmpty,
  AmFooterNote,
  AmNavDrawer,
  AmPageHeader,
  AmPullRefresh,
  AmSkeleton,
  AmStatusBar,
  AmSwitch,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { toast } from '@/app/platform/feedback';
import { formatClock, getPrefs } from '@/app/platform/prefs';
import { useAmDeviceStore } from '@/app/stores/device';
import type { Alarm } from '@/app/types/domain';

/**
 * 闹钟列表。
 *
 * 数据落在 manager-api，所以手机与桌面终端看到的是同一份 —— 这正是
 * 「同一个她，多个身体」在功能层面的体现。
 * source 字段区分是谁建的：用户手动，还是她通过 self.alarm.add_alarm 建的。
 */
const router = useRouter();
const device = useAmDeviceStore();

const alarms = ref<Alarm[]>([]);
const appointments = ref<Appointment[]>([]);
const states: Record<string, string> = { scheduled: '已预约', posted: '已投递', shown: '已展示', accepted: '已接听',
  connected: '已接通', expired: '已过期或跳过', missed: '未接', declined: '已拒接', cancelled: '已撤销', failed: '排程失败' };
let request = 0;
async function loadLocal(cancel?: Appointment) {
  const seq = ++request;
  try {
    const items = cancel ? await syncAppointment('cancel', cancel) : (await NativeAlarm.getCapabilities()).appointments;
    if (seq === request) appointments.value = items ?? [];
  } catch {
    if (seq === request) toast('无法核对本机预约，请刷新后确认', 'error');
  }
}
watch(subjectGeneration, () => { appointments.value = []; alarms.value = []; void loadLocal(); });
function formatLocal(a: Appointment) {
  return new Date(a.triggerAt).toLocaleString('zh-CN', { timeZone: a.zone, month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false });
}

const { loading, error, load, refresh } = useAsyncResource(async () => {
  void loadLocal();
  const generation = subjectGeneration.value;
  const mac = device.activeMac;
  if (!mac) {
    alarms.value = [];
    return;
  }
  const items = await alarmApi.byDevice(mac);
  if (generation === subjectGeneration.value) alarms.value = items;
});

const WEEK = ['一', '二', '三', '四', '五', '六', '日'];

/** 12/24 小时制跟随设置（老版的 24-hour_format 开关） */
function clock(a: Alarm): string {
  return formatClock(a.hour, a.minute, getPrefs().hour12);
}

function repeatText(a: Alarm): string {
  if (!a.repeatDays) return '仅一次';
  const d = a.repeatDays.split(',').filter(Boolean).map(Number).sort((x, y) => x - y);
  if (d.length === 7) return '每天';
  if (d.join(',') === '1,2,3,4,5') return '工作日';
  return d.map((n) => WEEK[n - 1] ?? String(n)).join('');
}

const sorted = computed(() =>
  [...alarms.value].sort((a, b) => a.hour * 60 + a.minute - (b.hour * 60 + b.minute)),
);

async function toggle(a: Alarm) {
  const next = a.enabled === false;
  a.enabled = next;
  try {
    // 64 位 Snowflake id 是字符串（http.ts / 代理层保护过精度），这里始终按字符串透传
    await alarmApi.update(String(a.id), buildAlarmPayload({ ...a, deviceId: device.activeMac, enabled: next }));
    void syncNativeAlarms();
  } catch (e) {
    // 服务端没接受就回滚，并且说出来 —— 静默回滚等于让用户以为自己没点到
    a.enabled = !next;
    toast(e instanceof Error ? e.message : '闹钟状态没能保存', 'error');
  }
}

/** 点卡片主体进入编辑页（/alarms/:id）：查看/改时间/删除都在那里（DEF-01）。 */
function openEditor(a: Alarm) {
  void router.push({ name: 'alarm-edit', params: { id: String(a.id) } });
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPullRefresh :on-refresh="refresh">
      <AmPageHeader title="闹钟" eyebrow="Initiative · Alarms">
        <template #action>
          <!-- 二级页在抽屉中无高亮项，保留返回按钮，方便没有系统返回键的 iOS 用户。 -->
          <span class="page__acts">
            <button class="page__back" @click="router.back()">返回</button>
            <button class="page__add" @click="router.push({ name: 'alarm-new' })">
              <Plus :size="12" /> 新建
            </button>
          </span>
        </template>
      </AmPageHeader>

      <div v-if="appointments.length" class="page__list">
        <AmCard v-for="a in appointments" :key="a.occurrenceId">
          <div class="al">
            <div class="al__main">
              <strong>{{ formatLocal(a) }} · {{ a.method === 'call' ? '来电' : '通知' }}</strong>
              <div class="al__meta">本机 · {{ a.zone }} · {{ a.state === 'accepted' && a.method === 'notification' ? '已打开' : states[a.state] || '待核对' }}</div>
            </div>
            <button v-if="['scheduled','posted','shown','accepted'].includes(a.state)" class="page__back" @click="loadLocal(a)">撤销预约</button>
          </div>
        </AmCard>
      </div>
      <AmSkeleton v-if="loading" :rows="3" />
      <AmEmpty
        v-else-if="error"
        variant="error"
        :title="error"
        @retry="load"
      />
      <AmEmpty
        v-else-if="!sorted.length && !appointments.length"
        art="alarm"
        title="还没有闹钟"
        hint="你也可以直接跟她说「明天七点叫我」，她会自己建。"
      />

      <div class="page__list">
        <AmCard
          v-for="(a, i) in sorted"
          :key="a.id"
          :variant="a.enabled === false ? 'dimmed' : 'base'"
          class="stagger"
          :style="{ '--i': Math.min(i, 8) }"
        >
          <div class="al">
            <!-- 卡片主体可点进编辑页；开关单独拦截点击，避免切开关时顺带跳走 -->
            <div
              class="al__main"
              role="button"
              tabindex="0"
              :aria-label="`编辑闹钟 ${clock(a)}`"
              @click="openEditor(a)"
              @keydown.enter.prevent="openEditor(a)"
              @keydown.space.prevent="openEditor(a)"
            >
              <div class="al__time num">{{ clock(a) }}</div>
              <div class="al__meta">{{ repeatText(a) }}</div>
              <div class="al__msg">「{{ a.message }}」</div>
            </div>
            <div class="al__side" @click.stop>
              <!-- 读屏下开关必须报出是哪只闹钟，否则一列全是无名开关 -->
              <AmSwitch
                :model-value="a.enabled !== false"
                :label="`闹钟 ${clock(a)}`"
                @click.stop
                @update:model-value="toggle(a)"
              />
              <AmBadge :tone="a.source === 'mcp' ? 'gold' : 'neutral'">
                {{ a.source === 'mcp' ? '她建的' : '手动' }}
              </AmBadge>
            </div>
          </div>
        </AmCard>
      </div>
      </AmPullRefresh>
    </div>
    <AmFooterNote>本机预约只在这台设备提醒，其他闹钟按设备同步</AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
/* 返回与新建并列。gap 要 ≥26px：.page__back 用负 margin 外扩了 12px 触达区，
   小于这个数两个按钮的可点区域会叠在一起 */
.page__acts { display: inline-flex; align-items: center; gap: 26px; }

.page__add {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: var(--gold);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: var(--ls-hud);
}


.page__list { display: flex; flex-direction: column; gap: 8px; }

.al { display: flex; justify-content: space-between; gap: 12px; }
.al__main { flex: 1 1 auto; min-width: 0; cursor: pointer; text-align: left; }
.al__main:focus-visible { outline: 2px solid var(--gold-dim); outline-offset: 4px; border-radius: var(--r-card); }
.al__time { font-size: 22px; font-weight: 500; letter-spacing: -0.01em; color: var(--text); }
.al__meta { margin-top: 3px; font-size: 11px; color: var(--text-2); }
.al__msg { margin-top: 4px; font-size: 11px; color: var(--text-3); text-wrap: pretty; }
.al__side { display: flex; flex-direction: column; align-items: flex-end; gap: 8px; flex: 0 0 auto; }

/* 列表进场：逐条 40ms 错峰淡入，第 8 条起齐发 —— 长列表尾部没人等它慢慢来 */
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
