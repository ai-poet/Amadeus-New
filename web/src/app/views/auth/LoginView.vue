<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { AmBackdrop, AmButton, AmInput, AmLogo, AmStatusBar } from '@/app/components/am';
import { useImageCaptcha } from '@/app/composables/useImageCaptcha';
import { ApiError } from '@/app/platform/http';
import { isNsgoHost } from '@/app/platform/nsgo';
import { postAuthTarget } from '@/app/platform/onboarding';
import { resolvePostLoginRedirect } from '@/app/router/authGuard';
import { useAmAuthStore } from '@/app/stores/auth';

const router = useRouter();
const route = useRoute();
const auth = useAmAuthStore();
const canConfigureProviders = isNsgoHost();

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
            <button type="button" class="login__toggle" @click="showPassword = !showPassword">
              {{ showPassword ? 'HIDE' : 'SHOW' }}
            </button>
          </template>
        </AmInput>

        <AmInput v-model="captcha" label="验证码" placeholder="五位字符" inputmode="text">
          <template #suffix>
            <button type="button" class="login__captcha" title="点击换一张" @click="refreshCaptcha">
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
          使用自己的 API Key 或自建服务 →
        </button>
      </form>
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
  padding: 28px 20px 24px;
  display: flex;
  flex-direction: column;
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
  padding: 6px 10px;
  font-family: var(--font-mono);
  font-size: 10px;
  letter-spacing: 0.14em;
  color: var(--text-3);
}
.login__forgot:active { color: var(--gold-dim); }

.login__provider-link {
  align-self: center;
  margin-top: 6px;
  padding: 8px 14px;
  border: 1px solid var(--line-gold);
  border-radius: var(--r-pill);
  background: rgba(255, 215, 0, 0.05);
  font-size: 11px;
  color: var(--gold);
}
.login__provider-link:hover { background: rgba(255, 215, 0, 0.1); }

.login__title { margin: 0 0 6px; font-size: 22px; font-weight: 500; }
.login__sub { margin: 0 0 24px; font-size: 12px; line-height: 1.8; color: var(--text-2); }

.login__form { display: flex; flex-direction: column; gap: 12px; }

.login__toggle {
  font-family: var(--font-mono);
  font-size: 9px;
  letter-spacing: 0.14em;
  color: var(--text-2);
}

.login__captcha {
  position: relative;
  width: 104px;
  height: 34px;
  border: 1px solid var(--line-gold);
  border-radius: 2px;
  overflow: hidden;
  display: grid;
  place-items: center;
  background: #fff;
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
  font-size: 11px;
  line-height: 1.6;
  color: var(--crimson);
}
</style>
