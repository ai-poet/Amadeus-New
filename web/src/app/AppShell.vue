<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmBootLogo, AmDesktopRail, AmDialog, AmToast } from '@/app/components/am';
import EasterEggGalleryModal from '@/app/components/am/EasterEggGalleryModal.vue';
import WindowTransitionOverlay from '@/app/components/WindowTransitionOverlay.vue';
import { activeToolConfirm, settleToolConfirm } from '@/app/services/mcp/toolConfirm';
import { downloadAndInstall, onNativeUpdateStatus } from '@/app/platform/appUpdate';
import sha256 from 'crypto-js/sha256';
import { activityOwner, bindProfile, profilePort } from '@/app/platform/profile';
import { innerOsBus } from '@/app/services/chat/innerOs';
import { clearRecallSources } from '@/app/services/memory/recallSources';
import { archiveOwner, connectArchive, refreshArchive } from '@/app/services/memory/localMemory';
import { resetMemoryPolicy } from '@/app/services/memory/modelContext';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';
import { callAfterglow, normalizeCallSource, recordMissedCall, missedCalls } from '@/app/services/call/callExperience';
import { projectionSubject, requestOutgoingCall, cancelCallEntry, matchesCall, revokeProjection, acceptProjection, answerQuote, bindQuotes, clearQuotes, publishSubtitle, quote, subjectGeneration, type QuoteProjection } from '@/app/platform/quoteProjection';
import { stopWebMedia } from '@/app/platform/mediaLease';
import { syncStandbyService } from '@/app/platform/audioBackground';
import { attachContacts, contactEvent, contactConnected } from '@/app/platform/contacts';
import { syncAppointment, takeAppointmentSession, type Occurrence } from '@/app/platform/nativeAlarm';
import { consumePendingCall, onIncomingCall, type IncomingCall } from '@/app/platform/fullScreenCall';
import { deviceProfile, onAppStateChange } from '@/app/platform/native';
import { hideSplash } from '@/app/platform/navigation';
import {
  markNativeVersionNotified,
  nativeUpdateNotificationKey,
  nativeVersionFromStatus,
  runStartupUpdateCheck,
  wasNativeVersionNotified,
  type NativeVersion,
} from '@/app/platform/ota';
import { diaryRevision } from '@/app/services/diary/dailyDiary';
import { notebookRevision } from '@/app/services/notebook/promiseBook';
import { localDay } from '@/app/stores/companion';
import { getPrefs, onPrefsChange } from '@/app/platform/prefs';
import { setEasterEggCallActive } from '@/app/services/easterEgg';
import { stageBus } from '@/app/stage/bus';
import { onBridgeNotice } from '@/app/platform/bridgeV2';
import { toast } from '@/app/platform/feedback';
import { ackNativeNavigate, navigateToPath, onNativeNavigate } from '@/app/platform/nsgoNavigate';
import {
  ackMobileScreenLook,
  stopMobileScreenSession,
  consumePendingLookFrame,
  onMobileLookFrame,
  onNsgoEvent,
  onVideoWatchThreshold,
  setCallPipState,
  showDesktopPetBubble,
  signalBridgeReady,
  syncStageState,
} from '@/app/platform/nsgo';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { mobileLookStopGeneration } from '@/app/platform/nsgoMobileBridge';
import { createMobileLookFrameDeduper, runMobileLookFrameInChat } from '@/app/platform/mobileVideoWatch';
import {
  attachNsgoFileDropBridge,
  attachNsgoSceneSyncBridge,
  fileDragActive,
  playPetGestureMotion,
  requestDialogInputFocus,
  runPetSendText,
  runPetStartRealtime,
  clearStageCallNotice,
  clearStageReminderNotice,
  setStageCallNotice,
  stageCallNotice,
  setStageReminderNotice,
  type PetQuickActionPayload,
} from '@/app/platform/nsgoDesktopBridge';
import {
  activeBackendState,
  onBackendChanged,
  reconcileAuthForBackendSwitch,
} from '@/app/platform/nsgoProviders';
import { initBarStyle } from '@/app/platform/themeColor';
import { migrateLegacyChat } from '@/app/services/chat/legacyChatMigration';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmDeviceStore } from '@/app/stores/device';
import { useAmSkinStore } from '@/app/stores/skin';
import {
  attachHandTrackingCoordinator,
  setHandTrackingRoute,
  setHandTrackingBusy,
} from '@/app/composables/useHandTracking';
import { attachFocusCompanionCoordinator } from '@/app/views/chat/stageFocus';
import { markBootLogoActive, markFreshLoginEntry } from '@/app/views/chat/stageClipTriggers';
import type { SkinId } from '@/app/stage';

const route = useRoute();
const router = useRouter();
const cleanups: Array<() => void> = [];
const auth = useAmAuthStore();
const chat = useAmChatStore();
const device = useAmDeviceStore();
const skin = useAmSkinStore();
const caps = usePlatformCapabilities();

const startupUpdate = ref<NativeVersion | null>(null);
const startupUpdating = ref(false);
const startupUpdateProgress = ref('');

const startupUpdateTitle = computed(() => {
  const ver = startupUpdate.value;
  if (!ver) return '';
  return ver.ready ? `新版本 ${ver.versionName} 已下载完成` : `发现新版本 ${ver.versionName}`;
});

const startupUpdateConfirmText = computed(() => {
  const ver = startupUpdate.value;
  if (!ver) return '立即更新';
  if (startupUpdating.value) return startupUpdateProgress.value || '更新中…';
  if (ver.restart) return '立即重启更新';
  if (ver.ready) return caps.value.isDesktop ? '立即安装并重启' : '立即安装';
  if (ver.canInstall === false) return caps.value.isIOS ? '前往 App Store' : '打开下载页';
  return ver.fileSize ? `立即更新（${ver.fileSize}）` : '立即更新';
});

function offerStartupUpdate(ver: NativeVersion | null) {
  if (!ver) return;
  const key = nativeUpdateNotificationKey(ver);
  if (key && wasNativeVersionNotified(key)) return;
  if (startupUpdate.value || startupUpdating.value) return;
  startupUpdate.value = ver;
}

function dismissStartupUpdate() {
  if (startupUpdating.value) return;
  const ver = startupUpdate.value;
  if (ver) {
    const key = nativeUpdateNotificationKey(ver);
    if (key) markNativeVersionNotified(key);
  }
  startupUpdate.value = null;
}

async function confirmStartupUpdate() {
  const ver = startupUpdate.value;
  if (!ver || startupUpdating.value) return;
  const key = nativeUpdateNotificationKey(ver);
  if (key) markNativeVersionNotified(key);
  startupUpdating.value = true;
  startupUpdateProgress.value = ver.canInstall === false ? '正在打开…' : '准备下载…';
  try {
    const done = await downloadAndInstall(ver, (stage, p) => {
      if (stage === 'downloading' && p) startupUpdateProgress.value = `下载中 ${p.percent}%`;
      else if (stage === 'installing') startupUpdateProgress.value = caps.value.isDesktop ? '准备重启…' : '调起安装器…';
      else if (stage === 'restart') startupUpdateProgress.value = '正在重启…';
    });
    startupUpdate.value = null;
    if (!done) {
      toast('请允许安装应用更新后，前往「我的 - 设置 - 应用版本」继续更新', 'info', 4500);
    } else if (ver.canInstall === false) {
      toast(caps.value.isIOS ? '已打开 App Store 更新页' : '已打开下载页', 'info');
    } else if (caps.value.isDesktop) {
      toast('更新已准备就绪，正在重启以完成安装…', 'success', 4000);
    } else {
      toast('已调起系统安装器，请按提示完成更新', 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新失败，可稍后在设置中重试', 'error', 4500);
    startupUpdate.value = null;
  } finally {
    startupUpdating.value = false;
    startupUpdateProgress.value = '';
  }
}

const isWideViewport = ref(typeof window !== 'undefined' ? window.innerWidth >= 860 : false);
const HIDE_RAIL_ROUTES = new Set(['login', 'register', 'retrieve-password', 'permissions', 'call', 'voice', 'vision', 'lock', 'pet-chat']);
const showDesktopRail = computed(
  () => isWideViewport.value && !HIDE_RAIL_ROUTES.has(String(route.name ?? '')),
);

watch([() => auth.isLoggedIn && auth.userId, () => device.activeAgentId], ([userId, agentId]) => {
  if (userId && agentId) void migrateLegacyChat(userId, agentId);
}, { immediate: true });

watch(() => auth.isLoggedIn, (loggedIn, prevLoggedIn) => {
  if (loggedIn) {
    if (prevLoggedIn === false) markFreshLoginEntry();
    void skin.load();
  } else {
    if (chat.isConnected || chat.sessionId) void chat.disconnect();
    skin.resetToDefault();
  }
});

watch(
  () => String(route.name ?? ''),
  (name, previous) => {
    if (previous) void chat.cancelRecording();
    if (previous && name !== 'voice' && name !== 'vision') cancelCallEntry();
    setHandTrackingRoute(name);
  },
  { immediate: true },
);

const BOOT_KEY = 'amadeus.bootPlayed';
const isPetChatBoot =
  typeof window !== 'undefined' &&
  (window.location.search.includes('pet=1') || window.location.hash.includes('/pet-chat'));
const showBoot = ref(!isPetChatBoot && !sessionStorage.getItem(BOOT_KEY));
if (showBoot.value) sessionStorage.setItem(BOOT_KEY, '1');
markBootLogoActive(showBoot.value);

function onBootLogoDone() {
  showBoot.value = false;
  markBootLogoActive(false);
}

const account = computed(() => auth.isLoggedIn && auth.userId && device.activeAgentId
  ? JSON.stringify([activeBackendState.mode, activeBackendState.profileId, auth.userId, device.activeAgentId]) : '');
if (isPetChatBoot) {
  void connectArchive();
} else {
  const companion = useCompanionStore();
  cleanups.push(onNsgoEvent('companion.changed', () => { void companion.refresh(); }),
    onNsgoEvent('archive.changed', () => { void refreshArchive(); }));
  watch(account, id => {
    activityOwner.value = id ? sha256(id).toString() : '';
    resetMemoryPolicy();
    void connectArchive();
    void bindProfile(!!id && activeBackendState.mode === 'local' && auth.userId === 'local' && device.activeAgentId === 'local').then(() => {
      if (account.value === id && profilePort.value) void connectArchive(profilePort.value);
    }).catch(() => {});
  }, { immediate: true, flush: 'sync' });
}
let boundAt = Date.now();
let lookGeneration = 0;
watch([account, () => auth.expireAt], ([id, expires], old) => {
  if (isPetChatBoot) return;
  boundAt = Date.now();
  if (old?.[0] && old[0] !== id) {
    lookGeneration++;
    if (caps.value.mobileScreenCaptureL1) void stopMobileScreenSession().catch(() => {});
    stopWebMedia();
    void chat.disconnect(true);
    chat.messages = [];
  }
  bindQuotes(id, expires);
}, { immediate: true, flush: 'sync' });

// 记录变化先清掉旧卡片。新摘要只在手动刷新时发送。
function invalidateTodayWidget() {
  const stateSubject = projectionSubject();
  if (caps.value.mobileHomeWidget && stateSubject) {
    syncStageState({ stateSubject, summaryDay: localDay(new Date()), dailySummary: '', todoCount: 0 });
  }
}
watch([diaryRevision, notebookRevision], invalidateTodayWidget);

// 只同步本轮发生过交谈的信号，时间由宿主记录，避免把历史回填当作刚聊天。
watch(() => [chat.messages.at(-1), chat.messages.at(-1)?.pending] as const, ([m]) => {
  const stateSubject = projectionSubject();
  if (!isPetChatBoot && stateSubject && m && !m.screenLook && !m.hydrated && m.at >= boundAt &&
      (m.role === 'user' || m.role === 'assistant')) {
    syncStageState({ stateSubject, chatActivity: true });
  }
});
watch(() => [chat.lastAssistant?.id, chat.lastAssistant?.text, chat.lastAssistant?.pending], () => {
  if (isPetChatBoot) return;
  const m = chat.lastAssistant;
  if (!m || m.screenLook || m.hydrated || m.at < boundAt || chat.chatAgentId !== device.activeAgentId) {
    if (quote.value?.kind === 'subtitle') clearQuotes();
    return;
  }
  if (!m.pending) publishSubtitle(m.id, m.text, m.at);
});
// 仅新来电重建响铃页。接听或拒接清投影时，原页仍需完成自己的交接。
const incomingViewKey = ref(0);
watch(quote, (current, previous) => {
  // 投影自带到期定时器，通常先于舞台倒计时清卡。只结算确实展示过且自然到期的来电。
  if (!current && previous?.kind === 'call' && stageCallNotice.value && previous.expiresAt <= Date.now()) {
    recordMissedCall({ occurrenceId: previous.occurrenceId, source: 'amadeus' },
      id => recordActivity('missed', 'call-' + id));
  }
  if (current?.kind === 'call') {
    // 到达较晚的主动来电不能抢走已在进行中的通话或录音。
    if (chat.realtimeCall || chat.recording || chat.capturePending || route.name === 'voice') {
      clearQuotes();
      return;
    }
    incomingViewKey.value++;
    callAfterglow.dismiss();
    void chat.interruptVoice();
    stopWebMedia();
  }
  clearStageCallNotice();
  clearStageReminderNotice();
  // Only pet.callNotice opens the foreground card. A projected lock-screen call stays on its chosen surface.
}, { flush: 'sync' });
watch(subjectGeneration, () => {
  clearStageReminderNotice();
  clearStageCallNotice();
  innerOsBus.reset();
  missedCalls.value = [];
  callAfterglow.dismiss();
}, { flush: 'sync' });
watch(archiveOwner, clearRecallSources, { flush: 'sync' });
let appointment: (Occurrence & { expiresAt: number }) | undefined;
watch(subjectGeneration, () => { appointment = undefined; });
watch(() => chat.realtimeCall && chat.recording && chat.isConnected, connected => {
  if (!connected) return;
  contactConnected();
  if (appointment && appointment.expiresAt > Date.now()) {
    const { occurrenceId, invitationId, actionId } = appointment;
    void syncAppointment('connected', { occurrenceId, invitationId, actionId }).catch(() => {});
    appointment = undefined;
  }
});
const pendingCalls = ref(0);
watch(() => pendingCalls.value > 0 || !!stageCallNotice.value || chat.realtimeCall ||
  route.name === 'call' || route.name === 'voice', setEasterEggCallActive,
  { flush: 'sync', immediate: true });
cleanups.push(() => setEasterEggCallActive(false));

async function goToCall(call: IncomingCall) {
  if (pendingCalls.value || chat.realtimeCall || chat.recording || chat.capturePending) return;
  pendingCalls.value++;
  try {
    if (call.appointment) {
      const owner = subjectGeneration.value;
      const session = takeAppointmentSession(call.appointment);
      if (session) await chat.returnToAppointment(session).catch(() => {
        if (owner === subjectGeneration.value) toast('原会话暂时无法连接，已返回聊天', 'error');
      });
      if (owner !== subjectGeneration.value || call.appointment.expiresAt <= Date.now()) return;
      appointment = call.appointment;
      await router.replace({ name: 'chat' });
      return;
    }
    if (call.answered) {
      // H5: 原生锁屏页已点「接听 CONNECT」，直达通话页避免二次响铃。
      await router.replace({ name: 'voice', query: { from: 'call' } });
      return;
    }
    await router.push({
      name: 'call',
      query: { source: normalizeCallSource(call.source).source },
    });
  } finally {
    pendingCalls.value--;
  }
}

onMounted(() => {
  cleanups.push(onBridgeNotice(message => toast(message,'info',4500)));
  void initBarStyle();

  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    const mq = window.matchMedia('(min-width: 860px)');
    isWideViewport.value = mq.matches;
    const onMq = (e: MediaQueryListEvent) => { isWideViewport.value = e.matches; };
    mq.addEventListener('change', onMq);
    cleanups.push(() => mq.removeEventListener('change', onMq));
  }

  // Desktop keyboard shortcuts (Mod+, -> settings, Mod+Shift+M -> providers)
  if (typeof window !== 'undefined' && caps.value.desktopRailShortcuts) {
    const onKeydown = (e: KeyboardEvent) => {
      const mod = e.metaKey || e.ctrlKey;
      if (!mod) return;
      if (e.key === ',' && !e.shiftKey && !e.altKey) {
        e.preventDefault();
        void router.push({ name: 'settings' });
      } else if (e.shiftKey && e.key.toLowerCase() === 'm' && caps.value.localProviders) {
        e.preventDefault();
        void router.push({ name: 'providers' });
      }
    };
    window.addEventListener('keydown', onKeydown);
    cleanups.push(() => window.removeEventListener('keydown', onKeydown));
  }

  const takeCall = () => {
    if (!isPetChatBoot) void consumePendingCall().then(call => { if (call) void goToCall(call); });
  };
  if (!isPetChatBoot) {
    cleanups.push(attachContacts(chat));
    cleanups.push(watch(subjectGeneration, takeCall));
    takeCall();
  }
  cleanups.push(onIncomingCall(goToCall));

  let blockVoiceNavUntil = 0;
  let overlaySendPendingUntil = 0;

  cleanups.push(
    onNativeNavigate((path) => {
      if (path === '/chat') takeCall();
      if (path === '/voice' && Date.now() < blockVoiceNavUntil && !activeBackendState.supportsVoiceInput) {
        ackNativeNavigate(path);
        return;
      }
      void navigateToPath(router, path);
    }),
  );

  if (caps.value.inNsgo) {
    let backendGeneration = 0;
    cleanups.push(() => { backendGeneration++; });
    let lastFailedToastAt = 0;
    cleanups.push(
      onNsgoEvent('reminder.deliveryFailed', () => {
        const now = Date.now();
        if (now - lastFailedToastAt < 10_000) return;
        lastFailedToastAt = now;
        toast('有一条提醒的通知没能弹出，请检查系统通知设置', 'error', 5000);
      }),
    );

    cleanups.push(
      onNsgoEvent<QuoteProjection>('quote.changed', acceptProjection),
      onNsgoEvent<QuoteProjection>('quote.revoked', revokeProjection),
      onNsgoEvent<QuoteProjection>('quote.answered', ev => {
        const q = quote.value;
        if (!chat.realtimeCall && !chat.recording && matchesCall(ev, q) && answerQuote(q)) contactEvent('accepted', q);
      }),
      onNsgoEvent<{ projection?: QuoteProjection }>('reminder.stageNotice', (ev) => {
        if (!ev || typeof ev !== 'object') return;
        if (!ev.projection || ev.projection.kind !== 'reminder' || ev.projection.occurrenceId !== quote.value?.occurrenceId || ev.projection.revision !== quote.value.revision || ev.projection.subject !== quote.value.subject) return;
        setStageReminderNotice({ text: quote.value.text });
        if (route.name !== 'chat') {
          void router.push({ name: 'chat' });
        }
      }),
    );

    // 2-1 她主动来电：舞台来电卡片（点通知已由 Go 侧 navigateTo('/') 到舞台；
    // 应用在前台时只推这张卡，不弹系统通知）。
    cleanups.push(
      onNsgoEvent<{ projection?: QuoteProjection }>('pet.callNotice', (ev) => {
        if (!ev || typeof ev !== 'object') return;
        if (!ev.projection || ev.projection.kind !== 'call' || ev.projection.occurrenceId !== quote.value?.occurrenceId || ev.projection.revision !== quote.value.revision || ev.projection.subject !== quote.value.subject) return;
        if (chat.realtimeCall || chat.recording || chat.capturePending || !matchesCall(ev.projection, quote.value)) return;
        const reason = 'reason' in ev && typeof ev.reason === 'string' ? ev.reason.trim() : '';
        if (reason && !quote.value.redacted && !ev.projection.redacted && quote.value.text !== '有一通来电') {
          setStageCallNotice({ text: quote.value.text, reason });
        } else {
          setStageCallNotice({ text: quote.value.text });
        }
        if (route.name !== 'chat') {
          void router.push({ name: 'chat' });
        }
      }),
    );

    cleanups.push(
      onNsgoEvent('dialog.focusInput', () => {
        if (route.name !== 'chat' && route.name !== 'history') {
          void router.push({ name: 'chat' }).then(() => {
            requestDialogInputFocus();
          });
          return;
        }
        requestDialogInputFocus();
      }),
    );

    // File drag-and-drop bridge for desktop
    if (caps.value.desktopFileDrop) {
      cleanups.push(attachNsgoFileDropBridge());
    }

    // Keep desktop pet background synced with stageBus.scene across all routes
    if (caps.value.desktopPetWindow) {
      cleanups.push(attachNsgoSceneSyncBridge());
    }

    // Zero-restart Provider hot-switch sync (for changes triggered externally or replayed on startup)
    cleanups.push(
      onBackendChanged((ev) => {
        // 换了 Provider：旧密钥留下的 401 错误条/鉴权阻断不再适用（R-02 P2）。
        const version = ++backendGeneration;
        const owner = account.value;
        chat.releaseAuthBlock();
        const modeChanged = ev.mode === 'local'
          ? auth.token !== 'local'
          : auth.token === 'local';
        cancelCallEntry();
        stopWebMedia();
        if (!modeChanged && (chat.sessionId || chat.connection !== 'closed')) {
          void chat.disconnect(true).then(() => {
            if (version === backendGeneration && owner === account.value && auth.isLoggedIn) {
              void chat.ensureSession().catch(() => {});
            }
          });
        }
        if (modeChanged) {
          void (async () => {
            await chat.disconnect().catch(() => {});
            if (version !== backendGeneration || owner !== account.value) return;
            const { needsCloudLogin } = reconcileAuthForBackendSwitch(ev.mode, auth);
            device.$reset();
            if (needsCloudLogin && route.name !== 'providers') {
              await router.replace({ name: 'login' });
            } else if (!needsCloudLogin && auth.isLoggedIn) {
              void chat.ensureSession().catch(() => {});
            }
          })();
        }
      }),
    );

    // Keep StageStateHub synced when the user is on non-stage routes (e.g. /settings, /voice, /tools)
    // so Android floating overlay panel receives live replies, speaking status, and errors.
    cleanups.push(
      watch(
        [
          () => String(route.name ?? ''),
          () => chat.emotion,
          () => chat.speaking,
          () => chat.recording,
          () => chat.connection,
          () => chat.lastAssistant?.screenLook ? '' : chat.lastAssistant?.text ?? '',
          () => activeBackendState.profileName,
        ],
        ([routeName, emotion, speaking, recording, connection, sub, backendName]) => {
          if (routeName === 'chat') return;
          if (sub && Date.now() < overlaySendPendingUntil) {
            overlaySendPendingUntil = 0;
          }
          syncStageState({
            expression: emotion || 'neutral',
            speaking,
            recording,
            connection,
            subtitle: sub,
            backendName,
          });
        },
      ),
    );
    cleanups.push(
      watch(
        () => chat.error,
        (err) => {
          if (!err || Date.now() >= overlaySendPendingUntil) return;
          overlaySendPendingUntil = 0;
          void showDesktopPetBubble(err, { emotion: 'error', durationMs: 6000 }).catch(() => {});
        },
      ),
    );

    // Desktop transparent pet & Android floating overlay quick actions (text/voice/realtime/skin/gesture)
    cleanups.push(
      onNsgoEvent<PetQuickActionPayload>('pet.quickAction', (ev) => {
        if (!ev || typeof ev !== 'object') return;
        if (ev.action === 'sendText' && typeof ev.text === 'string' && ev.text.trim()) {
          void runPetSendText(ev.text, ev.source, {
            isLoggedIn: () => auth.isLoggedIn,
            isConnected: () => chat.isConnected,
            ensureSession: () => chat.ensureSession(),
            isSpeaking: () => chat.speaking,
            isAwaitingReply: () => chat.awaitingReply,
            abort: () => chat.abort(),
            sendText: (text) => chat.sendText(text),
            getChatError: () => chat.error,
            toast,
            showPetBubble: showDesktopPetBubble,
            onSent: () => {
              if (ev.source === 'overlay') {
                overlaySendPendingUntil = Date.now() + 15_000;
              }
            },
          });
        } else if (ev.action === 'startRealtime') {
          void runPetStartRealtime({
            isLoggedIn: () => auth.isLoggedIn,
            supportsVoiceInput: () => activeBackendState.supportsVoiceInput,
            currentRouteName: () => String(route.name ?? ''),
            isConnected: () => chat.isConnected,
            ensureSession: () => chat.ensureSession(),
            startRealtimeCall: () => chat.startRealtimeCall(),
            getChatError: () => chat.error,
            pushVoiceRoute: () => { requestOutgoingCall(); return router.push({ name: 'voice' }); },
            toast,
            showPetBubble: showDesktopPetBubble,
            onVoiceUnsupported: () => {
              blockVoiceNavUntil = Date.now() + 2500;
              if (route.name === 'voice') {
                void router.replace({ name: 'chat' });
              }
            },
          });
        } else if (ev.action === 'toggleListen') {
          void (async () => {
            if (!auth.isLoggedIn) return;
            if (!activeBackendState.supportsVoiceInput) {
              toast('当前为纯文本模型，请用快捷输入框打字或切换实时语音模型', 'info', 4000);
              return;
            }
            const sourceRoute = route.fullPath;
            if (!chat.isConnected) await chat.ensureSession().catch(() => {});
            if (!auth.isLoggedIn || chat.realtimeCall || route.fullPath !== sourceRoute) return;
            if (chat.recording) await chat.stopRecording();
            else await chat.startRecording();
          })();
        } else if (ev.action === 'setSkin' && (ev.skin === 'default' || ev.skin === 'christmas')) {
          if (auth.isLoggedIn) {
            void skin.select(ev.skin as SkinId).catch(() => {});
          }
        } else if (ev.action === 'gesture') {
          // 2-3 桌宠手势「摸摸她」/「戳一下」：舞台在显示时播对应动作；
          // 主窗没开或舞台没挂（engine 为 null）静默忽略，绝不报错。
          playPetGestureMotion(ev.gesture);
        }
      }),
    );

    // M2 L0 刷视频提醒：悬浮窗不在时走通知 + 回主 App 后气泡汇总，不静默
    cleanups.push(
      onVideoWatchThreshold((ev) => {
        if (!ev?.text) return;
        if (!ev.deliveredOverlay) {
          toast(ev.text, 'info', 5500);
        }
      }),
    );

    // M2 L1「看看这条」：悬浮窗抓帧后若走 WebView 链路（云端模式或兜底），
    // 直接复用现有发图/防注入/TTS 通道并在回复到达后回推悬浮窗气泡。
    // 使用 requestId 幂等去重，保证 screen.lookFrame 重放与回前台 consumePendingLookFrame()
    // 绝不对同一帧双发互掐（C8）。
    const lookFrameDeduper = createMobileLookFrameDeduper();
    const processMobileLookFrame = (
      frame: Parameters<typeof runMobileLookFrameInChat>[0],
      opts?: { navigateToChat?: boolean },
    ) => {
      if (!frame?.imageBase64) return;
      const reqId = (frame.requestId || '').trim();
      if (!lookFrameDeduper.tryAcquire(reqId)) return;
      if (opts?.navigateToChat && route.name !== 'chat') {
        void router.push({ name: 'chat' });
      }
      const generation = ++lookGeneration;
      const stopToken = mobileLookStopGeneration();
      const owner = subjectGeneration.value;
      void runMobileLookFrameInChat(frame, {
        isCurrent: () => generation === lookGeneration && stopToken === mobileLookStopGeneration() &&
          owner === subjectGeneration.value,
        claimSend: async requestId => (await ackMobileScreenLook({ requestId, status: 'sending' })).ok,
        isLoggedIn: () => auth.isLoggedIn,
        isConnected: () => chat.isConnected,
        ensureSession: () => chat.ensureSession(),
        isSpeaking: () => chat.speaking,
        isAwaitingReply: () => chat.awaitingReply,
        abort: () => chat.abort(),
        sendImage: (dataUrl, prompt) => chat.sendImage(dataUrl, prompt, { screenLook: true }),
        getLastAssistant: () => chat.lastAssistant?.screenLook ? chat.lastAssistant : null,
        getEmotion: () => chat.emotion,
        getError: () => chat.error,
        notify: (text, kind, ms) => toast(text, kind, ms),
      }).finally(() => {
        lookFrameDeduper.markDone(reqId);
      });
    };

    cleanups.push(onNsgoEvent('screen.sessionEnded', () => { lookGeneration++; }));
    cleanups.push(onMobileLookFrame((frame) => processMobileLookFrame(frame)));

    // 启动同步一次用户 callPip 偏好到 Android 宿主，保持 Kotlin pipEnabled 与本地偏好一致（C6）。
    if (caps.value.mobilePip) {
      void setCallPipState({ enabled: getPrefs().callPip }).catch(() => {});
    }

    // 监听 NSGo 原生后台自动下载完成（例如 CheckDaily + automatic_downloads）
    cleanups.push(
      onNativeUpdateStatus((st) => {
        const readyVer = nativeVersionFromStatus(st);
        if (readyVer) offerStartupUpdate(readyVer);
      }),
    );

    // All listeners are registered: signal Go shell to replay buffered startup events.
    void signalBridgeReady();

    cleanups.push(
      onAppStateChange((active) => {
        if (!active || !caps.value.mobileScreenCaptureL1) return;
        const owner = subjectGeneration.value;
        const generation = lookGeneration;
        void consumePendingLookFrame()
          .then((pending) => {
            if (owner !== subjectGeneration.value || generation !== lookGeneration) return;
            if (!pending?.pending || !pending.imageBase64) return;
            processMobileLookFrame(pending, { navigateToChat: true });
          })
          .catch(() => {});
      }),
    );
  }

  // E2 摄像头摸立绘：仅桌面端挂载主 WebView 单路摄像头协调器
  if (caps.value.cameraHandTracking) {
    cleanups.push(watch(() => !!(pendingCalls.value || stageCallNotice.value || quote.value?.kind === 'call' ||
      chat.realtimeCall || chat.recording || chat.capturePending || !account.value),
      setHandTrackingBusy, { immediate: true, flush: 'sync' }));
    cleanups.push(attachHandTrackingCoordinator(String(route.name ?? '')));
  }

  // E3 专注陪伴模式：全局恢复倒计时/统计，并在跨路由期间继续同步不打扰与桌宠气泡。
  cleanups.push(attachFocusCompanionCoordinator());

  stageBus.startAutoTick();
  cleanups.push(() => stageBus.stopAutoTick());

  if (auth.isLoggedIn) void skin.load();
  let keepAlive = getPrefs().keepAlive;
  let diaryEnabled = getPrefs().diary;
  cleanups.push(onPrefsChange((prefs) => {
    if (diaryEnabled && !prefs.diary) invalidateTodayWidget();
    diaryEnabled = prefs.diary;
    if (!prefs.memorySources) clearRecallSources();
    if (!prefs.innerOs) innerOsBus.dismiss();
    if (prefs.keepAlive === keepAlive) return;
    keepAlive = prefs.keepAlive;
    void chat.onKeepAliveChanged();
  }));
  // Seal the capture paths synchronously before a hidden page can suspend.
  const releasePage = () => {
    lookGeneration++;
    cancelCallEntry();
    if (chat.realtimeCall || chat.recording || chat.capturePending) void chat.interruptVoice();
    stopWebMedia();
  };
  cleanups.push(watch(
    () => chat.realtimeCall || chat.recording || chat.capturePending || route.name === 'voice',
    (active, _, cleanup) => {
      if (!active) return;
      const devices = navigator.mediaDevices;
      window.addEventListener('blur', releasePage);
      devices?.addEventListener?.('devicechange', releasePage);
      cleanup(() => {
        window.removeEventListener('blur', releasePage);
        devices?.removeEventListener?.('devicechange', releasePage);
      });
    }, { immediate: true, flush: 'sync' },
  ));
  window.addEventListener('offline', releasePage);
  window.addEventListener('pagehide', releasePage);
  cleanups.push(() => {
    window.removeEventListener('offline', releasePage);
    window.removeEventListener('pagehide', releasePage);
    releasePage();
    if (chat.realtimeCall) void chat.stopRealtimeCall();
    void chat.disconnect(true);
  });

  const onVisibilityChange = () => {
    if (document.visibilityState === 'hidden') releasePage();
    if (document.visibilityState === 'visible' && auth.isLoggedIn) {
      void skin.load();
    }
  };
  document.addEventListener('visibilitychange', onVisibilityChange);
  cleanups.push(() => document.removeEventListener('visibilitychange', onVisibilityChange));

  cleanups.push(
    onAppStateChange((active) => {
      if (active) stageBus.startAutoTick();
      else {
        stageBus.stopAutoTick();
        releasePage();
      }
      if (active && stageBus.scene.mode === 'auto') stageBus.useAutoTime();
      if (active && auth.isLoggedIn) void skin.load();
      if (active && getPrefs().persistentNotification) void syncStandbyService(true);
      window.dispatchEvent(new CustomEvent('amadeus:appstate', { detail: { active } }));
    }),
  );

  if (getPrefs().persistentNotification) void syncStandbyService(true);

  void hideSplash();

  void (async () => {
    try {
      const { identifier } = await deviceProfile();
      const { bundle, nativeUpdate } = await runStartupUpdateCheck(identifier);
      if (bundle?.applied && !bundle.immediate) {
        toast('已下载新版本，下次启动生效', 'info');
      }
      if (nativeUpdate) {
        offerStartupUpdate(nativeUpdate);
      }
    } catch (e) {
      console.warn('[app] 更新检查失败', e);
    }
  })();
});

onUnmounted(() => {
  if (!isPetChatBoot) bindQuotes('', 0);
  cleanups.forEach((fn) => fn());
});
</script>

<template>
  <a v-if="showDesktopRail" href="#am-main-content" class="skip-link">跳到主内容</a>
  <div class="am-shell" :class="{ 'am-shell--rail': showDesktopRail }">
    <AmDesktopRail v-if="showDesktopRail" />
    <main id="am-main-content" class="am-shell__main" tabindex="-1">
      <RouterView v-slot="{ Component }">
        <Transition name="page" mode="out-in">
          <component :is="Component" :key="route.name === 'call' ? incomingViewKey : undefined" />
        </Transition>
      </RouterView>
    </main>
  </div>

  <!-- 桌面文件拖入暗金遮罩提示 -->
  <Transition name="drop-veil">
    <div v-if="caps.desktopFileDrop && fileDragActive" class="drop-overlay" aria-live="polite">
      <div class="drop-overlay__card">
        <div class="drop-overlay__title">松开鼠标发送文件</div>
        <div class="drop-overlay__sub">支持拖入图片识图，或在歌单页拖入音频导入</div>
      </div>
    </div>
  </Transition>

  <WindowTransitionOverlay />
  <EasterEggGalleryModal />
  <AmBootLogo v-if="showBoot" @done="onBootLogoDone" />
  <AmToast />
  <AmDialog
    :open="Boolean(startupUpdate)"
    :title="startupUpdateTitle"
    :message="startupUpdate?.changelog || startupUpdate?.description || '包含功能改进与问题修复。'"
    :confirm-text="startupUpdateConfirmText"
    cancel-text="稍后再说"
    :loading="startupUpdating"
    data-testid="startup-update-dialog"
    @confirm="confirmStartupUpdate"
    @cancel="dismissStartupUpdate"
  />
  <AmDialog
    :open="!!activeToolConfirm"
    :title="activeToolConfirm?.title ?? ''"
    :message="activeToolConfirm?.message ?? ''"
    confirm-text="允许"
    cancel-text="拒绝"
    danger
    @confirm="settleToolConfirm(true)"
    @cancel="settleToolConfirm(false)"
  >
    <label v-if="activeToolConfirm?.choice" class="remember-volume">
      <input v-model="activeToolConfirm.choice.remember" type="checkbox">
      本次会话内，记住这个应用的相同音量设置
    </label>
  </AmDialog>
</template>

<style scoped>
.remember-volume { display: flex; align-items: center; gap: 8px; min-height: 44px; }
.am-shell {
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: row;
  min-width: 0;
  overflow: hidden;
  background: var(--bg);
}

.am-shell__main {
  flex: 1 1 auto;
  min-width: 0;
  height: 100%;
  overflow: hidden;
  position: relative;
}

.drop-overlay {
  position: fixed;
  inset: 0;
  z-index: calc(var(--z-dialog) + 10);
  display: grid;
  place-items: center;
  background: rgba(1, 0, 4, 0.78);
  backdrop-filter: blur(4px);
  pointer-events: none;
}
.drop-overlay__card {
  padding: 28px 36px;
  border: 1.5px dashed var(--gold);
  border-radius: 12px;
  background: rgba(18, 15, 22, 0.92);
  box-shadow: var(--glow-card);
  text-align: center;
}
.drop-overlay__title {
  font-size: 16px;
  font-weight: 600;
  color: var(--gold);
  margin-bottom: 6px;
}
.drop-overlay__sub {
  font-size: 12px;
  color: var(--text-2);
}

.drop-veil-enter-active,
.drop-veil-leave-active {
  transition: opacity 0.14s ease;
}
.drop-veil-enter-from,
.drop-veil-leave-to {
  opacity: 0;
}

.skip-link {
  position: fixed;
  top: -64px;
  left: 12px;
  z-index: calc(var(--z-toast) + 1);
  padding: 8px 14px;
  border: 1px solid var(--gold);
  border-radius: var(--r-card);
  background: var(--bg-bar);
  color: var(--gold);
  font-size: 12px;
  text-decoration: none;
  transition: top var(--t-fast) ease-out;
}
.skip-link:focus {
  top: 12px;
}

.page-enter-active {
  transition: opacity 0.16s var(--ease-out), transform 0.16s var(--ease-out);
}
.page-leave-active {
  transition: opacity 0.11s ease-out;
}
.page-enter-from {
  opacity: 0;
  transform: translateX(8px);
}
.page-leave-to {
  opacity: 0;
}
@media (prefers-reduced-motion: reduce) {
  .page-enter-active,
  .page-leave-active {
    transition: opacity 0.12s ease-out;
    transform: none;
  }
}
</style>
