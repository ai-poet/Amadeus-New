<script setup lang="ts">
import { computed, ref } from 'vue';
import LoginView from '@/app/views/auth/LoginView.vue';
import RegisterView from '@/app/views/auth/RegisterView.vue';
import ProfileView from '@/app/views/account/ProfileView.vue';
import IncomingCallView from '@/app/views/chat/IncomingCallView.vue';
import StageView from '@/app/views/chat/StageView.vue';
import TogetherView from '@/app/views/chat/TogetherView.vue';
import VisionView from '@/app/views/chat/VisionView.vue';
import PermissionsView from '@/app/views/auth/PermissionsView.vue';
import AlarmsView from '@/app/views/tools/AlarmsView.vue';
import AlarmEditView from '@/app/views/tools/AlarmEditView.vue';
import DevicesView from '@/app/views/tools/DevicesView.vue';
import StageSettingsView from '@/app/views/tools/StageSettingsView.vue';
import LockScreenView from '@/app/views/chat/LockScreenView.vue';
import HistoryView from '@/app/views/chat/HistoryView.vue';
import TranscriptView from '@/app/views/chat/TranscriptView.vue';
import CreditsView from '@/app/views/account/CreditsView.vue';
import SubscriptionView from '@/app/views/account/SubscriptionView.vue';
import OrdersView from '@/app/views/account/OrdersView.vue';
import SettingsView from '@/app/views/account/SettingsView.vue';
import MemoryView from '@/app/views/memory/MemoryView.vue';
import ToolsView from '@/app/views/tools/ToolsView.vue';

/**
 * 仅 dev 构建注册的屏幕走查页（见 router/index.ts）。
 *
 * 用来对照设计稿逐屏核对，也让不便走完整登录流程的屏能被直接渲染验证。
 * 生产构建里这个路由根本不存在，不构成鉴权绕过。
 */
const SCREENS = [
  { id: '02', name: 'Sign in', group: '接入', comp: LoginView },
  { id: '03', name: 'Sign up', group: '接入', comp: RegisterView },
  { id: '05', name: 'Permissions', group: '接入', comp: PermissionsView },
  { id: '06', name: 'Stage', group: '对话', comp: StageView },
  { id: '07', name: '实时通话', group: '对话', comp: TogetherView },
  { id: '09', name: 'Vision', group: '对话', comp: VisionView },
  { id: '11', name: 'Incoming', group: '主动', comp: IncomingCallView },
  { id: '10', name: 'History', group: '对话', comp: HistoryView },
  { id: '10B', name: 'Transcript', group: '对话', comp: TranscriptView },
  { id: '12', name: 'Lock', group: '主动', comp: LockScreenView },
  { id: '13', name: 'Alarms', group: '主动', comp: AlarmsView },
  { id: '14', name: 'Alarm edit', group: '主动', comp: AlarmEditView },
  { id: '16', name: 'Devices', group: '能力', comp: DevicesView },
  { id: '18', name: 'Stage set', group: '能力', comp: StageSettingsView },
  { id: '20', name: 'Credits', group: '账户', comp: CreditsView },
  { id: '21', name: 'Plan', group: '账户', comp: SubscriptionView },
  { id: '22', name: 'Orders', group: '账户', comp: OrdersView },
  { id: '23', name: 'Settings', group: '账户', comp: SettingsView },
  { id: '17', name: 'Memory', group: '能力', comp: MemoryView },
  { id: '15', name: 'Tools', group: '能力', comp: ToolsView },
  { id: '19', name: 'Profile', group: '账户', comp: ProfileView },
] as const;

// 默认选不依赖鉴权的屏：需要登录态的屏在没有有效 token 时会触发 401，
// 而 401 的正确处理就是登出并跳登录页，会把走查页自己顶掉
const current = ref<string>('02');
const active = computed(() => SCREENS.find((s) => s.id === current.value) ?? SCREENS[0]);
</script>

<template>
  <div class="gal">
    <header class="gal__bar">
      <span class="gal__brand">AMADEUS · SCREENS</span>
      <span class="gal__hint">仅 dev 构建可见</span>
    </header>

    <nav class="gal__tabs">
      <button
        v-for="s in SCREENS"
        :key="s.id"
        class="gal__tab"
        :class="{ 'gal__tab--on': s.id === current }"
        @click="current = s.id"
      >
        <b>{{ s.id }}</b> {{ s.name }}
      </button>
    </nav>

    <div class="gal__stage">
      <div class="gal__phone">
        <component :is="active.comp" :key="active.id" />
      </div>
      <p class="gal__meta">{{ active.group }} · {{ active.name }} · 360×800dp</p>
    </div>
  </div>
</template>

<style scoped>
.gal {
  height: 100%;
  display: flex;
  flex-direction: column;
  background: #0b0b0b;
  overflow: hidden;
}

.gal__bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 12px 16px;
  border-bottom: 1px solid var(--line);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.2em;
}
.gal__brand { color: var(--gold); }
.gal__hint { color: var(--text-3); }

.gal__tabs {
  flex: 0 0 auto;
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--line);
}

.gal__tab {
  padding: 5px 10px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.1em;
  color: var(--text-2);
}
.gal__tab b { color: var(--text-3); font-weight: 400; }
.gal__tab--on {
  border-color: var(--gold);
  color: var(--gold);
  background: rgba(255, 215, 0, 0.1);
}
.gal__tab--on b { color: var(--gold); }

.gal__stage {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 18px;
  overflow: auto;
}

.gal__phone {
  width: 360px;
  height: 800px;
  flex: 0 0 auto;
  border: 1px solid var(--line);
  border-radius: 6px;
  overflow: hidden;
  background: var(--bg);
  display: flex;
  flex-direction: column;
}

.gal__meta {
  margin: 0;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.14em;
  color: var(--text-3);
}
</style>
