<script setup lang="ts">
import {
  Bell,
  Brain,
  ChevronLeft,
  ChevronRight,
  Cpu,
  MessageSquare,
  Monitor,
  Settings,
  Sparkles,
  User,
  Wrench,
} from 'lucide-vue-next';
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import amadeusLogo from '@/app/assets/brand/amadeus-logo.png';
import { AmStatusDot } from '@/app/components/am';
import { toast } from '@/app/platform/feedback';
import { controlDesktopPet, isNsgoDesktop, isNsgoHost } from '@/app/platform/nsgo';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { getStorage, setStorage } from '@/app/platform/storage';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { openGuestLogin } from '@/app/views/chat/stageGuest';

const RAIL_KEY = 'desktop.railExpanded.v1';

const PRIMARY_TABS = [
  { name: 'chat', label: '对话', caption: 'DIALOGUE', icon: MessageSquare },
  { name: 'memory', label: '记忆', caption: 'MEMORY', icon: Brain },
  { name: 'tools', label: '能力', caption: 'TOOLS', icon: Wrench },
  { name: 'me', label: '我的', caption: 'PROFILE', icon: User },
] as const;

const route = useRoute();
const router = useRouter();
const auth = useAmAuthStore();
const chat = useAmChatStore();

const expanded = ref(getStorage(RAIL_KEY) === '1');
const inNsgo = isNsgoHost();
const isDesktop = isNsgoDesktop();
const petVisible = ref(false);
const petBusy = ref(false);

const connectionTone = computed(() => {
  if (chat.isConnected) return 'teal';
  if (chat.connection === 'connecting' || chat.connection === 'handshaking' || chat.connection === 'reconnecting') {
    return 'gold';
  }
  return 'off';
});

function toggleExpand() {
  expanded.value = !expanded.value;
  void setStorage(RAIL_KEY, expanded.value ? '1' : '0');
}

function goPrimary(name: string) {
  if (!auth.isLoggedIn && name !== 'chat') {
    openGuestLogin();
    return;
  }
  void router.replace({ name });
}

function goSecondary(name: string) {
  if (!auth.isLoggedIn && name !== 'providers') {
    openGuestLogin();
    return;
  }
  void router.push({ name });
}

async function togglePet() {
  if (!isDesktop || petBusy.value) return;
  petBusy.value = true;
  try {
    const st = await controlDesktopPet({ action: 'toggle' });
    petVisible.value = st.visible;
    if (!st.supported && st.reason) {
      toast(st.reason, 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '切换桌宠失败', 'error');
  } finally {
    petBusy.value = false;
  }
}

onMounted(async () => {
  if (!isDesktop) return;
  try {
    const st = await controlDesktopPet({ action: 'status' });
    petVisible.value = st.visible;
  } catch {
    // ignore
  }
});
</script>

<template>
  <aside
    class="rail"
    :class="{ 'rail--expanded': expanded }"
    aria-label="桌面导航栏"
  >
    <div class="rail__top">
      <button
        type="button"
        class="rail__brand"
        :title="expanded ? 'Amadeus' : 'Amadeus（点击回到对话）'"
        @click="goPrimary('chat')"
      >
        <img class="rail__logo" :src="amadeusLogo" alt="Amadeus" />
        <span v-if="expanded" class="rail__brand-text">
          <strong>Amadeus</strong>
          <small>WORKBENCH</small>
        </span>
      </button>

      <nav class="rail__nav">
        <button
          v-for="tab in PRIMARY_TABS"
          :key="tab.name"
          type="button"
          class="rail__item"
          :class="{ 'rail__item--active': route.name === tab.name }"
          :aria-current="route.name === tab.name ? 'page' : undefined"
          :title="expanded ? undefined : `${tab.label} · ${tab.caption}`"
          @click="goPrimary(tab.name)"
        >
          <component :is="tab.icon" :size="18" class="rail__icon" aria-hidden="true" />
          <span v-if="expanded" class="rail__label">
            <span>{{ tab.label }}</span>
            <small>{{ tab.caption }}</small>
          </span>
        </button>
      </nav>
    </div>

    <div class="rail__bottom">
      <button
        v-if="inNsgo"
        type="button"
        class="rail__provider"
        :class="{ 'rail__item--active': route.name === 'providers' }"
        :title="`当前连接：${activeBackendState.profileName}（点击切换）`"
        @click="goSecondary('providers')"
      >
        <span class="rail__provider-dot">
          <Cpu :size="15" aria-hidden="true" />
          <AmStatusDot :tone="connectionTone" class="rail__dot-pin" />
        </span>
        <span v-if="expanded" class="rail__label">
          <span class="rail__ellipsis">{{ activeBackendState.profileName }}</span>
          <small>{{ activeBackendState.mode === 'local' ? 'BYOK / LOCAL' : 'CLOUD' }}</small>
        </span>
      </button>

      <button
        v-if="isDesktop"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--pet-on': petVisible }"
        :disabled="petBusy"
        :title="petVisible ? '隐藏透明桌宠' : '开启透明桌宠'"
        @click="togglePet"
      >
        <Sparkles :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>{{ petVisible ? '桌宠已开启' : '透明桌宠' }}</span>
          <small>DESKTOP PET</small>
        </span>
      </button>

      <button
        v-if="inNsgo"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'reminders' }"
        title="定时提醒"
        @click="goSecondary('reminders')"
      >
        <Bell :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>定时提醒</span>
          <small>REMINDERS</small>
        </span>
      </button>

      <button
        v-if="isDesktop"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'system' }"
        title="系统能力与热键"
        @click="goSecondary('system')"
      >
        <Monitor :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>系统能力</span>
          <small>SYSTEM</small>
        </span>
      </button>

      <button
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'settings' }"
        title="设置"
        @click="goSecondary('settings')"
      >
        <Settings :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>设置</span>
          <small>SETTINGS</small>
        </span>
      </button>

      <button
        type="button"
        class="rail__collapse"
        :aria-label="expanded ? '收起导航栏' : '展开导航栏'"
        :title="expanded ? '收起导航栏' : '展开导航栏'"
        @click="toggleExpand"
      >
        <component :is="expanded ? ChevronLeft : ChevronRight" :size="15" aria-hidden="true" />
        <span v-if="expanded">收起侧栏</span>
      </button>
    </div>
  </aside>
</template>

<style scoped>
.rail {
  flex: 0 0 68px;
  width: 68px;
  height: 100%;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  padding: 14px 8px 12px;
  border-right: 1px solid var(--line-gold);
  background: linear-gradient(180deg, rgba(16, 14, 18, 0.98) 0%, rgba(8, 7, 10, 0.99) 100%);
  transition: width var(--t-fast) ease, flex-basis var(--t-fast) ease;
  user-select: none;
  z-index: 5;
}
.rail--expanded {
  flex: 0 0 188px;
  width: 188px;
  padding: 14px 10px 12px;
}

.rail__top, .rail__bottom {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.rail__brand {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  height: 44px;
  margin-bottom: 8px;
  padding: 0 6px;
  border-radius: var(--r-card);
  color: var(--gold);
}
.rail--expanded .rail__brand { justify-content: flex-start; }
.rail__brand:hover { background: rgba(255, 215, 0, 0.08); }
.rail__logo {
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
  object-fit: contain;
  filter: drop-shadow(0 0 6px rgba(255, 215, 0, 0.25));
}
.rail__brand-text {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  line-height: 1.15;
  min-width: 0;
}
.rail__brand-text strong { font-size: 14px; letter-spacing: 0.04em; color: var(--gold); }
.rail__brand-text small { font-family: var(--font-mono); font-size: 8px; letter-spacing: 0.22em; color: var(--text-3); }

.rail__nav { display: flex; flex-direction: column; gap: 4px; }

.rail__item, .rail__provider {
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 11px;
  width: 100%;
  min-height: 40px;
  padding: 6px 10px;
  border-radius: var(--r-card);
  border: 1px solid transparent;
  color: var(--text-2);
  transition: background var(--t-fast) ease, color var(--t-fast) ease, border-color var(--t-fast) ease;
}
.rail--expanded .rail__item,
.rail--expanded .rail__provider {
  justify-content: flex-start;
}
.rail__item:hover, .rail__provider:hover {
  background: rgba(255, 215, 0, 0.08);
  color: var(--text);
}
.rail__item--active {
  color: var(--gold);
  border-color: rgba(255, 215, 0, 0.32);
  background: rgba(255, 215, 0, 0.1);
}
.rail__item--pet-on {
  color: var(--teal);
  border-color: rgba(3, 213, 183, 0.35);
  background: rgba(3, 213, 183, 0.08);
}

.rail__icon { flex: 0 0 auto; }

.rail__provider {
  border-color: var(--line);
  background: rgba(255, 255, 255, 0.02);
  margin-bottom: 2px;
}
.rail__provider-dot {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: 0 0 auto;
}
.rail__dot-pin {
  position: absolute;
  right: -4px;
  bottom: -3px;
}

.rail__label {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  min-width: 0;
  line-height: 1.2;
  font-size: 12px;
  text-align: left;
}
.rail__label small {
  font-family: var(--font-mono);
  font-size: 8px;
  letter-spacing: 0.14em;
  color: var(--text-3);
}
.rail__ellipsis {
  max-width: 122px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rail__collapse {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 30px;
  margin-top: 4px;
  border-top: 1px solid var(--line);
  padding-top: 6px;
  font-size: 10px;
  color: var(--text-3);
}
.rail__collapse:hover { color: var(--gold); }
</style>
