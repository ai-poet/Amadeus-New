import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, expect, it, vi } from 'vitest';
import { authApi } from '@/app/api';
import { clearAuthStorage, getStorage, setStorage } from '@/app/platform/storage';
import { useAmAuthStore } from './auth';
import { useAmDeviceStore } from './device';

vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: async () => ({ keys: [] }), get: async () => ({ value: null }), set: async () => {}, remove: async () => {} },
}));
vi.mock('@/app/api', () => ({
  authApi: { login: vi.fn(), register: vi.fn(), userInfo: vi.fn(), refreshToken: vi.fn() },
}));

const login = { username: 'new', password: 'test', captcha: 'code', captchaId: 'id' };
const result = { userId: '42', token: 'new-token', refreshToken: 'new-token', expire: 3600, expiresIn: 3600 };

beforeEach(() => {
  setActivePinia(createPinia());
  clearAuthStorage();
  setStorage('lastUsedDeviceId', 'old');
  setStorage('virtualMacAddress', '02:00:00:00:00:01');
  setStorage('lastSessionId', 'old-session');
});

it.each(['login', 'register'] as const)('%s 成功后清空旧设备、角色和会话，保留新登录态', async (action) => {
  const auth = useAmAuthStore();
  const device = useAmDeviceStore();
  auth.persist('old-token', 3600, '41');
  device.activeAgentId = 'old-agent';
  device.agents = [{ id: 'old-agent', agentName: 'old' }];
  device.devices = [{ id: 'old', ownerId: '41', macAddress: '02:00:00:00:00:01' }];
  expect(device.activeDevice?.id).toBe('old');
  vi.mocked(authApi[action]).mockResolvedValueOnce(result);
  vi.mocked(authApi.userInfo).mockResolvedValueOnce({ id: '42', username: 'new' });

  await auth[action](login);

  for (const key of ['lastUsedDeviceId', 'virtualMacAddress', 'lastSessionId']) {
    expect(getStorage(key)).toBeNull();
  }
  expect(device.$state).toMatchObject({ activeDeviceId: '', activeAgentId: '', devices: [], agents: [] });
  expect(getStorage('token')).toBe('new-token');
  expect(getStorage('userId')).toBe('42');
  expect(auth.user?.username).toBe('new');
});

it('同一账号续期不丢失设备和会话', async () => {
  const auth = useAmAuthStore();
  auth.persist('old-token', 3600, '42');
  vi.mocked(authApi.refreshToken).mockResolvedValueOnce(result);
  await auth.refreshIfNeeded();
  expect(auth.token).toBe('new-token');
  expect(useAmDeviceStore().activeDeviceId).toBe('old');
  expect(getStorage('lastSessionId')).toBe('old-session');
});
