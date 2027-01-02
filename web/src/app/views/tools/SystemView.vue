<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import {
  AmBadge,
  AmButton,
  AmCard,
  AmFooterNote,
  AmListRow,
  AmNavDrawer,
  AmPageHeader,
  AmSkeleton,
  AmStatusBar,
  AmSwitch,
} from '@/app/components/am';
import Alpha8StateBadge from '@/app/components/alpha8/Alpha8StateBadge.vue';
import Alpha8WidgetPreview from '@/app/components/alpha8/Alpha8WidgetPreview.vue';
import {
  resolveGestureStateAsset,
  mobileProjectionBadge,
} from '@/app/services/alpha8/assetMap';
import { capabilityBroker, statusLabel } from '@/app/platform/capabilityBroker';
import { toast } from '@/app/platform/feedback';
import { onAppStateChange } from '@/app/platform/native';
import { NativeAlarm, type AlarmCapabilities } from '@/app/platform/nativeAlarm';
import { notifyPetRestricted } from '@/app/platform/petFeedback';
import {
  buildTodayWidgetSummary,
  captureSystemScreen,
  controlDesktopPet,
  fetchSystemCapabilities,
  getMobileScreenStatus,
  getOverlayPermission,
  getPipStatus,
  getSensitiveBlacklist,
  getVideoWatchStatus,
  getWidgetStatus,
  nsgoCall,
  onMobileLookResult,
  onMobileScreenSessionEnded,
  onNsgoEvent,
  onVideoWatchUpdate,
  openOverlaySettings,
  openUsageStatsSettings,
  pinAppWidget,
  syncWidgetTodaySummary,
  setCallPipState,
  setMobileScreenSessionPrefs,
  stopMobileScreenSession,
  triggerMobileLookOnce,
  type NsgoHotKeyCap,
  type NsgoMobileLookLastResult,
  type NsgoMobileScreenStatus,
  type NsgoOverlayPermissionResult,
  type NsgoPetStatus,
  type NsgoPipStatus,
  type NsgoSensitiveBlacklist,
  type NsgoVideoWatchStatus,
  type NsgoWidgetStatus,
  type SystemCapabilitiesSnapshot,
  updateSystemCapabilities,
} from '@/app/platform/nsgo';
import { localDay } from "@/app/stores/companion";
import { useLocalClock } from "@/app/services/diary/useLocalClock";
import { projectionSubject, subjectGeneration, quoteEnabled } from '@/app/platform/quoteProjection';
import { askWhatAreYouDoingOnce } from '@/app/services/desk/deskCompanion';
import { diaryRevision, listDiaries } from '@/app/services/diary/dailyDiary';
import { notebookRevision, loadPromises } from '@/app/services/notebook/promiseBook';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { gesturesEnabled, getPrefs, onPrefsChange, setPrefs } from '@/app/platform/prefs';
import {
  getScreenCaptureGateState,
  lookAtScreenOnce,
  MOBILE_SCREEN_LOOK_PRIVACY_NOTE,
  permissionLabel,
  permissionNameLabel,
  PET_TOUCH_PRIVACY_NOTE,
  SCREEN_AWARE_PRIVACY_NOTE,
  SCREEN_CAPTURE_LOOK_PROMPT,
  SCREEN_CAPTURE_PRIVACY_NOTE,
  type SystemCapabilityToggleKey,
  toggleCapabilityPatch,
  VIDEO_WATCH_PRIVACY_NOTE,
} from '@/app/platform/nsgoSystem';
import {
  describeMobileLookOutcome,
  formatThresholdList,
  formatWatchDuration,
  groupSensitiveBlacklist,
  MOBILE_LOOK_SESSION_PRESETS,
  parseVideoWatchThresholds,
  thresholdsEqual,
  VIDEO_WATCH_THRESHOLD_PRESETS,
} from '@/app/platform/mobileVideoWatch';
import { useHandTracking } from '@/app/composables/useHandTracking';
import { useAmChatStore } from '@/app/stores/chat';

const route = useRoute();
const router = useRouter();
const chat = useAmChatStore();
const caps = usePlatformCapabilities();
const handTracking = useHandTracking();

const loading = ref(false);
const saving = ref(false);
const screenCapturing = ref(false);
const screenCaptureError = ref('');
const snapshot = ref<SystemCapabilitiesSnapshot | null>(null);
const petStatus = ref<NsgoPetStatus | null>(null);
const petSaving = ref(false);
const overlayPerm = ref<NsgoOverlayPermissionResult | null>(null);
const widgetStatus = ref<NsgoWidgetStatus | null>(null);
const widgetBusy = ref(false);
const pipStatus = ref<NsgoPipStatus | null>(null);
const callPipEnabled = ref(getPrefs().callPip);
const cameraGesturesEnabled = ref(gesturesEnabled());

function toggleCameraGestures(enabled: boolean) {
  cameraGesturesEnabled.value = enabled;
  setPrefs({ cameraGestures: enabled });
}
const videoWatchStatus = ref<NsgoVideoWatchStatus | null>(null);
const videoWatchThresholdsInput = ref('5, 15, 30');
const videoWatchSaving = ref(false);
const mobileScreenStatus = ref<NsgoMobileScreenStatus | null>(null);
const mobileScreenLooking = ref(false);
const mobileScreenBusy = ref(false);
const sensitiveBlacklist = ref<NsgoSensitiveBlacklist | null>(null);
const blacklistOpen = ref(false);
const alarmCaps = ref<AlarmCapabilities | null>(null);
const hotkeySaving = ref('');
const editingHotKeyId = ref('');
const editingHotKeyCombo = ref('');
const hotkeyNotice = ref<Record<string, string>>({});

const bubbleQuietHours = ref('00:00-07:00');
const bubbleMaxPerDay = ref(6);
const bubbleSaving = ref(false);
const callSaving = ref(false);
const callWakingHours = ref('10:00-21:00');
const callMaxPerDay = ref(1);
const callMinGapHours = ref(6);

function syncFunFields(snap: SystemCapabilitiesSnapshot | null) {
  const pb = snap?.capabilities.fun?.petBubbles;
  if (pb) {
    bubbleQuietHours.value = pb.quietHours || '00:00-07:00';
    bubbleMaxPerDay.value = pb.maxPerDay || 6;
  }
  const cm = snap?.capabilities.fun?.callMe;
  if (cm) {
    callWakingHours.value = cm.wakingHours || '10:00-21:00';
    callMaxPerDay.value = cm.maxPerDay || 1;
    callMinGapHours.value = cm.minGapHours || 6;
  }
  const pt = snap?.capabilities.fun?.petTouch;
  if (pt) {
    handTracking.setEnabled(Boolean(pt.enabled));
  }
  const vw = snap?.capabilities.fun?.videoWatch;
  if (vw?.thresholds?.length) {
    videoWatchThresholdsInput.value = formatThresholdList(vw.thresholds);
  }
}

const petTouchBadgeText = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return '未开启';
  switch (handTracking.status.value) {
    case 'active':
      return '摄像头已开';
    case 'starting':
      return '开启中…';
    case 'denied':
      return '未授权';
    case 'unavailable':
    case 'error':
      return '不可用';
    default:
      return '已开启';
  }
});

const petTouchBadgeTone = computed<'success' | 'gold' | 'amber' | 'danger' | 'neutral'>(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return 'neutral';
  switch (handTracking.status.value) {
    case 'active':
      return 'success';
    case 'starting':
      return 'gold';
    case 'denied':
      return 'danger';
    case 'unavailable':
    case 'error':
      return 'amber';
    default:
      return 'gold';
  }
});

const petTouchStatusText = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) {
    return '关闭中，不会访问摄像头。';
  }
  switch (handTracking.status.value) {
    case 'active':
      return handTracking.surface.value === 'pet'
        ? '摄像头已开 · 正在识别手势并响应透明桌宠（切回舞台页将自动切到主窗立绘）。'
        : '摄像头已开 · 本地手势识别已就绪（回到舞台立绘或显示透明桌宠即可隔空摸摸/戳一下）。';
    case 'starting':
      return '正在开启摄像头并加载本地手势识别模型…';
    case 'denied':
    case 'unavailable':
    case 'error':
      return handTracking.reason.value || '摄像头当前不可用，请检查设备连接与系统权限。';
    default:
      return '已开启，仅在主舞台可见时使用摄像头。';
  }
});

const petTouchHasProblem = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return false;
  const st = handTracking.status.value;
  return st === 'denied' || st === 'unavailable' || st === 'error';
});

const petTouchAlpha8State = computed(() => {
  if (!snapshot.value?.capabilities.fun?.petTouch?.enabled) return null;
  const st = handTracking.status.value;
  if (st === 'denied') {
    return resolveGestureStateAsset({ state: 'locked', permissionGranted: false, sessionActive: false });
  }
  if (st === 'unavailable' || st === 'error') {
    return resolveGestureStateAsset({ state: 'failed', permissionGranted: true, sessionActive: false });
  }
  if (st === 'active') {
    return resolveGestureStateAsset({ state: handTracking.recognition.value, permissionGranted: true, sessionActive: true });
  }
  return null;
});

const mobileScreenAlpha8State = computed(() => {
  return mobileProjectionBadge(mobileScreenStatus.value, mobileScreenEnabled.value);
});

function hotkeyStateLabel(state: string): string {
  switch (state) {
    case 'registered':
      return '已注册';
    case 'taken':
      return '已被占用';
    case 'pending':
      return '注册中';
    case 'disabled':
      return '已关闭';
    default:
      return '当前平台不支持';
  }
}

const hasUnsupportedHotKey = computed(() =>
  Boolean(snapshot.value?.capabilities.hotkeys?.some((hk) => hk.enabled && hk.state === 'unsupported')),
);
const hasTakenHotKey = computed(() =>
  Boolean(snapshot.value?.capabilities.hotkeys?.some((hk) => hk.enabled && hk.state === 'taken')),
);
const hasSharedHotKey = computed(() =>
  Boolean(
    snapshot.value?.capabilities.hotkeys?.some(
      (hk) => hk.enabled && hk.state === 'registered' && hk.sharedCombination,
    ),
  ),
);

/**
 * 2-2 看屏轻量版：没有带 -screen-aware / AMADEUS_SCREEN_AWARE=1 启动开关时，
 * 设置页要提示「开关打开也不会读取」。只有明确 launchEnabled === true 才算带了
 * 启动开关；字段缺失（旧主机）或 false 都按未带处理 —— 后端
 * fun.screenAware.launchEnabled 始终输出（不再 omitempty），这里是双保险。
 */
const screenAwareLaunchMissing = computed(() => {
  const sa = snapshot.value?.capabilities.fun?.screenAware;
  return Boolean(sa) && sa?.launchEnabled !== true;
});

const deskCheckBusy = ref(false);
const deskCheckReply = ref('');

let deskGeneration = 0;
let deskTimer: ReturnType<typeof setTimeout>;
function clearDeskReply() {
  deskGeneration++;
  clearTimeout(deskTimer);
  deskCheckReply.value = '';
  deskCheckBusy.value = false;
}
watch([subjectGeneration, () => snapshot.value?.capabilities.fun?.screenAware?.enabled],
  clearDeskReply, { flush: 'sync' });
onUnmounted(clearDeskReply);

async function runDeskWhatAreYouDoing() {
  if (deskCheckBusy.value) return;
  clearDeskReply();
  const generation = deskGeneration;
  deskCheckBusy.value = true;
  try {
    const res = await askWhatAreYouDoingOnce();
    if (generation !== deskGeneration) return;
    deskCheckReply.value = res.reply;
    deskTimer = setTimeout(clearDeskReply, 15000);
  } finally {
    if (generation === deskGeneration) deskCheckBusy.value = false;
  }
}

const widgetClock = useLocalClock();
const diaryEnabled = ref(getPrefs().diary);
onUnmounted(onPrefsChange(p => {
  diaryEnabled.value = p.diary;
  cameraGesturesEnabled.value = gesturesEnabled(p);
}));
function widgetInput(day: string) {
  const quoteAllowed = quoteEnabled.value && !!projectionSubject();
  const hasDiary = quoteAllowed && diaryEnabled.value && listDiaries().some(d => d.day === day);
  const todoCount = quoteAllowed ? loadPromises().filter(p => !p.done && p.confirmation === 'confirmed'
    && p.dueAt && localDay(new Date(p.dueAt)) === day).length : 0;
  return { quoteAllowed, hasDiary, todoCount };
}
const widgetTodaySummary = computed(() => {
  void subjectGeneration.value;
  void diaryRevision.value;
  void notebookRevision.value;
  return buildTodayWidgetSummary(widgetInput(localDay(widgetClock.value)));
});

const screenPaused = computed(() => capabilityBroker.get('screen.look')?.agentPolicy === 'off');
const screenCaptureGate = computed(() => {
  const gate = getScreenCaptureGateState(snapshot.value?.capabilities.screenCapture);
  if (!screenPaused.value) return gate;
  const desc = '看屏已暂停，请在「她能做什么」中恢复。';
  return { ...gate, canLookOnce:false, badgeText:'已暂停', badgeTone:'neutral' as const, desc, disabledReason:desc };
});

let screenPageActive = true;
onUnmounted(() => { screenPageActive = false; });
async function lookOnceAtScreen() {
  if (!caps.value.desktopScreenCapture || screenCapturing.value) return;
  if (!screenCaptureGate.value.canLookOnce) {
    const reason = screenCaptureGate.value.disabledReason || '请先开启看屏开关';
    screenCaptureError.value = reason;
    toast(reason, 'info', 4000);
    return;
  }
  screenCapturing.value = true;
  screenCaptureError.value = '';
  try {
    const owner = subjectGeneration.value;
    await lookAtScreenOnce({
      isCurrent: () => screenPageActive && !document.hidden && owner === subjectGeneration.value && screenCaptureGate.value.canLookOnce,
      cap: snapshot.value?.capabilities.screenCapture,
      capture: () => captureSystemScreen(),
      chat,
      prompt: SCREEN_CAPTURE_LOOK_PROMPT,
      onSent: async () => {
        toast('已发送一帧，点评只在舞台临时显示', 'success');
        await router.push({ name: 'chat' });
      },
    });
  } catch (e) {
    const msg = e instanceof Error ? e.message : '截屏失败，请稍后重试';
    screenCaptureError.value = msg;
    toast(msg, 'error', 4500);
  } finally {
    screenCapturing.value = false;
  }
}

function hotkeyStateTone(state: string): 'success' | 'danger' | 'gold' | 'neutral' {
  switch (state) {
    case 'registered':
      return 'success';
    case 'taken':
      return 'danger';
    case 'pending':
      return 'gold';
    default:
      return 'neutral';
  }
}

async function refreshPetStatus() {
  if (!caps.value.desktopPetWindow && !caps.value.mobileOverlayPet) return;
  try {
    petStatus.value = await controlDesktopPet({ action: 'status' });
  } catch {
    petStatus.value = null;
  }
}

async function refreshMobileCompanionStatus() {
  const c = caps.value;
  if (!c.nativeSystemHost || !c.isMobile) return;
  const [ovPerm, wid, pip, vw, mScreen, bl, aCaps] = await Promise.all([
    c.mobileOverlayPet ? getOverlayPermission().catch(() => null) : Promise.resolve(null),
    c.mobileHomeWidget ? getWidgetStatus().catch(() => null) : Promise.resolve(null),
    c.mobilePip ? getPipStatus().catch(() => null) : Promise.resolve(null),
    c.mobileVideoWatchL0 ? getVideoWatchStatus().catch(() => null) : Promise.resolve(null),
    c.mobileScreenCaptureL1 ? getMobileScreenStatus().catch(() => null) : Promise.resolve(null),
    c.mobileScreenCaptureL1
      ? (sensitiveBlacklist.value ? Promise.resolve(sensitiveBlacklist.value) : getSensitiveBlacklist().catch(() => null))
      : Promise.resolve(null),
    c.mobileExactAlarm ? NativeAlarm.getCapabilities().catch(() => null) : Promise.resolve(null),
  ]);
  overlayPerm.value = ovPerm;
  widgetStatus.value = wid;
  pipStatus.value = pip;
  videoWatchStatus.value = vw;
  if (vw?.thresholds?.length) {
    videoWatchThresholdsInput.value = formatThresholdList(vw.thresholds);
  }
  mobileScreenStatus.value = mScreen;
  if (bl) sensitiveBlacklist.value = bl;
  alarmCaps.value = aCaps;
}

async function openAndroidExactAlarmSettings() {
  if (!caps.value.mobileExactAlarm) return;
  try {
    await NativeAlarm.openExactAlarmSettings();
    toast('请在系统「闹钟和提醒」中允许 Amadeus，返回后自动刷新状态', 'info', 4200);
  } catch (e) {
    toast(e instanceof Error ? e.message : '无法打开精确闹钟设置', 'error');
  }
}

const videoWatchSupported = computed(() => {
  if (!caps.value.mobileVideoWatchL0) return false;
  if (videoWatchStatus.value) return Boolean(videoWatchStatus.value.supported);
  return true;
});

const videoWatchEnabled = computed(() => {
  if (snapshot.value?.capabilities.fun?.videoWatch !== undefined) {
    return Boolean(snapshot.value.capabilities.fun.videoWatch.enabled);
  }
  return Boolean(videoWatchStatus.value?.enabled);
});

const videoWatchPermGranted = computed(() => videoWatchStatus.value?.permission === 'granted');

const videoWatchActiveThresholds = computed<number[]>(() => {
  const fromSnap = snapshot.value?.capabilities.fun?.videoWatch?.thresholds;
  if (Array.isArray(fromSnap) && fromSnap.length > 0) return fromSnap;
  const fromSt = videoWatchStatus.value?.thresholds;
  if (Array.isArray(fromSt) && fromSt.length > 0) return fromSt;
  return [5, 15, 30];
});

const videoWatchPerAppChips = computed(() => {
  const perApp = videoWatchStatus.value?.todayPerApp;
  if (!perApp) return [];
  const nameByPkg = new Map(
    (videoWatchStatus.value?.trackedApps ?? []).map((a) => [a.packageName.toLowerCase(), a.displayName]),
  );
  return Object.entries(perApp)
    .filter(([, sec]) => Number(sec) > 0)
    .sort((a, b) => Number(b[1]) - Number(a[1]))
    .map(([pkg, sec]) => ({
      pkg,
      name: nameByPkg.get(pkg.toLowerCase()) || pkg,
      duration: formatWatchDuration(Number(sec)),
    }));
});

const mobileScreenSupported = computed(() => {
  if (!caps.value.mobileScreenCaptureL1) return false;
  if (mobileScreenStatus.value) return Boolean(mobileScreenStatus.value.supported);
  return Boolean(snapshot.value?.capabilities.screenCapture.supported);
});

const mobileScreenEnabled = computed(() =>
  !screenPaused.value && Boolean(snapshot.value?.capabilities.screenCapture.enabled) &&
  Boolean(mobileScreenStatus.value?.enabled) && !mobileScreenStatus.value?.stopping &&
  !mobileScreenStatus.value?.releaseUnconfirmed,
);

const mobileScreenOutcome = computed(() =>
  describeMobileLookOutcome(mobileScreenStatus.value?.lastResult),
);

const blacklistGroups = computed(() =>
  groupSensitiveBlacklist(sensitiveBlacklist.value?.entries),
);

async function openMobileUsageStatsPermission() {
  if (!caps.value.mobileVideoWatchL0) return;
  try {
    await openUsageStatsSettings();
    toast('请在系统「使用情况访问权限」中找到 Amadeus 并开启，返回后自动生效', 'info', 4800);
    await refreshMobileCompanionStatus();
  } catch (e) {
    toast(e instanceof Error ? e.message : '无法打开使用情况访问权限设置', 'error');
  }
}

async function applyVideoWatchThresholds(next: number[]) {
  if (!caps.value.mobileVideoWatchL0 || videoWatchSaving.value) return;
  videoWatchSaving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities({
      fun: {
        videoWatch: {
          thresholds: next,
        },
      },
    });
    syncFunFields(snapshot.value);
    await refreshMobileCompanionStatus();
    toast(`刷视频提醒阈值已更新为 ${next.join(' / ')} 分钟`, 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存提醒阈值失败', 'error');
    await load();
  } finally {
    videoWatchSaving.value = false;
  }
}

async function saveCustomVideoWatchThresholds() {
  const parsed = parseVideoWatchThresholds(videoWatchThresholdsInput.value);
  if (!parsed) {
    toast('请输入 1–240 之间的分钟数，用逗号分隔（例如 5, 15, 30）', 'error');
    return;
  }
  await applyVideoWatchThresholds(parsed);
}

async function updateMobileScreenSessionMode(keepSession: boolean, sessionTtlSec: number) {
  if (!caps.value.mobileScreenCaptureL1 || mobileScreenBusy.value) return;
  mobileScreenBusy.value = true;
  try {
    mobileScreenStatus.value = await setMobileScreenSessionPrefs({ keepSession, sessionTtlSec });
    toast(
      keepSession
        ? '已切到短时会话模式（3 分钟内重复点「看看这条」免重复确认）'
        : '已切到单次用完即停模式（每次抓完 1 帧立即销毁投屏服务）',
      'info',
      3800,
    );
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新看屏会话模式失败', 'error');
  } finally {
    mobileScreenBusy.value = false;
  }
}

async function triggerMobileLookFromSettings() {
  if (!caps.value.mobileScreenCaptureL1 || mobileScreenLooking.value) return;
  if (!mobileScreenSupported.value) {
    toast(mobileScreenStatus.value?.reason || '当前环境不支持 Android 按需截屏点评', 'info', 4000);
    return;
  }
  if (!mobileScreenEnabled.value) {
    toast('请先打开「允许「看看这条」单帧看屏」开关', 'info', 3600);
    return;
  }
  mobileScreenLooking.value = true;
  try {
    const res: NsgoMobileLookLastResult = await triggerMobileLookOnce({ source: 'system' });
    await refreshMobileCompanionStatus();
    if (res.status === 'ok') {
      toast(res.commentary ? `红莉栖：${res.commentary}` : '红莉栖已完成本条画面点评', 'success', 5000);
    } else if (res.status === 'blocked_sensitive') {
      toast(res.message || '这个页面不方便看哦', 'info', 4200);
    } else if (res.status === 'usage_permission_required') {
      toast(res.message || '请先授予「使用情况访问权限」以启用隐私黑名单保护', 'info', 4600);
    } else if (res.status === 'cancelled') {
      toast('已取消本次屏幕共享授权', 'info', 2800);
    } else if (res.status === 'pending_foreground') {
      toast(res.message || '已抓到画面，请前往对话页查看点评', 'info', 4200);
    } else {
      toast(res.message || '截屏点评未完成，请稍后重试', 'error', 4200);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '触发「看看这条」失败', 'error', 4200);
  } finally {
    mobileScreenLooking.value = false;
  }
}

async function stopActiveMobileProjection() {
  if (!caps.value.mobileScreenCaptureL1 || mobileScreenBusy.value) return;
  mobileScreenBusy.value = true;
  try {
    const state = await stopMobileScreenSession();
    mobileScreenStatus.value = state;
    if (state.released === true && !state.sessionActive && !state.stopping && !state.releaseUnconfirmed) {
      toast('宿主已确认结束投屏会话', 'success');
    } else {
      toast(state.reason || '投屏释放尚未确认，请核对系统指示并重试', 'info', 4500);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '停止投屏会话失败', 'error');
  } finally {
    mobileScreenBusy.value = false;
  }
}

const mobileOverlayPermGranted = computed(() => {
  const st = overlayPerm.value?.status || petStatus.value?.permission;
  return st === 'granted';
});

const mobileOverlaySupported = computed(() => {
  if (!caps.value.mobileOverlayPet) return false;
  if (petStatus.value) return Boolean(petStatus.value.supported);
  return true;
});

const pendingAutoShowOverlay = ref(false);

async function openMobileOverlayPermission() {
  if (!caps.value.mobileOverlayPet) return;
  try {
    await openOverlaySettings(true);
    toast('请在系统设置中允许 Amadeus「显示在其他应用上层」，完成后返回即可开启悬浮窗', 'info', 4500);
    await refreshMobileCompanionStatus();
    await refreshPetStatus();
  } catch (e) {
    toast(e instanceof Error ? e.message : '无法打开悬浮窗权限设置', 'error');
  }
}

async function updateMobileOverlay(patch: {
  action?: 'show' | 'hide' | 'toggle' | 'update';
  style?: 'phone';
  muted?: boolean;
  passive?: boolean;
  skin?: string;
}) {
  if (!caps.value.mobileOverlayPet || petSaving.value) return;
  if (patch.action === 'show' && !mobileOverlayPermGranted.value) {
    // Re-check live permission before bouncing to Settings so returning after grant never loops (C5).
    const livePerm = await getOverlayPermission().catch(() => null);
    if (livePerm) overlayPerm.value = livePerm;
    if (!mobileOverlayPermGranted.value) {
      pendingAutoShowOverlay.value = true;
      toast('请先授予「悬浮窗 / 显示在其他应用上层」权限', 'info', 4000);
      await openMobileOverlayPermission();
      return;
    }
  }
  pendingAutoShowOverlay.value = false;
  petSaving.value = true;
  try {
    petStatus.value = await controlDesktopPet({
      action: patch.action ?? 'update',
      style: patch.style,
      muted: patch.muted,
      passive: patch.passive,
      clickThroughLocked: patch.passive,
      skin: patch.skin,
    });
    if (petStatus.value?.permission === 'denied') {
      overlayPerm.value = { status: 'denied', supported: true };
      toast(petStatus.value.reason || '请先授予悬浮窗权限', 'info', 4000);
    } else if (petStatus.value && !petStatus.value.supported && petStatus.value.reason) {
      toast(petStatus.value.reason, 'info', 4000);
    } else if (patch.passive === true) {
      toast('已开启触摸穿透，悬浮窗将不再拦截底层操作；可随时回到此处关闭', 'info', 4500);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新悬浮窗设置失败', 'error');
  } finally {
    petSaving.value = false;
  }
}

async function requestPinMobileWidget() {
  if (widgetBusy.value) return;
  widgetBusy.value = true;
  try {
    const res = await pinAppWidget('companion');
    if (res.requested) {
      toast('已向系统桌面发起添加小组件请求，请在系统弹窗中确认', 'success', 4000);
    } else {
      toast(
        res.reason || '当前桌面不支持一键固定，请在手机桌面长按空白处 → 添加小组件 → 选择 Amadeus',
        'info',
        5000,
      );
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '添加桌面小组件失败', 'error');
  } finally {
    widgetBusy.value = false;
  }
}

async function triggerRefreshMobileWidget() {
  if (widgetBusy.value) return;
  widgetBusy.value = true;
  try {
    const day = localDay(new Date());
    const owner = subjectGeneration.value;
    const synced = await syncWidgetTodaySummary(widgetInput(day), day);
    if (owner !== subjectGeneration.value) return;
    if (synced) {
      toast('桌面小组件已刷新', 'success');
      await refreshMobileCompanionStatus();
    } else {
      toast('桌面小组件暂未更新。', 'info', 4000);
    }
  } finally {
    widgetBusy.value = false;
  }
}

async function toggleCallPip(enabled: boolean) {
  callPipEnabled.value = enabled;
  setPrefs({ callPip: enabled });
  try {
    pipStatus.value = await setCallPipState({ enabled });
  } catch {
    // 宿主不支持 PiP 时仍保留偏好
  }
}

/** 桌宠受限原因（如无合成器 X11）；受限时点开关/点说明都提示它。 */
function petUnsupportedReason(): string {
  if (!petStatus.value || petStatus.value.supported) return '';
  return (
    petStatus.value.reason ||
    '当前桌面会话不支持透明桌宠（如无合成器 X11），已跳过桌宠以免出现白底方框'
  );
}

/** 受限时点桌宠开关/说明：toast 原因，而不是静默无反应。 */
function explainPetRestricted() {
  const reason = petUnsupportedReason();
  if (reason) notifyPetRestricted(reason);
}

const PET_SCALE_PRESETS = [
  { label: '小', value: 0.8 },
  { label: '标准', value: 1.0 },
  { label: '大', value: 1.25 },
  { label: '超大', value: 1.5 },
] as const;

const PET_SKIN_PRESETS = [
  { label: '白大褂', value: 'default' },
  { label: '圣诞装', value: 'christmas' },
] as const;

async function updatePet(patch: {
  action?: 'show' | 'hide' | 'toggle' | 'update';
  alwaysOnTop?: boolean;
  allWorkspaces?: boolean;
  clickThroughLocked?: boolean;
  scale?: number;
  skin?: string;
}) {
  if (!caps.value.desktopPetWindow || petSaving.value) return;
  petSaving.value = true;
  try {
    petStatus.value = await controlDesktopPet({
      action: patch.action ?? 'update',
      alwaysOnTop: patch.alwaysOnTop,
      allWorkspaces: patch.allWorkspaces,
      clickThroughLocked: patch.clickThroughLocked,
      scale: patch.scale,
      skin: patch.skin,
    });
    if (petStatus.value && !petStatus.value.supported && petStatus.value.reason) {
      toast(petStatus.value.reason, 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新桌宠设置失败', 'error');
  } finally {
    petSaving.value = false;
  }
}

async function toggleHotKey(hk: NsgoHotKeyCap, enabled: boolean) {
  if (hotkeySaving.value) return;
  hotkeySaving.value = hk.id;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
  try {
    await nsgoCall('hotkeys.update', { id: hk.id, enabled });
    await load();
  } catch (e) {
    const msg = e instanceof Error ? e.message : '更新全局热键失败';
    hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: msg };
    toast(msg, 'error');
    await load();
  } finally {
    hotkeySaving.value = '';
  }
}

function startEditHotKey(hk: NsgoHotKeyCap) {
  editingHotKeyId.value = hk.id;
  editingHotKeyCombo.value = hk.combination;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
}

function cancelEditHotKey() {
  editingHotKeyId.value = '';
  editingHotKeyCombo.value = '';
}

async function saveHotKeyCombination(hk: NsgoHotKeyCap) {
  const combo = editingHotKeyCombo.value.trim();
  if (!combo) {
    toast('请输入快捷键组合，例如 ctrl+shift+a', 'info');
    return;
  }
  if (hotkeySaving.value) return;
  hotkeySaving.value = hk.id;
  hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: '' };
  try {
    await nsgoCall('hotkeys.update', { id: hk.id, combination: combo });
    editingHotKeyId.value = '';
    editingHotKeyCombo.value = '';
    toast('全局快捷键已更新', 'success');
    await load();
  } catch (e) {
    const msg = e instanceof Error ? e.message : '更新全局热键失败';
    hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: msg };
    toast(msg, 'error', 4000);
    await load();
  } finally {
    hotkeySaving.value = '';
  }
}

async function savePetBubblesSettings() {
  if (!caps.value.nativeSystemHost || bubbleSaving.value) return;
  const quietHours = bubbleQuietHours.value.trim();
  const maxPerDay = Math.trunc(Number(bubbleMaxPerDay.value));
  if (!/^\d{2}:\d{2}-\d{2}:\d{2}$/.test(quietHours)) {
    toast('免打扰时段格式须为 HH:MM-HH:MM（如 00:00-07:00）', 'error');
    return;
  }
  if (!Number.isFinite(maxPerDay) || maxPerDay < 1 || maxPerDay > 50) {
    toast('每日冒泡上限须在 1 到 50 之间', 'error');
    return;
  }
  bubbleSaving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities({
      fun: {
        petBubbles: {
          quietHours,
          maxPerDay,
        },
      },
    });
    syncFunFields(snapshot.value);
    toast('桌宠冒泡设置已保存', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存桌宠冒泡设置失败', 'error');
    await load();
  } finally {
    bubbleSaving.value = false;
  }
}

async function saveCallMeSettings() {
  if (!caps.value.nativeSystemHost || callSaving.value) return;
  const wakingHours = callWakingHours.value.trim();
  const maxPerDay = Math.trunc(Number(callMaxPerDay.value));
  const minGapHours = Math.trunc(Number(callMinGapHours.value));
  if (!/^\d{2}:\d{2}-\d{2}:\d{2}$/.test(wakingHours)) {
    toast('可打扰时段格式须为 HH:MM-HH:MM（如 10:00-21:00）', 'error');
    return;
  }
  if (!Number.isFinite(maxPerDay) || maxPerDay < 1 || maxPerDay > 10) {
    toast('每日来电上限须在 1 到 10 之间', 'error');
    return;
  }
  if (!Number.isFinite(minGapHours) || minGapHours < 1 || minGapHours > 24) {
    toast('两次来电的最小间隔须在 1 到 24 小时之间', 'error');
    return;
  }
  callSaving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities({
      fun: {
        callMe: {
          wakingHours,
          maxPerDay,
          minGapHours,
        },
      },
    });
    syncFunFields(snapshot.value);
    toast('她的来电设置已保存', 'success');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存来电设置失败', 'error');
    await load();
  } finally {
    callSaving.value = false;
  }
}

async function videoTask() {
  if (videoWatchSaving.value) return;
  videoWatchSaving.value = true;
  const minutes = videoWatchStatus.value?.running ? 0 : 60;
  try {
    videoWatchStatus.value = await nsgoCall<NsgoVideoWatchStatus>('videoWatch.lease',{minutes});
    if (minutes && !videoWatchStatus.value.running) toast('尚未开始，请核对使用情况访问权限', 'info');
  } catch { toast('任务未更新，请检查权限或重试', 'error'); }
  finally { videoWatchSaving.value = false; }
}

const permissionRows = computed(() => {
  const perms = snapshot.value?.permissions ?? {};
  return caps.value.systemPermissionKeys.map((name) => ({
    name,
    label: permissionNameLabel(name),
    status: perms[name] ?? 'unknown',
    statusText: permissionLabel(perms[name]),
  })).filter(row => !['accessibility','inputMonitoring'].includes(row.name));
});

/** 上一轮加载时桌宠开关是否可用，用于捕获「首次报告受限」（受限期点开关无反应，直接弹原因）。 */
let petUsableLastLoad = true;
const petCardEl = ref<HTMLElement | null>(null);

/** 受限原因在卡片里：第一次发现受限时（如无合成器 X11）主动说明并让卡片可见。 */
function announcePetRestricted() {
  explainPetRestricted();
  void nextTick(() => {
    try {
      petCardEl.value?.scrollIntoView?.({ block: 'center' });
    } catch {
      // scrollIntoView 在某些 webview 缺失，忽略
    }
  });
}

watch(
  () => petStatus.value?.supported,
  (supported) => {
    if (supported === undefined) return;
    const usable = Boolean(supported);
    if (petUsableLastLoad && !usable) announcePetRestricted();
    petUsableLastLoad = usable;
  },
);

let loadSeq = 0;
const scrolledSection = ref('');

function scrollToRequestedSection() {
  const raw = route.query.section;
  const section = typeof raw === 'string' ? raw.trim() : '';
  if (!section || scrolledSection.value === section) return;
  if (typeof document === 'undefined') return;
  const el = document.getElementById(section);
  if (!el) return;
  scrolledSection.value = section;
  try {
    el.scrollIntoView({ behavior: 'smooth', block: 'start' });
  } catch {
    el.scrollIntoView?.();
  }
}

async function load() {
  if (!caps.value.nativeSystemHost) return;
  const seq = ++loadSeq;
  loading.value = true;
  try {
    const snap = await fetchSystemCapabilities();
    if (seq === loadSeq) {
      snapshot.value = snap;
      syncFunFields(snap);
    }
    await refreshPetStatus();
    await refreshMobileCompanionStatus();
  } catch (e) {
    if (seq === loadSeq) toast(e instanceof Error ? e.message : '读取系统能力失败', 'error');
  } finally {
    if (seq === loadSeq) {
      loading.value = false;
      await nextTick();
      scrollToRequestedSection();
    }
  }
}

watch(
  () => caps.value.hasAndroidHost,
  (ready, prev) => {
    if (ready && !prev && !unmounted) void load();
  },
);

async function toggle(key: SystemCapabilityToggleKey, value: boolean) {
  if (!caps.value.nativeSystemHost || saving.value) return;
  if (key === 'inputControl.enabled' && value) {
    // 控屏（P3-P2）未交付，不允许打开。
    toast('输入控制将在 P3-P2 交付后可用', 'info');
    return;
  }
  if (key === 'screenCapture.enabled' && value && !snapshot.value?.capabilities.screenCapture.supported) {
    const reason = screenCaptureGate.value.disabledReason || '当前平台/会话不支持屏幕捕获';
    screenCaptureError.value = reason;
    toast(reason, 'info', 4000);
    return;
  }
  saving.value = true;
  try {
    snapshot.value = await updateSystemCapabilities(toggleCapabilityPatch(key, value));
    syncFunFields(snapshot.value);
    if (key === 'fun.petTouch.enabled') {
      handTracking.setEnabled(value);
    }
    if (key === 'screenCapture.enabled') {
      screenCaptureError.value = '';
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存开关失败', 'error');
    await load();
  } finally {
    saving.value = false;
  }
}

async function requestNotificationPerm() {
  try {
    await nsgoCall('notification.request');
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '申请通知权限失败', 'error');
  }
}

async function requestPerm(name: string) {
  try {
    await nsgoCall('permission.request', { name });
    await load();
  } catch (e) {
    toast(e instanceof Error ? e.message : '申请权限失败', 'error');
  }
}

async function openPermSettings(name: string) {
  try {
    const res = await nsgoCall<{ opened: boolean }>('permission.openSettings', { name });
    if (!res?.opened) {
      toast('当前平台无法直接打开该系统设置页', 'info');
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '打开系统设置失败', 'error');
  }
}

let unmounted = false;
let offCaps: (() => void) | null = null;
let offOverlayEnd: (() => void) | null = null;
let offVideoWatch: (() => void) | null = null;
let offLookResult: (() => void) | null = null;
let offProjEnded: (() => void) | null = null;
let offAppState: (() => void) | null = null;
let foregroundRefreshing = false;
// The shell pushes system.capabilities as a content-free invalidation signal
// (the snapshot itself is re-fetched over HTTP); coalesce bursts.
let reloadTimer: ReturnType<typeof setTimeout> | null = null;

async function handleReturnToForeground() {
  if (unmounted || !caps.value.nativeSystemHost || foregroundRefreshing) return;
  foregroundRefreshing = true;
  try {
    await load();
    // If user came back after being sent to Android overlay settings, auto-open overlay once granted.
    if (pendingAutoShowOverlay.value && !unmounted) {
      pendingAutoShowOverlay.value = false;
      if (mobileOverlayPermGranted.value && !petStatus.value?.visible) {
        await updateMobileOverlay({ action: 'show' });
      }
    }
  } finally {
    foregroundRefreshing = false;
  }
}

function onVisibilityReturn() {
  if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
    void handleReturnToForeground();
  }
}

function onWindowFocusReturn() {
  void handleReturnToForeground();
}

onMounted(() => {
  offCaps = onNsgoEvent('system.capabilities', () => {
    if (unmounted || reloadTimer !== null) return;
    reloadTimer = setTimeout(() => {
      reloadTimer = null;
      if (!unmounted) void load();
    }, 150);
  });
  offOverlayEnd = onNsgoEvent<{ reason?: string; message?: string }>('pet.overlayEnded', (ev) => {
    if (unmounted) return;
    if (ev?.message) toast(ev.message, 'info', 4500);
    void refreshPetStatus();
    void refreshMobileCompanionStatus();
  });
  offVideoWatch = onVideoWatchUpdate((st) => {
    if (!unmounted) videoWatchStatus.value = st;
  });
  offLookResult = onMobileLookResult((res) => {
    if (unmounted) return;
    if (mobileScreenStatus.value) {
      mobileScreenStatus.value = { ...mobileScreenStatus.value, lastResult: res, busy: false };
    }
  });
  offProjEnded = onMobileScreenSessionEnded(() => {
    if (unmounted) return;
    // 旧投屏结束事件可能迟于下一次主动授权到达，重新读状态，不从事件推断。
    void getMobileScreenStatus().then(st => {
      if (!unmounted) mobileScreenStatus.value = st;
    }).catch(() => {});
  });
  offAppState = onAppStateChange((active) => {
    if (active && !unmounted) void handleReturnToForeground();
  });
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityReturn);
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('focus', onWindowFocusReturn);
  }
  void load();
});

onUnmounted(() => {
  unmounted = true;
  if (reloadTimer !== null) {
    clearTimeout(reloadTimer);
    reloadTimer = null;
  }
  offCaps?.();
  offOverlayEnd?.();
  offVideoWatch?.();
  offLookResult?.();
  offProjEnded?.();
  offAppState?.();
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityReturn);
  }
  if (typeof window !== 'undefined') {
    window.removeEventListener('focus', onWindowFocusReturn);
  }
});
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="系统能力" :eyebrow="caps.isDesktop ? 'Desktop · System' : 'Mobile · System'">
        <template #action>
          <button class="page__back" @click="router.back()">返回</button>
        </template>
      </AmPageHeader>

      <AmCard v-if="!caps.nativeSystemHost" variant="hint" class="card">
        当前环境不支持系统能力管理（仅 NSGo 客户端可用）。
      </AmCard>

      <AmSkeleton v-else-if="loading && !snapshot" :rows="4" />

      <template v-else-if="snapshot">
        <div class="am-grid-2 sys-grid">
        <AmCard class="card">
          <div class="meta-row">
            <span class="meta__label">平台</span>
            <AmBadge tone="gold">{{ snapshot.platform }}</AmBadge>
          </div>
          <div class="meta-row">
            <span class="meta__label">内置 MCP</span>
            <AmBadge :tone="snapshot.capabilities.mcp.initialized ? 'success' : 'neutral'">
              {{ snapshot.capabilities.mcp.initialized ? '已就绪' : '未就绪' }} ·
              {{ snapshot.capabilities.mcp.tools }} 工具
            </AmBadge>
          </div>
          <div class="meta-sub num">
            {{ snapshot.capabilities.mcp.serverName }}@{{ snapshot.capabilities.mcp.serverVersion }}
            · protocol {{ snapshot.capabilities.mcp.protocolVersion }}
          </div>
          <AmListRow bare title="启用内置 MCP">
            <AmSwitch
              :model-value="snapshot.capabilities.mcp.enabled"
              label="启用内置 MCP"
              :disabled="saving"
              @update:model-value="toggle('mcp.enabled', $event)"
            />
          </AmListRow>
        </AmCard>

        <AmCard v-if="caps.desktopPetWindow" ref="petCardEl" class="card pet-card" data-testid="desktop-pet-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">桌面透明桌宠</h2>
            <AmBadge :tone="petStatus?.supported ? (petStatus.visible ? 'success' : 'neutral') : 'amber'">
              {{ !petStatus?.supported ? '受限' : (petStatus.visible ? '显示中' : '已隐藏') }}
            </AmBadge>
          </div>
          <p
            v-if="petStatus && !petStatus.supported"
            class="pet-restricted"
            role="status"
            title="点击查看原因"
            @click="explainPetRestricted"
          >
            <span class="pet-restricted__lead">受限原因：</span>{{ petUnsupportedReason() }}
          </p>
          <AmListRow bare title="显示透明桌宠" desc="像素级透明穿透、呼吸眨眼与口型同步">
            <AmSwitch
              :model-value="Boolean(petStatus?.visible)"
              label="显示透明桌宠"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ action: v ? 'show' : 'hide' })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="始终置顶">
            <AmSwitch
              :model-value="petStatus?.alwaysOnTop ?? true"
              label="桌宠始终置顶"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ alwaysOnTop: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="全桌面空间跟随">
            <AmSwitch
              :model-value="petStatus?.allWorkspaces ?? true"
              label="全桌面跟随"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ allWorkspaces: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare title="锁定鼠标穿透" desc="防误触，锁定时可在此处或托盘解锁">
            <AmSwitch
              :model-value="Boolean(petStatus?.clickThroughLocked)"
              label="锁定鼠标穿透"
              :disabled="petSaving || !petStatus?.supported"
              @update:model-value="(v) => updatePet({ clickThroughLocked: v })"
              @disabled-click="explainPetRestricted"
            />
          </AmListRow>
          <AmListRow bare stack title="桌宠大小" desc="实时缩放透明桌宠立绘与窗口尺寸">
            <div class="pet-seg" role="group" aria-label="桌宠缩放大小">
              <button
                v-for="preset in PET_SCALE_PRESETS"
                :key="preset.value"
                type="button"
                class="pet-seg__btn num"
                :class="{ 'pet-seg__btn--active': Math.abs((petStatus?.scale ?? 1) - preset.value) < 0.05 }"
                :disabled="petSaving || !petStatus?.supported"
                @click="updatePet({ scale: preset.value })"
              >
                {{ preset.label }}
              </button>
            </div>
          </AmListRow>
          <AmListRow bare stack title="桌宠服装" desc="右键桌宠也可随时一键换装">
            <div class="pet-seg" role="group" aria-label="桌宠服装">
              <button
                v-for="skin in PET_SKIN_PRESETS"
                :key="skin.value"
                type="button"
                class="pet-seg__btn"
                :class="{ 'pet-seg__btn--active': (petStatus?.skin || 'default') === skin.value }"
                :disabled="petSaving || !petStatus?.supported"
                @click="updatePet({ skin: skin.value })"
              >
                {{ skin.label }}
              </button>
            </div>
          </AmListRow>
          <template v-if="snapshot.capabilities.fun">
            <div class="sub-divider" />
            <AmListRow
              bare
              title="定时冒泡（时间感知）"
              :desc="`清晨/午间/深夜问候 + 白天每 ${snapshot.capabilities.fun.petBubbles.intervalMinMinutes}–${snapshot.capabilities.fun.petBubbles.intervalMaxMinutes} 分钟随机一句`"
            >
              <AmSwitch
                :model-value="snapshot.capabilities.fun.petBubbles.enabled"
                label="桌宠定时冒泡开关"
                :disabled="saving"
                @update:model-value="toggle('fun.petBubbles.enabled', $event)"
              />
            </AmListRow>
            <div class="bubble-cfg">
              <label class="bubble-cfg__field">
                <span>免打扰时段（本机时区）</span>
                <input
                  v-model="bubbleQuietHours"
                  type="text"
                  class="bubble-cfg__input num"
                  placeholder="00:00-07:00"
                  aria-label="桌宠冒泡免打扰时段"
                  :disabled="bubbleSaving"
                  @keydown.enter="savePetBubblesSettings"
                />
              </label>
              <label class="bubble-cfg__field bubble-cfg__field--num">
                <span>每日上限</span>
                <input
                  v-model.number="bubbleMaxPerDay"
                  type="number"
                  min="1"
                  max="50"
                  class="bubble-cfg__input num"
                  aria-label="桌宠每日冒泡上限"
                  :disabled="bubbleSaving"
                  @keydown.enter="savePetBubblesSettings"
                />
              </label>
              <AmButton
                size="sm"
                variant="outline"
                :disabled="bubbleSaving"
                @click="savePetBubblesSettings"
              >
                保存
              </AmButton>
            </div>
            <p class="meta-sub num" style="margin-top: 8px; margin-bottom: 0">
              今日已冒泡 {{ snapshot.capabilities.fun.petBubbles.firedToday ?? 0 }} / {{ snapshot.capabilities.fun.petBubbles.maxPerDay }} 次（02:00 起算一天，00:00–02:00 不冒泡）· 通话/播报中自动延后 30 分钟
            </p>
            <template v-if="snapshot.capabilities.fun.petGestures">
              <div class="sub-divider" />
              <AmListRow
                bare
                title="桌宠互动手势"
                desc="右键桌宠出现「摸摸她」「戳一下」：换表情、出气泡，舞台开着时还会做动作"
              >
                <AmSwitch
                  :model-value="snapshot.capabilities.fun.petGestures.enabled"
                  label="桌宠互动手势开关"
                  :disabled="saving"
                  @update:model-value="toggle('fun.petGestures.enabled', $event)"
                />
              </AmListRow>
            </template>
          </template>
        </AmCard>

        <AmCard v-if="caps.proactiveCall && snapshot.capabilities.fun?.callMe" class="card" data-testid="call-me-card">
          <h2 class="section__title">她主动来电</h2>
          <AmListRow
            bare
            title="她可以打给我"
            :desc="caps.isDesktop
              ? '还需在设置中开启本机自发邀约，她会在允许时段内来电（系统通知，点开进舞台接听）；通话中、播报中或免打扰时段会跳过，不补响'
              : caps.mobileLockScreenCall
                ? '还需在设置中开启本机自发邀约，她会在允许时段内来电（Android 支持锁屏全屏来电）；通话中、专注或免打扰时段会跳过，不补响'
                : '还需在设置中开启本机自发邀约，她会在允许时段内来电（以系统通知送达，点开即可接听）；通话中、专注或免打扰时段会跳过，不补响'"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.callMe.enabled"
              label="她可以打给我开关"
              :disabled="saving"
              @update:model-value="toggle('fun.callMe.enabled', $event)"
            />
          </AmListRow>
          <div class="bubble-cfg">
            <label class="bubble-cfg__field">
              <span>可打扰时段（本机时区）</span>
              <input
                v-model="callWakingHours"
                type="text"
                class="bubble-cfg__input num"
                placeholder="10:00-21:00"
                aria-label="她主动来电的可打扰时段"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <label class="bubble-cfg__field bubble-cfg__field--num">
              <span>每日上限</span>
              <input
                v-model.number="callMaxPerDay"
                type="number"
                min="1"
                max="10"
                class="bubble-cfg__input num"
                aria-label="她主动来电每日上限"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <label class="bubble-cfg__field bubble-cfg__field--num">
              <span>最小间隔（小时）</span>
              <input
                v-model.number="callMinGapHours"
                type="number"
                min="1"
                max="24"
                class="bubble-cfg__input num"
                aria-label="她主动来电最小间隔小时"
                :disabled="callSaving"
                @keydown.enter="saveCallMeSettings"
              />
            </label>
            <AmButton
              size="sm"
              variant="outline"
              :disabled="callSaving"
              @click="saveCallMeSettings"
            >
              保存
            </AmButton>
          </div>
          <p class="meta-sub num" style="margin-top: 8px; margin-bottom: 0">
            今日已打来 {{ snapshot.capabilities.fun.callMe.firedToday ?? 0 }} / {{ snapshot.capabilities.fun.callMe.maxPerDay }} 次 · 连续两次来电至少间隔 {{ snapshot.capabilities.fun.callMe.minGapHours }} 小时 ·
            {{ caps.isDesktop ? '免打扰时段沿用桌宠冒泡的「免打扰时段」' : `免打扰时段 ${bubbleQuietHours}（00:00–02:00 不打扰）` }}
          </p>
          <div
            v-if="caps.mobileExactAlarm && snapshot.capabilities.fun.callMe.enabled && alarmCaps && !alarmCaps.exactAlarm"
            class="pet-restricted"
            role="status"
            style="margin-top: 10px; margin-bottom: 0"
            data-testid="call-me-exact-alarm-hint"
          >
            <span class="pet-restricted__lead">未开启「精确闹钟」：</span>
            本人预约会使用非精确闹钟，息屏省电时可能延迟，不能保证准点。自发来电只在应用运行时发起。
            <div class="screen-capture-acts" style="margin-top: 8px">
              <AmButton size="sm" variant="outline" data-testid="call-me-exact-alarm-btn" @click="openAndroidExactAlarmSettings">
                开启精确闹钟
              </AmButton>
            </div>
          </div>
        </AmCard>

        <AmCard v-if="caps.physicalKeyHotkeys && snapshot.capabilities.hotkeys?.length" class="card" data-testid="desktop-hotkeys-card">
          <h2 class="section__title">全局快捷键</h2>
          <p v-if="hasUnsupportedHotKey" class="meta-sub">
            当前平台或桌面会话不支持全局快捷键，快捷键不会在后台生效。
          </p>
          <p v-else-if="hasTakenHotKey" class="meta-sub">
            部分热键组合被系统或其他应用占用，可点击「修改」更换组合。
          </p>
          <p v-else-if="hasSharedHotKey" class="meta-sub">
            部分组合（如 ctrl+alt+方向键/字母）同时被桌面环境占用，按键时两边都会响应；可在「修改」里换成普通组合。
          </p>
          <div v-for="hk in snapshot.capabilities.hotkeys" :key="hk.id" class="perm-item perm-item--stack">
            <div class="perm-item__row">
              <div class="perm-item__info">
                <span class="perm-item__name">{{ hk.label }}</span>
                <kbd class="kbd num">{{ hk.combination }}</kbd>
              </div>
              <div class="perm-item__acts">
                <AmBadge :tone="hotkeyStateTone(hk.state)">{{ hotkeyStateLabel(hk.state) }}</AmBadge>
                <AmButton
                  v-if="editingHotKeyId !== hk.id"
                  size="sm"
                  variant="ghost"
                  :disabled="hotkeySaving === hk.id"
                  @click="startEditHotKey(hk)"
                >
                  修改
                </AmButton>
                <AmSwitch
                  :model-value="hk.enabled"
                  :label="`启用 ${hk.label}`"
                  :disabled="hotkeySaving === hk.id"
                  @update:model-value="(v) => toggleHotKey(hk, v)"
                />
              </div>
            </div>
            <div v-if="editingHotKeyId === hk.id" class="hk-edit">
              <input
                v-model="editingHotKeyCombo"
                type="text"
                class="bubble-cfg__input num"
                placeholder="例如 ctrl+shift+a"
                :aria-label="`${hk.label} 快捷键组合`"
                :disabled="hotkeySaving === hk.id"
                @keydown.enter="saveHotKeyCombination(hk)"
                @keydown.escape="cancelEditHotKey"
              />
              <AmButton
                size="sm"
                variant="outline"
                :disabled="hotkeySaving === hk.id"
                @click="saveHotKeyCombination(hk)"
              >
                保存
              </AmButton>
              <AmButton
                size="sm"
                variant="ghost"
                :disabled="hotkeySaving === hk.id"
                @click="cancelEditHotKey"
              >
                取消
              </AmButton>
            </div>
            <p v-if="hotkeyNotice[hk.id]" class="hk-notice" role="alert">
              {{ hotkeyNotice[hk.id] }}
            </p>
          </div>
        </AmCard>

        <AmCard class="card">
          <h2 class="section__title">通知与定时提醒</h2>
          <AmListRow
            bare
            title="通知权限"
            :value="permissionLabel(snapshot.capabilities.notification.permission)"
          >
            <AmButton size="sm" variant="outline" @click="requestNotificationPerm">
              授权通知
            </AmButton>
          </AmListRow>
          <AmListRow
            bare
            title="定时提醒"
            :desc="`当前 ${snapshot.capabilities.reminders.count} 条`"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.reminders.enabled"
              label="定时提醒开关"
              :disabled="saving"
              @update:model-value="toggle('reminders.enabled', $event)"
            />
          </AmListRow>
          <AmListRow bare title="提醒提示音">
            <AmSwitch
              :model-value="snapshot.capabilities.reminders.sound"
              label="提醒提示音开关"
              :disabled="saving"
              @update:model-value="toggle('reminders.sound', $event)"
            />
          </AmListRow>
          <AmListRow
            v-if="snapshot.capabilities.fun"
            bare
            title="红莉栖口吻通知"
            desc="到点提醒以她的口吻通知你，关闭后恢复通用文案"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.notifyVoice.enabled"
              label="红莉栖口吻通知开关"
              :disabled="saving"
              @update:model-value="toggle('fun.notifyVoice.enabled', $event)"
            />
          </AmListRow>
          <AmListRow
            bare
            chevron
            title="管理提醒"
            @click="router.push({ name: 'reminders' })"
          />
        </AmCard>

        <AmCard v-if="caps.cameraHandTracking && snapshot.capabilities.fun?.petTouch" class="card" data-testid="pet-touch-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">摄像头摸立绘</h2>
            <AmBadge :tone="petTouchBadgeTone">{{ petTouchBadgeText }}</AmBadge>
          </div>
          <AmListRow
            bare
            title="开启摄像头摸立绘（Hand-to-Pet）"
            desc="隔空伸手停留摸头、快进或捏合戳一下、滑动连摸，仅在可见的主舞台识别，桌宠仅跟随视线"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.petTouch.enabled"
              label="摄像头摸立绘开关"
              :disabled="saving"
              @update:model-value="toggle('fun.petTouch.enabled', $event)"
            />
          </AmListRow>
          <AmListRow
            bare
            title="手势互动（挥手 / 比心 / 停手 / 指向看屏）"
            desc="指向只打开轻量读取面板，点击读取才查看前台应用状态。关闭总开关会释放相机。"
          >
            <AmSwitch
              :model-value="cameraGesturesEnabled"
              label="手势互动开关"
              :disabled="!snapshot.capabilities.fun.petTouch.enabled"
              data-testid="camera-gestures-switch"
              @update:model-value="toggleCameraGestures"
            />
          </AmListRow>
          <p class="meta-sub" style="margin-top: 4px">
            隐私说明：{{ PET_TOUCH_PRIVACY_NOTE }}。
          </p>
          <p
            v-if="petTouchHasProblem"
            class="pet-restricted"
            role="status"
            data-testid="pet-touch-error"
          >
            <span class="pet-restricted__lead">摄像头状态：</span>{{ petTouchStatusText }}
          </p>
          <p v-else class="meta-sub" style="margin-bottom: 0" data-testid="pet-touch-status">
            摄像头状态：{{ petTouchStatusText }}
          </p>
          <div v-if="petTouchAlpha8State" style="margin-top: 6px" data-testid="pet-touch-alpha8-state">
            <Alpha8StateBadge :state="petTouchAlpha8State" />
          </div>
          <div v-if="petTouchHasProblem" class="pet-touch-acts">
            <AmButton size="sm" variant="outline" @click="handTracking.retry()">重新检测摄像头</AmButton>
            <AmButton
              v-if="handTracking.status.value === 'denied'"
              size="sm"
              variant="ghost"
              @click="requestPerm('camera')"
            >
              申请摄像头权限
            </AmButton>
          </div>
        </AmCard>

        <AmCard v-if="caps.desktopScreenCapture" class="card" data-testid="desktop-screen-card">
          <h2 class="section__title">看屏与输入控制</h2>
          <AmListRow
            v-if="snapshot.capabilities.fun?.screenAware"
            bare
            title="看屏轻量版「你在干嘛」"
            :desc="`${SCREEN_AWARE_PRIVACY_NOTE}。默认关；还需要用 -screen-aware 或 AMADEUS_SCREEN_AWARE=1 启动，仅在你点按轻量看屏或手动单帧看屏时读取一次，不轮询；手动单帧时会作为本次辅助上下文随该帧发给模型`"
          >
            <AmSwitch
              :model-value="snapshot.capabilities.fun.screenAware.enabled"
              label="看屏轻量版开关"
              :disabled="saving"
              @update:model-value="toggle('fun.screenAware.enabled', $event)"
            />
          </AmListRow>
          <p v-if="snapshot.capabilities.fun?.screenAware" class="meta-sub" style="margin-top: 0">
            隐私说明：{{ SCREEN_AWARE_PRIVACY_NOTE }}。
            <template v-if="screenAwareLaunchMissing">
              当前未带 -screen-aware 启动开关，开关打开也不会读取。
            </template>
          </p>
          <div v-if="snapshot.capabilities.fun?.screenAware" class="screen-capture-acts" style="margin-bottom: 6px">
            <AmButton
              size="sm"
              variant="ghost"
              data-testid="screen-aware-ask-btn"
              :disabled="deskCheckBusy"
              @click="runDeskWhatAreYouDoing"
            >
              {{ deskCheckBusy ? '读取中…' : '问我在干嘛（单次读取）' }}
            </AmButton>
          </div>
          <p v-if="deskCheckReply" class="meta-sub" role="status" data-testid="screen-aware-ask-reply" style="margin-top: 0">
            {{ deskCheckReply }}
          </p>
          <div class="sub-divider" />
          <div class="meta-row" style="margin-top: 8px; margin-bottom: 4px" data-testid="screen-capture-section">
            <span class="meta__label">看屏（Screen Capture）</span>
            <AmBadge :tone="screenCaptureGate.badgeTone">{{ screenCaptureGate.badgeText }}</AmBadge>
          </div>
          <AmListRow bare title="单次看屏" :desc="screenCaptureGate.desc">
            <AmButton v-if="!snapshot.capabilities.screenCapture.enabled && snapshot.capabilities.screenCapture.supported"
              size="sm" :disabled="saving" @click="toggle('screenCapture.enabled', true)">恢复旧版已关闭的看屏</AmButton>
            <AmButton v-else size="sm" variant="ghost" @click="router.push('/settings/abilities')">管理授权</AmButton>
          </AmListRow>
          <p class="meta-sub" style="margin-top: 2px">
            隐私说明：{{ SCREEN_CAPTURE_PRIVACY_NOTE }}。
          </p>
          <p
            v-if="!snapshot.capabilities.screenCapture.supported"
            class="pet-restricted"
            role="status"
            data-testid="screen-capture-unsupported"
          >
            <span class="pet-restricted__lead">暂不可用：</span>{{ screenCaptureGate.disabledReason }}
          </p>
          <p
            v-else-if="screenCaptureGate.permissionDenied"
            class="pet-restricted"
            role="status"
            data-testid="screen-capture-denied"
          >
            <span class="pet-restricted__lead">缺少权限：</span>{{ screenCaptureGate.desc }}
          </p>
          <div class="screen-capture-acts">
            <AmButton
              size="sm"
              variant="outline"
              data-testid="screen-capture-look-btn"
              :disabled="!screenCaptureGate.canLookOnce || screenCapturing"
              @click="lookOnceAtScreen"
            >
              {{ screenCapturing ? '截屏中…' : '让她看一次' }}
            </AmButton>
            <AmButton
              v-if="screenCaptureGate.permissionDenied"
              size="sm"
              variant="ghost"
              @click="openPermSettings('screenRecording')"
            >
              打开屏幕录制设置
            </AmButton>
            <span
              v-if="!screenCaptureGate.canLookOnce"
              class="meta-sub"
              style="margin: 0"
              data-testid="screen-capture-disabled-hint"
            >
              {{ screenCaptureGate.disabledReason }}
            </span>
          </div>
          <p
            v-if="screenCaptureError"
            class="hk-notice"
            role="alert"
            style="margin-top: 6px; margin-bottom: 6px"
            data-testid="screen-capture-error"
          >
            {{ screenCaptureError }}
          </p>
          <template v-if="caps.desktopInputControl">
            <div class="sub-divider" />
            <AmListRow
              bare
              title="输入控制（Input Control）"
              :desc="snapshot.capabilities.inputControl.supported ? '已就绪' : 'P3-P2 未交付 · 暂不可开启'"
            >
              <AmSwitch
                :model-value="snapshot.capabilities.inputControl.enabled"
                label="输入控制开关"
                :disabled="saving || !snapshot.capabilities.inputControl.supported"
                @update:model-value="toggle('inputControl.enabled', $event)"
              />
            </AmListRow>
          </template>
        </AmCard>

        <AmCard v-if="caps.mobileOverlayPet" id="mobile-overlay" class="card" data-testid="mobile-overlay-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">悬浮窗形象</h2>
            <AmBadge
              :tone="
                !mobileOverlaySupported
                  ? 'neutral'
                  : !mobileOverlayPermGranted
                    ? 'amber'
                    : petStatus?.visible
                      ? 'success'
                      : 'neutral'
              "
            >
              {{
                !mobileOverlaySupported
                  ? '仅 Android'
                  : !mobileOverlayPermGranted
                    ? '未授权'
                    : petStatus?.visible
                      ? '显示中'
                      : '已隐藏'
              }}
            </AmBadge>
          </div>
          <p v-if="!mobileOverlaySupported" class="meta-sub">
            系统悬浮窗仅支持 Android（iOS 禁止应用在其他 App 上方绘制浮窗，请使用下方桌面小组件）。
          </p>
          <template v-else>
            <div v-if="!mobileOverlayPermGranted" class="pet-restricted" role="status" data-testid="mobile-overlay-perm-guide">
              <span class="pet-restricted__lead">需要悬浮窗权限：</span>
              请先开启「显示在其他应用上层 / 悬浮窗」，开启后她即可浮在其他应用上方伴你聊天与专注。
              <div class="screen-capture-acts" style="margin-top: 8px">
                <AmButton size="sm" variant="outline" data-testid="mobile-overlay-perm-btn" @click="openMobileOverlayPermission">
                  开启悬浮窗权限
                </AmButton>
              </div>
            </div>
            <AmListRow
              bare
              title="显示悬浮窗形象"
              desc="退到桌面或刷其他应用时保持 15fps 呼吸/眨眼/动作，拖动自动贴边，长按或点「⋯」开快捷菜单"
            >
              <AmSwitch
                :model-value="Boolean(petStatus?.visible)"
                label="显示悬浮窗形象"
                :disabled="petSaving"
                @update:model-value="(v) => updateMobileOverlay({ action: v ? 'show' : 'hide' })"
              />
            </AmListRow>
            <AmListRow bare stack title="悬浮窗样式" desc="经典红手机框（唯一悬浮窗样式，可拖动贴边、点开对话与通话）">
              <div class="pet-seg" role="group" aria-label="悬浮窗样式">
                <span class="pet-seg__btn pet-seg__btn--active" data-testid="mobile-overlay-style-phone">红手机框</span>
              </div>
            </AmListRow>
            <AmListRow bare stack title="悬浮窗服装" desc="与主舞台换装同步">
              <div class="pet-seg" role="group" aria-label="悬浮窗服装">
                <button
                  v-for="skin in PET_SKIN_PRESETS"
                  :key="skin.value"
                  type="button"
                  class="pet-seg__btn"
                  :class="{ 'pet-seg__btn--active': (petStatus?.skin || 'default') === skin.value }"
                  :disabled="petSaving"
                  @click="updateMobileOverlay({ skin: skin.value })"
                >
                  {{ skin.label }}
                </button>
              </div>
            </AmListRow>
            <AmListRow bare title="静音悬浮窗冒泡" desc="关闭定时台词与点击冒泡，仅保留立绘动作与提醒">
              <AmSwitch
                :model-value="Boolean(petStatus?.muted)"
                label="静音悬浮窗冒泡"
                :disabled="petSaving"
                @update:model-value="(v) => updateMobileOverlay({ muted: v })"
              />
            </AmListRow>
            <AmListRow bare title="触摸穿透（Passive）" desc="开启后悬浮窗不拦截点击，直接操作下方应用；可随时回到此处关闭">
              <AmSwitch
                :model-value="Boolean(petStatus?.passive ?? petStatus?.clickThroughLocked)"
                label="悬浮窗触摸穿透"
                :disabled="petSaving"
                @update:model-value="(v) => updateMobileOverlay({ passive: v })"
              />
            </AmListRow>
          </template>
        </AmCard>

        <AmCard v-if="caps.mobileHomeWidget" class="card" data-testid="mobile-widget-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">桌面小组件</h2>
            <AmBadge :tone="widgetStatus?.available ? 'success' : 'neutral'">
              {{ widgetStatus?.available ? '已就绪 · 2×2 / 4×2' : '待添加' }}
            </AmBadge>
          </div>
          <p class="meta-sub" style="margin-bottom: 8px">
            {{
              caps.mobileWidgetPin
                ? '在手机桌面常驻「红手机外框 + 当前表情立绘 + 时段台词与今日专注进度」，无需悬浮窗权限，应用关闭后仍保留最后状态，点击直达对话舞台。'
                : '在主屏幕长按空白处 → 点左上角「+」搜索 Amadeus 添加「小 / 中」小组件，即可展示当前表情立绘、时段台词与今日专注状态。'
            }}
          </p>
          <p class="meta-sub" data-testid="mobile-widget-today-summary" style="margin-top: 4px; margin-bottom: 8px">
            今日摘要预览（原话权限开启后可显示日记标记或待办数）：{{ widgetTodaySummary.preview }}
          </p>
          <Alpha8WidgetPreview :phrase="widgetTodaySummary.preview" />
          <div class="screen-capture-acts">
            <AmButton
              v-if="caps.mobileWidgetPin"
              size="sm"
              variant="outline"
              data-testid="mobile-widget-pin-btn"
              :disabled="widgetBusy"
              @click="requestPinMobileWidget"
            >
              添加桌面小组件
            </AmButton>
            <AmButton
              size="sm"
              variant="ghost"
              data-testid="mobile-widget-refresh-btn"
              :disabled="widgetBusy"
              @click="triggerRefreshMobileWidget"
            >
              立即刷新
            </AmButton>
          </div>
          <p v-if="widgetStatus?.lastUpdatedAt" class="meta-sub num" style="margin-top: 8px; margin-bottom: 0">
            最近同步：{{ widgetStatus.lastUpdatedAt }}
          </p>
        </AmCard>

        <AmCard v-if="caps.mobileVideoWatchL0" id="mobile-video-watch" class="card" data-testid="mobile-video-watch-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">屏幕使用感知 · 刷视频提醒（L0）</h2>
            <AmBadge
              :tone="
                !videoWatchSupported
                  ? 'neutral'
                  : !videoWatchEnabled
                    ? 'neutral'
                    : !videoWatchPermGranted
                      ? 'amber'
                      : videoWatchStatus?.running
                        ? 'success'
                        : 'gold'
              "
            >
              {{
                !videoWatchSupported
                  ? '仅 Android'
                  : !videoWatchEnabled
                    ? '已关闭'
                    : !videoWatchPermGranted
                      ? '待授权'
                      : videoWatchStatus?.running
                        ? '监听中'
                        : '已就绪'
              }}
            </AmBadge>
          </div>
          <p v-if="!videoWatchSupported" class="meta-sub">
            屏幕使用感知（UsageStats）仅支持 Android（iOS 不开放跨应用前台时长统计）。
          </p>
          <template v-else>
            <div
              v-if="!videoWatchPermGranted"
              class="pet-restricted"
              role="status"
              data-testid="mobile-usage-perm-guide"
            >
              <span class="pet-restricted__lead">需要「使用情况访问权限」：</span>
              授权后由你开始限时任务，空闲时不监听；仅识别抖音/快手/B 站/小红书/YouTube 等短视频包名与停留时长。
              <div class="screen-capture-acts" style="margin-top: 8px">
                <AmButton
                  size="sm"
                  variant="outline"
                  data-testid="mobile-usage-perm-btn"
                  @click="openMobileUsageStatsPermission"
                >
                  开启使用情况访问权限
                </AmButton>
              </div>
            </div>
            <AmListRow v-if="!videoWatchEnabled" bare title="此前已关闭刷视频提醒" desc="恢复后仍需手动开始限时任务">
              <AmButton size="sm" :disabled="saving" @click="toggle('fun.videoWatch.enabled', true)">恢复</AmButton>
            </AmListRow>
            <p v-if="capabilityBroker.get('video.watch')?.agentPolicy === 'off'" class="meta-sub">
              已暂停，请在「她能做什么」中恢复。
            </p>
            <AmButton v-if="capabilityBroker.supports('videoWatch.lease')" size="sm"
              :disabled="videoWatchSaving || (!videoWatchStatus?.running && (!videoWatchPermGranted || !videoWatchEnabled || capabilityBroker.get('video.watch')?.agentPolicy === 'off'))"
              @click="videoTask">
              {{ videoWatchStatus?.running ? '停止本次监听' : '按下方阈值提醒我 · 监听 1 小时' }}
            </AmButton>
            <p class="meta-sub">本轮只统计时长。提醒沿用主动邀约的气泡开关、免扰时段和次数上限。通知关闭时请回前台查看。</p>
            <p class="meta-sub" style="margin-top: 2px" data-testid="mobile-video-watch-privacy">
              隐私说明：{{ VIDEO_WATCH_PRIVACY_NOTE }}。
            </p>
            <AmListRow bare stack title="连续刷屏提醒阈值（分钟）" desc="跨短视频 App 离开超过 3 分钟自动重置本轮计数">
              <div class="pet-seg" role="group" aria-label="刷视频提醒阈值预设">
                <button
                  v-for="preset in VIDEO_WATCH_THRESHOLD_PRESETS"
                  :key="preset.label"
                  type="button"
                  class="pet-seg__btn num"
                  :class="{ 'pet-seg__btn--active': thresholdsEqual(videoWatchActiveThresholds, preset.value) }"
                  :disabled="videoWatchSaving"
                  @click="applyVideoWatchThresholds([...preset.value])"
                >
                  {{ preset.label }}
                </button>
              </div>
            </AmListRow>
            <div class="bubble-cfg">
              <label class="bubble-cfg__field">
                <span>自定义阈值（1–240 分钟，逗号分隔）</span>
                <input
                  v-model="videoWatchThresholdsInput"
                  type="text"
                  class="bubble-cfg__input num"
                  placeholder="5, 15, 30"
                  aria-label="自定义刷视频提醒阈值"
                  :disabled="videoWatchSaving"
                  @keydown.enter="saveCustomVideoWatchThresholds"
                />
              </label>
              <AmButton
                size="sm"
                variant="outline"
                :disabled="videoWatchSaving"
                @click="saveCustomVideoWatchThresholds"
              >
                保存
              </AmButton>
              <AmButton
                size="sm"
                variant="ghost"
                @click="refreshMobileCompanionStatus"
              >
                刷新统计
              </AmButton>
            </div>
            <div class="watch-stats" data-testid="mobile-video-watch-stats">
              <div class="watch-stats__row">
                <span class="meta-sub" style="margin: 0">当前前台应用</span>
                <strong class="watch-stats__val num">
                  {{
                    videoWatchStatus?.currentAppName
                      ? `${videoWatchStatus.currentAppName}${videoWatchStatus.isVideoApp ? ` · 连刷 ${formatWatchDuration(videoWatchStatus.continuousSeconds)}` : ''}`
                      : '未检测到短视频应用'
                  }}
                </strong>
              </div>
              <div class="watch-stats__row">
                <span class="meta-sub" style="margin: 0">今日刷视频累计</span>
                <strong class="watch-stats__val num">
                  {{ formatWatchDuration(videoWatchStatus?.todayVideoSeconds) }}
                </strong>
              </div>
              <div v-if="videoWatchPerAppChips.length" class="watch-chips">
                <span v-for="chip in videoWatchPerAppChips" :key="chip.pkg" class="watch-chip num">
                  {{ chip.name }} · {{ chip.duration }}
                </span>
              </div>
              <p v-if="videoWatchStatus?.lastAlertText" class="meta-sub" style="margin: 6px 0 0">
                最近提醒：{{ videoWatchStatus.lastAlertText }}
              </p>
            </div>
          </template>
        </AmCard>

        <AmCard v-if="caps.mobileScreenCaptureL1" id="mobile-screen-look" class="card" data-testid="mobile-screen-look-card">
          <div class="meta-row">
            <h2 class="section__title" style="margin: 0">看看这条 · 按需单帧看屏（L1）</h2>
            <AmBadge
              :tone="
                !mobileScreenSupported
                  ? 'neutral'
                  : mobileScreenStatus?.sessionActive
                    ? 'gold'
                    : mobileScreenEnabled
                      ? 'success'
                      : 'neutral'
              "
            >
              {{
                !mobileScreenSupported
                  ? '仅 Android'
                  : mobileScreenStatus?.releaseUnconfirmed ? '释放未确认'
                  : mobileScreenStatus?.stopping ? '停止中'
                  : mobileScreenStatus?.sessionActive
                    ? '投屏会话中'
                    : mobileScreenEnabled
                      ? '已就绪'
                      : '未开启'
              }}
            </AmBadge>
          </div>
          <p v-if="!mobileScreenSupported" class="meta-sub">
            按需跨应用单帧截屏（MediaProjection）仅支持 Android 原生宿主安装包（iOS 系统禁止跨应用截屏）。
          </p>
          <template v-else>
            <AmListRow bare title="看看这条" :desc="screenPaused ? '已暂停' : '需系统投屏授权。每次点击仅向视觉服务分享一帧。'">
              <AmButton v-if="!snapshot.capabilities.screenCapture.enabled" size="sm"
                :disabled="saving" @click="toggle('screenCapture.enabled', true)">恢复旧版已关闭的看屏</AmButton>
              <AmButton v-else size="sm" variant="ghost" @click="router.push('/settings/abilities')">管理授权</AmButton>
            </AmListRow>
            <p class="meta-sub" style="margin-top: 2px" data-testid="mobile-screen-look-privacy">
              隐私边界：{{ MOBILE_SCREEN_LOOK_PRIVACY_NOTE }}。
            </p>
            <div v-if="mobileScreenAlpha8State" style="margin: 6px 0" data-testid="mobile-screen-alpha8-state">
              <Alpha8StateBadge :state="mobileScreenAlpha8State" />
            </div>
            <AmListRow
              bare
              stack
              title="投屏会话释放策略"
              desc="Android 14+ 新建投屏需系统确认。舞台始终单帧释放。这里的短会话仅供设置页和悬浮窗手动再点。"
            >
              <div class="pet-seg" role="group" aria-label="投屏会话策略">
                <button
                  v-for="preset in MOBILE_LOOK_SESSION_PRESETS"
                  :key="preset.label"
                  type="button"
                  class="pet-seg__btn"
                  :class="{ 'pet-seg__btn--active': Boolean(mobileScreenStatus?.keepSession) === preset.keepSession }"
                  :disabled="mobileScreenBusy"
                  @click="updateMobileScreenSessionMode(preset.keepSession, preset.ttlSec)"
                >
                  {{ preset.label }}
                </button>
              </div>
            </AmListRow>
            <div class="screen-capture-acts" style="margin-top: 8px">
              <AmButton
                size="sm"
                variant="outline"
                data-testid="mobile-screen-look-btn"
                :disabled="!mobileScreenEnabled || mobileScreenLooking"
                @click="triggerMobileLookFromSettings"
              >
                {{ mobileScreenLooking ? '正在查看画面…' : '看看这条' }}
              </AmButton>
              <AmButton
                v-if="mobileScreenStatus?.sessionActive || mobileScreenAlpha8State?.mustOfferStop || mobileScreenLooking"
                size="sm"
                variant="ghost"
                data-testid="mobile-screen-stop-btn"
                :disabled="mobileScreenBusy"
                @click="stopActiveMobileProjection"
              >
                结束投屏会话
              </AmButton>
              <AmButton
                size="sm"
                variant="ghost"
                data-testid="mobile-blacklist-toggle"
                @click="blacklistOpen = !blacklistOpen"
              >
                {{ blacklistOpen ? '收起隐私黑名单' : `查看隐私黑名单（${sensitiveBlacklist?.total ?? 0} 项）` }}
              </AmButton>
            </div>
            <div
              class="look-result-box"
              :class="`look-result-box--${mobileScreenOutcome.tone}`"
              data-testid="mobile-screen-last-result"
            >
              <div class="meta-row" style="margin-bottom: 4px">
                <span class="meta__label" style="font-size: 12px">最近一次看屏结果</span>
                <AmBadge :tone="mobileScreenOutcome.tone">{{ mobileScreenOutcome.label }}</AmBadge>
              </div>
              <p class="meta-sub" style="margin: 0">{{ mobileScreenOutcome.detail }}</p>
              <p
                v-if="mobileScreenStatus?.lastResult?.capturedAt"
                class="meta-sub num"
                style="margin: 4px 0 0"
              >
                {{ mobileScreenStatus.lastResult.appName ? `${mobileScreenStatus.lastResult.appName} · ` : '' }}
                {{ mobileScreenStatus.lastResult.capturedAt }}
                {{ mobileScreenStatus.lastResult.ttsPlayed ? ' · 已播语音' : '' }}
              </p>
            </div>
            <div v-if="blacklistOpen" class="blacklist-panel" data-testid="mobile-blacklist-panel">
              <p class="meta-sub" style="margin-bottom: 6px">
                以下敏感应用为硬编码强制屏蔽（命中时拒绝截屏并提示「{{ sensitiveBlacklist?.message || '这个页面不方便看哦' }}」）：
              </p>
              <div v-for="group in blacklistGroups" :key="group.category" class="blacklist-group">
                <div class="blacklist-group__title">{{ group.title }}</div>
                <div class="watch-chips">
                  <span v-for="item in group.entries" :key="item.packageName" class="watch-chip">
                    {{ item.label }}
                  </span>
                </div>
              </div>
            </div>
          </template>
        </AmCard>

        <AmCard v-if="caps.isMobile" class="card" data-testid="mobile-companion-card">
          <h2 class="section__title">移动端互动与陪伴</h2>
          <p class="meta-sub" style="margin-bottom: 8px">
            {{
              caps.isIOS
                ? '已就绪：主舞台轻点立绘（摸摸头/三连戳与触觉反馈）、书桌↔休息角快切、她主动来电、桌面小组件、锁屏音频保活与 S;G 彩蛋原声图鉴。受 iOS 系统限制，不提供跨应用悬浮窗与跨应用看屏。'
                : '已就绪：主舞台轻点立绘（点头部摸摸头、点脸颊/肩部三连戳与触觉反馈）、书桌↔休息角快切、她主动来电、悬浮窗形象、桌面小组件与 S;G 彩蛋原声图鉴。'
            }}
          </p>
          <AmListRow
            v-if="caps.mobilePip"
            bare
            title="通话切后台画中画（PiP）"
            data-testid="mobile-pip-row"
            :desc="pipStatus?.supported === false
              ? '当前设备不支持系统画中画'
              : '实时通话中回到桌面时自动缩成系统画中画小窗，点击小窗即可回到通话页'"
          >
            <AmSwitch
              :model-value="callPipEnabled"
              label="通话切后台画中画开关"
              :disabled="pipStatus?.supported === false"
              @update:model-value="toggleCallPip"
            />
          </AmListRow>
          <AmListRow
            bare
            chevron
            title="舞台交互设置"
            desc="管理轻点立绘互动、闲时小动作与场景"
            @click="router.push({ name: 'stage-settings' })"
          />
          <AmListRow
            bare
            chevron
            :title="caps.mobileLockScreenCall ? '权限与保活引导' : '权限与通知引导'"
            :desc="caps.mobileLockScreenCall
              ? '检查悬浮窗、锁屏来电、精确闹钟与后台保活开关'
              : '检查麦克风、摄像头与系统通知权限'"
            @click="router.push({ name: 'permissions' })"
          />
        </AmCard>

        <AmCard class="card">
          <h2 class="section__title">系统权限</h2>
          <AmListRow bare chevron title="她能做什么" :desc="'看屏 · ' + statusLabel(capabilityBroker.get('screen.look'))" @click="router.push('/settings/abilities')" />
          <div v-for="p in permissionRows" :key="p.name" class="perm-item">
            <div class="perm-item__info">
              <span class="perm-item__name">{{ p.label }}</span>
              <span class="perm-item__status num">{{ p.statusText }}</span>
            </div>
            <div class="perm-item__acts">
              <AmButton size="sm" variant="outline" @click="requestPerm(p.name)">申请</AmButton>
              <AmButton size="sm" variant="ghost" @click="openPermSettings(p.name)">设置</AmButton>
            </div>
          </div>
        </AmCard>
        </div>
      </template>
    </div>
    <AmFooterNote>
      {{ caps.isDesktop
        ? '仅本机生效 · 能力与热键保存在本地，API Key 存于系统钥匙串'
        : '仅本机生效 · 能力配置保存在本机，API Key 存于系统安全存储' }}
    </AmFooterNote>
    <AmNavDrawer />
  </div>
</template>

<style scoped>
.sys-grid > * { min-width: 0; }
.card { margin-bottom: 0; min-width: 0; }
.section__title { margin: 0 0 10px; font-size: 14.5px; font-weight: 600; line-height: 1.3; color: var(--text-hi); }
.meta-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-bottom: 10px; }
.meta__label { font-size: 13.5px; font-weight: 500; color: var(--text); }
.meta-sub { font-size: 11.5px; line-height: 1.5; color: var(--text-2); margin: 0 0 10px; word-break: break-word; }
/* 桌宠受限原因：显眼一行（琥珀色告警），不再挤在徽章下被裁掉 */
.pet-restricted {
  margin: 0 0 10px;
  padding: 7px 10px;
  border: 1px solid rgba(255, 196, 18, 0.38);
  border-radius: var(--r-badge);
  background: rgba(255, 196, 18, 0.08);
  font-size: 12px;
  line-height: 1.55;
  color: var(--amber);
  word-break: break-word;
  cursor: help;
}
.pet-restricted__lead { font-weight: 600; }
.pet-seg {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 3px;
  padding: 2px;
  max-width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--line);
  border-radius: var(--r-pill);
  background: var(--surface);
}
.pet-seg__btn {
  min-height: 28px;
  padding: 2px 10px;
  border-radius: var(--r-pill);
  font-size: 11.5px;
  color: var(--text-2);
  white-space: nowrap;
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out, color var(--t-fast) ease-out;
}
@media (max-width: 560px) {
  .pet-seg {
    display: flex;
    width: 100%;
    padding: 3px;
    border-radius: var(--r-badge);
  }
  .pet-seg__btn {
    flex: 1 1 auto;
    min-width: 0;
    padding: 4px 8px;
    text-align: center;
    border-radius: calc(var(--r-badge) - 2px);
  }
}
@media (hover: hover) {
  .pet-seg__btn:not(:disabled):hover {
    color: var(--gold);
  }
}
.pet-seg__btn--active {
  background: var(--gold);
  color: var(--bg-bar);
  font-weight: 600;
}
.pet-seg__btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}
.perm-item {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 0;
  border-bottom: 1px solid var(--line);
}
.perm-item:last-child { border-bottom: none; padding-bottom: 2px; }
.perm-item__info { display: flex; flex-direction: column; align-items: flex-start; gap: 4px; flex: 1 1 140px; min-width: 0; }
.perm-item__name { font-size: 13.5px; font-weight: 500; color: var(--text); }
.perm-item__status { font-size: 11.5px; color: var(--text-2); }
.perm-item__acts { display: flex; align-items: center; gap: 8px; flex: 0 0 auto; }
.kbd {
  display: inline-block;
  padding: 2px 7px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  background: var(--surface);
  font-size: 11px;
  line-height: 1.4;
  color: var(--gold);
}
.sub-divider {
  height: 1px;
  margin: 8px 0 4px;
  background: var(--line);
}
.bubble-cfg {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 8px;
  margin-top: 8px;
}
.bubble-cfg__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex: 1 1 130px;
  min-width: 0;
  font-size: 11px;
  color: var(--text-2);
}
.bubble-cfg__field--num {
  flex: 0 0 78px;
}
.bubble-cfg__input {
  height: 32px;
  padding: 0 9px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
  color: var(--text);
  font-size: 12px;
  min-width: 0;
  width: 100%;
  box-sizing: border-box;
}
.bubble-cfg__input:focus {
  border-color: var(--gold);
  outline: none;
}
.perm-item--stack {
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
}
.perm-item__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.hk-edit {
  display: flex;
  align-items: center;
  gap: 6px;
}
.hk-notice {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--crimson);
}
.pet-touch-acts,
.screen-capture-acts {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}
.watch-stats {
  margin-top: 10px;
  padding: 9px 11px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.watch-stats__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}
.watch-stats__val {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--text-hi);
  min-width: 0;
  overflow-wrap: anywhere;
  text-align: right;
}
.watch-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 2px;
}
.watch-chip {
  padding: 2px 8px;
  border: 1px solid var(--line);
  border-radius: var(--r-pill);
  background: var(--bg);
  font-size: 11px;
  color: var(--text-2);
}
.look-result-box {
  margin-top: 10px;
  padding: 9px 11px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
}
.look-result-box--amber {
  border-color: rgba(255, 196, 18, 0.36);
}
.look-result-box--danger {
  border-color: rgba(255, 92, 114, 0.38);
}
.blacklist-panel {
  margin-top: 10px;
  padding: 9px 11px;
  border: 1px solid var(--line);
  border-radius: var(--r-badge);
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.blacklist-group__title {
  font-size: 11.5px;
  font-weight: 600;
  color: var(--text);
  margin-bottom: 4px;
}
</style>
