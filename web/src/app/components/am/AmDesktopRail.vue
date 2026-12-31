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
import AmStatusDot from './AmStatusDot.vue';
import { errorMessage } from '@/app/platform/error';
import { toast } from '@/app/platform/feedback';
import { DEFAULT_PET_RESTRICTED_REASON, notifyPetRestricted } from '@/app/platform/petFeedback';
import { controlDesktopPet } from '@/app/platform/nsgo';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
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
/** 折叠态悬停提示（原生 title 在 WebKitGTK 下常不显示），以及键盘聚焦时同样可见。 */
const hoveredTip = ref('');
const caps = usePlatformCapabilities();
const petVisible = ref(false);
const petBusy = ref(false);
/** 桌宠受限时的原因（launcher Sparkles 点击直接 toast 它）。 */
const petUnavailableReason = ref('');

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

function reportPetRestricted(reason: string) {
  petUnavailableReason.value = reason;
  notifyPetRestricted(reason);
}

/** 点击受限的 Sparkles：每次都提示原因（即使启动时已经主动提示过）。 */
function explainPetRestricted() {
  notifyPetRestricted(petUnavailableReason.value);
}

async function togglePet() {
  if (!caps.value.desktopPetWindow || petBusy.value) return;
  petBusy.value = true;
  try {
    const st = await controlDesktopPet({ action: 'toggle' });
    petVisible.value = st.visible;
    if (!st.supported) {
      reportPetRestricted(st.reason || DEFAULT_PET_RESTRICTED_REASON);
    } else {
      petUnavailableReason.value = '';
    }
  } catch (e) {
    toast(errorMessage(e, '切换桌宠失败'), 'error');
  } finally {
    petBusy.value = false;
  }
}

/** 本次启动是否已因「首次发现桌宠受限」主动提示过原因（Sparkles 点击也会提示）。 */
let petRestrictedAnnounced = false;

function announcePetRestricted(reason: string) {
  if (petRestrictedAnnounced || !reason) return;
  petRestrictedAnnounced = true;
  notifyPetRestricted(reason);
}

onMounted(async () => {
  if (!caps.value.desktopPetWindow) return;
  try {
    const st = await controlDesktopPet({ action: 'status' });
    petVisible.value = st.visible;
    petUnavailableReason.value = st.supported ? '' : (st.reason || '');
    if (!st.supported) {
      announcePetRestricted(
        st.reason || '当前桌面会话不支持透明桌宠（如无合成器 X11）',
      );
    }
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
        aria-label="Amadeus 首页"
        :title="expanded ? 'Amadeus' : 'Amadeus（点击回到对话）'"
        @click="goPrimary('chat')"
      >
        <img class="rail__logo" :src="amadeusLogo" alt="" aria-hidden="true" />
        <span v-if="expanded" class="rail__brand-text">
          <strong>Amadeus</strong>
          <small>WORKBENCH</small>
        </span>
      </button>

      <nav class="rail__nav" aria-label="主导航">
        <button
          v-for="tab in PRIMARY_TABS"
          :key="tab.name"
          type="button"
          class="rail__item"
          :class="{ 'rail__item--active': route.name === tab.name }"
          :aria-label="tab.label"
          :aria-current="route.name === tab.name ? 'page' : undefined"
          :title="`${tab.label} · ${tab.caption}`"
          @mouseenter="hoveredTip = tab.name"
          @mouseleave="hoveredTip = ''"
          @focus="hoveredTip = tab.name"
          @blur="hoveredTip = ''"
          @click="goPrimary(tab.name)"
        >
          <component :is="tab.icon" :size="18" class="rail__icon" aria-hidden="true" />
          <span v-if="expanded" class="rail__label">
            <span>{{ tab.label }}</span>
            <small>{{ tab.caption }}</small>
          </span>
          <span v-if="!expanded && hoveredTip === tab.name" class="rail__tip" aria-hidden="true">
            {{ tab.label }} · {{ tab.caption }}
          </span>
        </button>
      </nav>
    </div>

    <div class="rail__bottom">
      <button
        v-if="caps.localProviders"
        type="button"
        class="rail__provider"
        :class="{ 'rail__item--active': route.name === 'providers' }"
        :aria-label="`连接与模型：${activeBackendState.profileName}`"
        :title="`当前连接：${activeBackendState.profileName}（点击切换）`"
        @mouseenter="hoveredTip = 'providers'"
        @mouseleave="hoveredTip = ''"
        @focus="hoveredTip = 'providers'"
        @blur="hoveredTip = ''"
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
        <span v-if="!expanded && hoveredTip === 'providers'" class="rail__tip" aria-hidden="true">
          连接与模型 · {{ activeBackendState.profileName }}
        </span>
      </button>

      <button
        v-if="caps.desktopPetWindow"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--pet-on': petVisible }"
        :disabled="petBusy"
        :aria-pressed="petVisible"
        :aria-label="petUnavailableReason ? `透明桌宠不可用：${petUnavailableReason}` : (petVisible ? '隐藏透明桌宠' : '开启透明桌宠')"
        :title="petUnavailableReason ? `透明桌宠不可用（点击查看原因）` : (petVisible ? '隐藏透明桌宠' : '开启透明桌宠')"
        @mouseenter="hoveredTip = 'pet'"
        @mouseleave="hoveredTip = ''"
        @focus="hoveredTip = 'pet'"
        @blur="hoveredTip = ''"
        @click="petUnavailableReason ? explainPetRestricted() : togglePet()"
      >
        <Sparkles :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>{{ petVisible ? '桌宠已开启' : '透明桌宠' }}</span>
          <small>DESKTOP PET</small>
        </span>
        <span v-if="!expanded && hoveredTip === 'pet'" class="rail__tip" aria-hidden="true">
          {{ petUnavailableReason ? '透明桌宠不可用' : (petVisible ? '隐藏透明桌宠' : '开启透明桌宠') }}
        </span>
      </button>

      <button
        v-if="caps.localReminders"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'reminders' }"
        aria-label="定时提醒"
        title="定时提醒"
        @mouseenter="hoveredTip = 'reminders'"
        @mouseleave="hoveredTip = ''"
        @focus="hoveredTip = 'reminders'"
        @blur="hoveredTip = ''"
        @click="goSecondary('reminders')"
      >
        <Bell :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>定时提醒</span>
          <small>REMINDERS</small>
        </span>
        <span v-if="!expanded && hoveredTip === 'reminders'" class="rail__tip" aria-hidden="true">
          定时提醒 · REMINDERS
        </span>
      </button>

      <button
        v-if="caps.nativeSystemHost"
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'system' }"
        :aria-label="caps.physicalKeyHotkeys ? '系统能力与热键' : '系统能力'"
        :title="caps.physicalKeyHotkeys ? '系统能力与热键' : '系统能力'"
        @mouseenter="hoveredTip = 'system'"
        @mouseleave="hoveredTip = ''"
        @focus="hoveredTip = 'system'"
        @blur="hoveredTip = ''"
        @click="goSecondary('system')"
      >
        <Monitor :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>系统能力</span>
          <small>SYSTEM</small>
        </span>
        <span v-if="!expanded && hoveredTip === 'system'" class="rail__tip" aria-hidden="true">
          {{ caps.physicalKeyHotkeys ? '系统能力与热键 · SYSTEM' : '系统能力 · SYSTEM' }}
        </span>
      </button>

      <button
        type="button"
        class="rail__item"
        :class="{ 'rail__item--active': route.name === 'settings' }"
        aria-label="设置"
        title="设置"
        @mouseenter="hoveredTip = 'settings'"
        @mouseleave="hoveredTip = ''"
        @focus="hoveredTip = 'settings'"
        @blur="hoveredTip = ''"
        @click="goSecondary('settings')"
      >
        <Settings :size="17" class="rail__icon" aria-hidden="true" />
        <span v-if="expanded" class="rail__label">
          <span>设置</span>
          <small>SETTINGS</small>
        </span>
        <span v-if="!expanded && hoveredTip === 'settings'" class="rail__tip" aria-hidden="true">
          设置 · SETTINGS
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
  transition: width var(--t-med) var(--ease-out), flex-basis var(--t-med) var(--ease-out);
  user-select: none;
  z-index: 5;
}
.rail--expanded {
  flex: 0 0 192px;
  width: 192px;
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
  margin-bottom: 10px;
  padding: 0 6px;
  border-radius: var(--r-card);
  color: var(--gold);
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
.rail--expanded .rail__brand { justify-content: flex-start; }
@media (hover: hover) {
  .rail__brand:hover { background: rgba(255, 215, 0, 0.08); }
}
.rail__brand:active { transform: scale(0.96); }
.rail__logo {
  width: 30px;
  height: 30px;
  flex: 0 0 auto;
  border-radius: 5px;
  object-fit: contain;
  filter: drop-shadow(0 0 6px rgba(255, 215, 0, 0.25));
}
.rail__brand-text {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  line-height: 1.2;
  min-width: 0;
}
.rail__brand-text strong { font-size: 14px; letter-spacing: 0.04em; color: var(--gold); }
.rail__brand-text small { font-family: var(--font-mono); font-size: 9px; letter-spacing: 0.18em; color: var(--text-3); }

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
  cursor: pointer;
  transition:
    background-color var(--t-fast) ease-out,
    color var(--t-fast) ease-out,
    border-color var(--t-fast) ease-out,
    transform var(--t-fast) ease-out;
}
.rail--expanded .rail__item,
.rail--expanded .rail__provider {
  justify-content: flex-start;
}
@media (hover: hover) {
  .rail__item:hover, .rail__provider:hover {
    background: rgba(255, 215, 0, 0.08);
    color: var(--text-hi);
  }
}
.rail__item:not(:disabled):active,
.rail__provider:not(:disabled):active {
  transform: scale(0.96);
}
.rail__item--active {
  color: var(--gold);
  border-color: rgba(255, 215, 0, 0.34);
  background: rgba(255, 215, 0, 0.11);
}
.rail__item--active::before {
  content: '';
  position: absolute;
  left: -1px;
  top: 9px;
  bottom: 9px;
  width: 3px;
  border-radius: 0 2px 2px 0;
  background: var(--gold);
}
.rail__item--pet-on {
  color: var(--teal);
  border-color: rgba(3, 213, 183, 0.38);
  background: rgba(3, 213, 183, 0.09);
}

.rail__icon { flex: 0 0 auto; }

.rail__provider {
  border-color: var(--line);
  background: rgba(255, 255, 255, 0.025);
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
  line-height: 1.25;
  font-size: 12.5px;
  font-weight: 500;
  text-align: left;
}
.rail__label small {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.12em;
  color: var(--text-3);
}
.rail__ellipsis {
  max-width: 124px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.rail__collapse {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 32px;
  margin-top: 4px;
  border-top: 1px solid var(--line);
  padding-top: 6px;
  font-size: 11px;
  color: var(--text-3);
  cursor: pointer;
  transition: color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .rail__collapse:hover { color: var(--gold); }
}

/* 折叠态自绘悬停提示（原生 title 在 WebKitGTK/无合成器下常不弹出） */
.rail__item, .rail__brand, .rail__provider, .rail__collapse { position: relative; }
.rail__tip {
  position: absolute;
  left: calc(100% + 10px);
  top: 50%;
  transform: translateY(-50%);
  z-index: 20;
  padding: 5px 10px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-card);
  background: rgba(18, 14, 24, 0.96);
  color: var(--text-hi);
  font: 500 12px/1.3 var(--font-sans);
  letter-spacing: normal;
  text-transform: none;
  white-space: nowrap;
  pointer-events: none;
  box-shadow: 0 8px 20px rgba(0, 0, 0, 0.55);
}
</style>
