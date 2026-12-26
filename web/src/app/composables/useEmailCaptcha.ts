import { computed, onUnmounted, ref } from 'vue';
import { authApi } from '@/app/api';
import { toast } from '@/app/platform/feedback';
import { ApiError } from '@/app/platform/http';
import { useImageCaptcha } from './useImageCaptcha';

/**
 * 图形验证码 + 邮箱验证码的组合逻辑。
 *
 * 注册与找回密码是同一套流程：图形验证码先过，才能请求邮箱验证码 ——
 * 服务端 /user/emailVerification 本身就要校验图形码。
 *
 * 三个容易踩的点：
 *   图形码是一次性的，每次失败都必须换新的，否则服务端一直报「验证码错误」
 *   请求邮件验证码时图形码已被服务端消费，成功也要换
 *   发送后要有冷却，否则用户狂点会把自己送进服务端的频率限制
 */

const COOLDOWN_SECONDS = 60;

export function useEmailCaptcha() {
  const email = ref('');
  const { captcha, captchaId, captchaSrc, refreshCaptcha } = useImageCaptcha();
  const emailCode = ref('');

  const sending = ref(false);
  const cooldown = ref(0);
  let timer: ReturnType<typeof setInterval> | null = null;

  function isEmail(v: string): boolean {
    return /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/.test(v.trim());
  }

  const emailValid = computed(() => isEmail(email.value));

  const canSend = computed(
    () => !sending.value && cooldown.value === 0 && emailValid.value && captcha.value.trim().length > 0,
  );

  function startCooldown() {
    cooldown.value = COOLDOWN_SECONDS;
    timer = setInterval(() => {
      cooldown.value -= 1;
      if (cooldown.value <= 0 && timer) {
        clearInterval(timer);
        timer = null;
      }
    }, 1000);
  }

  /** 返回错误文案；成功返回空串。调用方决定怎么展示 */
  async function sendEmailCode(): Promise<string> {
    if (!canSend.value) return '';
    sending.value = true;
    try {
      await authApi.sendEmailCode(email.value.trim(), captcha.value.trim(), captchaId.value);
      toast('验证码已发送，请查收邮箱', 'success');
      startCooldown();
      return '';
    } catch (e) {
      // 图形码已被服务端消费掉，不换新的话下一次必然再失败
      refreshCaptcha();
      return e instanceof ApiError ? e.message : '验证码发送失败';
    } finally {
      sending.value = false;
    }
  }

  onUnmounted(() => {
    if (timer) clearInterval(timer);
  });

  return {
    email,
    captcha,
    captchaId,
    captchaSrc,
    emailCode,
    sending,
    cooldown,
    canSend,
    emailValid,
    isEmail,
    refreshCaptcha,
    sendEmailCode,
  };
}
