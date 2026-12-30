<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue';
import { useRouter } from 'vue-router';
import { authApi } from '@/app/api';
import { AmButton, AmCard, AmDialog, AmInput, AmListRow, AmPageHeader, AmSectionTitle, AmStatusBar, AmSwitch } from '@/app/components/am';
import { useEasterEggGallery } from '@/app/composables/useEasterEggGallery';
import { downloadAndInstall } from '@/app/platform/appUpdate';
import { syncStandbyService } from '@/app/platform/audioBackground';
import { toast } from '@/app/platform/feedback';
import { getBaseUrl } from '@/app/platform/http';
import { appProfile, isAndroid } from '@/app/platform/native';
import { hasNsgoAndroidHost, isNsgoDesktop, isNsgoHost } from '@/app/platform/nsgo';
import { activeBackendState } from '@/app/platform/nsgoProviders';
import { checkNativeVersion, isNewerThanInstalled, storedBundleVersion, type NativeVersion } from '@/app/platform/ota';
import { getPrefs, nextSwitchValue, setPrefs, type AppPrefs } from '@/app/platform/prefs';
import { setStorage } from '@/app/platform/storage';
import { playSfx, RINGTONES, stopSfx } from '@/app/services/audio/sfx';
import { wsManager } from '@/app/services/websocket';
import { resolvePasswordChangeSession, validatePasswordChange } from '@/app/services/account/password';
import { loadSpriteManifest } from '@/app/stage';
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
const inNsgo = isNsgoHost();
const isDesktop = isNsgoDesktop();
const showAndroidKeepAlive = !isNsgoHost() || hasNsgoAndroidHost();
const showApkUpdate = !isNsgoHost() || isAndroid();

function save(patch: Partial<AppPrefs>) {
  prefs.value = setPrefs(patch);
}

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

// ---------------------------------------------------------------- 版本信息与 APK 更新

const appVersion = ref('2.0.0');
// 键名统一走 platform/ota：这里曾手写 'webBundleVersion' 而 ota 写的是
// 'ota.bundleVersion'，两行版本号里的热更那行永远显示 `—`
const bundleVersion = ref(storedBundleVersion() || '—');
const cacheSize = ref('—');

const checkingUpdate = ref(false);
const pendingUpdate = ref<NativeVersion | null>(null);
const updating = ref(false);
/** 下载进度文案，显示在「应用版本」行的 value 位置 */
const updateStatus = ref('');

async function checkUpdate() {
  if (checkingUpdate.value || updating.value) return;
  checkingUpdate.value = true;
  updateStatus.value = '检查中…';
  try {
    const latest = await checkNativeVersion();
    // 与冷启动检查共用同一套比较（platform/ota.isNewerThanInstalled）
    if (!latest || !(await isNewerThanInstalled(latest))) {
      toast('已是最新版本', 'success');
      return;
    }
    pendingUpdate.value = latest;
  } finally {
    checkingUpdate.value = false;
    updateStatus.value = '';
  }
}

async function runUpdate() {
  const ver = pendingUpdate.value;
  if (!ver) return;
  pendingUpdate.value = null;
  updating.value = true;
  try {
    const done = await downloadAndInstall(ver, (stage, p) => {
      if (stage === 'downloading' && p) updateStatus.value = `下载中 ${p.percent}%`;
      else if (stage === 'installing') updateStatus.value = '调起安装器…';
    });
    if (!done) {
      // 停在授权引导：用户从系统设置回来后需要重新点一次
      toast('请允许安装权限后，再点一次「应用版本」', 'info', 4000);
    }
  } catch (e) {
    toast(e instanceof Error ? e.message : '更新失败', 'error');
  } finally {
    updating.value = false;
    updateStatus.value = '';
  }
}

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
  // 版本号走 platform 层（Web 降级也在那里处理），view 不直接依赖宿主细节
  const { version, build } = await appProfile();
  if (version) appVersion.value = build && build !== '0' ? `${version} (${build})` : version;
  await skin.waitInFlight();
  await refreshSpriteCount();
});

watch([() => skin.effectiveSkin, () => skin.skinVersion], () => {
  void refreshSpriteCount();
});

// 试听铃声是循环播放的：用系统返回键离开这一屏也必须停，
// 不然铃声会无限循环放下去
onUnmounted(() => stopSfx());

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
          <section v-if="inNsgo" class="settings-sec">
            <AmSectionTitle>连接与系统</AmSectionTitle>
            <AmCard class="group">
              <AmListRow
                title="连接与模型（Provider）"
                desc="切换赛灵云端、通义千问 / OpenAI 实时语音或 DeepSeek / Ollama"
                :value="activeBackendState.profileName"
                chevron
                @click="router.push({ name: 'providers' })"
              />
              <AmListRow
                :title="isDesktop ? '系统能力与桌宠' : '系统能力与来电'"
                :desc="isDesktop
                  ? '桌宠定时冒泡、全局快捷键、提醒口吻与内置 MCP'
                  : '她主动来电、提醒口吻、系统权限与内置 MCP'"
                chevron
                @click="router.push({ name: 'system' })"
              />
              <AmListRow v-if="showAndroidKeepAlive" title="后台保活" desc="锁屏后继续听（录音走前台服务）">
                <AmSwitch :model-value="prefs.keepAlive" label="后台保活" @update:model-value="(v) => save({ keepAlive: v })" />
              </AmListRow>
              <AmListRow v-if="showAndroidKeepAlive" title="常驻通知" desc="状态栏显示 Amadeus 图标">
                <AmSwitch :model-value="prefs.persistentNotification" label="常驻通知" @update:model-value="togglePersistent" />
              </AmListRow>
              <!-- 首启引导只出现一次，这里是回访入口——来电/闹钟不响先来这排查 -->
              <AmListRow
                :title="isDesktop ? '权限与能力授权' : '权限与保活'"
                :desc="isDesktop ? '麦克风、摄像头、通知权限及能力授权' : '来电、闹钟、锁屏收听所需的系统开关'"
                chevron
                @click="router.push({ name: 'permissions' })"
              />
              <AmListRow title="立绘素材" :desc="cacheSize" />
            </AmCard>
          </section>

          <section class="settings-sec">
            <AmSectionTitle>对话</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="空闲时主动搭话" desc="超过 2 小时无互动">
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
              <AmListRow title="12 小时制" desc="闹钟时间以上午/下午显示" @click="updateHour12()">
                <AmSwitch :model-value="prefs.hour12" label="12 小时制" @click.stop @update:model-value="updateHour12" />
              </AmListRow>
              <AmListRow title="震动反馈" desc="按键触觉与来电震动">
                <AmSwitch :model-value="prefs.vibration" label="震动反馈" @update:model-value="(v) => save({ vibration: v })" />
              </AmListRow>
              <AmListRow title="闹钟铃声" :value="ringtoneLabel" chevron @click="openRingtones" />
              <AmListRow
                title="S;G 彩蛋图鉴"
                desc="收集隐藏原声与名台词（不改变正常对话）"
                :value="`${eggGallery.unlockedCount.value}/${eggGallery.totalCount.value}`"
                chevron
                @click="eggGallery.openGallery()"
              />
            </AmCard>
          </section>

          <section v-if="!inNsgo" class="settings-sec">
            <AmSectionTitle>系统</AmSectionTitle>
            <AmCard class="group">
              <AmListRow v-if="showAndroidKeepAlive" title="后台保活" desc="锁屏后继续听（录音走前台服务）">
                <AmSwitch :model-value="prefs.keepAlive" label="后台保活" @update:model-value="(v) => save({ keepAlive: v })" />
              </AmListRow>
              <AmListRow v-if="showAndroidKeepAlive" title="常驻通知" desc="状态栏显示 Amadeus 图标">
                <AmSwitch :model-value="prefs.persistentNotification" label="常驻通知" @update:model-value="togglePersistent" />
              </AmListRow>
              <AmListRow title="权限与保活" desc="来电、闹钟、锁屏收听所需的系统开关" chevron @click="router.push({ name: 'permissions' })" />
              <AmListRow title="立绘素材" :desc="cacheSize" />
            </AmCard>
          </section>

          <section class="settings-sec">
            <AmSectionTitle>账户与关于</AmSectionTitle>
            <AmCard class="group">
              <AmListRow title="修改密码" desc="需要验证当前密码，改密后本机保持登录" chevron @click="openPassword" />
              <AmListRow
                title="应用版本"
                :desc="showApkUpdate ? '点击检查 APK 更新' : '点击检查新版本'"
                :value="updateStatus || appVersion"
                chevron
                @click="checkUpdate"
              />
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
      :title="`发现新版本 ${pendingUpdate?.versionName ?? ''}`"
      :message="pendingUpdate?.changelog || pendingUpdate?.description || '包含功能改进与问题修复。'"
      :confirm-text="pendingUpdate?.fileSize ? `下载（${pendingUpdate.fileSize}）` : '下载并安装'"
      @confirm="runUpdate"
      @cancel="pendingUpdate = null"
    />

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
