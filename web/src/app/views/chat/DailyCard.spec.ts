// @vitest-environment happy-dom
import { it, expect, vi } from 'vitest';
import { mount, flushPromises } from '@vue/test-utils';
import { createPinia, setActivePinia } from 'pinia';
import { nextTick } from 'vue';
import DailyCard from './DailyCard.vue';
import { recordActivity, useCompanionStore } from '@/app/stores/companion';
import { allowContext, bindMemoryPolicy } from '@/app/services/memory/modelContext';
import { archiveState, notesModified } from '@/app/services/memory/localMemory';
vi.mock('@/app/services/memory/localMemory', async () => {
  const { ref } = await import('vue');
  return {
    archiveState: ref('primary'),
    notesModified: ref(0),
    getMemory: () => '- 报告',
    searchMemory: () => [],
  };
});
it('挂载后晨选、改选、晚间回顾、隔日接续及授权撤销', async () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date(2027, 0, 1, 8));
  setActivePinia(createPinia());
  bindMemoryPolicy(() => 'local');
  const s = useCompanionStore();
  const wrapper = mount(DailyCard);
  try {
    await flushPromises();
    expect(wrapper.text()).toContain('晨间小事');
    await wrapper.get('button').trigger('click');
    const click = async (text: string) => {
      await wrapper
        .findAll('button')
        .find((b) => b.text() === text)!
        .trigger('click');
      await flushPromises();
    };
    await click('开启接续');
    await click('专注一会儿');
    vi.setSystemTime(new Date(2027, 0, 1, 13));
    window.dispatchEvent(new Event('focus'));
    await click('答三道题');
    expect(s.state.checkpoint).toBe('quiz');
    recordActivity('focus', 'focus1', 900);
    await flushPromises();
    vi.setSystemTime(new Date(2027, 0, 1, 20));
    window.dispatchEvent(new Event('focus'));
    await nextTick();
    expect(wrapper.text()).toContain('晚间回顾');
    notesModified.value = Date.now();
    vi.setSystemTime(new Date(2027, 0, 2, 8));
    window.dispatchEvent(new Event('focus'));
    await nextTick();
    expect(wrapper.text()).toContain('15 分钟');
    expect(wrapper.text()).not.toContain('报告');
    allowContext('archive', true);
    await nextTick();
    expect(wrapper.text()).toContain('昨天你提到「报告」');
    allowContext('archive', false);
    await nextTick();
    expect(wrapper.text()).not.toContain('报告');
    await click('删除');
    expect(wrapper.text()).not.toContain('15 分钟');
    await click('暂停');
    await click('恢复');
    await click('关闭接续');
    expect(wrapper.text()).toContain('恢复每日接续');
  } finally {
    wrapper.unmount();
    archiveState.value = 'readonly';
    vi.useRealTimers();
  }
});

it('只有视频时长只询问是否继续，撤权后同一修订也撤去卡片内容', async () => {
  const { profilePort } = await import('@/app/platform/profile');
  setActivePinia(createPinia());
  let allowed = true;
  profilePort.value = async <T>() =>
    ({
      revision: 4,
      paused: false,
      closed: false,
      checkpoint: '',
      days: { revision: 4, lastActivityRef: allowed ? 'video1' : '' },
      activities: allowed ? [{ id: 'video1', kind: 'video', result: 200, day: '2027-01-01' }] : [],
    }) as T;
  const wrapper = mount(DailyCard);
  try {
    await flushPromises();
    await wrapper.get('button').trigger('click');
    expect(wrapper.text()).toContain('还想继续一起看吗？');
    expect(wrapper.text()).not.toMatch(/剧情|歌名|报告|200/);
    allowed = false;
    window.dispatchEvent(new Event('focus'));
    await flushPromises();
    expect(wrapper.text()).not.toContain('一起看');
  } finally {
    wrapper.unmount();
    profilePort.value = undefined;
  }
});
