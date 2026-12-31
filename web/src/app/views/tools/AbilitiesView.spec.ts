import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { appRoutes } from '@/app/router/routes';
import { capabilityBroker } from '@/app/platform/capabilityBroker';

it('设置页两端提供入口，目录每项有实际路由和替代方式',() => {
  const source = readFileSync(new URL('./AbilitiesView.vue',import.meta.url),'utf8');
  const settings = readFileSync(new URL('../account/SettingsView.vue',import.meta.url),'utf8');
  expect(settings.match(/title="她能做什么"/g)).toHaveLength(2);
  expect(appRoutes.some(r=>r.path==='/settings/abilities')).toBe(true);
  expect(source).toContain('DeviceControlCard');
  for(const a of capabilityBroker.items.value){
    expect(appRoutes.some(r=>r.path===a.route)).toBe(true);
    expect([a.purpose,a.destination,a.example,a.fallback].every(Boolean)).toBe(true);
  }
});
