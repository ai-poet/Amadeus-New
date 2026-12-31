<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import RineChatPanel from '@/app/components/chat/RineChatPanel.vue';
import { requestDialogInputFocus } from '@/app/platform/nsgoDesktopBridge';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';

/**
 * 桌宠透明小组件的「对话态」专页（#/pet-chat）。
 *
 * 透明小窗右侧原生按钮把小组件从「立绘态」切到「对话态」时，Go 侧把这扇小窗
 * 的 core.WebView 指到本页（手机竖屏宽度 ~380×520），本页铺满复用 RINE 聊天
 * 面板（气泡/输入/会话切换/清空），再点右侧按钮由 Go 侧切回立绘层。
 *
 * 复用规则：
 * - 连接仍是 chat store 的同一会话（App 级），主窗口/桌宠发出去的是同一条链路；
 * - 不放返回按钮与底部导航（foreign 小窗没有路由栈），也不渲染 AmNavDrawer；
 * - 任何尺寸下都按窄屏排版（compact）。
 */
const auth = useAmAuthStore();
const chat = useAmChatStore();
const panelRef = ref<InstanceType<typeof RineChatPanel> | null>(null);
const ready = ref(false);

const needsLogin = computed(() => !auth.isLoggedIn);
const blocked = computed(() => chat.authBlocked && !chat.isConnected);
/**
 * 小窗是独立的 WebView，页面一打开就要有会话：AppShell 在 nsgo 宿主里只对
 * chat / history 自动补 ensureSession，这里自己补（锁屏/弹窗没登录时跳过）。
 */
if (auth.isLoggedIn && !blocked.value) void chat.ensureSession().catch(() => {});

/** 把焦点交给输入框（连接就绪后输入框才解除 disabled）。 */
function focusPanelInput() {
  requestDialogInputFocus();
  panelRef.value?.focusInput();
}

async function connectIfNeeded() {
  if (!auth.isLoggedIn) return;
  if (!chat.isConnected) {
    await chat.ensureSession().catch(() => {});
  }
  if (chat.isConnected) focusPanelInput();
}

// 连接就绪那一刻输入框才可用：补一次聚焦（放顶层让 Vue 卸载时自动释放 watcher）。
watch(
  () => chat.isConnected,
  (connected) => {
    if (ready.value && connected) focusPanelInput();
  },
);

onMounted(() => {
  // 必须保留 data-am-app，确保全套 Amadeus 暗金设计令牌、按钮重置与 100% 视口布局生效
  document.documentElement.setAttribute('data-am-app', '');
  document.documentElement.setAttribute('data-pet-chat', '');
  ready.value = true;
  void connectIfNeeded();
  if (chat.isConnected) focusPanelInput();
});

onBeforeUnmount(() => {
  document.documentElement.removeAttribute('data-pet-chat');
});
</script>

<template>
  <div class="petchat">
    <RineChatPanel v-if="!needsLogin && !blocked" ref="panelRef" compact class="petchat__panel" />
    <div v-else class="petchat__gate">
      <p class="petchat__gate-title">{{ needsLogin ? '还没登录' : '当前模型密钥未通过鉴权' }}</p>
      <p class="petchat__gate-text">
        {{ needsLogin
          ? '主窗口里登录或配置好模型后，再回到这里和红莉栖聊天。'
          : '到主窗口的「连接与模型」里换一把有效的 API Key，然后在这里重新打开对话。' }}
      </p>
      <button v-if="blocked" type="button" class="petchat__gate-btn" @click="chat.reconnect()">
        重试连接
      </button>
      <p class="petchat__gate-hint">（主窗口的「连接与模型」页改完密钥会自动恢复）</p>
    </div>
  </div>
</template>

<style scoped>
.petchat {
  width: 100%;
  height: 100%;
  max-height: 100%;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border-radius: 14px;
  border: 1px solid rgba(255, 215, 0, 0.36);
  background: #0a090e;
  box-shadow: inset 0 1px 0 rgba(255, 215, 0, 0.14);
  box-sizing: border-box;
}
.petchat__panel {
  flex: 1 1 0;
  min-width: 0;
  min-height: 0;
  width: 100%;
  height: 100%;
}
.petchat__gate {
  flex: 1 1 0;
  min-height: 0;
  height: 100%;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 24px;
  text-align: center;
}
.petchat__gate-title {
  margin: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--gold);
}
.petchat__gate-text {
  margin: 0;
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--text-2);
}
.petchat__gate-hint {
  margin: 0;
  font-size: 11px;
  color: var(--text-3);
}
.petchat__gate-btn {
  margin-top: 6px;
  min-height: 36px;
  padding: 0 18px;
  border: 1px solid var(--gold);
  border-radius: var(--r-pill);
  background: rgba(255, 215, 0, 0.08);
  color: var(--gold);
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
}
</style>
