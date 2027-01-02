// @vitest-environment happy-dom
import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import RineBubble from './RineBubble.vue';

describe('RineBubble 换语气重说入口', () => {
  it('assistant 气泡可展示换个语气按钮与临时语气标记，不修改正文且保留重新生成', async () => {
    const wrapper = mount(RineBubble, {
      props: {
        role: 'assistant',
        text: '才没有在偷笑！',
        retonable: true,
        regenerable: true,
        retoneTag: '（哼）· 傲娇',
      },
      global: {
        stubs: { AmAvatar: true, ChatMarkdown: true },
      },
    });

    expect(wrapper.get('.rb__text').text()).toBe('才没有在偷笑！');
    expect(wrapper.get('[data-testid="retone-tag"]').text()).toBe('（哼）· 傲娇');
    expect(wrapper.find('.rb__regenerate').exists()).toBe(true);

    await wrapper.get('[data-testid="bubble-retone-btn"]').trigger('click');
    expect(wrapper.emitted('retone')).toHaveLength(1);
    expect(wrapper.emitted('regenerate')).toBeUndefined();
    wrapper.unmount();
  });

  it('user 气泡绝不渲染换个语气按钮', () => {
    const wrapper = mount(RineBubble, {
      props: {
        role: 'user',
        text: '你刚才是不是在笑',
        retonable: true,
      },
      global: {
        stubs: { AmAvatar: true, ChatMarkdown: true },
      },
    });
    expect(wrapper.find('[data-testid="bubble-retone-btn"]').exists()).toBe(false);
    wrapper.unmount();
  });
});
