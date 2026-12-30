<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmBackdrop, AmButton, AmInput, AmLogo, AmStatusBar } from '@/app/components/am';
import { useImageCaptcha } from '@/app/composables/useImageCaptcha';
import { ApiError } from '@/app/platform/http';
import { getPlatformCapabilities } from '@/app/platform/platformCapabilities';
import { postAuthTarget } from '@/app/platform/onboarding';
import { resolvePostLoginRedirect } from '@/app/router/authGuard';
import { useAmAuthStore } from '@/app/stores/auth';

const router = useRouter();
const route = useRoute();
const auth = useAmAuthStore();
const canConfigureProviders = getPlatformCapabilities().localProviders;

// 改密成功会失效所有 token，跳回登录时带上账号省一次手输
const username = ref(typeof route.query.account === 'string' ? route.query.account : '');
const password = ref('');
const { captcha, captchaId, captchaSrc, refreshCaptcha } = useImageCaptcha();
const showPassword = ref(false);
const loading = ref(false);
const error = ref('');

onMounted(() => {
  void auth.loadPublicConfig();
  refreshCaptcha();
});

async function submit() {
  error.value = '';
  if (!username.value.trim()) return (error.value = '请输入账号');
  if (!password.value) return (error.value = '请输入密码');
  if (!captcha.value.trim()) return (error.value = '请输入验证码');

  loading.value = true;
  try {
    await auth.login({
      username: username.value.trim(),
      password: password.value,
      captcha: captcha.value.trim(),
      captchaId: captchaId.value,
    });
    const redirect = resolvePostLoginRedirect(route.query.redirect);
    if (redirect) {
      await router.replace(redirect);
    } else {
      // 首次登录先过权限引导：来电/闹钟/保活的三道系统闸门没人带着开，
      // 「她主动打电话」这个核心能力在真机上就是哑的
      await router.replace({ name: postAuthTarget() });
    }
  } catch (e) {
    error.value = e instanceof ApiError ? e.message : '登录失败，请重试';
    refreshCaptcha();
  } finally {
    loading.value = false;
  }
}
</script>

<template>
  <div class="login">
    <AmStatusBar />
    <AmBackdrop :dim="0.62" />

    <div class="login__body">
      <div class="login__card">
        <!-- 头图是 AI 生成的实验室夜景（amadeus_ui 管线），字标叠在其上；
             字标本身就带 AMADEUS 字样，不再另外排一行文字 -->
        <div class="login__brand">
          <img class="login__banner" src="@/app/assets/ui/login-banner.webp" alt="" aria-hidden="true" />
          <AmLogo variant="wordmark" :size="132" class="login__mark" />
        </div>

        <h1 class="login__title">欢迎回来</h1>
        <p class="login__sub">登录后她会记得你们之前聊过的一切。</p>

        <form class="login__form" @submit.prevent="submit">
          <AmInput v-model="username" label="账号" placeholder="用户名或邮箱" autocomplete="username" />

          <AmInput
            v-model="password"
            label="密码"
            :type="showPassword ? 'text' : 'password'"
            placeholder="请输入密码"
            autocomplete="current-password"
          >
            <template #suffix>
              <button
                type="button"
                class="login__toggle"
                :aria-label="showPassword ? '隐藏密码' : '显示密码'"
                @click="showPassword = !showPassword"
              >
                {{ showPassword ? 'HIDE' : 'SHOW' }}
              </button>
            </template>
          </AmInput>

          <AmInput v-model="captcha" label="验证码" placeholder="五位字符" inputmode="text">
            <template #suffix>
              <button
                type="button"
                class="login__captcha"
                title="点击换一张"
                aria-label="换一张图形验证码"
                @click="refreshCaptcha"
              >
                <img v-if="captchaSrc" :src="captchaSrc" alt="图形验证码" />
              </button>
            </template>
          </AmInput>

          <p v-if="error" class="login__error" role="alert">{{ error }}</p>

          <AmButton variant="primary" block :loading="loading" type="submit">登 录</AmButton>
          <AmButton
            v-if="auth.publicConfig?.allowUserRegister !== false"
            variant="dim"
            block
            @click="router.push({ name: 'register', query: route.query.redirect ? { redirect: route.query.redirect } : undefined })"
          >
            注册新账号
          </AmButton>

          <!-- 入口要放在登录表单里。忘了密码的人不会去别的页面找 -->
          <button
            type="button"
            class="login__forgot"
            @click="router.push({ name: 'retrieve-password' })"
          >
            忘记密码？
          </button>

          <button
            v-if="canConfigureProviders"
            type="button"
            class="login__provider-link"
            @click="router.push({ name: 'providers' })"
          >
            使用本地直连模型（API Key） →
          </button>
        </form>
      </div>
    </div>
  </div>
</template>

<style scoped>
.login {
  position: relative;
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--bg);
  overflow: hidden;
}

.login__body {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overscroll-behavior: contain;
  padding: 28px 20px 24px;
  display: flex;
  flex-direction: column;
}
.login__card {
  width: 100%;
  display: flex;
  flex-direction: column;
}
@media (min-width: 640px) {
  .login__body {
    justify-content: center;
    align-items: center;
    padding: 32px 24px;
  }
  .login__card {
    max-width: 448px;
    padding: 0 30px 28px;
    border: 1px solid var(--line-gold);
    border-radius: 10px;
    background: rgba(14, 13, 16, 0.9);
    box-shadow: 0 24px 64px rgba(0, 0, 0, 0.72), var(--glow-card);
    backdrop-filter: blur(10px);
    overflow: hidden;
  }
  .login__brand {
    margin: 0 -30px 20px;
    height: 132px;
  }
  .login__mark {
    margin: 0 0 8px 30px;
  }
}

.login__brand {
  position: relative;
  display: flex;
  align-items: flex-end;
  height: 148px;
  margin: 0 -20px 22px;
  overflow: hidden;
}
.login__banner {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
  /* 底部渐隐融进纯黑页面，字标与标题不被图抢 */
  -webkit-mask-image: linear-gradient(180deg, #000 55%, transparent 100%);
  mask-image: linear-gradient(180deg, #000 55%, transparent 100%);
  opacity: 0.85;
}
.login__mark { position: relative; margin: 0 0 6px 20px; }

.login__forgot {
  align-self: center;
  margin-top: 2px;
  padding: 8px 12px;
  font-family: var(--font-mono);
  font-size: 11px;
  letter-spacing: 0.1em;
  color: var(--text-2);
  cursor: pointer;
  transition: color var(--t-fast) ease-out;
}
@media (hover: hover) {
  .login__forgot:hover { color: var(--gold); }
}
.login__forgot:active { color: var(--gold-dim); }

.login__provider-link {
  align-self: center;
  margin-top: 4px;
  padding: 9px 16px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-pill);
  background: rgba(255, 215, 0, 0.06);
  font-size: 12px;
  font-weight: 500;
  color: var(--gold);
  cursor: pointer;
  transition: background-color var(--t-fast) ease-out, border-color var(--t-fast) ease-out, transform var(--t-fast) ease-out;
}
@media (hover: hover) {
  .login__provider-link:hover {
    background: rgba(255, 215, 0, 0.13);
    border-color: var(--gold);
  }
}
.login__provider-link:active { transform: scale(0.96); }

.login__title { margin: 0 0 6px; font-size: 22px; font-weight: 600; line-height: 1.25; text-wrap: balance; color: var(--text-hi); }
.login__sub { margin: 0 0 22px; font-size: 13px; line-height: 1.65; color: var(--text-2); text-wrap: pretty; }

.login__form { display: flex; flex-direction: column; gap: 14px; }

.login__toggle {
  font-family: var(--font-mono);
  font-size: 10px;
  font-weight: 600;
  letter-spacing: 0.1em;
  color: var(--gold-dim);
  padding: 6px;
  margin: -6px -4px -6px 0;
  cursor: pointer;
}
@media (hover: hover) {
  .login__toggle:hover { color: var(--gold); }
}

.login__captcha {
  position: relative;
  width: 104px;
  height: 34px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-badge);
  overflow: hidden;
  display: grid;
  place-items: center;
  background: #fff;
  cursor: pointer;
}
/* 「点击换一张」的靶区只有 34px 高：伪元素纵向补到 44px，视觉不变 */
.login__captcha::before {
  content: '';
  position: absolute;
  inset: -5px 0;
}
.login__captcha img { width: 100%; height: 100%; object-fit: cover; }

.login__error {
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--crimson);
}
</style>
