import type { LoginResponse, PublicConfig, UserInfo } from '@/app/types/domain';
import { resolveAvatarUrl } from '@/app/platform/avatar';
import { buildUrl, http } from '@/app/platform/http';

export interface LoginData {
  username: string;
  password: string;
  captcha: string;
  captchaId: string;
}

export interface RetrievePasswordData {
  email: string;
  /** 邮箱验证码 */
  code: string;
  /** 新密码 */
  password: string;
  captcha: string;
  captchaId: string;
}

export interface RegisterData extends LoginData {
  /** test 环境 enableMobileRegister=false，走邮箱注册时必填 */
  email?: string;
  emailCaptcha?: string;
  mobileCaptcha?: string;
}

export const authApi = {
  /** 验证码是 image/gif 二进制流，uuid 由客户端生成并作为后续的 captchaId */
  captchaUrl: (uuid: string) => buildUrl('/user/captcha', { uuid }),

  publicConfig: () => http.get<PublicConfig>('/user/pub-config', { ignoreAuth: true, silent: true }),

  login: (data: LoginData) => http.post<LoginResponse>('/user/login', data, { ignoreAuth: true, silent: true }),

  register: (data: RegisterData) =>
    http.post<LoginResponse>('/user/register', data, { ignoreAuth: true, silent: true }),

  sendEmailCode: (email: string, captcha: string, captchaId: string) =>
    http.post<void>('/user/emailVerification', { email, captcha, captchaId }, { ignoreAuth: true, silent: true }),

  userInfo: () => http.get<UserInfo>('/user/info', { silent: true }),

  updateUserInfo: (data: Partial<Pick<UserInfo, 'nickname' | 'avatar' | 'birthday' | 'bio'>>) =>
    http.put<void>('/user/info', data),

  /**
   * 头像上传（multipart/form-data）。
   * multipart 字段固定 `file`，并附 `platform=app&type=avatar`
   * （H5 把它们作为表单字段发送；服务端目前只读 file，但保持同一份请求形状）。
   * 响应历史上出现过字符串 / url / appUrl / app_url 四种形态，统一交给
   * resolveAvatarUrl 归一；拿不到地址时抛错，不能把「上传成功」当成功。
   */
  uploadAvatar: async (file: Blob, fileName = 'avatar.jpg'): Promise<string> => {
    const form = new FormData();
    form.append('file', file, fileName);
    form.append('platform', 'app');
    form.append('type', 'avatar');
    const data = await http.post<unknown>('/picture/upload', form);
    const url = resolveAvatarUrl(data);
    if (!url) throw new Error('上传成功但未返回头像地址');
    return url;
  },

  /** 服务端会轮转出新 token；refreshToken 字段不能拿来换 token */
  refreshToken: () => http.post<LoginResponse>('/user/refresh-token'),

  changePassword: (password: string, newPassword: string) =>
    http.put<Partial<LoginResponse> | null>('/user/change-password', { password, newPassword }),

  /**
   * 找回密码。走邮箱路径 —— test 环境 enable_mobile_register 是关的，
   * 手机号那条服务端会直接拒。
   *
   * 注意是 PUT 不是 POST，且要求 code（邮箱验证码）与图形验证码同时给。
   */
  retrievePassword: (data: RetrievePasswordData) =>
    http.put<void>('/user/retrieve-password', data, { ignoreAuth: true, silent: true }),
};
