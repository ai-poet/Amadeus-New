// @vitest-environment happy-dom
import { mount, flushPromises } from '@vue/test-utils';
import { expect, it, vi } from 'vitest';
import { profileGeneration, profilePort } from '@/app/platform/profile';
import TransferPanel from './TransferPanel.vue';

const calls = vi.hoisted(() => ({
  execute: vi.fn(async () => ({ outcome: 'verified' })),
  apply: vi.fn(async () => true),
  readCurrent: vi.fn(async () => ({ revision: 2, values: { notes: '本代笔记', progress: { completed: 8, checkpoint: 'music' } } })),
  close: vi.fn(),
}));
vi.mock('@/app/platform/nsgoCore', () => ({ nsgoCall: calls.execute, isNsgoAndroid: () => false }));
vi.mock('@/app/components/am', () => ({ AmButton: { template: '<button><slot /></button>' } }));
vi.mock('@/app/services/memory/transferSession', () => ({
  destination: async () => 'a'.repeat(64),
  openDestination: async () => ({ close() {} }),
  reviewImport: async () => ({
    selected: ['notes'], conflicts: ['notes'], apply: calls.apply, readCurrent: calls.readCurrent, close: calls.close,
  }),
}));
vi.mock('@/app/services/memory/transfer', () => ({
  readTransferred: async () => ({ revision: 1, values: { notes: '上代笔记' } }),
}));

it('本人确认后显示迁移库回读结果，清除输入，切换主体清空投影', async () => {
  profilePort.value = async <T>() => ({} as T);
  const panel = mount(TransferPanel);
  const click = async (label: string) => {
    await panel.findAll('button').find(button => button.text().includes(label))!.trigger('click');
    await flushPromises();
  };
  try {
    await click('在本机接收');
    expect(panel.text()).toContain('上代笔记');
    await panel.get('textarea').setValue('ciphertext');
    await panel.get('input:not([readonly])').setValue('secret');
    await click('检查权限与预览冲突');
    expect(panel.text()).toContain('已有不同内容');
    expect(panel.find('[data-testid="transfer-alpha8-state"]').text()).toContain('版本冲突');
    expect(panel.find('[data-testid="alpha8-state-icon"]').exists()).toBe(false);
    expect(calls.apply).not.toHaveBeenCalled();
    await click('确认导入');
    expect(calls.apply).toHaveBeenCalledWith(true);
    expect(calls.readCurrent).toHaveBeenCalledOnce();
    expect(calls.close).toHaveBeenCalledOnce();
    expect(panel.text()).toContain('本代笔记');
    expect(panel.text()).toContain('音乐');
    expect(panel.find('[data-testid="alpha8-state-icon"]').attributes('src')).toBe('/alpha8/states/h-received.webp');
    expect(panel.find('[data-testid="transfer-alpha8-state"]').text()).toContain('本机已接收并回读迁移库');
    expect(panel.text()).not.toContain('对方已接收');
    expect(panel.text()).not.toContain('上代笔记');
    expect(panel.find('textarea,input').exists()).toBe(false);
    profileGeneration.value++;
    await flushPromises();
    expect(panel.text()).not.toContain('本代笔记');
    expect(panel.find('[data-testid="transfer-alpha8-state"]').exists()).toBe(false);
  } finally {
    panel.unmount();
    profilePort.value = undefined;
  }
});
