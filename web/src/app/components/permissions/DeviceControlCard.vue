<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmBadge, AmButton, AmCard } from '@/app/components/am';
import {
  capabilityBroker as broker, nextNeed, permissionKeys, policyLabel, requestId, statusLabel,
  type Ability, type AgentPolicy, type Outcome, type DeviceField,
} from '@/app/platform/capabilityBroker';
import { nsgoCall, nsgoPlatform } from '@/app/platform/nsgoCore';

const props = defineProps<{ ability: Ability; compact?: boolean }>();
const router = useRouter();
const busy = ref(false);
const message = ref('');
const waiting = ref<Outcome>();
const need = computed(() => nextNeed(props.ability));
const device = computed(() => ['android','ios'].includes(nsgoPlatform()) ? '手机' : '设备');
const platformNames: Record<string,string> = {
  android:'Android',ios:'iOS',macos:'macOS',windows:'Windows',linux:'Linux',web:'网页',
};
const missing = computed(() => props.ability.alternatives.map(branch => branch
  .filter(n => n.systemStatus !== 'ready').map(n => permissionKeys[n.key]?.title ?? n.key).join('、'))
  .filter(Boolean).join(' 或 '));
const readiness = computed(() => {
  const a = props.ability;
  if (!a.supported) return '本端不支持';
  if (a.systemStatus === 'ready') return '已就绪';
  if (need.value?.reason === 'service_unbound') return '服务已断开';
  if (need.value?.state === 'restricted') return '系统限制';
  if (a.systemStatus === 'degraded') return `待核对 ${missing.value}`;
  return `需要${missing.value}`;
});
const actionLabel = computed(() => {
  if (waiting.value || need.value?.action === 'retry') return '重新检查';
  if (need.value?.action === 'settings') return '去设置';
  if (need.value?.action === 'request') return '申请权限';
  return '试一次';
});

async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true;
  message.value = '';
  try { await action(); }
  catch { message.value = '未能完成，请重新检查或稍后重试。'; }
  finally { busy.value = false; }
}
const stopOp = computed(() => {
  if (props.ability.id === 'video.watch') return 'videoWatch.lease';
  if (props.ability.id === 'screen.session') return 'screen.stopSession';
  return '';
});
function stopTask() {
  void run(async () => {
    await nsgoCall(stopOp.value, stopOp.value === 'videoWatch.lease' ? {minutes:0} : {});
    message.value = '已请求停止本次任务。';
    await broker.refresh(true);
  });
}
function policy(value: AgentPolicy) {
  void run(async () => {
    if (waiting.value) await broker.cancel(waiting.value);
    waiting.value = undefined;
    await broker.setPolicy(props.ability, value);
    message.value = value === 'off' ? '已暂停发起新任务。系统授权可在设备设置中撤销。' : '已更新。';
  });
}
function showOutcome(o: Outcome) {
  waiting.value = o.state === 'pending_settings' ? o : undefined;
  if (o.state === 'failed') message.value = '等待复查，请重试。';
  else if (o.state === 'denied') message.value = `未获允许。可${props.ability.fallback}。`;
  else if (o.state === 'cancelled') message.value = '本次请求已取消。';
  else if (o.state === 'unsupported') message.value = props.ability.fallback;
  else if (waiting.value) message.value = '等待系统设置生效，返回后重新检查。';
  else message.value = o.missing.length ? '请继续核对所需权限。' : '已核对权限，可前往使用。';
}

async function checkAgain() {
  await broker.refresh(true);
  if (waiting.value) showOutcome(await broker.resume(waiting.value));
}
watch(() => props.ability.revision, () => {
  if (waiting.value && !busy.value && !document.hidden) void run(checkAgain);
});
onUnmounted(() => { if (waiting.value) void broker.cancel(waiting.value).catch(() => {}); });

function act() {
  void run(async () => {
    const a = props.ability;
    if (!a.supported || a.agentPolicy === 'off') return;
    const n = need.value;
    if (waiting.value || n?.action === 'retry') return checkAgain();
    if (n && (n.action === 'settings' || n.action === 'request')) {
      const outcome = await broker.prepare({requestId:requestId(),ability:a.id,operation:'try',args:{}});
      if (!outcome.missing.includes(n.key)) { showOutcome(outcome); await broker.refresh(true); return; }
      const result = await broker.resolve({requestId:outcome.requestId,key:n.key,action:n.action});
      showOutcome(result);
      await broker.refresh(true);
      return;
    }
    const section: Record<string,string> = {
      'pet.overlay':'mobile-overlay','video.watch':'mobile-video-watch',
      'screen.look':'mobile-screen-look','screen.session':'mobile-screen-look',
    };
    await router.push({path:a.route,query:section[a.id] ? {section:section[a.id]} : {}});
  });
}

function summary(kind:'battery'|'storage') {
  void run(async () => {
    const fields: DeviceField[] = kind === 'battery' ? ['batteryPct','charging'] : ['freeBytes'];
    const id = requestId();
    let o = await broker.prepare({requestId:id,ability:'device.summary',operation:'read',args:{fields}});
    if (o.reason === 'confirm') o = await broker.resolve({requestId:id,key:'',action:'confirm'});
    if (o.state !== 'ready') return showOutcome(o);
    const result = await broker.summary(fields,id);
    if (!result.ok) { message.value = result.error.message; return; }
    const {batteryPct, charging, freeBytes} = result.data.values;
    if (kind === 'storage') message.value = freeBytes == null ? '可用空间未知' : `可用空间 ${(BigInt(freeBytes) / 1048576n).toString()} MiB`;
    else message.value = [batteryPct == null ? '电量未知' : `剩余电量 ${batteryPct}%`,
      charging == null ? '充电状态未知' : charging ? '正在充电' : '未充电'].join(' · ');
  });
}
</script>

<template>
  <AmCard class="ability" :data-ability="ability.id">
    <div class="heading">
      <h3>{{ ability.title }}</h3>
      <AmBadge :tone="ability.state === 'ready' ? 'success' : 'neutral'">{{ statusLabel(ability) }}</AmBadge>
    </div>
    <p class="example">“{{ ability.example }}”</p>
    <p>{{ ability.purpose }}。{{ ability.destination }}。</p>
    <p v-if="!compact" class="platforms">{{ ability.platforms.map(p => platformNames[p]).join(' · ') || '当前版本未提供' }}</p>
    <div class="line">
      <div>她可以做什么<br><strong>{{ ability.supported ? policyLabel[ability.agentPolicy] : '提供操作指导' }}</strong></div>
      <div v-if="ability.supported" class="actions">
        <AmButton v-if="stopOp && broker.supports(stopOp)" size="sm" variant="ghost"
          :disabled="busy" @click="stopTask">停止本次</AmButton>
        <AmButton v-if="ability.agentPolicy !== 'off'" size="sm" variant="ghost" :disabled="busy"
          @click="policy(ability.agentPolicy === 'ask' ? 'on' : 'ask')">{{ ability.agentPolicy === 'ask' ? '按风险询问' : '每次询问' }}</AmButton>
        <AmButton size="sm" :disabled="busy" @click="policy(ability.agentPolicy === 'off' ? 'on' : 'off')">
          {{ ability.agentPolicy === 'off' ? '恢复' : '暂停' }}
        </AmButton>
      </div>
    </div>
    <div class="line">
      <div>{{ device }}是否就绪<br><strong>{{ readiness }}</strong></div>
      <div v-if="ability.supported && ability.agentPolicy !== 'off'" class="actions">
        <template v-if="ability.id === 'device.summary'">
          <AmButton size="sm" :disabled="busy" @click="summary('battery')">查电量</AmButton>
          <AmButton size="sm" :disabled="busy" @click="summary('storage')">查空间</AmButton>
        </template>
        <AmButton v-else size="sm" :loading="busy" @click="act">{{ actionLabel }}</AmButton>
        <AmButton v-if="waiting" size="sm" variant="ghost" @click="run(async () => { if (waiting) await broker.cancel(waiting); waiting = undefined; })">取消</AmButton>
      </div>
    </div>
    <p v-if="ability.optional.length">可选 · {{ ability.optional.map(n => permissionKeys[n.key]?.title ?? n.key).join('、') }}</p>
    <p v-if="message" class="result" role="status">{{ message }}</p>
    <p>替代方式 · {{ ability.fallback }}</p>
  </AmCard>
</template>

<style scoped>
.ability { min-width: 0; color: var(--text-2); font-size: 12px; line-height: 1.65; }
.heading, .line, .actions { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.heading, .line { justify-content: space-between; }
h3, strong { font-weight: 600; color: var(--text-hi); }
h3 { font-size: 16px; margin: 0; }
p { margin: 6px 0 0; overflow-wrap: anywhere; }
.example, .result { color: var(--gold); font-size: 14px; }
.platforms { font-size: 11px; }
.line { border-top: 1px solid var(--line); padding: 10px 0 4px; margin-top: 10px; }
.actions { gap: 4px; }
.actions :deep(button) { min-height: 44px; }
</style>
