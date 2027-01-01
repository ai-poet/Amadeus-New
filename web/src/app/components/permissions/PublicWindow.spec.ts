// @vitest-environment happy-dom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createPinia, setActivePinia } from 'pinia';
import { flushPromises, mount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { profileGeneration } from '@/app/platform/profile';
import { nsgoCall } from '@/app/platform/nsgoCore';
import { clearWindowSelection, selectedWindow } from '@/app/platform/windowSelection';
import { resetFocusRuntimeForTests, useAmFocusStore } from '@/app/stores/focus';
import PublicTask from './PublicTask.vue';

vi.mock('@/app/platform/nsgoCore', async importOriginal => ({
  ...await importOriginal<typeof import('@/app/platform/nsgoCore')>(),
  nsgoCall: vi.fn(async () => ({})),
}));
const call = vi.mocked(nsgoCall);
const open = () => mount(PublicTask, { props: { op: 'window.focus' } });
const executions = () => call.mock.calls.filter(([op]) => op === 'ability.execute');
const lifetime = 7200000;
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date','setTimeout','clearTimeout','setInterval','clearInterval'] });
  setActivePinia(createPinia());
});
afterEach(() => {
  resetFocusRuntimeForTests();
  clearWindowSelection();
  call.mockClear();
  vi.useRealTimers();
});

async function select() {
  const wrapper = open();
  call.mockResolvedValueOnce({ state: 'committed', outcome: 'selected' });
  await wrapper.get('button').trigger('click');
  await flushPromises();
  const taskId = executions().at(-1)![2];
  expect(selectedWindow.value).toEqual({ taskId, selectedAt: Date.now(), expiresAt: Date.now() + lifetime });
  expect(wrapper.get('button').text()).toContain('确认切回');
  return { wrapper, taskId };
}

it('专注中可选窗，暂停仍等待，完成、再次专注和停止都不会自动切窗', async () => {
  const focus = useAmFocusStore();
  focus.start();
  const { wrapper, taskId } = await select();
  const button = wrapper.get('button');
  expect(button.element.disabled).toBe(true);
  expect(wrapper.text()).toContain('专注中');
  await button.trigger('click');
  focus.pause();
  await nextTick();
  expect(button.element.disabled).toBe(true);
  focus.resume();
  focus.enterBreakFromFocus(Date.now());
  await nextTick();
  expect(wrapper.text()).toContain('本轮专注已结束');
  expect(button.element.disabled).toBe(false);
  focus.skipBreak();
  await nextTick();
  expect(button.element.disabled).toBe(true);
  expect(wrapper.text()).not.toContain('已结束');
  focus.stop();
  await nextTick();
  expect(button.element.disabled).toBe(false);
  expect(wrapper.text()).toContain('已结束');
  focus.start();
  await nextTick();
  expect(button.element.disabled).toBe(true);
  focus.stop();
  await nextTick();
  expect(executions()).toHaveLength(1);
  call.mockResolvedValueOnce({ state: 'handedOff', outcome: 'handed_off' });
  await button.trigger('click');
  await flushPromises();
  expect(executions()[1][1]).toEqual({ operation: 'window.focus', args: { targetRef: taskId } });
  expect(wrapper.text()).toContain('已交接');
  expect(selectedWindow.value).toBeUndefined();
  wrapper.unmount();
});

it('切到舞台后保留选择，返回时恢复确认，刷新页面不保留', async () => {
  const { wrapper, taskId } = await select();
  wrapper.unmount();
  const focus = useAmFocusStore();
  focus.start();
  focus.stop();
  const back = open();
  expect(back.text()).toContain('已结束');
  expect(back.get('button').element.disabled).toBe(false);
  expect(call).not.toHaveBeenCalledWith('ability.stopTask', { taskId });
  expect(executions()).toHaveLength(1);
  back.unmount();
  window.dispatchEvent(new Event('pagehide'));
  expect(call).toHaveBeenCalledWith('ability.stopTask', { taskId });
  expect(JSON.stringify(localStorage)).not.toContain(taskId);
  const fresh = open();
  expect(fresh.text()).not.toContain('确认切回');
  fresh.unmount();
});

it.each(['过期','停止','换号','计时器挂起','手动','失败'])('%s 时释放引用并阻止复用', async reason => {
  const { wrapper, taskId } = await select();
  if (reason === '停止') await wrapper.findAll('button')[1].trigger('click');
  else if (reason === '换号' || reason === '过期') {
    wrapper.unmount();
    if (reason === '换号') profileGeneration.value++;
    else await vi.advanceTimersByTimeAsync(lifetime);
  } else {
    if (reason === '计时器挂起') vi.setSystemTime(Date.now() + lifetime);
    if (reason === '失败') call.mockRejectedValueOnce({ code: 'EXPIRED' });
    if (reason === '手动') call.mockResolvedValueOnce({ state: 'committed', outcome: 'manual' });
    await wrapper.get('button').trigger('click');
    await flushPromises();
    expect(wrapper.text()).toContain('手动切换');
  }
  expect(executions()).toHaveLength(['失败','手动'].includes(reason) ? 2 : 1);
  expect(call).toHaveBeenCalledWith('ability.stopTask', { taskId });
  expect(selectedWindow.value).toBeUndefined();
  if (wrapper.exists()) wrapper.unmount();
  const back = open();
  expect(back.text()).not.toContain('确认切回');
  if (reason === '过期') expect(back.text()).toContain('过期');
  back.unmount();
});

it.each([true,false])('选窗或切窗执行中卸载会立即停止，拒绝迟到结果 %s', async confirming => {
  const wrapper = confirming ? (await select()).wrapper : open();
  let finish!: (v: unknown) => void;
  call.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  await wrapper.get('button').trigger('click');
  wrapper.unmount();
  for (const [, , taskId] of executions()) expect(call).toHaveBeenCalledWith('ability.stopTask', { taskId });
  finish({ state: 'committed', outcome: 'selected' });
  await flushPromises();
  expect(selectedWindow.value).toBeUndefined();
});
