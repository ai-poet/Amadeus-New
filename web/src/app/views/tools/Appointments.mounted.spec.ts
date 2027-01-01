// @vitest-environment happy-dom
import { afterEach, expect, it, vi } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import { createMemoryHistory, createRouter } from 'vue-router';
import { bindQuotes } from '@/app/platform/quoteProjection';
import type { Appointment } from '@/app/platform/nativeAlarm';
import AlarmEditView from './AlarmEditView.vue';
import AlarmsView from './AlarmsView.vue';

vi.mock('@/app/stores/device', () => ({ useAmDeviceStore: () => ({ activeMac: '', activeAgentId: 'agent' }) }));
vi.mock('@/app/stores/chat', () => ({ useAmChatStore: () => ({ chatAgentId: 'agent', sessionId: 'original' }) }));

afterEach(() => {
  bindQuotes('', 0);
  vi.unstubAllGlobals();
});

async function setup(notifications = true) {
  const items = new Map<string, Appointment>();
  const call = vi.fn(async (op: string, args?: { appointment?: Appointment & { op: string } }) => {
    if (op === 'alarm.sync') {
      const item = args!.appointment!;
      const state = item.op === 'book' ? 'scheduled' : 'cancelled';
      items.set(item.occurrenceId, { ...item, state });
    }
    return { notifications, localAppointments: true, exactAlarm: false, fullScreenIntent: false, appointments: [...items.values()] };
  });
  vi.stubGlobal('__AMADEUS_NATIVE__', { host: 'nsgo', platform: 'android', capabilities: { androidHost: true }, call });
  bindQuotes('owner', 0);
  const router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: AlarmEditView }, { path: '/alarms', component: AlarmsView },
  ] });
  await router.push('/');
  const global = { plugins: [router], stubs: { AmStatusBar: true, AmNavDrawer: true, AmDialog: true,
    AmPullRefresh: { template: '<div><slot/></div>' }, AmPageHeader: true } };
  const edit = mount(AlarmEditView, { global });
  await flushPromises();
  return { global, edit, call, items };
}

it('无同步设备仍可确认明日时区和降级方式，重建列表后原号撤销', async () => {
  const { global, edit, call, items } = await setup();
  expect(edit.text()).toContain('明天');
  expect(edit.text()).toContain(Intl.DateTimeFormat().resolvedOptions().timeZone);
  expect(edit.text()).toContain('不能保证准点');
  await edit.get('input[value="call"]').setValue();
  expect(edit.text()).toContain('普通通知');
  await edit.get('[aria-label="分钟加五"]').trigger('click');
  await edit.get('.page__save').trigger('click');
  await flushPromises();
  const row = [...items.values()][0];
  expect(row.method).toBe('call');
  expect(new Date(row.triggerAt).getMinutes()).toBe(5);
  expect(JSON.stringify(call.mock.calls)).not.toContain('original');
  edit.unmount();
  const list = mount(AlarmsView, { global });
  await flushPromises();
  expect(list.text()).toContain('已预约');
  await list.get('.al button').trigger('click');
  await flushPromises();
  expect(list.text()).toContain('已撤销');
  expect(list.text()).not.toContain('撤销预约');
  expect(items.size).toBe(1);
  expect(items.get(row.occurrenceId)?.actionId).toBe(row.actionId);
  expect(call.mock.calls.filter(([op]) => op === 'alarm.sync')).toHaveLength(2);
  list.unmount();
});

it('通知不可用时明确说明且禁用确认', async () => {
  const { edit, items } = await setup(false);
  expect(edit.text()).toContain('通知已关闭');
  expect(edit.get('.page__save').attributes('disabled')).toBeDefined();
  expect(items.size).toBe(0);
  edit.unmount();
});
