import { readFileSync } from 'node:fs';
import { expect,it } from 'vitest';
import { capabilityBroker, nextNeed, statusLabel } from '@/app/platform/capabilityBroker';

it('OS 就绪与发起策略独立，卡片包含申请、复查、暂停和降级',() => {
  const source = readFileSync(new URL('./DeviceControlCard.vue',import.meta.url),'utf8');
  for(const text of ['她可以做什么','是否就绪','broker.resolve','broker.resume','broker.setPolicy','ability.fallback','重新检查','查电量','查空间']) {
    expect(source).toContain(text);
  }
  const a = capabilityBroker.get('vision.video')!;
  expect(nextNeed(a)?.key).toBe('camera');
  expect(statusLabel({...a,agentPolicy:'off'})).toBe('已暂停');
  expect(statusLabel({...a,supported:false})).toBe('不支持');
  expect(statusLabel({...a,agentPolicy:'ask',systemStatus:'ready'})).toBe('执行前询问');
});
