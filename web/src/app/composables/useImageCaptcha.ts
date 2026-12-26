import { ref } from 'vue';
import { authApi } from '@/app/api';
import { toast } from '@/app/platform/feedback';
import { randomId } from '@/app/platform/uuid';

/** 登录、注册和找回密码共用一次性图形码，图片 URL 与提交的 captchaId 必须一致。 */
export function useImageCaptcha() {
  const captcha = ref('');
  const captchaId = ref('');
  const captchaSrc = ref('');

  function refreshCaptcha() {
    captcha.value = '';
    try {
      captchaId.value = randomId();
      captchaSrc.value = `${authApi.captchaUrl(captchaId.value)}&_=${Date.now()}`;
    } catch {
      captchaId.value = '';
      captchaSrc.value = '';
      toast('验证码加载失败，请点击验证码重试', 'error');
    }
  }

  return { captcha, captchaId, captchaSrc, refreshCaptcha };
}
