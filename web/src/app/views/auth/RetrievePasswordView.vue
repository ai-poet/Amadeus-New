<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useRouter } from 'vue-router';
import { authApi } from '@/app/api';
import { AmBackdrop, AmButton, AmInput, AmLogo, AmStatusBar } from '@/app/components/am';
import { useEmailCaptcha } from '@/app/composables/useEmailCaptcha';
import { toast } from '@/app/platform/feedback';
import { ApiError } from '@/app/platform/http';

/**
 * 找回密码。
 *
 * 不做这一屏的代价是：用户忘了密码就永久进不来 —— 账号里有她全部的记忆。
 *
 * 走邮箱路径。服务端 enable_mobile_register 在 test 环境是关的，
 * 手机号那条会被直接拒。
 */
const router = useRouter();

const {
  email,
  captcha,
  captchaId,
  captchaSrc,
  emailCode,
  sending,
  cooldown,
  canSend,
  emailValid,
  refreshCaptcha,
  sendEmailCode,
} = useEmailCaptcha();

const password = ref('');
const confirm = ref('');
const showPassword = ref(false);
const loading = ref(false);
const error = ref('');

const canSubmit = computed(
  () =>
    !loading.value &&
    emailValid.value &&
    emailCode.value.trim().length > 0 &&
    password.value.length >= 6 &&
    password.value === confirm.value,
);

onMounted(refreshCaptcha);

async function onSend() {
  error.value = await sendEmailCode();
}

async function submit() {
  error.value = '';
  if (!emailValid.value) return (error.value = '请输入有效的邮箱地址');
  if (password.value.length < 6) return (error.value = '新密码至少 6 位');
  if (password.value !== confirm.value) return (error.value = '两次输入的密码不一致');
  if (!emailCode.value.trim()) return (error.value = '请输入邮箱验证码');

  loading.value = true;
  try {
    await authApi.retrievePassword({
      email: email.value.trim(),
      code: emailCode.value.trim(),
      password: password.value,
      captcha: captcha.value.trim(),
      captchaId: captchaId.value,
    });
    toast('密码已重置，请用新密码登录', 'success');
    await router.replace({ name: 'login' });
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : '重置失败，请重试';
    // 图形码已被消费，且邮箱验证码多半也失效了
    refreshCaptcha();
    emailCode.value = '';
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <div class="page rp">
    <AmStatusBar />
    <AmBackdrop :dim="0.66" />

    <div class="page__body rp__body">
      <div class="rp__inner">
      <div class="rp__brand">
        <AmLogo variant="wordmark" :size="110" />
      </div>

      <h1 class="rp__title">找回密码</h1>
      <p class="rp__sub">验证邮箱后设置新密码。她记得的东西都还在。</p>

      <form class="rp__form" @submit.prevent="submit">
        <AmInput
          v-model="email"
          label="注册邮箱"
          type="email"
          placeholder="you@example.com"
          autocomplete="email"
          inputmode="email"
        />

        <AmInput v-model="captcha" label="图形验证码" placeholder="五位字符" inputmode="text">
          <template #suffix>
            <button type="button" class="rp__captcha" title="点击换一张" @click="refreshCaptcha">
              <img v-if="captchaSrc" :src="captchaSrc" alt="图形验证码" />
            </button>
          </template>
        </AmInput>

        <AmInput
          v-model="emailCode"
          label="邮箱验证码"
          placeholder="查收邮件后填写"
          inputmode="numeric"
        >
          <template #suffix>
            <button type="button" class="rp__send" :disabled="!canSend" @click="onSend">
              {{ cooldown > 0 ? `${cooldown}s` : sending ? '发送中' : '发送' }}
            </button>
          </template>
        </AmInput>

        <AmInput
          v-model="password"
          label="新密码"
          :type="showPassword ? 'text' : 'password'"
          placeholder="至少 6 位"
          autocomplete="new-password"
        >
          <template #suffix>
            <button type="button" class="rp__toggle" @click="showPassword = !showPassword">
              {{ showPassword ? 'HIDE' : 'SHOW' }}
            </button>
          </template>
        </AmInput>

        <AmInput
          v-model="confirm"
          label="确认新密码"
          :type="showPassword ? 'text' : 'password'"
          placeholder="再输入一次"
          autocomplete="new-password"
        />

        <p v-if="error" class="rp__error" role="alert">{{ error }}</p>

        <AmButton variant="primary" block :loading="loading" :disabled="!canSubmit" type="submit">
          重 置 密 码
        </AmButton>
        <AmButton variant="dim" block @click="router.back()">返回登录</AmButton>
      </form>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* 骨架复用全局 .page / .page__body，这里只叠差异：
   relative + 内容层 relative 是给 absolute 的背景层让位 */
.rp { position: relative; overflow: hidden; }
.rp__body { position: relative; padding: 28px 20px 24px; overscroll-behavior: contain; max-width: none; margin: 0; }
/* 滚动容器必须通栏：原先 .rp__body 自己限宽 480px 居中，滚动条停在视口中部（DEF P3）。
   内容用 .rp__inner 限宽居中，滚动条回到视口最右。全局 @media(≥860px) 的
   .page__body 限宽 920 也在上面 .rp__body 里被 max-width:none 覆盖。 */
.rp__inner { width: 100%; max-width: 480px; margin: 0 auto; }
@media (min-width: 640px) {
  .rp__body { padding: 32px 32px 28px; }
}

.rp__brand { display: flex; align-items: center; }
.rp__title { margin: 20px 0 6px; font-size: 22px; font-weight: 600; line-height: 1.25; color: var(--text-hi); text-wrap: balance; }
.rp__sub { margin: 0 0 22px; font-size: 13px; line-height: 1.65; color: var(--text-2); text-wrap: pretty; }

.rp__form { display: flex; flex-direction: column; gap: 14px; }

.rp__toggle,
.rp__send {
  font-family: var(--font-mono);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.1em;
  color: var(--gold);
  padding: 6px;
  cursor: pointer;
}
.rp__send:disabled { color: var(--text-3); cursor: not-allowed; }

.rp__captcha { display: block; line-height: 0; cursor: pointer; }
.rp__captcha img { height: 28px; border-radius: var(--r-badge); }

.rp__error { margin: 0; font-size: 12px; line-height: 1.6; color: var(--crimson); text-wrap: pretty; }
</style>
