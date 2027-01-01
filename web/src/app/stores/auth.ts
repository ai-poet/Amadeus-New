import type { PublicConfig, UserInfo } from '@/app/types/domain';
import { defineStore } from 'pinia';
import { authApi, type LoginData, type RegisterData } from '@/app/api';
import {
  clearAuthStorage, clearDeviceSessionStorage, getStorage, getStorageJson, setStorage, setStorageJson,
} from '@/app/platform/storage';
import { runSessionResets } from './sessionReset';

function resetDeviceSession() {
  // $reset 会从存储重新初始化 activeDeviceId，必须先删除旧值。
  clearDeviceSessionStorage();
  runSessionResets();
}

/**
 * 鉴权状态。
 *
 * 服务端的 token 是不透明字符串（不是 JWT），所以过期时间只能靠登录时返回的
 * `expire` 秒数自己算，本地解不出任何 claim。
 */
export const useAmAuthStore = defineStore('am-auth', {
  state: () => ({
    token: getStorage('token') ?? '',
    expireAt: Number(getStorage('tokenExpireAt') ?? 0),
    userId: getStorage('userId') ?? '',
    user: getStorageJson<UserInfo | null>('userInfo', null),
    publicConfig: null as PublicConfig | null,
  }),

  getters: {
    isLoggedIn: (s) => Boolean(s.token) && (s.expireAt === 0 || s.expireAt > Date.now()),
    /** 剩余有效期不足三天就该续期 */
    shouldRefresh: (s) =>
      Boolean(s.token) && s.expireAt > 0 && s.expireAt - Date.now() < 3 * 24 * 3600 * 1000,
    displayName: (s) => s.user?.nickname || s.user?.username || '',
  },

  actions: {
    persist(token: string, expireSeconds: number, userId: string) {
      this.token = token;
      this.expireAt = Date.now() + expireSeconds * 1000;
      this.userId = userId;
      setStorage('token', token);
      setStorage('tokenExpireAt', String(this.expireAt));
      setStorage('userId', userId);
    },

    async loadPublicConfig() {
      try {
        this.publicConfig = await authApi.publicConfig();
      } catch {
        // 公共配置拿不到不该挡住登录，用保守默认值
        this.publicConfig = {
          enableMobileRegister: false,
          enableEmailRegister: true,
          allowUserRegister: true,
          version: '',
          year: '',
          mobileAreaList: [],
        };
      }
      return this.publicConfig;
    },

    async login(data: LoginData) {
      const res = await authApi.login(data);
      this.persist(res.token, res.expire ?? res.expiresIn ?? 2592000, res.userId);
      resetDeviceSession();
      await this.fetchUser();
      return res;
    },

    async register(data: RegisterData) {
      const res = await authApi.register(data);
      this.persist(res.token, res.expire ?? res.expiresIn ?? 2592000, res.userId);
      resetDeviceSession();
      await this.fetchUser();
      return res;
    },

    async fetchUser() {
      try {
        this.user = await authApi.userInfo();
        setStorageJson('userInfo', this.user);
      } catch {
        this.user = null;
      }
      return this.user;
    },

    /** 服务端会轮转出新 token，旧的立即失效 */
    async refreshIfNeeded() {
      if (!this.shouldRefresh) return;
      try {
        const res = await authApi.refreshToken();
        const previous = this.userId;
        this.persist(res.token, res.expire ?? res.expiresIn ?? 2592000, res.userId ?? previous);
        if (previous !== this.userId) resetDeviceSession();
      } catch {
        // 续期失败不主动登出，等下一次 401 再处理
      }
    },

    logout() {
      this.token = '';
      this.expireAt = 0;
      this.userId = '';
      this.user = null;
      clearAuthStorage();
      runSessionResets();
    },
  },
});
