<script setup lang="ts">
import { Plus } from 'lucide-vue-next';
import { ref } from 'vue';
import { useRouter } from 'vue-router';
import {
  AmBadge,
  AmCard,
  AmEmpty,
  AmNavDrawer,
  AmPageHeader,
  AmPullRefresh,
  AmSkeleton,
  AmStatusBar,
  AmStatusDot,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { toast } from '@/app/platform/feedback';
import { getStorage } from '@/app/platform/storage';
import { deviceMac, useAmDeviceStore } from '@/app/stores/device';
import type { Device } from '@/app/types/domain';

/**
 * 设备联动。
 *
 * 这是「同一个她，多个身体」在界面上的落点：手机以虚拟设备身份接入，
 * 与 ESP32 硬件挂在同一个 agent 下，因而共享记忆与闹钟。
 */
const router = useRouter();
const device = useAmDeviceStore();

const { loading, error, load, refresh } = useAsyncResource(async () => {
  await device.loadDevices();
});

const myMac = ref(getStorage('virtualMacAddress') ?? '');

function isMine(d: Device): boolean {
  return Boolean(myMac.value) && d.macAddress?.toUpperCase() === myMac.value.toUpperCase();
}

function online(d: Device): boolean {
  if (!d.lastConnectedAt) return false;
  return Date.now() - new Date(d.lastConnectedAt.replace(' ', 'T')).getTime() < 5 * 60_000;
}

function offlineFor(d: Device): string {
  if (!d.lastConnectedAt) return '从未连接';
  const days = Math.floor((Date.now() - new Date(d.lastConnectedAt.replace(' ', 'T')).getTime()) / 86_400_000);
  return days >= 1 ? `离线 ${days} 天` : '离线';
}

const binding = ref(false);

/**
 * 把这台手机注册成虚拟设备并绑到当前角色。
 *
 * 正常路径下进入对话时会自动做这件事，这里是手动补救入口 ——
 * 自动注册失败过、或用户清过数据时用得上。
 */
async function bindThisPhone() {
  if (binding.value) return;
  binding.value = true;
  try {
    const agentId = await device.ensureAgent();
    await device.registerVirtualDevice(agentId);
    myMac.value = getStorage('virtualMacAddress') ?? '';
    await load();
    toast('这台手机已绑定', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '绑定失败', 'error');
  } finally {
    binding.value = false;
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPullRefresh :on-refresh="refresh">
      <AmPageHeader title="她在哪里" eyebrow="Capability · Devices">
        <template #action>
          <!-- 二级页在抽屉中无高亮项，保留返回按钮，方便没有系统返回键的 iOS 用户。 -->
          <span class="page__acts">
            <button class="page__back" @click="router.back()">返回</button>
            <button class="page__add" :disabled="binding" @click="bindThisPhone">
              <Plus :size="12" /> {{ binding ? '绑定中' : '绑定' }}
            </button>
          </span>
        </template>
      </AmPageHeader>

      <p class="page__sub">同一个红莉栖，多个身体。</p>

      <AmSkeleton v-if="loading" :rows="2" :height="72" />
      <AmEmpty
        v-else-if="error"
        variant="error"
        :title="error"
        @retry="load"
      />
      <AmEmpty
        v-else-if="!device.devices.length"
        title="还没有设备"
        hint="进入对话时会自动把这台手机注册进来。"
      />

      <div class="list">
        <AmCard
          v-for="(d, i) in device.devices"
          :key="d.id"
          :variant="isMine(d) ? 'emphasis' : online(d) ? 'base' : 'dimmed'"
          class="stagger"
          :style="{ '--i': Math.min(i, 8) }"
        >
          <div class="dev">
            <div class="dev__main">
              <div class="dev__head">
                <AmStatusDot :tone="isMine(d) ? 'gold' : online(d) ? 'teal' : 'off'" />
                <span class="dev__name">{{ isMine(d) ? '这台手机' : d.alias || d.board || '未命名设备' }}</span>
              </div>
              <div class="dev__mac num">{{ deviceMac(d) || d.id }}</div>
              <div class="dev__meta">
                {{ isMine(d) ? '虚拟设备' : d.board || '硬件终端' }}
                <template v-if="d.appVersion"> · 固件 {{ d.appVersion }}</template>
                <template v-if="!online(d) && !isMine(d)"> · {{ offlineFor(d) }}</template>
              </div>
            </div>
            <AmBadge :tone="isMine(d) ? 'gold' : online(d) ? 'success' : 'neutral'">
              {{ isMine(d) ? '当前' : online(d) ? '在线' : '离线' }}
            </AmBadge>
          </div>
        </AmCard>
      </div>

      <div class="page__rule" />

      <!--
        记忆互通是架构事实（所有设备挂同一个 agent），不是可开关的选项。
        这里曾经放过一个绑在本地 ref 上的假开关 —— 拨了不落库、刷新即复位。
        事实就用陈述句说，别用开关撒谎。
      -->
      <div class="opt">
        <div class="opt__main">
          <div class="opt__label">记忆互通</div>
          <div class="opt__desc">所有设备挂在同一个她名下，长期记忆与闹钟天然共享</div>
        </div>
        <AmBadge tone="success">始终开启</AmBadge>
      </div>
      </AmPullRefresh>
    </div>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
/* 返回与绑定并列。gap 要 ≥26px：.page__back 用负 margin 外扩了 12px 触达区，
   小于这个数两个按钮的可点区域会叠在一起 */
.page__acts { display: inline-flex; align-items: center; gap: 26px; }

.page__add {
  display: inline-flex; align-items: center; gap: 4px;
  color: var(--gold); font-family: var(--font-mono); font-size: 10px; letter-spacing: var(--ls-hud);
}
.page__sub { margin: -12px 0 16px; font-size: 12px; color: var(--text-2); }
.page__rule { height: 1px; background: var(--line); margin: 18px 0 4px; }

.list { display: flex; flex-direction: column; gap: 8px; }

.dev { display: flex; align-items: flex-start; justify-content: space-between; gap: 12px; }
.dev__main { min-width: 0; }
.dev__head { display: flex; align-items: center; gap: 7px; }
.dev__name { font-size: 14px; color: var(--text); }
.dev__mac { margin-top: 4px; font-size: 10px; letter-spacing: 0.04em; color: var(--text-2); word-break: break-all; }
.dev__meta { margin-top: 3px; font-size: 11px; color: var(--text-3); }

.opt { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 10px 0; }
.opt__label { font-size: 12px; color: var(--text); }
.opt__desc { margin-top: 3px; font-size: 11px; color: var(--text-2); }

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
