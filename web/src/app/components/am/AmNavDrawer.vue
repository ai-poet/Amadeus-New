<script setup lang="ts">
import { Brain, Menu, MessageSquare, User, Wrench, X } from 'lucide-vue-next';
import { nextTick, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { tapFeedback } from '@/app/platform/feedback';
import { onBackButton } from '@/app/platform/navigation';
import { useAmAuthStore } from '@/app/stores/auth';
import { openGuestLogin } from '@/app/views/chat/stageGuest';
import amadeusLogo from '@/app/assets/brand/amadeus-logo.png';
import tabChat from '@/app/assets/ui/tab-chat.webp';
import tabMe from '@/app/assets/ui/tab-me.webp';
import tabMemory from '@/app/assets/ui/tab-memory.webp';
import tabTools from '@/app/assets/ui/tab-tools.webp';

const TABS = [
  { name: 'chat', label: '对话', caption: 'DIALOGUE', img: tabChat, fallback: MessageSquare },
  { name: 'memory', label: '记忆', caption: 'MEMORY', img: tabMemory, fallback: Brain },
  { name: 'tools', label: '能力', caption: 'TOOLS', img: tabTools, fallback: Wrench },
  { name: 'me', label: '我的', caption: 'PROFILE', img: tabMe, fallback: User },
] as const;

const route = useRoute();
const router = useRouter();
const auth = useAmAuthStore();
const open = ref(false);
const trigger = ref<HTMLButtonElement | null>(null);
const closeBtn = ref<HTMLButtonElement | null>(null);
const broken = ref<Record<string, boolean>>({});

function close() {
  open.value = false;
}

function handleGuestTab() {
  void tapFeedback();
  close();
  void nextTick(openGuestLogin);
}

function go(name: string) {
  if (!auth.isLoggedIn && name !== 'chat') return handleGuestTab();
  void tapFeedback();
  void router.replace({ name });
  close(); // 重选当前页不会触发路由变化
}

function trapTab(event: KeyboardEvent) {
  const panel = event.currentTarget as HTMLElement;
  const buttons = panel.querySelectorAll('button');
  const first = buttons[0];
  const last = buttons[buttons.length - 1];
  const active = document.activeElement;
  if (event.shiftKey && (active === first || active === panel)) {
    event.preventDefault();
    last.focus();
  } else if (!event.shiftKey && active === last) {
    event.preventDefault();
    first.focus();
  }
}

watch(() => route.fullPath, close);
watch(open, (visible, _, onCleanup) => {
  if (!visible) {
    trigger.value?.focus({ preventScroll: true });
    return;
  }

  // 把手是页面根节点的直接子元素。仅隔离这一页，不影响独立的弹窗和 Toast。
  const page = trigger.value?.parentElement;
  const wasInert = page?.inert;
  if (page) page.inert = true;
  closeBtn.value?.focus({ preventScroll: true });
  const offBack = onBackButton(() => {
    close();
    return true;
  });
  onCleanup(() => {
    offBack();
    if (page && !wasInert) page.inert = false;
  });
}, { flush: 'post' });
</script>

<template>
  <button
    ref="trigger"
    type="button"
    class="drawer-trigger"
    aria-label="打开菜单"
    aria-haspopup="dialog"
    :aria-expanded="open"
    aria-controls="am-nav-drawer"
    :title="open ? '菜单已打开' : '打开菜单'"
    @click="open = true"
  >
    <span><Menu :size="16" aria-hidden="true" /></span>
  </button>

  <Teleport to="body">
    <Transition name="drawer" @before-leave="el => el.setAttribute('inert', '')">
      <div v-if="open" class="drawer-mask" @click.self="close">
        <div
          id="am-nav-drawer"
          class="drawer"
          role="dialog"
          aria-modal="true"
          aria-label="主菜单"
          tabindex="-1"
          @keydown.esc.prevent="close"
          @keydown.tab="trapTab"
        >
          <header class="drawer__header">
            <button type="button" class="drawer__brand" aria-label="Amadeus 首页" @click="go('chat')">
              <img class="drawer__logo" :src="amadeusLogo" alt="Amadeus" />
              <span>Amadeus</span>
            </button>
            <button ref="closeBtn" class="drawer__close" type="button" aria-label="关闭菜单" @click="close">
              <X :size="18" aria-hidden="true" />
            </button>
          </header>

          <button
            v-for="tab in TABS"
            :key="tab.name"
            type="button"
            class="drawer__item"
            :aria-current="route.name === tab.name ? 'page' : undefined"
            @click="go(tab.name)"
          >
            <img
              v-if="!broken[tab.name]"
              class="drawer__icon"
              :src="tab.img"
              alt=""
              @error="broken[tab.name] = true"
            />
            <component :is="tab.fallback" v-else class="drawer__icon" :size="24" aria-hidden="true" />
            {{ tab.label }}
            <span class="drawer__caption" aria-hidden="true">{{ tab.caption }}</span>
          </button>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
/* 可见把手只伸入屏幕 26px，按钮本身保留 44px 触达宽度。
   桌面宽屏（>=860px）显示左侧常驻导航栏 AmDesktopRail 时隐藏抽屉把手，缩窄后自动回退。 */
.drawer-trigger {
  position: fixed;
  z-index: calc(var(--z-drawer) - 1);
  left: 0;
  top: 50%;
  transform: translateY(-50%);
  width: 44px;
  height: 54px;
  cursor: pointer;
}
@media (min-width: 860px) {
  :global(.am-shell--rail) .drawer-trigger {
    display: none;
  }
}

.drawer-trigger span {
  display: grid;
  place-items: center;
  width: 26px;
  height: 100%;
  border: 1px solid rgba(255, 215, 0, 0.45);
  border-left: none;
  border-radius: 0 8px 8px 0;
  color: var(--gold);
  background: rgba(10, 10, 10, 0.82);
  box-shadow: var(--glow-card);
}

.drawer-mask {
  position: fixed;
  inset: 0;
  z-index: var(--z-drawer);
  background: rgba(0, 0, 0, 0.62);
  overflow: hidden;
}

.drawer {
  width: min(78vw, 280px);
  height: 100%;
  padding: env(safe-area-inset-top) 0 env(safe-area-inset-bottom) env(safe-area-inset-left);
  overflow-y: auto;
  overscroll-behavior: contain;
  border-right: 1px solid var(--gold-lo);
  background: linear-gradient(var(--surface-card), var(--bg-bar));
  box-shadow: 8px 0 32px rgba(0, 0, 0, 0.6);
}

.drawer__header {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 14px 10px 14px 22px;
  margin-bottom: 12px;
  border-bottom: 1px solid var(--line-gold);
}

.drawer__brand {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
  min-height: 44px;
  color: var(--gold);
  font: 600 18px var(--font-sans);
  letter-spacing: 0.04em;
  cursor: pointer;
}

.drawer__brand span {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}

.drawer__logo {
  flex-shrink: 0;
  width: 36px;
  height: 36px;
  object-fit: contain;
  filter: drop-shadow(0 0 4px rgba(255, 215, 0, 0.2));
}

.drawer__close {
  display: grid;
  place-items: center;
  flex-shrink: 0;
  width: 44px;
  height: 44px;
  margin-left: auto;
  color: var(--text);
  cursor: pointer;
}

.drawer__item {
  display: flex;
  align-items: center;
  gap: 16px;
  width: 100%;
  min-height: 64px;
  padding: 10px 22px;
  color: var(--text-2);
  cursor: pointer;
  outline-offset: -3px;
}

.drawer__caption {
  margin-left: auto;
  font: 10px var(--font-mono);
  letter-spacing: var(--ls-hud);
}

.drawer__icon {
  width: 24px;
  height: 24px;
  object-fit: contain;
  filter: grayscale(1) brightness(0.8);
}

.drawer__item[aria-current="page"] {
  color: var(--gold);
  background: linear-gradient(90deg, rgba(255, 215, 0, 0.12), transparent);
  box-shadow: inset 3px 0 var(--gold);
}

.drawer__item[aria-current="page"] .drawer__icon {
  filter: brightness(1.15) drop-shadow(0 0 5px rgba(255, 215, 0, 0.55));
}

.drawer__item:not([aria-current]):is(:hover, :active) {
  color: var(--text);
}

.drawer__item:hover,
.drawer__item:active,
.drawer__brand:hover,
.drawer__brand:active,
.drawer__close:hover,
.drawer__close:active,
.drawer-trigger:hover span,
.drawer-trigger:active span {
  background-color: var(--line-gold);
}

.drawer-enter-active,
.drawer-leave-active {
  transition: opacity var(--t-med) ease;
}

.drawer-enter-active .drawer,
.drawer-leave-active .drawer {
  transition: transform var(--t-med) ease;
}

.drawer-enter-from,
.drawer-leave-to {
  opacity: 0;
}

.drawer-enter-from .drawer,
.drawer-leave-to .drawer {
  transform: translateX(-100%);
}

@media (prefers-reduced-motion: reduce) {
  .drawer-enter-active,
  .drawer-leave-active,
  .drawer-enter-active .drawer,
  .drawer-leave-active .drawer {
    transition: none;
    transform: none;
  }
}
</style>
