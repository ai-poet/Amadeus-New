// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import PromiseBookCard from './PromiseBookCard.vue';
import PromiseProposalBar from './PromiseProposalBar.vue';
import {
  addPromise,
  detectPromiseCandidates,
  loadPromises,
  setPromiseReminderAdapterForTests,
  usePromiseBook,
} from '@/app/services/notebook/promiseBook';

describe('PromiseBookCard 与 PromiseProposalBar', () => {
  const baseNow = new Date(2027, 0, 2, 14, 0, 0, 0).getTime();

  beforeEach(() => {
    localStorage.clear();
    setPromiseReminderAdapterForTests({
      isSupported: () => false,
      create: async () => ({ id: 'unused' }),
      remove: async () => {},
    });
    usePromiseBook().reload();
  });

  it('空态温和展示，新增、分栏、到期轻问一次、编辑与二次确认删除全流程正常', async () => {
    const wrapper = mount(PromiseBookCard, {
      props: { now: baseNow },
      global: { stubs: { teleport: true } },
    });

    expect(wrapper.get('[data-testid="promise-empty"]').text()).toContain('还没记下什么，明天有事就告诉我');

    // 新增一条「她替你记着的」
    await wrapper.get('[data-testid="promise-text-input"]').setValue('明天9点面试');
    await wrapper.get('form').trigger('submit.prevent');
    await flushPromises();

    expect(wrapper.find('[data-testid="promise-empty"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="promise-col-userPromise"]').text()).toContain('明天9点面试');

    // 勾选完成
    await wrapper.get('[data-testid="promise-done-checkbox"]').trigger('change');
    await flushPromises();
    expect(wrapper.text()).toContain('已搞定');

    // 编辑改文案
    await wrapper.get('[data-testid="promise-edit-btn"]').trigger('click');
    await wrapper.get('[data-testid="promise-edit-input"]').setValue('明天9点终面');
    await wrapper.get('[data-testid="promise-edit-save"]').trigger('click');
    await flushPromises();
    expect(wrapper.text()).toContain('明天9点终面');

    // 删除需二次确认
    await wrapper.get('[data-testid="promise-delete-btn"]').trigger('click');
    await flushPromises();
    expect(loadPromises()).toHaveLength(1);
    const confirmBtn = wrapper
      .findAll('button')
      .find((b) => b.text() === '删除' && b.attributes('data-testid') !== 'promise-delete-btn');
    expect(confirmBtn).toBeTruthy();
    await confirmBtn!.trigger('click');
    await flushPromises();
    expect(loadPromises()).toHaveLength(0);
    wrapper.unmount();
  });

  it('到期条目高亮「到点轻问一次」，点击后切为「已轻问过一次」', async () => {
    addPromise(
      { kind: 'herTask', text: '提醒我带伞', dueAt: baseNow - 60_000 },
      { now: () => baseNow - 3_600_000 },
    );
    usePromiseBook().reload();

    const wrapper = mount(PromiseBookCard, {
      props: { now: baseNow },
      global: { stubs: { teleport: true } },
    });
    expect(wrapper.get('[data-testid="promise-col-herTask"]').text()).toContain('提醒我带伞');
    expect(wrapper.get('[data-testid="promise-due-badge"]').text()).toContain('到点轻问一次');

    await wrapper.get('[data-testid="promise-ask-once-btn"]').trigger('click');
    await flushPromises();
    expect(wrapper.get('[data-testid="promise-asked-badge"]').text()).toContain('已轻问过一次');
    wrapper.unmount();
  });

  it('聊天侧提议条：确认入本与拒绝两条路径均可控，绝不自动保存', async () => {
    const [cand] = detectPromiseCandidates('今晚把图发你', new Date(baseNow));
    expect(cand).toBeTruthy();

    const wrapper = mount(PromiseProposalBar, {
      props: { candidate: cand },
    });
    expect(wrapper.text()).toContain('要我记下来吗？');

    // 拒绝路径
    await wrapper.get('[data-testid="promise-proposal-dismiss"]').trigger('click');
    expect(wrapper.emitted('dismiss')).toHaveLength(1);
    expect(loadPromises()).toHaveLength(0);

    // 确认路径
    await wrapper.get('[data-testid="promise-proposal-confirm"]').trigger('click');
    expect(wrapper.emitted('confirm')?.[0]?.[0]).toEqual(cand);
    wrapper.unmount();
  });
});
