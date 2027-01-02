// @vitest-environment happy-dom
import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import Alpha8Card from '@/app/components/alpha8/Alpha8Card.vue';
import Alpha8DeskProps from '@/app/components/alpha8/Alpha8DeskProps.vue';
import Alpha8GameControls from '@/app/components/alpha8/Alpha8GameControls.vue';
import Alpha8StateBadge from '@/app/components/alpha8/Alpha8StateBadge.vue';
import Alpha8WidgetPreview from '@/app/components/alpha8/Alpha8WidgetPreview.vue';
import { resolveGestureStateAsset, resolveScreenShareAsset, resolveTransferStateAsset } from './assetMap';

describe('Alpha8 组件层约束与隐私防泄漏测试', () => {
  it('Alpha8Card 锁定态绝不渲染私人标题、摘要、正文或缩略图到 DOM', () => {
    const wrapper = mount(Alpha8Card, {
      props: {
        scene: 'memory',
        status: 'locked',
        publicUnlockCondition: '完成一次专注陪伴即可解锁',
        title: '绝密私人标题-不能出现',
        summary: '绝密私人摘要-不能出现',
        body: '绝密聊天正文-不能出现',
        thumbnail: 'https://example.invalid/private-thumb.png',
        privacyTag: '仅主人可见',
      },
    });
    expect(wrapper.text()).toContain('完成一次专注陪伴即可解锁');
    expect(wrapper.html()).not.toContain('绝密私人标题');
    expect(wrapper.html()).not.toContain('绝密私人摘要');
    expect(wrapper.html()).not.toContain('绝密聊天正文');
    expect(wrapper.html()).not.toContain('private-thumb.png');
    expect(wrapper.html()).not.toContain('仅主人可见');
    expect(wrapper.find('[data-testid="alpha8-card-summary"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-card-thumb"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('Alpha8Card 节日 J 组仅在活动有效+开启+主动打开时叠加角花和纪念印，关闭/过期立即撤饰', async () => {
    const wrapper = mount(Alpha8Card, {
      props: {
        scene: 'festival',
        status: 'commemorative',
        title: '新年问候',
        summary: '愿新的一年依然从容顺遂。',
        eventActive: true,
        festivalDecorEnabled: true,
        festivalGreetingOpen: true,
      },
    });
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(true);

    // 关闭节日问候卡立即撤两件
    await wrapper.setProps({ festivalGreetingOpen: false });
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(false);

    // 活动过期即使打开也绝不叠加
    await wrapper.setProps({ festivalGreetingOpen: true, eventActive: false });
    expect(wrapper.find('[data-testid="alpha8-festival-corner"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-festival-stamp"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('Alpha8Card 缺图时触发 @error 回退纯文字卡片', async () => {
    const wrapper = mount(Alpha8Card, {
      props: {
        scene: 'record',
        status: 'normal',
        title: '一局井字棋记录',
        summary: '本机已记录',
      },
    });
    await wrapper.get('[data-testid="alpha8-card-bg"]').trigger('error');
    expect(wrapper.find('[data-testid="alpha8-card-bg"]').exists()).toBe(false);
    expect(wrapper.text()).toContain('一局井字棋记录');
    wrapper.unmount();
  });

  it('Alpha8StateBadge 覆盖 D/E/H 状态图展示与缺图自动撤图留文字', async () => {
    const dState = resolveGestureStateAsset({ state: 'scanning', permissionGranted: true, sessionActive: true });
    const wrapper = mount(Alpha8StateBadge, { props: { state: dState } });
    expect(wrapper.find('[data-testid="alpha8-state-icon"]').attributes('src')).toBe('/alpha8/states/d-scanning.webp');
    expect(wrapper.text()).toContain('手势识别中');

    await wrapper.get('[data-testid="alpha8-state-icon"]').trigger('error');
    expect(wrapper.find('[data-testid="alpha8-state-icon"]').exists()).toBe(false);
    expect(wrapper.text()).toContain('手势识别中');

    await wrapper.setProps({
      state: resolveScreenShareAsset({ state: 'restricted', streamActive: true }),
    });
    expect(wrapper.find('[data-testid="alpha8-state-icon"]').attributes('src')).toBe('/alpha8/states/e-restricted.webp');
    expect(wrapper.text()).toContain('分享中，内容受限');

    await wrapper.setProps({
      state: resolveTransferStateAsset({
        state: 'received',
        paired: true,
        consentValid: true,
        connected: true,
        targetAckMatched: true,
      }),
    });
    expect(wrapper.find('[data-testid="alpha8-state-icon"]').attributes('src')).toBe('/alpha8/states/h-received.webp');
    expect(wrapper.text()).toContain('对方已接收');
    wrapper.unmount();
  });

  it('Alpha8GameControls 计分底使用安全区百分比样式，结算章中性且暂停/继续互斥', async () => {
    const wrapper = mount(Alpha8GameControls, {
      props: {
        phase: 'playing',
        scoreText: '2 / 3',
        showPauseResume: true,
      },
    });
    const scoreVal = wrapper.get('[data-testid="alpha8-game-score-value"]');
    expect(scoreVal.attributes('style')).toContain('18.75%');
    expect(scoreVal.attributes('style')).toContain('62.5%');
    expect(wrapper.find('[data-testid="alpha8-game-pause-btn"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="alpha8-game-resume-btn"]').exists()).toBe(false);

    await wrapper.setProps({ phase: 'paused' });
    expect(wrapper.find('[data-testid="alpha8-game-pause-btn"]').exists()).toBe(false);
    expect(wrapper.find('[data-testid="alpha8-game-resume-btn"]').exists()).toBe(true);

    await wrapper.setProps({ phase: 'settled', showRetry: true });
    expect(wrapper.find('[data-testid="alpha8-game-result-seal"]').exists()).toBe(true);
    expect(wrapper.find('[data-testid="alpha8-game-retry-btn"]').exists()).toBe(true);
    wrapper.unmount();
  });

  it('Alpha8DeskProps 只在书桌且有效状态时显示，切到休息区/切景/冲突立即隐藏', async () => {
    const wrapper = mount(Alpha8DeskProps, {
      props: { place: 'desk', time: 'night', focusActive: true },
    });
    expect(wrapper.findAll('img').map((el) => el.attributes('data-prop-id'))).toEqual(['book', 'cup', 'lamp']);

    await wrapper.setProps({ place: 'lounge' });
    expect(wrapper.find('[data-testid="alpha8-desk-props"]').exists()).toBe(false);

    await wrapper.setProps({ place: 'desk', transitioning: true });
    expect(wrapper.find('[data-testid="alpha8-desk-props"]').exists()).toBe(false);

    await wrapper.setProps({ transitioning: false, hasConflict: true });
    expect(wrapper.find('[data-testid="alpha8-desk-props"]').exists()).toBe(false);
    wrapper.unmount();
  });

  it('Alpha8WidgetPreview 展示 2×2/4×2 底板，锁屏隐藏原话，默认维持常规红手机框', async () => {
    const wrapper = mount(Alpha8WidgetPreview, {
      props: { phrase: '今日专注 25 分钟', progressRatio: 0.5, lockScreen: false },
    });
    expect(wrapper.find('[data-testid="alpha8-widget-small"]').text()).toContain('今日专注 25 分钟');
    expect(wrapper.find('[data-testid="alpha8-widget-medium"]').text()).toContain('今日专注 25 分钟');
    expect(wrapper.get('[data-testid="alpha8-frame-policy"]').text()).toContain('phone_frame.png');
    await wrapper.setProps({ lockScreen: true });
    expect(wrapper.text()).not.toContain('今日专注');
    expect(wrapper.find('.a8-w__progress').exists()).toBe(false);
    expect(wrapper.find('.frame-preview').exists()).toBe(false);
    await wrapper.get('.frame-preview-toggle').trigger('click');
    expect(wrapper.get('.frame-preview').attributes('src')).toBe('/alpha8/widgets/frame-tall.webp');
    await wrapper.get('.frame-preview').trigger('error');
    expect(wrapper.text()).toContain('预览图暂不可用');
    wrapper.unmount();
  });
});
