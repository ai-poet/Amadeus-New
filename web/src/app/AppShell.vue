<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { AmBootLogo, AmDialog, AmToast } from '@/app/components/am';
import { activeToolConfirm, settleToolConfirm } from '@/app/services/mcp/toolConfirm';
import { syncStandbyService } from '@/app/platform/audioBackground';
import { consumePendingCall, onIncomingCall, type IncomingCall } from '@/app/platform/fullScreenCall';
import { deviceProfile, onAppStateChange } from '@/app/platform/native';
import { hideSplash } from '@/app/platform/navigation';
import { markNativeVersionNotified, runStartupUpdateCheck } from '@/app/platform/ota';
import { getPrefs } from '@/app/platform/prefs';
import { stageBus } from '@/app/stage/bus';
import { toast } from '@/app/platform/feedback';
import { navigateToPath, onNativeNavigate } from '@/app/platform/nsgoNavigate';
import { isNsgoHost, onNsgoEvent } from '@/app/platform/nsgo';
import { initBarStyle } from '@/app/platform/themeColor';
import { migrateLegacyChat } from '@/app/services/chat/legacyChatMigration';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmDeviceStore } from '@/app/stores/device';
import { useAmSkinStore } from '@/app/stores/skin';

/**
 * 路由外壳。这里自己不加 padding；安全区由 tokens.css 里 body 上的
 * env(safe-area-inset-*) 全局兜底 —— 各屏并没有自理，别在 view 里再叠一层。
 *
 * 这里还负责三件只该做一次的事：状态栏配色、来电接管、更新检查。
 * 放在 App 而不是 main.ts，是因为它们都要用 router。
 */
const router = useRouter();
const cleanups: Array<() => void> = [];
const auth = useAmAuthStore();
const device = useAmDeviceStore();
const skin = useAmSkinStore();

// 等正常登录和角色加载完成，不为迁移发起网络请求或阻塞启动。
watch([() => auth.isLoggedIn && auth.userId, () => device.activeAgentId], ([userId, agentId]) => {
  if (userId && agentId) void migrateLegacyChat(userId, agentId);
}, { immediate: true });

// 登录后拉取一次皮肤配置；登出后恢复默认皮肤
watch(() => auth.isLoggedIn, (loggedIn) => {
  if (loggedIn) void skin.load();
  else skin.resetToDefault();
});

/**
 * 开机动画只在冷启动放一次。
 *
 * 用 sessionStorage 而不是 ref 常量：重载 WebView 后不重复展示开机画面，
 * 那不是新的一次启动，不该再播一遍。
 */
const BOOT_KEY = 'amadeus.bootPlayed';
const showBoot = ref(!sessionStorage.getItem(BOOT_KEY));
if (showBoot.value) sessionStorage.setItem(BOOT_KEY, '1');

function goToCall(call: IncomingCall) {
  void router.push({
    name: 'call',
    query: { message: call.message, source: call.source, alarmId: call.alarmId },
  });
}

onMounted(() => {
  void initBarStyle();

  // 冷启动被来电拉起：原生把 Intent 暂存着，这里主动取
  void consumePendingCall().then((call) => {
    if (call) goToCall(call);
  });
  // 已在前台时又来一通，走事件
  cleanups.push(onIncomingCall(goToCall));

  // 原生导航（通知点击 / 托盘「提醒」）：壳在 WebView 里派发 amadeus:navigate。
  // 页面可能还没 mounted（启动期点通知），nsgoNavigate 会暂存并在 router ready 后重放。
  cleanups.push(
    onNativeNavigate((path) => {
      void navigateToPath(router, path);
    }),
  );

  // 提醒通知未能送达（系统拒绝 / 通知服务不可用 / 补发窗口过期）：壳只推一个不含内容的失效信号，
  // 这里给用户一次性提示（§5.1 兜底），并节流去重避免连续失败时刷屏。
  if (isNsgoHost()) {
    let lastFailedToastAt = 0;
    cleanups.push(
      onNsgoEvent('reminder.deliveryFailed', () => {
        const now = Date.now();
        if (now - lastFailedToastAt < 10_000) return;
        lastFailedToastAt = now;
        toast('有一条提醒的通知没能弹出，请检查系统通知设置', 'error', 5000);
      }),
    );
  }

  // 跟随时间的场景推进。放在这里而不是舞台屏：切到别的 Tab 再回来时
  // 时段也该是对的，而不是停在离开那一刻
  stageBus.startAutoTick();
  cleanups.push(() => stageBus.stopAutoTick());

  // 启动拉一次皮肤配置；切后台回到前台再拉一次（不轮询）
  if (auth.isLoggedIn) void skin.load();
  const onVisibilityChange = () => {
    if (document.visibilityState === 'visible' && auth.isLoggedIn) {
      void skin.load();
    }
  };
  document.addEventListener('visibilitychange', onVisibilityChange);
  cleanups.push(() => document.removeEventListener('visibilitychange', onVisibilityChange));

  // 进后台时会话会被系统掐断，回前台要让 store 有机会自愈
  cleanups.push(
    onAppStateChange((active) => {
      // 后台里跑定时器没意义，回前台时立刻对齐一次时段
      if (active) stageBus.startAutoTick();
      else stageBus.stopAutoTick();
      if (active && stageBus.scene.mode === 'auto') stageBus.useAutoTime();
      if (active && auth.isLoggedIn) void skin.load();
      // standby 前台服务只能在可见状态启动（Android 15），所以对齐动作
      // 放在每次回前台，被系统杀掉后也能自愈
      if (active && getPrefs().persistentNotification) void syncStandbyService(true);
      window.dispatchEvent(new CustomEvent('amadeus:appstate', { detail: { active } }));
    }),
  );

  // 冷启动时同样对齐一次
  if (getPrefs().persistentNotification) void syncStandbyService(true);

  // 首屏已经可看，可以收起启动图了
  void hideSplash();

  // 更新检查不阻塞任何东西，失败也只记录不打扰
  void (async () => {
    try {
      const { identifier } = await deviceProfile();
      const { bundle, nativeUpdate } = await runStartupUpdateCheck(identifier);
      if (bundle?.applied && !bundle.immediate) {
        toast('已下载新版本，下次启动生效', 'info');
      }
      if (nativeUpdate) {
        toast(`有新版本 ${nativeUpdate.versionName}，可在「我的 - 设置」里更新`, 'info', 4000);
        // 标记已提示，否则每次冷启动都弹同一条
        markNativeVersionNotified(nativeUpdate.versionCode);
      }
    } catch (e) {
      console.warn('[app] 更新检查失败', e);
    }
  })();
});

onUnmounted(() => {
  cleanups.forEach((fn) => fn());
});
</script>

<template>
  <RouterView v-slot="{ Component }">
    <!--
      out-in 页面转场：懒加载页首次进入时 chunk 还在路上，会闪一帧白，
      让旧页先淡出正好把这段空窗遮住一半 —— 观感立刻不一样。
      120ms 贴着 --t-fast，慢了会让切 Tab 显得迟钝。
    -->
    <Transition name="page" mode="out-in">
      <component :is="Component" />
    </Transition>
  </RouterView>
  <!--
    盖在最上层而不是挡住渲染：下面的路由照常加载，
    动画播完就撤 —— 开场动画不该让启动变慢，只该让它好看
  -->
  <AmBootLogo v-if="showBoot" @done="showBoot = false" />
  <AmToast />
  <!-- confirm:true 工具（拨号/剪贴板/定位/删闹钟）的逐次确认弹窗：
       挂在 App 级，无论用户此刻在哪一屏都拦得住 -->
  <AmDialog
    :open="!!activeToolConfirm"
    :title="activeToolConfirm?.title ?? ''"
    :message="activeToolConfirm?.message ?? ''"
    confirm-text="允许"
    cancel-text="拒绝"
    danger
    @confirm="settleToolConfirm(true)"
    @cancel="settleToolConfirm(false)"
  />
</template>

<style scoped>
/* 进场轻微右移入、出场原地淡出：位移只给进场，双向都动会显得晃。
   时长不用 var(--t-fast)（0.15s）而是压到 0.12s：转场叠加在路由切换上，
   任何多余的等待都会被感知成「卡」。reduced-motion 由 tokens.css 全局兜底 */
.page-enter-active,
.page-leave-active {
  transition: opacity 0.12s ease, transform 0.12s ease;
}
.page-enter-from {
  opacity: 0;
  transform: translateX(8px);
}
.page-leave-to {
  opacity: 0;
}
</style>
