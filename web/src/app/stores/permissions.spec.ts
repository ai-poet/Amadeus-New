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

it('仅统计可执行项，暂停、缺权限与手动替代项仍可发现',async()=>{
  setActivePinia(createPinia());
  const store=useAmPermissionStore();
  await capabilityBroker.refresh();
  expect(store.availableCount).toBe(store.abilities.filter(a=>a.available===true).length);
  expect(store.abilities).toHaveLength(39);
  for (const id of ['device.control','notification.read','profile.transfer','research.open']) {
    expect(store.abilities.find(a=>a.id===id)).toMatchObject({supported:false,available:false,policy:'off',effectiveOps:[]});
  }
  const before=store.availableCount;
  const chat=capabilityBroker.get('chat')!;
  await capabilityBroker.setPolicy(chat,'off');
  expect(store.availableCount).toBe(before-1);
  expect(store.stateLabel('chat')).toBe('已暂停');
  await capabilityBroker.setPolicy(capabilityBroker.get('chat')!,'ask');
  expect(store.availableCount).toBe(before);
});
