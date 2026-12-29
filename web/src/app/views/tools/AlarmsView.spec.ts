import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./AlarmsView.vue', import.meta.url), 'utf8');
const script = sfc.match(/<script\b[^>]*>([\s\S]*?)<\/script>/)?.[1] ?? '';
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';

describe('DEF-01 AlarmsView 闹钟卡片可进编辑页', () => {
  it('卡片主体绑定点击 → router.push({ name: alarm-edit, params: { id } })', () => {
    const mainBlock = template.match(/<div\b[^>]*class="al__main"[\s\S]*?>\s*\n\s*<div class="al__time/)?.[0] ?? '';
    expect(mainBlock).not.toBe('');
    expect(mainBlock).toContain('@click="openEditor(a)"');
    expect(mainBlock).toContain('role="button"');
    expect(mainBlock).toContain('tabindex="0"');
    expect(mainBlock).toContain('@keydown.enter.prevent="openEditor(a)"');

    const fn = script.match(/function openEditor\(a: Alarm\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(fn).toContain("router.push({ name: 'alarm-edit', params: { id: String(a.id) } })");
  });

  it('AmSwitch 的点击不冒泡到卡片（开关上 @click.stop，侧栏容器同拦截）', () => {
    const switchTag = template.match(/<AmSwitch\b[^>]*\/>/)?.[0] ?? '';
    expect(switchTag).toContain('@click.stop');
    expect(switchTag).toContain('@update:model-value="toggle(a)"');
    expect(template).toMatch(/<div class="al__side" @click\.stop>/);
  });

  it('切换开关 PUT 用字符串 id（Snowflake 64 位不丢精度）', () => {
    const toggleFn = script.match(/async function toggle\(a: Alarm\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(toggleFn).toContain('alarmApi.update(String(a.id), buildAlarmPayload(');
    expect(toggleFn).not.toMatch(/alarmApi\.update\(a\.id/);
  });

  it('路由 /alarms/:id 指向同一编辑页，编辑页 PUT/DELETE 直接用路由字符串 id', () => {
    const routes = readFileSync(new URL('../../router/routes.ts', import.meta.url), 'utf8');
    expect(routes).toContain("{ path: '/alarms/:id', name: 'alarm-edit'");
    const edit = readFileSync(new URL('./AlarmEditView.vue', import.meta.url), 'utf8');
    expect(edit).toContain("const id = String(route.params.id ?? '');");
    expect(edit).toContain('await alarmApi.update(id, payload);');
    expect(edit).toContain('await alarmApi.remove(id);');
    expect(edit).toContain('list.find((x) => String(x.id) === id)');
  });
});
