import { createPinia, setActivePinia } from 'pinia';
import { expect, it } from 'vitest';
import { useAmPermissionStore } from './permissions';
import { capabilityBroker } from '@/app/platform/capabilityBroker';
import { setStorageJson } from '@/app/platform/storage';

it('旧默认 false 不隐藏工具，保留明确暂停，显示偏好不能替代 OS 授权', async () => {
  setActivePinia(createPinia());
  await setStorageJson('toolPermissions',{clipboard:false,camera:false});
  const store = useAmPermissionStore();
  await capabilityBroker.refresh();
  store.showOptional(true);
  expect(store.osState('unknown-key')).toBe('unknown');
  expect(store.osState('camera')).toBe('unknown');
  expect(store.stateLabel('vision.camera')).toBe('已暂停');
  expect(store.abilities.find(a=>a.id==='clipboard')?.agentPolicy).toBe('ask');
  expect(store.stateLabel('device.control')).toBe('不支持');
});
