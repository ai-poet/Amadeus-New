import { createPinia, setActivePinia } from 'pinia';
import { beforeEach, expect, it, vi } from 'vitest';
import { agentApi, deviceApi } from '@/app/api';
import { ApiError } from '@/app/platform/http';
import { clearAuthStorage, getStorage, setStorage } from '@/app/platform/storage';
import { randomBytes } from '@/app/platform/uuid';
import type { Device } from '@/app/types/domain';
import { useAmAuthStore } from './auth';
import { useAmDeviceStore } from './device';

vi.mock('@/app/platform/kv', () => ({
  kvStore: { keys: async () => ({ keys: [] }), get: async () => ({ value: null }), set: async () => {}, remove: async () => {} },
}));
vi.mock('@/app/api', () => ({
  agentApi: { list: vi.fn() },
  deviceApi: { list: vi.fn(), registerVirtual: vi.fn(), bind: vi.fn() },
}));
vi.mock('@/app/platform/uuid', () => ({ randomBytes: vi.fn() }));

// 相邻的大整数转 Number 会被当成同一用户。
const uid = '9007199254740992';
const mine = { id: 'mine', ownerId: uid, macAddress: '02:00:00:00:00:01' };
const other = { id: 'other', ownerId: '9007199254740993', macAddress: '02:00:00:00:00:02' };
const newMac = '02:00:00:00:00:00';
const list = vi.mocked(deviceApi.list);
const page = (items: Device[], total = items.length) => ({ total, list: items });

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(randomBytes).mockImplementation(() => new Uint8Array(6));
  clearAuthStorage();
  setActivePinia(createPinia());
  useAmAuthStore().userId = ` ${uid} `;
});

it('缓存设备不在列表，跳过无效 MAC 和无归属记录，重选本人第一台合法设备', async () => {
  setStorage('lastUsedDeviceId', 'missing');
  list.mockResolvedValueOnce(page([
    { ...mine, id: 'broken', macAddress: 'bad' },
    { ...other, ownerId: null },
    { ...other, ownerId: ' ' },
    { ...mine, ownerId: ` ${uid} ` },
  ]));
  const device = useAmDeviceStore();
  await device.loadDevices();
  expect(device.activeMac).toBe(mine.macAddress);
  expect(getStorage('lastUsedDeviceId')).toBe(mine.id);
});

it('缓存 ID 在列表但 MAC 已失效，改选可用设备', async () => {
  setStorage('lastUsedDeviceId', 'broken');
  list.mockResolvedValueOnce(page([{ ...mine, id: 'broken', macAddress: '' }, mine]));
  const device = useAmDeviceStore();
  await device.loadDevices();
  expect(device.activeDeviceId).toBe(mine.id);
});

it('本人设备可按 MAC 命中，保留原选择', async () => {
  setStorage('lastUsedDeviceId', mine.macAddress);
  list.mockResolvedValueOnce(page([{ ...other, ownerId: uid }, mine]));
  const device = useAmDeviceStore();
  await device.loadDevices();
  expect(device.activeDeviceId).toBe(mine.macAddress);
  expect(device.activeDevice).toEqual(mine);
});

it('空列表清空内存和持久化的设备 ID', async () => {
  setStorage('lastUsedDeviceId', other.id);
  list.mockResolvedValueOnce(page([]));
  const device = useAmDeviceStore();
  await device.loadDevices();
  expect(device.activeDeviceId).toBe('');
  expect(device.activeDevice).toBeNull();
  expect(getStorage('lastUsedDeviceId')).toBeNull();
});

it('超管缓存命中他人设备时，建连前重新拉取并翻页找到本人设备', async () => {
  setStorage('lastUsedDeviceId', other.id);
  const device = useAmDeviceStore();
  device.devices = [{ ...other, ownerId: uid }];
  list.mockResolvedValueOnce(page(Array(100).fill(other), 250))
    .mockResolvedValueOnce(page([other, mine], 250));
  expect(await device.ensureChatDevice('agent')).toEqual(mine);
  expect(list).toHaveBeenNthCalledWith(2, 2, 100);
  expect(list).toHaveBeenCalledTimes(2);
  expect(device.activeDeviceId).toBe(mine.id);
  expect(deviceApi.registerVirtual).not.toHaveBeenCalled();
});

it('分页达到上限也不选他人设备', async () => {
  list.mockResolvedValue(page(Array(100).fill(other), 5000));
  const device = useAmDeviceStore();
  await device.loadDevices();
  expect(list).toHaveBeenCalledTimes(10);
  expect(device.activeDevice).toBeNull();
  expect(device.activeDeviceId).toBe('');
});

it('无本人可用设备时生成新 MAC，不重绑旧账号缓存，绑定后回读归属', async () => {
  setStorage('virtualMacAddress', other.macAddress);
  const created = { ...mine, macAddress: newMac };
  list.mockResolvedValueOnce(page([other])).mockResolvedValueOnce(page([other, created]));
  vi.mocked(deviceApi.registerVirtual).mockResolvedValueOnce('123456');
  const device = useAmDeviceStore();
  expect(await device.ensureChatDevice('agent')).toEqual(created);
  expect(deviceApi.registerVirtual).toHaveBeenCalledWith(newMac, expect.any(String));
  expect(deviceApi.bind).toHaveBeenCalledWith('agent', '123456');
  expect(device.activeMac).toBe(newMac);
});

it('绑定后只回读到他人的同 MAC 设备，拒绝用于建连', async () => {
  list.mockResolvedValueOnce(page([])).mockResolvedValueOnce(page([{ ...other, macAddress: newMac }]));
  vi.mocked(deviceApi.registerVirtual).mockResolvedValueOnce('123456');
  const device = useAmDeviceStore();
  await expect(device.ensureChatDevice('agent')).rejects.toThrow('未在列表中找到');
  expect(device.activeMac).toBe('');
});

it('换号后才返回的设备列表不能写回新账号', async () => {
  list.mockResolvedValueOnce(page([mine]));
  const device = useAmDeviceStore();
  const pending = device.loadDevices();
  useAmAuthStore().userId = other.ownerId;
  await expect(pending).rejects.toThrow('账号已切换');
  expect(device.devices).toEqual([]);
  expect(getStorage('lastUsedDeviceId')).toBeNull();
});

it('换号后才返回的角色不能覆盖新账号的角色', async () => {
  vi.mocked(agentApi.list).mockResolvedValueOnce([{ id: 'old', agentName: 'old' }]);
  const device = useAmDeviceStore();
  const pending = device.loadAgents();
  useAmAuthStore().userId = other.ownerId;
  await expect(pending).rejects.toThrow('账号已切换');
  expect(device.agents).toEqual([]);
  expect(device.activeAgentId).toBe('');
});

it('同账号注册断网重试时复用本次生成的 MAC', async () => {
  list.mockResolvedValueOnce(page([])).mockResolvedValueOnce(page([]))
    .mockResolvedValueOnce(page([{ ...mine, macAddress: newMac }]));
  vi.mocked(deviceApi.registerVirtual)
    .mockRejectedValueOnce(new ApiError(-1, '网络连接失败', '/device/register'))
    .mockResolvedValueOnce('123456');
  const device = useAmDeviceStore();
  await expect(device.ensureChatDevice('agent')).rejects.toThrow('网络连接失败');
  await device.ensureChatDevice('agent');
  expect(randomBytes).toHaveBeenCalledOnce();
  expect(device.activeMac).toBe(newMac);
});

it('activeAgentId 持久化并在冷启动时立即恢复，支持从 lastSessionId 回退，登出清存储后归零', async () => {
  vi.mocked(agentApi.list).mockResolvedValueOnce([{ id: 'agent-kurisu', agentName: '牧濑红莉栖' }]);
  const first = useAmDeviceStore();
  await first.loadAgents();
  expect(first.activeAgentId).toBe('agent-kurisu');
  expect(getStorage('lastUsedAgentId')).toBe('agent-kurisu');

  // 模拟刷新/重开：新建 Pinia 实例，冷启动首帧即拿到上次角色 ID
  setActivePinia(createPinia());
  const reloaded = useAmDeviceStore();
  expect(reloaded.activeAgentId).toBe('agent-kurisu');

  // 兼容旧版仅存 lastSessionId 的升级用户
  clearAuthStorage();
  setStorage('lastSessionId', JSON.stringify({ agentId: 'agent-legacy', sessionId: 's1' }));
  setActivePinia(createPinia());
  expect(useAmDeviceStore().activeAgentId).toBe('agent-legacy');

  // 登出清存储后归零
  clearAuthStorage();
  setActivePinia(createPinia());
  expect(useAmDeviceStore().activeAgentId).toBe('');
});
