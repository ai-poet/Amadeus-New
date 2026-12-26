<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRouter } from 'vue-router';
import { authApi } from '@/app/api';
import {
  AmAvatar,
  AmButton,
  AmCard,
  AmInput,
  AmPageHeader,
  AmSkeleton,
  AmStatusBar,
} from '@/app/components/am';
import { useAsyncResource } from '@/app/composables/useAsyncResource';
import { AVATAR_ACCEPT, prepareAvatar } from '@/app/platform/avatar';
import { pickNsgoImage, useNsgoFilePicker } from '@/app/platform/filePicker';
import { toast } from '@/app/platform/feedback';
import { ApiError } from '@/app/platform/http';
import { useAmAuthStore } from '@/app/stores/auth';

/**
 * 资料编辑。
 *
 * 服务端 PUT /user/info 只认这四个字段，其余（用户名、邮箱）不可改 ——
 * 那两个是登录凭据，界面上如实展示为只读，而不是给个改不动的输入框。
 */
const router = useRouter();
const auth = useAmAuthStore();

const nickname = ref('');
const bio = ref('');
const birthday = ref('');
const avatar = ref('');

const saving = ref(false);

/** 只读信息，展示用 */
const account = ref<{ username: string; email: string }>({ username: '', email: '' });

const dirty = ref(false);
const canSave = computed(() => !saving.value && dirty.value);

function markDirty() {
  dirty.value = true;
}

const { loading, error } = useAsyncResource(async () => {
  const me = await authApi.userInfo();
  account.value = { username: me.username ?? '', email: me.email ?? '' };
  nickname.value = me.nickname ?? '';
  bio.value = me.bio ?? '';
  birthday.value = me.birthday ?? '';
  avatar.value = me.avatar ?? '';
  dirty.value = false;
});

/**
 * 头像上传链路。
 *
 * 与其它字段不同，头像是「选完即保存」：原图要在本机裁成 512 方图再传，
 * 用户看不到进度就会以为没反应，所以上传中禁用按钮、失败文案留在页面上。
 */
const avatarInput = ref<HTMLInputElement | null>(null);
const uploadingAvatar = ref(false);
const avatarError = ref('');

async function uploadAvatarFile(file: File) {
  if (uploadingAvatar.value) return;
  uploadingAvatar.value = true;
  avatarError.value = '';
  try {
    const blob = await prepareAvatar(file);
    const url = await authApi.uploadAvatar(blob);
    await authApi.updateUserInfo({ avatar: url });
    avatar.value = url;
    // store 里缓存的是旧头像，不刷新的话「我的」页还是上一张
    await auth.fetchUser();
    toast('头像已更新', 'success');
  } catch (e) {
    // 压缩、网络、服务端任一环失败都要用户看得见
    avatarError.value = e instanceof Error ? e.message : '头像上传失败';
    toast(avatarError.value, 'error');
  } finally {
    uploadingAvatar.value = false;
  }
}

async function onAvatarPicked() {
  const input = avatarInput.value;
  const file = input?.files?.[0];
  if (!input || !file || uploadingAvatar.value) return;
  // 清空选择值，失败后还能再次选中同一张图
  input.value = '';
  await uploadAvatarFile(file);
}

async function triggerAvatarPick() {
  if (uploadingAvatar.value) return;
  if (useNsgoFilePicker()) {
    try {
      const file = await pickNsgoImage({ maxDimension: 1024, quality: 0.9 });
      if (file) await uploadAvatarFile(file);
    } catch (e) {
      avatarError.value = e instanceof Error ? e.message : '选图失败';
      toast(avatarError.value, 'error');
    }
    return;
  }
  avatarInput.value?.click();
}

async function save() {
  if (!canSave.value) return;
  saving.value = true;
  error.value = '';
  try {
    // 头像已在上传时单独落库，这里不再重复提交，避免覆盖成旧地址
    await authApi.updateUserInfo({
      nickname: nickname.value.trim(),
      bio: bio.value.trim(),
      // 空串会被服务端当成「清空」，这里保持原样传递，由用户决定
      birthday: birthday.value.trim(),
    });
    // store 里缓存着用户信息，不刷新的话「我的」页还是旧昵称
    await auth.fetchUser();
    dirty.value = false;
    toast('已保存', 'success');
    router.back();
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : '保存失败';
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <div class="page">
    <AmStatusBar />
    <div class="page__body">
      <AmPageHeader title="编辑资料" eyebrow="Account · Profile">
        <template #action><button class="page__back" @click="router.back()">返回</button></template>
      </AmPageHeader>

      <AmSkeleton v-if="loading" :rows="4" :height="56" />

      <template v-else>
        <AmCard variant="hint">
          用户名与邮箱是登录凭据，不能在这里改。
          换邮箱请先用「找回密码」验证新地址。
        </AmCard>

        <div class="ro">
          <div class="ro__row"><span>用户名</span><span class="num">{{ account.username || '—' }}</span></div>
          <div class="ro__row"><span>邮箱</span><span class="num">{{ account.email || '—' }}</span></div>
        </div>

        <form class="form" @submit.prevent="save">
          <AmInput
            v-model="nickname"
            label="昵称"
            placeholder="她怎么称呼你"
            @update:model-value="markDirty"
          />

          <AmInput
            v-model="birthday"
            label="生日"
            placeholder="yyyy-MM-dd"
            inputmode="numeric"
            @update:model-value="markDirty"
          />

          <label class="field">
            <span class="field__label">简介</span>
            <textarea
              v-model="bio"
              class="field__area"
              rows="4"
              placeholder="想让她知道的事 —— 作息、在做的项目、口味"
              @input="markDirty"
            />
          </label>

          <!-- 头像：与其他字段不同，选图即上传，不需要再点保存。
               原图在本地裁成 512 方图，弱网下也不会传一张 8 MB 的照片。 -->
          <div class="avatar">
            <AmAvatar :src="avatar" :name="nickname" :size="52" ring />
            <div class="avatar__field">
              <span class="field__label">头像</span>
              <input
                ref="avatarInput"
                type="file"
                :accept="AVATAR_ACCEPT"
                hidden
                aria-label="选择头像图片"
                @change="onAvatarPicked"
              />
              <AmButton
                variant="outline"
                size="sm"
                :loading="uploadingAvatar"
                :disabled="uploadingAvatar"
                @click="triggerAvatarPick"
              >{{ uploadingAvatar ? '处理中…' : '更换头像' }}</AmButton>
              <p v-if="avatarError" class="avatar__error" role="alert">{{ avatarError }}</p>
              <p v-else class="avatar__hint">png / jpg / webp / gif，不超过 2 MB；居中裁成正方形上传</p>
            </div>
          </div>

          <p v-if="error" class="form__error" role="alert">{{ error }}</p>

          <AmButton variant="primary" block :loading="saving" :disabled="!canSave" type="submit">
            保 存
          </AmButton>
        </form>
      </template>
    </div>
  </div>
</template>

<style scoped>
/* 预览与输入并排：头像是个方形块，和单行输入并排正好齐高 */
.avatar { display: flex; align-items: flex-start; gap: 14px; }
.avatar__field { flex: 1; min-width: 0; display: flex; flex-direction: column; align-items: flex-start; gap: 6px; }
.avatar__hint { margin: 0; font-size: 10px; line-height: 1.6; color: var(--text-3); }
.avatar__error { margin: 0; font-size: 11px; line-height: 1.6; color: var(--crimson); }

.page__body { padding: 24px 20px 24px; }

.ro { margin: 12px 0 18px; }
.ro__row {
  display: flex; align-items: baseline; justify-content: space-between; gap: 12px;
  padding: 10px 0; border-bottom: 1px solid var(--line);
  font-size: 12px; color: var(--text-2);
}
.ro__row:last-child { border-bottom: none; }
.ro__row .num { color: var(--text-3); font-size: 11px; word-break: break-all; text-align: right; }

.form { display: flex; flex-direction: column; gap: 14px; }

.field { display: block; }
.field__label {
  display: block; margin-bottom: 7px;
  font-family: var(--font-mono); font-size: 10px;
  letter-spacing: var(--ls-hud); text-transform: uppercase; color: var(--text-2);
}
.field__area {
  width: 100%;
  padding: 11px 12px;
  border-radius: var(--r-card);
  border: 1px solid var(--line);
  background: var(--surface);
  color: var(--text);
  font-family: var(--font-sans);
  font-size: 13px;
  line-height: 1.7;
  resize: vertical;
}
.field__area:focus-visible { border-color: var(--gold); }

.form__error { margin: 0; font-size: 11px; line-height: 1.7; color: var(--crimson); }
</style>
