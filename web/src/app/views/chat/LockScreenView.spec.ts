// @vitest-environment happy-dom
import { mount } from '@vue/test-utils';
import { nextTick } from 'vue';
import { afterEach, expect, it, vi } from 'vitest';
import { bindQuotes, consumeAnswer, enableQuotes, publishSubtitle } from '@/app/platform/quoteProjection';
import LockScreenView from './LockScreenView.vue';

const { replace } = vi.hoisted(() => ({ replace: vi.fn() }));
vi.mock('vue-router', () => ({ useRouter: () => ({ replace }) }));
vi.mock('@/app/components/am', () => ({
  AmCard: { template: '<div><slot /></div>' },
  AmStatusDot: { template: '<span />' },
}));

afterEach(() => {
  bindQuotes('', 0);
  vi.useRealTimers();
  vi.clearAllMocks();
});

it('锁屏按纯文本显示授权原话，点击只进聊天，换号或到期撤下', async () => {
  vi.useFakeTimers();
  const view = mount(LockScreenView);
  try {
    bindQuotes('local-alice', Date.now() + 60_000);
    enableQuotes(true);
    publishSubtitle('1', '她说\n  <b>早安</b>', Date.now());
    await nextTick();
    expect(view.get('.note__text').text()).toBe('她说 <b>早安</b>');
    expect(view.find('b').exists()).toBe(false);
    await view.get('.note__btn--gold').trigger('click');
    expect(replace).toHaveBeenCalledOnce();
    expect(replace).toHaveBeenCalledWith({ name: 'chat' });
    expect(consumeAnswer()).toBe(false);
    bindQuotes('local-bob', Date.now() + 60_000);
    await nextTick();
    expect(view.find('.note').exists()).toBe(false);
    enableQuotes(true);
    publishSubtitle('2', '第二条', Date.now() - 20 * 60_000 + 200);
    await nextTick();
    expect(view.get('.note__text').text()).toBe('第二条');
    await vi.advanceTimersByTimeAsync(200);
    expect(view.find('.note').exists()).toBe(false);
  } finally {
    view.unmount();
  }
});
