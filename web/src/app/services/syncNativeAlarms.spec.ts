import { afterEach, expect, it, vi } from 'vitest';
import { syncNativeAlarms } from './syncNativeAlarms';

const { byDevice, sync, generation, enabled } = vi.hoisted(() => ({
  byDevice: vi.fn(), sync: vi.fn(), generation: { value: 1 }, enabled: { value: true },
}));
vi.mock('@/app/api', () => ({ alarmApi: { byDevice }, ALARM_IMPROV_MESSAGE: 'improv' }));
vi.mock('@/app/platform/nsgoCore', () => ({ hasNsgoAndroidHost: () => true }));
vi.mock('@/app/platform/nativeAlarm', () => ({ NativeAlarm: { sync }, toNativeAlarms: (items: unknown[]) => items }));
vi.mock('@/app/platform/quoteProjection', () => ({ subjectGeneration: generation, quoteEnabled: enabled }));
vi.mock('@/app/stores/device', () => ({ useAmDeviceStore: () => ({ activeAgentId: 'agent', activeMac: 'device' }) }));
afterEach(() => { vi.clearAllMocks(); enabled.value = true; });

it('闹钟在途换号或后续删除时不复活旧排程', async () => {
  byDevice.mockResolvedValue([{ agentId: 'agent', message: 'old' }]);
  const pending = syncNativeAlarms();
  generation.value++;
  await pending;
  expect(sync).not.toHaveBeenCalled();
  const old = syncNativeAlarms();
  byDevice.mockResolvedValueOnce([]);
  await Promise.all([old, syncNativeAlarms()]);
  expect(sync).toHaveBeenCalledOnce();
  expect(sync).toHaveBeenCalledWith({ alarms: [] });
});

it('只有同角色且授权的闹钟可以显示原话', async () => {
  byDevice.mockResolvedValue([
    { agentId: 'agent', message: '早安' }, { agentId: 'other', message: 'secret' },
    { agentId: 'agent', message: 'improv' },
  ]);
  await syncNativeAlarms();
  expect(sync.mock.calls[0][0].alarms.map((a: {message: string}) => a.message)).toEqual(['早安','有一通来电','有一通来电']);
  enabled.value = false;
  await syncNativeAlarms();
  expect(JSON.stringify(sync.mock.calls[1])).not.toContain('早安');
});
