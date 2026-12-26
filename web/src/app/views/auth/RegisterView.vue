<script setup lang="ts">
import { computed, onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { authApi } from '@/app/api';
import { AmBackdrop, AmButton, AmInput, AmLogo, AmStatusBar } from '@/app/components/am';
import { useEmailCaptcha } from '@/app/composables/useEmailCaptcha';
import { toast } from '@/app/platform/feedback';
import { ApiError } from '@/app/platform/http';
import { postAuthTarget } from '@/app/platform/onboarding';
import { resolvePostLoginRedirect } from '@/app/router/authGuard';
import { useAmAuthStore } from '@/app/stores/auth';

/**
 * 注册。
 *
 * 走邮箱而不是设计稿画的手机号：服务端 pub-config 实测
 * enableMobileRegister=false、enableEmailRegister=true，
 * 手机号那条路后端根本没开。
 *
 * 两道验证码是串联的：图形验证码先过，才能请求邮箱验证码 ——
 * 服务端 /user/emailVerification 本身就要校验图形码。
 */
const route = useRoute();
const router = useRouter();
const auth = useAmAuthStore();

// 图形码 + 邮箱验证码 + 冷却这套逻辑与找回密码屏完全一致，抽在 composable 里
const {
  email,
  captcha,
  captchaId,
  captchaSrc,
  emailCode: emailCaptcha,
  sending,
  cooldown,
  canSend: canSendEmail,
  emailValid,
  refreshCaptcha,
  sendEmailCode: doSendEmailCode,
} = useEmailCaptcha();

const password = ref('');
const confirm = ref('');
const showPassword = ref(false);

const loading = ref(false);
const error = ref('');

const mobileOnly = computed(
  () => auth.publicConfig?.enableEmailRegister === false,
);

onMounted(() => {
  void auth.loadPublicConfig();
  refreshCaptcha();
});

async function sendEmailCode() {
  error.value = await doSendEmailCode();
}

async function submit() {
  error.value = '';
  if (!emailValid.value) return (error.value = '请输入有效的邮箱地址');
  if (password.value.length < 6) return (error.value = '密码至少 6 位');
  if (password.value !== confirm.value) return (error.value = '两次输入的密码不一致');
  if (!captcha.value.trim()) return (error.value = '请输入图形验证码');
  if (!emailCaptcha.value.trim()) return (error.value = '请输入邮箱验证码');

  loading.value = true;
  try {
    await authApi.register({
      // 服务端把用户名与邮箱视作同一个标识，这里统一用邮箱
      username: email.value.trim(),
      email: email.value.trim(),
      password: password.value,
      captcha: captcha.value.trim(),
      captchaId: captchaId.value,
      emailCaptcha: emailCaptcha.value.trim(),
    });
    toast('注册成功，正在为你登录', 'success');
    // 注册接口不保证回传可用的登录态，稳妥起见再走一次登录
    await auth.login({
      username: email.value.trim(),
      password: password.value,
      captcha: captcha.value.trim(),
      captchaId: captchaId.value,
    });
    const redirect = resolvePostLoginRedirect(route.query.redirect);
    if (redirect) {
      await router.replace(redirect);
    } else {
      await router.replace({ name: postAuthTarget() });
    }
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : '注册失败，请重试';
    refreshCaptcha();
    emailCaptcha.value = '';
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <div class="page reg">
    <AmStatusBar />
    <AmBackdrop :dim="0.66" />
    <div class="page__body reg__body">
      <div class="reg__brand">
        <AmLogo variant="wordmark" :size="110" />
      </div>

      <h1 class="reg__title">创建账号</h1>
      <p class="reg__sub">注册后她会开始记住你 —— 作息、项目、口味。</p>

      <!-- 后端关掉邮箱注册时如实说明，而不是让用户对着填不通的表单发呆 -->
      <p v-if="mobileOnly" class="reg__error" role="alert">
        服务端当前未开放邮箱注册，请联系管理员。
      </p>

      <form class="reg__form" @submit.prevent="submit">
        <AmInput
          v-model="email"
          label="邮箱"
          type="email"
          placeholder="you@example.com"
          autocomplete="email"
          inputmode="email"
        />

        <AmInput
          v-model="password"
          label="密码"
          :type="showPassword ? 'text' : 'password'"
          placeholder="至少 6 位"
          autocomplete="new-password"
        >
          <template #suffix>
            <button type="button" class="reg__toggle" @click="showPassword = !showPassword">
              {{ showPassword ? 'HIDE' : 'SHOW' }}
            </button>
          </template>
        </AmInput>

        <AmInput
          v-model="confirm"
          label="确认密码"
          :type="showPassword ? 'text' : 'password'"
          placeholder="再输入一次"
          autocomplete="new-password"
        />

        <AmInput v-model="captcha" label="图形验证码" placeholder="五位字符" inputmode="text">
          <template #suffix>
            <button type="button" class="reg__captcha" title="点击换一张" @click="refreshCaptcha">
              <img v-if="captchaSrc" :src="captchaSrc" alt="图形验证码" />
            </button>
          </template>
        </AmInput>

        <AmInput v-model="emailCaptcha" label="邮箱验证码" placeholder="查收邮件后填写" inputmode="numeric">
          <template #suffix>
            <button
              type="button"
              class="reg__send"
              :disabled="!canSendEmail"
              @click="sendEmailCode"
            >
              {{ cooldown > 0 ? `${cooldown}s` : sending ? '发送中' : '发送' }}
            </button>
          </template>
        </AmInput>

        <p v-if="error" class="reg__error" role="alert">{{ error }}</p>

        <AmButton variant="primary" block :loading="loading" type="submit">注 册</AmButton>
        <AmButton variant="dim" block @click="router.back()">返回登录</AmButton>
      </form>
    </div>
  </div>
</template>

<style scoped>
/* 骨架复用全局 .page / .page__body，这里只叠差异：
   relative + 内容层 relative 是给 absolute 的背景层让位，否则会盖住表单 */
.reg { position: relative; min-height: 0; }
.reg__body {
  position: relative;
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 28px 20px max(24px, env(safe-area-inset-bottom));
}
@media (min-width: 640px) {
  .reg__body {
    max-width: 480px;
    width: 100%;
    margin: auto;
    padding: 32px 32px 28px;
  }
}

.reg__brand { display: flex; align-items: center; }

.reg__title { margin: 20px 0 6px; font-size: 22px; font-weight: 600; line-height: 1.25; color: var(--text-hi); text-wrap: balance; }
.reg__sub { margin: 0 0 22px; font-size: 13px; line-height: 1.65; color: var(--text-2); text-wrap: pretty; }

.reg__form { display: flex; flex-direction: column; gap: 14px; }

/* 矮屏只收紧留白，输入框和按钮保持原高度；错误提示撑开后仍可滚动。 */
@media (max-height: 760px) {
  .reg__body { padding-top: 18px; }
  .reg__title { margin-top: 14px; }
  .reg__sub { margin-bottom: 14px; }
  .reg__form { gap: 12px; }
}

.reg__toggle,
.reg__send {
  font-family: var(--font-mono);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.1em;
  color: var(--gold);
  padding: 6px;
  cursor: pointer;
}
.reg__send:disabled { color: var(--text-3); cursor: not-allowed; }

.reg__captcha { display: block; line-height: 0; cursor: pointer; }
.reg__captcha img { height: 28px; border-radius: var(--r-badge); }

.reg__error { margin: 0; font-size: 12px; line-height: 1.6; color: var(--crimson); text-wrap: pretty; }
</style>
