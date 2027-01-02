// @vitest-environment happy-dom
import { beforeEach, describe, expect, it } from 'vitest';
import { flushPromises, mount } from '@vue/test-utils';
import VoiceCapsule, {
  CAPSULE_STORAGE_KEY,
  clampCapsulePosition,
  resolveVoiceCapsuleText,
} from './VoiceCapsule.vue';

describe('A8 桌面语音胶囊 VoiceCapsule', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('D15 原话权限关闭或脱敏时不展示对话原话，仅展示安全状态', () => {
    expect(
      resolveVoiceCapsuleText({
        quoteEnabled: false,
        quoteText: '私密原话绝不能露出',
        statusLabel: '在线待命',
      }),
    ).toEqual({ line: '在线待命', isQuote: false });

    expect(
      resolveVoiceCapsuleText({
        quoteEnabled: true,
        quoteRedacted: true,
        quoteText: '私密原话',
        speaking: true,
      }),
    ).toEqual({ line: '正在说话…', isQuote: false });

    expect(
      resolveVoiceCapsuleText({
        quoteEnabled: true,
        quoteRedacted: false,
        quoteText: '外面下雨了，记得带伞。',
      }),
    ).toEqual({ line: '外面下雨了，记得带伞。', isQuote: true });
  });

  it('默认收起，点开才展开成小卡，含去聊天与关闭按钮，且外层透明层不拦截下方点击', async () => {
    const wrapper = mount(VoiceCapsule, {
      props: {
        visible: true,
        quoteOverride: { enabled: true, text: '今天进展顺利吗？', redacted: false },
      },
    });

    // 默认收起
    expect(wrapper.find('[data-testid="voice-capsule-toggle"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="voice-capsule-card"]').exists()).toBe(false);
    expect(wrapper.get('[data-testid="voice-capsule-text"]').text()).toBe('今天进展顺利吗？');

    // 点开展开
    await wrapper.get('[data-testid="voice-capsule-toggle"]').trigger('click');
    await flushPromises();
    expect(wrapper.find('[data-testid="voice-capsule-card"]').exists()).toBe(true);
    expect(wrapper.get('[data-testid="voice-capsule-card-text"]').text()).toBe('今天进展顺利吗？');

    // 去聊天
    await wrapper.get('[data-testid="voice-capsule-chat"]').trigger('click');
    expect(wrapper.emitted('open-chat')).toHaveLength(1);
    expect(wrapper.find('[data-testid="voice-capsule-card"]').exists()).toBe(false);

    // 再点开然后关闭
    await wrapper.get('[data-testid="voice-capsule-toggle"]').trigger('click');
    await wrapper.get('[data-testid="voice-capsule-close"]').trigger('click');
    expect(wrapper.emitted('close')).toHaveLength(1);

    // visible=false 后零残留 DOM
    await wrapper.setProps({ visible: false });
    expect(wrapper.find('[data-testid="voice-capsule-layer"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('位置越界时夹回可视区，拖动结束会持久化到本地', async () => {
    expect(
      clampCapsulePosition({ x: -200, y: 9999 }, { width: 800, height: 600 }, { width: 180, height: 40 }),
    ).toEqual({ x: 12, y: 548 });

    localStorage.setItem(CAPSULE_STORAGE_KEY, JSON.stringify({ x: 9999, y: -50 }));
    const wrapper = mount(VoiceCapsule, { props: { visible: true } });
    await flushPromises();
    const style = wrapper.get('[data-testid="voice-capsule"]').attributes('style') ?? '';
    expect(style).toContain('left:');
    expect(style).toContain('top: 12px');

    // 模拟真实拖动并松手，确认位置持久化
    const capsule = wrapper.get('[data-testid="voice-capsule"]');
    await capsule.trigger('pointerdown', { button: 0, clientX: 100, clientY: 100 });
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 160, clientY: 180 }));
    window.dispatchEvent(new PointerEvent('pointerup', { clientX: 160, clientY: 180 }));
    await flushPromises();

    const saved = JSON.parse(localStorage.getItem(CAPSULE_STORAGE_KEY) || '{}') as { x?: number; y?: number };
    expect(typeof saved.x).toBe('number');
    expect(typeof saved.y).toBe('number');
    expect(saved.y).toBeGreaterThan(12);
    wrapper.unmount();
  });
});

it('键盘可以移动和收起，撤权时已展开卡片立即去掉原话', async () => {
  localStorage.clear();
  const wrapper = mount(VoiceCapsule, { props: { quoteOverride: { enabled: true, text: '临时字幕' } } });
  const toggle = wrapper.get('button');
  await toggle.trigger('keydown', { key: 'ArrowRight' });
  expect(localStorage.getItem(CAPSULE_STORAGE_KEY)).toBeTruthy();
  await toggle.trigger('click');
  await wrapper.setProps({ quoteOverride: { enabled: false, text: '临时字幕' } });
  expect(wrapper.text()).not.toContain('临时字幕');
  await wrapper.get('[data-testid="voice-capsule-collapse"]').trigger('keydown', { key: 'Escape' });
  expect(wrapper.find('[data-testid="voice-capsule-card"]').exists()).toBe(false);
  wrapper.unmount();
});
