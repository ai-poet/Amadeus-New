// @vitest-environment happy-dom
import { flushPromises, mount } from '@vue/test-utils';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { getMemory, hydrateLocalMemory, setMemory } from '@/app/services/memory/localMemory';
import { allowContext, bindMemoryPolicy, modelContext } from '@/app/services/memory/modelContext';
import {
  beginRecallTurn,
  clearRecallSources,
  commitRecallForAssistant,
  recordRecallSource,
  SENSITIVE_HIDDEN_PLACEHOLDER,
} from '@/app/services/memory/recallSources';
import { activeToolConfirm, settleToolConfirm } from '@/app/services/mcp/toolConfirm';
import { latestAttachedRecall } from '@/app/services/memory/recallSources';
import { getPrefs, setPrefs } from '@/app/platform/prefs';
import MemorySourcesCard from './MemorySourcesCard.vue';

const { toastMock } = vi.hoisted(() => ({ toastMock: vi.fn() }));
vi.mock('@/app/platform/feedback', () => ({ toast: toastMock }));

describe('MemorySourcesCard 组件交互', () => {
  beforeEach(async () => {
    toastMock.mockClear();
    setPrefs({ memorySources: true });
    await hydrateLocalMemory();
    await setMemory('user', '- 不吃香菜\n- 密码是 123456');
    bindMemoryPolicy(() => 'alice');
    allowContext('archive', true);
    clearRecallSources();
  });

  it('默认折叠，展开显示脱敏正文、编辑更正与二次确认忘掉，支持关闭提示', async () => {
    beginRecallTurn();
    modelContext('香菜');
    recordRecallSource({
      kind: 'legacy',
      scope: 'archive',
      target: 'user',
      snippet: '- 密码是 123456',
    });
    const sources = commitRecallForAssistant('5000|assistant');

    const wrapper = mount(MemorySourcesCard, {
      props: { sources, enabled: true },
    });

    // 默认折叠：只见条数与摘要，未展开列表
    expect(wrapper.get('[data-testid="memory-sources-toggle"]').text()).toContain('她想起了 2 条记忆');
    expect(wrapper.find('[data-testid="memory-sources-list"]').exists()).toBe(false);

    // 展开后：敏感行已隐藏正文，不露出原始路径
    await wrapper.get('[data-testid="memory-sources-toggle"]').trigger('click');
    const snippets = wrapper.findAll('[data-testid="memory-source-snippet"]').map((n) => n.text());
    expect(snippets[0]).toBe('- 不吃香菜');
    expect(snippets[1]).toBe(SENSITIVE_HIDDEN_PLACEHOLDER);
    expect(wrapper.text()).not.toContain('123456');
    expect(wrapper.text()).not.toContain('memories/');

    // 点击第一条「记错了」→ 输入并保存 → 真实更新 localMemory 并弹回执 toast
    await wrapper.findAll('[data-testid="memory-source-edit-btn"]')[0].trigger('click');
    await wrapper.get('[data-testid="memory-source-edit-input"]').setValue('只吃一点香菜');
    await wrapper.get('[data-testid="memory-source-edit-save"]').trigger('click');
    await flushPromises();
    expect(getMemory('user')).toContain('- 不吃香菜');
    expect(activeToolConfirm.value?.message).not.toContain('123456');
    expect(activeToolConfirm.value?.message).toContain('只吃一点香菜');
    settleToolConfirm(true);
    await flushPromises();
    await wrapper.setProps({ sources: latestAttachedRecall.value!.sources });
    expect(getMemory('user')).toContain('- 只吃一点香菜');
    expect(toastMock).toHaveBeenCalledWith('已更正这条记忆', 'success');

    // 点击「忘掉这条」必须先出现二次确认，点确认后才真正删除
    await wrapper.findAll('[data-testid="memory-source-forget-btn"]')[0].trigger('click');
    await flushPromises();
    expect(activeToolConfirm.value?.message).toContain('删除这条记忆');
    expect(getMemory('user')).toContain('只吃一点香菜');
    settleToolConfirm(true);
    await flushPromises();
    expect(getMemory('user')).not.toContain('只吃一点香菜');
    expect(toastMock).toHaveBeenCalledWith('已忘掉这条记忆', 'success');

    // 关闭来源提示：写入 prefs 并触发 disable 事件
    await wrapper.get('[data-testid="memory-sources-disable"]').trigger('click');
    expect(getPrefs().memorySources).toBe(false);
    expect(wrapper.emitted('disable')).toHaveLength(1);
    wrapper.unmount();

    // enabled=false 时完全不渲染
    const hidden = mount(MemorySourcesCard, {
      props: { sources, enabled: false },
    });
    expect(hidden.find('[data-testid="memory-sources-card"]').exists()).toBe(false);
    hidden.unmount();
  });
});
