<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import LocalDiagnostics from './LocalDiagnostics.vue';
import { useRouter } from 'vue-router';
import { authApi } from '@/app/api';
import { AmButton, AmCard, AmDialog, AmInput, AmListRow, AmPageHeader, AmSectionTitle, AmStatusBar, AmSwitch } from '@/app/components/am';
import { useEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import {
  downloadAndInstall,
  getNativeUpdateStatus,
  onNativeUpdateProgress,
  onNativeUpdateStatus,
  setNativeAutoUpdate,
  type NativeUpdateStatus,
} from '@/app/platform/appUpdate';
import { syncStandbyService } from '@/app/platform/audioBackground';
import { toast } from '@/app/platform/feedback';
import { enableQuotes, quoteEnabled } from '@/app/platform/quoteProjection';
import { getBaseUrl } from '@/app/platform/http';
import { appProfile } from '@/app/platform/native';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import {
  checkForAppUpdate,
  nativeVersionFromStatus,
  storedBundleVersion,
  type NativeVersion,
} from '@/app/platform/ota';
import { usePlatformCapabilities } from '@/app/platform/platformCapabilities';
import { subjectGeneration } from '@/app/platform/quoteProjection';
import { contactStatus, pauseContacts, localTopics, saveLocalTopics, refreshContactStatus } from '@/app/platform/contacts';
import { capsuleEnabled, getPrefs, nextSwitchValue, setPrefs, type AppPrefs } from '@/app/platform/prefs';
import { setStorage } from '@/app/platform/storage';
import { playSfx, RINGTONES, stopSfx } from '@/app/services/audio/sfx';
import { wsManager } from '@/app/services/websocket';
import { resolvePasswordChangeSession, validatePasswordChange } from '@/app/services/account/password';
import { loadSameSkinManifest as loadSpriteManifest } from '@/app/stage';
import { useAmAuthStore } from '@/app/stores/auth';
import { useAmChatStore } from '@/app/stores/chat';
import { useAmSkinStore } from '@/app/stores/skin';

/**
 * 设置。
 *
 * 版本号分成「应用版本」与「热更新版本」两行 —— 热更新会让两者不一致，
 * 排查「代码是新的但壳是旧的」时这两个数字缺一不可。
 *
 * 每个开关都必须有真实消费方（见 platform/prefs.ts）：
 * idleGreeting → chat store 空闲计时器；keepAlive → 录音走原生前台服务；
 * persistentNotification → standby 服务显隐；免打扰 → 空闲搭话静默窗口。
 */
const router = useRouter();
const auth = useAmAuthStore();
const skin = useAmSkinStore();
const eggGallery = useEasterEggGallery();

const prefs = ref<AppPrefs>(getPrefs());
const caps = usePlatformCapabilities();

const systemEntryTitle = computed(() =>
  caps.value.isDesktop
    ? '系统能力与桌宠'
    : caps.value.isAndroid
      ? '系统能力与伴随'
      : '系统能力与来电',
);
const systemEntryDesc = computed(() =>
  caps.value.isDesktop
    ? '桌宠定时冒泡、全局快捷键、看屏与内置 MCP'
    : caps.value.isAndroid
      ? '悬浮窗、截屏说话、刷视频提醒、小组件与主动来电'
      : '她主动来电、桌面小组件、提醒口吻与内置 MCP',
);
const permissionEntryTitle = computed(() =>
  caps.value.isDesktop
    ? '权限与能力授权'
    : caps.value.isAndroid || caps.value.mobileBackgroundKeepAlive
      ? '手机功能与权限'
      : '权限与通知',
);
const permissionEntryDesc = computed(() =>
  caps.value.isDesktop
    ? '麦克风、摄像头、通知权限及能力授权'
    : caps.value.isAndroid || caps.value.mobileBackgroundKeepAlive
      ? '悬浮窗、截屏说话、实时通话、通知、使用情况与电池保活'
      : '麦克风、摄像头、通知与能力授权',
);
const versionRowDesc = computed(() => {
  const st = nativeUpdateStatus.value;
  if (st?.phase === 'downloading') return '正在后台下载并校验更新包…';
  if (st?.phase === 'installing') return '正在启动系统安装程序…';
  if (st?.phase === 'handedOff') return '已交给系统安装，重开应用后核验版本和资料';
  if (st?.phase === 'verified') return '已核验新版本，原有资料可读';
  if (st?.phase === 'cancelled') return '更新已取消，当前版本可继续使用';
  if (st?.phase === 'unknown') return '更新结果待核，请重新打开应用确认版本和资料';
  const ready = nativeVersionFromStatus(st);
  if (ready) return `新版本 v${ready.versionName} 已下载完成，点击立即安装`;
  if (st?.managed === 'development') return '开发构建（不自动检查线上发布）';
  if (st?.managed === 'store') {
    return st.store ? `由 ${st.store} 托管更新` : '由应用商店托管更新';
  }
  switch (caps.value.updateMechanism) {
    case 'native-self':
      return '点击检查新版本（支持签名校验、自动下载与重启安装）';
    case 'android-apk':
      return '点击检查新版本（支持签名校验与 APK 安装）';
    case 'ios-store':
      return '点击检查 App Store 新版本';
    default:
      return '网页版无需手动安装客户端更新';
  }
});

function save(patch: Partial<AppPrefs>) {
  prefs.value = setPrefs(patch);
}

const personalTopics = ref(localTopics());
function readTopics() {
  prefs.value = getPrefs();
  personalTopics.value = localTopics();
  if (personalTopics.value.day !== new Date().toDateString()) personalTopics.value.weather = '';
}
watch(subjectGeneration, readTopics, { immediate: true });
function saveTopics() {
  saveLocalTopics(personalTopics.value.birthday, personalTopics.value.weather);
}
const contactSummary = computed(() => {
  const p = prefs.value;
  if (!p.invitations) return '已全部关闭';
  if (p.contactMode === 'quiet') return '安静档';
  if (p.quietUntil > Date.now()) return '今天安静';
  if (contactStatus.value.paused) return '连续两次未回应，已暂停到手动恢复';
  const until = contactStatus.value.cooldown ?? 0;
  if (until > Date.now()) return '暂停至 ' + new Date(until).toLocaleString();
  return '仅当前身份在本机发起，每 24 小时最多两次，至少间隔四小时';
});
function updateHour12(switchValue?: boolean) {
  save({ hour12: nextSwitchValue(prefs.value.hour12, switchValue) });
}

/** 常驻通知开关要立刻反映到原生服务，而不是等下次录音 */
function togglePersistent(on: boolean) {
  save({ persistentNotification: on });
  void syncStandbyService(on);
}

// ---------------------------------------------------------------- 免打扰时段

const editingDnd = ref(false);
const dndStart = ref(prefs.value.dndStart);
const dndEnd = ref(prefs.value.dndEnd);

function openDnd() {
  dndStart.value = prefs.value.dndStart;
  dndEnd.value = prefs.value.dndEnd;
  editingDnd.value = true;
}

function saveDnd() {
  save({ dndStart: dndStart.value, dndEnd: dndEnd.value });
  editingDnd.value = false;
}

// ---------------------------------------------------------------- 闹钟铃声

const pickingRingtone = ref(false);
const ringtoneChoice = ref(prefs.value.alarmRingtone);

const ringtoneLabel = computed(
  () => RINGTONES.find((r) => r.id === prefs.value.alarmRingtone)?.label ?? RINGTONES[0].label,
);

function openRingtones() {
  ringtoneChoice.value = prefs.value.alarmRingtone;
  pickingRingtone.value = true;
}

/** 点选即试听 —— 选铃声不听一遍等于盲选 */
function previewRingtone(id: string) {
  ringtoneChoice.value = id;
  const tone = RINGTONES.find((r) => r.id === id);
  if (tone) playSfx(tone.file, { volume: 0.8 });
}

function saveRingtone() {
  save({ alarmRingtone: ringtoneChoice.value });
  stopSfx();
  pickingRingtone.value = false;
}

function cancelRingtone() {
  stopSfx();
  pickingRingtone.value = false;
}

// ---------------------------------------------------------------- 版本信息与原生自动更新

const appVersion = ref('2.0.0-beta-1');
// 键名统一走 platform/ota：这里曾手写 'webBundleVersion' 而 ota 写的是
// 'ota.bundleVersion'，两行版本号里的热更那行永远显示 `—`
const bundleVersion = ref(storedBundleVersion() || '—');
const cacheSize = ref('—');

const nativeUpdateStatus = ref<NativeUpdateStatus | null>(null);
const savingAutoUpdate = ref(false);
const checkingUpdate = ref(false);
const pendingUpdate = ref<NativeVersion | null>(null);
const updating = ref(false);
/** 实时更新状态/进度文案，显示在「应用版本」行的 value 位置 */
const updateStatus = ref('');

const canConfigureAutoChecks = computed(() => {
  const st = nativeUpdateStatus.value;
  return Boolean(caps.value.inNsgo && st && (st.managed === 'self' || st.managed === 'page'));
});

const canConfigureAutoDownloads = computed(() => {
  const st = nativeUpdateStatus.value;
  return Boolean(caps.value.inNsgo && st && st.managed === 'self');
});

const versionRowValue = computed(() => {
  if (updateStatus.value) return updateStatus.value;
  const st = nativeUpdateStatus.value;
  if (st?.phase === 'downloading') return `下载中 ${st.percent}%`;
  if (st?.phase === 'installing') return '正在安装…';
  const ready = nativeVersionFromStatus(st);
  if (ready) return `安装 v${ready.versionName}`;
  return appVersion.value;
});

const pendingUpdateTitle = computed(() => {
  const ver = pendingUpdate.value;
  if (!ver) return '';
  if (ver.ready) return `新版本 ${ver.versionName} 已就绪`;
  return `发现新版本 ${ver.versionName}`;
});

const pendingUpdateConfirmText = computed(() => {
  const ver = pendingUpdate.value;
  if (!ver) return '立即更新';
  if (ver.restart) return '立即重启更新';
  if (ver.ready) return caps.value.isDesktop ? '立即安装并重启' : '立即安装';
  if (ver.canInstall === false) return caps.value.isIOS ? '前往 App Store' : '打开下载页';
  return ver.fileSize ? `下载并安装（${ver.fileSize}）` : '下载并安装';
});

const canInstallOnQuit = computed(() => {
  const ver = pendingUpdate.value;
  return Boolean(
    ver &&
    ver.source === 'nsgo' &&
    ver.canInstall &&
    !ver.restart &&
    caps.value.isDesktop,
  );
});

async function refreshNativeUpdateStatus() {
  if (!caps.value.inNsgo) return;
  try {
    nativeUpdateStatus.value = await getNativeUpdateStatus();
  } catch {
    // 忽略读取状态失败，避免打断设置页打开
  }
}

async function toggleAutoChecks(on: boolean) {
  if (savingAutoUpdate.value) return;
  savingAutoUpdate.value = true;
  try {
    const next = await setNativeAutoUpdate({ automaticChecks: on });
    if (next) nativeUpdateStatus.value = next;
    toast(on ? '已开启启动与每日自动检查更新' : '已关闭自动检查更新', 'info');
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存更新偏好失败', 'error');
  } finally {
    savingAutoUpdate.value = false;
  }
}

async function toggleAutoDownloads(on: boolean) {
  if (savingAutoUpdate.value) return;
  savingAutoUpdate.value = true;
  try {
    const next = await setNativeAutoUpdate({ automaticDownloads: on });
    if (next) nativeUpdateStatus.value = next;
    toast(
      on
        ? caps.value.isDesktop
          ? '已开启后台自动下载（退出时自动安装）'
          : '已开启后台自动下载（完成后提示安装）'
        : '已关闭后台自动下载',
      'info',
    );
  } catch (e) {
    toast(e instanceof Error ? e.message : '保存更新偏好失败', 'error');
  } finally {
    savingAutoUpdate.value = false;
  }
}

async function checkUpdate() {
  if (checkingUpdate.value || updating.value) return;
  const readyVer = nativeVersionFromStatus(nativeUpdateStatus.value);
  if (readyVer) {
    pendingUpdate.value = readyVer;
    return;
  }
  checkingUpdate.value = true;
  updateStatus.value = '检查中…';
  try {
    const outcome = await checkForAppUpdate({ background: false });
    if (outcome.status) nativeUpdateStatus.value = outcome.status;
    if ((outcome.kind === 'available' || outcome.kind === 'ready') && outcome.update) {
      pendingUpdate.value = outcome.update;
      return;
    }
    if (outcome.kind === 'up-to-date') {
      toast(outcome.message, 'success');
      return;
    }
    if (outcome.kind === 'error') {
      toast(outcome.message, 'error', 4000);
      return;
    }
    toast(outcome.message, 'info', 4000);
  } finally {
    checkingUpdate.value = false;
    updateStatus.value = '';
  }
}

async function runUpdate(opts?: { onQuit?: boolean }) {
  const ver = pendingUpdate.value;
  if (!ver) return;
  pendingUpdate.value = null;
  updating.value = true;
  try {
    const done = await downloadAndInstall(
      ver,
      (stage, p) => {
        if (stage === 'downloading' && p) updateStatus.value = `下载中 ${p.percent}%`;
        else if (stage === 'installing') updateStatus.value = caps.value.isDesktop ? '准备重启安装…' : '调起安装器…';
        else if (stage === 'onQuit') updateStatus.value = '退出时自动安装';
        else if (stage === 'restart') updateStatus.value = '正在重启…';
      },
      opts,
    );
    if (!done) {
      // 停在授权引导：Android 用户从系统设置回来后需要重新点一次
      toast('请先在系统设置中允许安装应用更新，返回后再点一次「应用版本」', 'info', 4500);
    } else if (opts?.onQuit) {
      toast('新版本已下载完成，退出时将尝试安装，重开后核验', 'info', 4500);
    } else if (ver.canInstall === false) {
      toast(caps.value.isIOS ? '已打开 App Store 更新页' : '已打开版本下载页', 'info');
    } else if (caps.value.isDesktop) {
      toast('更新包已校验通过，重开后将核验版本和资料', 'info', 4000);
    } else {
      toast('已调起系统安装器，请按提示完成更新', 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新失败', 'error', 4500);
  } finally {
    updating.value = false;
    updateStatus.value = '';
    void refreshNativeUpdateStatus();
  }
}

const updateCleanups: Array<() => void> = [];

async function refreshSpriteCount() {
  // 立绘包体积：manifest 里的表情数 × 每表情分件数，粗算即可
  try {
    const m = await loadSpriteManifest(skin.effectiveSkin, skin.skinVersion);
    cacheSize.value = `${Object.keys(m.expressions).length} 个表情已缓存`;
  } catch {
    cacheSize.value = '未生成';
  }
}

onMounted(async () => {
  void refreshContactStatus();
  // 版本号走 platform 层（Web 降级也在那里处理），view 不直接依赖宿主细节
  const { version, build } = await appProfile();
  if (version) appVersion.value = build && build !== '0' ? `${version} (${build})` : version;
  if (caps.value.inNsgo) {
    updateCleanups.push(
      onNativeUpdateStatus((st) => {
        nativeUpdateStatus.value = st;
      }),
      onNativeUpdateProgress((p) => {
        if (updating.value || nativeUpdateStatus.value?.phase === 'downloading') {
          updateStatus.value = `下载中 ${p.percent}%`;
        }
      }),
    );
    void refreshNativeUpdateStatus();
  }
  await skin.waitInFlight();
  await refreshSpriteCount();
});

watch([() => skin.effectiveSkin, () => skin.skinVersion], () => {
  void refreshSpriteCount();
});

// 试听铃声是循环播放的：用系统返回键离开这一屏也必须停，
// 不然铃声会无限循环放下去
onUnmounted(() => {
  stopSfx();
  updateCleanups.forEach((fn) => fn());
});

// ---------------------------------------------------------------- 修改密码

const pwdOpen = ref(false);
const changingPassword = ref(false);
const pwdOld = ref('');
const pwdNew = ref('');
const pwdConfirm = ref('');
const pwdError = ref('');

function openPassword() {
  pwdOld.value = '';
  pwdNew.value = '';
  pwdConfirm.value = '';
  pwdError.value = '';
  pwdOpen.value = true;
}

async function submitPassword() {
  if (changingPassword.value) return;
  const invalid = validatePasswordChange({
    oldPassword: pwdOld.value,
    newPassword: pwdNew.value,
    confirm: pwdConfirm.value,
  });
  if (invalid) {
    pwdError.value = invalid;
    return;
  }
  changingPassword.value = true;
  pwdError.value = '';
  const account = auth.user?.email || auth.user?.username || '';
  try {
    const data = await authApi.changePassword(pwdOld.value.trim(), pwdNew.value.trim());
    pwdOpen.value = false;
    // 仅兼容未下发凭据的旧版服务端；有新 token 时不能再用旧 token 请求刷新。
    const session = resolvePasswordChangeSession(data, auth.userId)
      ?? resolvePasswordChangeSession(await authApi.refreshToken().catch(() => null), auth.userId);
    if (session) {
      auth.persist(session.token, session.expire, session.userId);
      wsManager.updateToken(session.token);
      toast('密码已修改', 'success');
    } else {
      toast('密码已修改，请用新密码重新登录', 'success', 4000);
      const chat = useAmChatStore();
      chat.messages = [];
      void chat.disconnect();
      auth.logout();
      void router.replace({ name: 'login', query: account ? { account } : undefined });
    }
  } catch (e) {
    // 旧密码错误、弱密码等服务端文案直接展示，弹窗保持打开让用户改
    pwdError.value = e instanceof Error ? e.message : '修改失败，请稍后重试';
    toast(pwdError.value, 'error');
  } finally {
    changingPassword.value = false;
  }
}

function logout() {
  // 登出连带断会话：不断的话 wsManager 拿着失效 token 继续重连，
  // 换号后看到的还是上一个账号的消息
  const chat = useAmChatStore();
  chat.messages = [];
  void chat.disconnect();
  auth.logout();
  setStorage('lastLogoutAt', String(Date.now()));
  void router.replace({ name: 'login' });
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="设置" eyebrow="Account · Settings">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>

      <div class="settings-grid">
        <div class="settings-col">
          <section v-if="caps.nativeSystemHost" class="settings-sec" data-testid="settings-nsgo-section">
            <AmSectionTitle>连接与系统</AmSectionTitle>
            <AmCard class="group">
              <AmListRow
                v-if="caps.localProviders"
                title="连接与模型（Provider）"
                desc="切换赛灵云端、通义千问 / OpenAI 实时语音或 DeepSeek / Ollama"
                :value="activeBackendState.profileName"
                chevron
                @click="router.push({ name: 'providers' })"
              />
              <AmListRow
                :title="systemEntryTitle"
                :desc="systemEntryDesc"
                chevron
                @click="router.push({ name: 'system' })"
              />
              <AmListRow
                v-if="caps.mobileBackgroundKeepAlive"
                title="后台保活"
                desc="录音使用前台服务，切到后台时停麦"
                data-testid="settings-keepalive-row"
              >
                <AmSwitch :model-value="prefs.keepAlive" label="后台保活" @update:model-value="(v) => save({ keepAlive: v })" />
              </AmListRow>
              <AmListRow
                v-if="caps.mobileBackgroundKeepAlive"
                title="常驻通知"
                desc="状态栏显示 Amadeus 图标"
                data-testid="settings-persistent-row"
              >
                <AmSwitch :model-value="prefs.persistentNotification" label="常驻通知" @update:model-value="togglePersistent" />
              </AmListRow>
              <AmListRow title="在本机显示她的原话" desc="允许锁屏、来电、通知和桌面组件显示当前角色的原话">
                <AmSwitch :model-value="quoteEnabled" label="在本机显示她的原话" @update:model-value="enableQuotes" />
              </AmListRow>
              <!-- 首启引导只出现一次，这里是回访入口——来电/闹钟不响先来这排查 -->
              <AmListRow
                :title="permissionEntryTitle"
                :desc="permissionEntryDesc"
                chevron
                @click="router.push({ name: 'permissions' })"
              />
              <AmListRow title="她能做什么" desc="查看用途、设备状态和执行前确认方式" chevron @click="router.push({ name: 'abilities' })" />
              <AmListRow title="立绘素材" :desc="cacheSize" />
            </AmCard>
          </section>

          <section class="settings-sec">
            <AmSectionTitle>主动互动与免扰</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="本机自发邀约" :desc="contactSummary">
                <AmSwitch label="本机自发邀约" :model-value="prefs.invitations" @update:model-value="v => save({ invitations: v })" />
              </AmListRow>
              <AmListRow title="会议中" desc="预约和自发互动都跳过，结束后不补响">
                <AmSwitch label="会议中" :model-value="prefs.meeting" @update:model-value="v => save({ meeting: v })" />
              </AmListRow>
              <div class="contact-controls">
                <label>互动档位
                  <select v-model="prefs.contactMode" @change="save({ contactMode: prefs.contactMode })">
                    <option value="quiet">安静</option><option value="normal">正常</option><option value="active">活跃</option>
                  </select>
                </label>
                <div v-if="prefs.contactMode === 'active'" @change="save({ contactTopics: [...prefs.contactTopics] })">
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="time" />问候</label>
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="break" />休息</label>
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="quiz" />猜梗</label>
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="calendar" />元旦</label>
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="birthday" />生日</label>
                  <label><input v-model="prefs.contactTopics" type="checkbox" value="weather" />天气</label>
                  <label v-if="prefs.contactTopics.includes('birthday')">生日（月-日）
                    <input v-model="personalTopics.birthday" maxlength="5" placeholder="03-15" @change="saveTopics" />
                  </label>
                  <label v-if="prefs.contactTopics.includes('weather')">今天的天气
                    <select v-model="personalTopics.weather" @change="saveTopics">
                      <option value="">不提供</option><option v-for="w in ['晴','阴','雨','雪']" :key="w">{{ w }}</option>
                    </select>
                  </label>
                  <p>只在本机选题，天气由你填写，当天有效。不会读取位置。</p>
                </div>
                <label>可打扰时段
                  <input v-model="prefs.contactStart" aria-label="开始" type="time" @change="save({ contactStart: prefs.contactStart })" />
                  至 <input v-model="prefs.contactEnd" aria-label="结束" type="time" @change="save({ contactEnd: prefs.contactEnd })" />
                </label>
                <p>22:00 到次日 08:00 始终安静。来电还需在系统能力中开启，仅限 10:00 到 21:00。本人预约不占额度。</p>
                <button @click="prefs = pauseContacts('today')">今天安静</button>
                <button @click="prefs = pauseContacts('call')">{{ prefs.pauseCalls ? '来电已暂停' : '暂停来电' }}</button>
                <button @click="prefs = pauseContacts('greeting')">{{ prefs.pauseGreetings ? '搭话已暂停' : '暂停搭话' }}</button>
                <button @click="prefs = pauseContacts('bubble')">{{ prefs.pauseBubbles ? '气泡已暂停' : '暂停气泡' }}</button>
                <button @click="prefs = pauseContacts('all')">全部关闭</button>
                <button @click="prefs = pauseContacts('resume')">解除暂停</button>
              </div>
            </AmCard>
            <AmSectionTitle>对话</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="空闲时主动搭话" desc="开启本机自发邀约后，空闲两小时显示一张本地卡片">
                <!-- label 会映射成 aria-label：开关本体无文字，缺了读屏只能念「开关」 -->
                <AmSwitch :model-value="prefs.idleGreeting" label="空闲时主动搭话" @update:model-value="(v) => save({ idleGreeting: v })" />
              </AmListRow>
              <AmListRow title="自我整理记忆" desc="聊得久时她安静地记下值得记的（消耗少量积分）">
                <AmSwitch :model-value="prefs.selfReview" label="自我整理记忆" @update:model-value="(v) => save({ selfReview: v })" />
              </AmListRow>
              <AmListRow title="独处陪伴" desc="长按立绘后她隔一阵自己说一句（每句消耗积分，最多十句）">
                <AmSwitch :model-value="prefs.selfTalk" label="独处陪伴" @update:model-value="(v) => save({ selfTalk: v })" />
              </AmListRow>
              <AmListRow
                title="免打扰时段"
                desc="时段内不主动搭话"
                :value="`${prefs.dndStart} – ${prefs.dndEnd}`"
                chevron
                @click="openDnd"
              />
            </AmCard>
          </section>
        </div>

        <div class="settings-col">
          <section class="settings-sec">
            <AmSectionTitle>界面</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="舞台字幕" desc="显示她说的话">
                <AmSwitch :model-value="prefs.showSubtitles" label="舞台字幕" @update:model-value="(v) => save({ showSubtitles: v })" />
              </AmListRow>
              <AmListRow title="内心 OS 小气泡" desc="互动或闲置时偶尔浮现一句她的心里话（不朗读、不进记录）">
                <AmSwitch :model-value="prefs.innerOs" label="内心 OS 小气泡" @update:model-value="(v) => save({ innerOs: v })" />
              </AmListRow>
              <AmListRow title="显示记忆来源提示" desc="在她的回复下方展示「她想起了…」记忆来源与纠错入口">
                <AmSwitch :model-value="prefs.memorySources" label="显示记忆来源提示" @update:model-value="(v) => save({ memorySources: v })" />
              </AmListRow>
              <AmListRow title="她的轻日记" desc="按本机陪伴档案每天最多写一篇 3–4 句轻日记，不引用聊天原文">
                <AmSwitch :model-value="prefs.diary" label="她的轻日记" @update:model-value="(v) => save({ diary: v })" />
              </AmListRow>
              <AmListRow title="我们的小日报" desc="在回忆册展示当日一起做过的小事文字摘要，不另建存储">
                <AmSwitch :model-value="prefs.dailyGazette" label="我们的小日报" @update:model-value="(v) => save({ dailyGazette: v })" />
              </AmListRow>
              <AmListRow title="她的信 / 留言条" desc="本机延迟小纸条与留言盒，关闭后不再生成新纸条">
                <AmSwitch :model-value="prefs.letters" label="她的信 / 留言条" @update:model-value="(v) => save({ letters: v })" />
              </AmListRow>
              <AmListRow title="纪念日轻提醒" desc="仅由本机档案推导认识天数与首次记录，不打卡不清零">
                <AmSwitch :model-value="prefs.anniversaryReminders" label="纪念日轻提醒" @update:model-value="(v) => save({ anniversaryReminders: v })" />
              </AmListRow>
              <AmListRow title="她想起了…" desc="在今日卡和回忆册回顾一至三天前的本机日记、活动或承诺">
                <AmSwitch :model-value="prefs.memoryCallback" label="她想起了…" @update:model-value="(v) => save({ memoryCallback: v })" />
              </AmListRow>
              <AmListRow title="每日三件小事" desc="每天推荐三件可选的小事，每周还有一件新提议">
                <AmSwitch :model-value="prefs.smallThings" label="每日三件小事" @update:model-value="(v) => save({ smallThings: v })" />
              </AmListRow>
              <AmListRow title="好感与信任展示" desc="在回忆册和今日卡显示数值与等级，隐藏后仍会累积">
                <AmSwitch :model-value="prefs.relationship" label="好感与信任展示" @update:model-value="(v) => save({ relationship: v })" />
              </AmListRow>
              <AmListRow title="桌面语音胶囊" desc="开启后在桌面舞台显示可拖动的状态胶囊，原话另需授权">
                <AmSwitch :model-value="capsuleEnabled(prefs)" label="桌面语音胶囊" @update:model-value="(v) => save({ voiceCapsule: v })" />
              </AmListRow>
              <AmListRow title="一起听一会儿" desc="在歌单播放页手动开启「陪我听」后，她按节拍轻动作陪伴（不抓系统音频、不自动播歌）">
                <AmSwitch :model-value="prefs.listenAlong" label="一起听一会儿" @update:model-value="(v) => save({ listenAlong: v })" />
              </AmListRow>
              <AmListRow title="12 小时制" desc="闹钟时间以上午/下午显示" @click="updateHour12()">
                <AmSwitch :model-value="prefs.hour12" label="12 小时制" @click.stop @update:model-value="updateHour12" />
              </AmListRow>
              <AmListRow v-if="caps.mobileHaptics" title="震动反馈" desc="按键触觉与来电震动" data-testid="settings-haptics-row">
                <AmSwitch :model-value="prefs.vibration" label="震动反馈" @update:model-value="(v) => save({ vibration: v })" />
              </AmListRow>
              <AmListRow title="闹钟铃声" :value="ringtoneLabel" chevron @click="openRingtones" />
              <AmListRow
                v-if="caps.easterEggGallery"
                title="S;G 彩蛋图鉴"
                desc="收集隐藏原声与名台词（不改变正常对话）"
                :value="`${eggGallery.unlockedCount.value}/${eggGallery.totalCount.value}`"
                chevron
                @click="eggGallery.openGallery()"
              />
            </AmCard>
          </section>

          <section v-if="!caps.nativeSystemHost" class="settings-sec" data-testid="settings-web-system-section">
            <AmSectionTitle>系统</AmSectionTitle>
            <AmCard class="group">
              <AmListRow :title="permissionEntryTitle" :desc="permissionEntryDesc" chevron @click="router.push({ name: 'permissions' })" />
              <AmListRow title="她能做什么" desc="查看用途、设备状态和执行前确认方式" chevron @click="router.push({ name: 'abilities' })" />
              <AmListRow title="立绘素材" :desc="cacheSize" />
            </AmCard>
          </section>

          <LocalDiagnostics />

          <section class="settings-sec">
            <AmSectionTitle>账户与关于</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="修改密码" desc="需要验证当前密码，改密后本机保持登录" chevron @click="openPassword" />
              <AmListRow
                title="应用版本"
                :desc="versionRowDesc"
                :value="versionRowValue"
                chevron
                data-testid="settings-app-version-row"
                @click="checkUpdate"
              />
              <AmListRow
                v-if="canConfigureAutoChecks"
                title="自动检查更新"
                desc="启动与每日自动检查新版本"
                data-testid="settings-auto-update-checks-row"
              >
                <AmSwitch
                  :model-value="Boolean(nativeUpdateStatus?.automaticChecks)"
                  :disabled="savingAutoUpdate"
                  label="自动检查更新"
                  @update:model-value="toggleAutoChecks"
                />
              </AmListRow>
              <AmListRow
                v-if="canConfigureAutoDownloads"
                title="后台自动下载更新"
                :desc="caps.isDesktop ? '发现新版本后自动下载，退出时安装' : '发现新版本后自动下载安装包'"
                data-testid="settings-auto-update-downloads-row"
              >
                <AmSwitch
                  :model-value="Boolean(nativeUpdateStatus?.automaticDownloads)"
                  :disabled="savingAutoUpdate"
                  label="后台自动下载更新"
                  @update:model-value="toggleAutoDownloads"
                />
              </AmListRow>
              <AmListRow title="热更新版本" :value="bundleVersion" />
              <AmListRow title="服务器" :value="getBaseUrl().replace(/^https?:\/\//, '')" />
            </AmCard>
          </section>
        </div>
      </div>

      <div class="settings-footer">
        <AmButton variant="danger" class="page__logout" @click="logout">退出登录</AmButton>
      </div>
    </div>

    <AmDialog
      :open="pwdOpen"
      title="修改密码"
      message="新密码需同时包含数字和大小写字母。本机保持登录，改密后其他设备需用新密码重新登录。"
      confirm-text="保存"
      :loading="changingPassword"
      @confirm="submitPassword"
      @cancel="pwdOpen = false"
    >
      <div class="pwd">
        <AmInput v-model="pwdOld" label="当前密码" type="password" autocomplete="current-password" />
        <AmInput v-model="pwdNew" label="新密码" type="password" autocomplete="new-password" />
        <AmInput v-model="pwdConfirm" label="确认新密码" type="password" autocomplete="new-password" />
        <p v-if="pwdError" class="pwd__error" role="alert">{{ pwdError }}</p>
      </div>
    </AmDialog>

    <AmDialog
      :open="editingDnd"
      title="免打扰时段"
      message="时段内她不会主动搭话。支持跨午夜，如 23:00 – 07:00。"
      confirm-text="保存"
      @confirm="saveDnd"
      @cancel="editingDnd = false"
    >
      <div class="dnd">
        <label class="dnd__field">
          <span>开始</span>
          <input v-model="dndStart" type="time" class="dnd__input" />
        </label>
        <span class="dnd__dash">–</span>
        <label class="dnd__field">
          <span>结束</span>
          <input v-model="dndEnd" type="time" class="dnd__input" />
        </label>
      </div>
    </AmDialog>

    <AmDialog
      :open="Boolean(pendingUpdate)"
      :title="pendingUpdateTitle"
      :message="pendingUpdate?.changelog || pendingUpdate?.description || '包含功能改进与问题修复。'"
      :confirm-text="pendingUpdateConfirmText"
      cancel-text="稍后再说"
      @confirm="runUpdate()"
      @cancel="pendingUpdate = null"
    >
      <div v-if="canInstallOnQuit" class="update-extra">
        <AmButton variant="dim" block @click="runUpdate({ onQuit: true })">
          下载并在退出时自动安装
        </AmButton>
      </div>
    </AmDialog>

    <AmDialog
      :open="pickingRingtone"
      title="闹钟铃声"
      message="点选即试听。命运石之门原声，与老版同一套。"
      confirm-text="就这首"
      @confirm="saveRingtone"
      @cancel="cancelRingtone"
    >
      <div class="tones">
        <button
          v-for="t in RINGTONES"
          :key="t.id"
          class="tones__item"
          :class="{ 'tones__item--on': ringtoneChoice === t.id }"
          @click="previewRingtone(t.id)"
        >
          {{ t.label }}
        </button>
      </div>
    </AmDialog>
  </div>
</template>

<style scoped>
.contact-controls { padding: 12px 16px; line-height: 1.6; font-size: 14px; }
.contact-controls label { display: inline-block; margin-right: 8px; }
.contact-controls button, .contact-controls select, .contact-controls input[type=time] {
  color: inherit; background: transparent; border: 1px solid currentColor; border-radius: 8px; padding: 8px;
  margin: 4px; min-height: 40px;
}
.page__body { display: flex; flex-direction: column; }
/* 滚动由全局 .page__body 负责，卡片不能收缩裁掉内部的行。 */
.page__body > * { flex: 0 0 auto; }

.settings-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 20px;
  align-items: start;
}
@media (min-width: 860px) {
  .settings-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 20px;
  }
}
.settings-col { display: flex; flex-direction: column; gap: 20px; min-width: 0; }
.settings-sec { min-width: 0; }
.group { margin-bottom: 0; }
.group :deep(.card__body) { padding: 0; }

.settings-footer {
  margin-top: 28px;
  display: flex;
  justify-content: flex-end;
}
.page__logout { width: 100%; }
@media (min-width: 640px) {
  .page__logout { width: auto; min-width: 180px; }
}

.dnd { display: flex; align-items: flex-end; justify-content: center; gap: 12px; margin-top: 14px; }
.update-extra { margin-top: 12px; }
.pwd { display: flex; flex-direction: column; gap: 10px; margin-top: 14px; text-align: left; }
.pwd__error { margin: 0; font-size: 12px; line-height: 1.5; color: var(--crimson); }
.dnd__field { display: flex; flex-direction: column; gap: 6px; font-size: 11px; color: var(--text-2); }
.dnd__dash { padding-bottom: 9px; color: var(--text-2); }
.dnd__input {
  height: 38px; padding: 0 10px;
  border: 1px solid var(--line); border-radius: var(--r-card);
  background: var(--surface); color: var(--text);
  font-family: var(--font-mono); font-size: 13px;
  color-scheme: dark;
  transition: border-color var(--t-fast) ease-out, box-shadow var(--t-fast) ease-out;
}
.dnd__input:focus {
  border-color: var(--gold);
  box-shadow: 0 0 0 3px rgba(255, 215, 0, 0.14);
  outline: none;
}

.tones {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 14px;
  max-height: 40vh;
  overflow-y: auto;
  overscroll-behavior: contain;
}
.tones__item {
  padding: 10px 12px;
  text-align: left;
  border: 1px solid var(--line);
  border-radius: var(--r-card);
  font-size: 13px;
  color: var(--text-2);
  cursor: pointer;
  transition: border-color var(--t-fast) ease-out, color var(--t-fast) ease-out, background-color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .tones__item:hover { border-color: var(--gold-dim); color: var(--text); }
}
.tones__item--on { border-color: var(--gold); color: var(--gold); background: rgba(255, 215, 0, 0.09); }
</style>
