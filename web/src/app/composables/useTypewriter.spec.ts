import { effectScope, nextTick, ref } from 'vue';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { useTypewriter } from './useTypewriter';

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('useTypewriter', () => {
  it('instant 为 true 时跳过逐字动画直接全量上屏（缓存恢复/切回已完成回复）', async () => {
    const raf = vi.fn(() => 1);
    const caf = vi.fn();
    vi.stubGlobal('requestAnimationFrame', raf);
    vi.stubGlobal('cancelAnimationFrame', caf);

    const text = ref('上次已经说完的回复');
    const isInstant = ref(true);
    const scope = effectScope();
    const shown = scope.run(() => useTypewriter(() => text.value, { instant: () => isInstant.value }))!;

    expect(shown.value).toBe('上次已经说完的回复');
    expect(raf).not.toHaveBeenCalled();

    // 切换为流式输出（instant=false）后才启动逐字动画
    isInstant.value = false;
    text.value = '全新的流式回复内容';
    await nextTick();
    expect(shown.value).toBe('');
    expect(raf).toHaveBeenCalledOnce();

    scope.stop();
    expect(caf).toHaveBeenCalledWith(1);
  });

  it('流式逐字进行中若 instant 仅因 pending 结束翻为 true（源文本未变），不中断平滑追赶', async () => {
    const callbacks: Array<(t: number) => void> = [];
    vi.stubGlobal('requestAnimationFrame', (cb: (t: number) => void) => {
      callbacks.push(cb);
      return callbacks.length;
    });
    vi.stubGlobal('cancelAnimationFrame', vi.fn());

    const text = ref('一二三四五六七八九十');
    const pending = ref(true);
    const scope = effectScope();
    const shown = scope.run(() => useTypewriter(() => text.value, { instant: () => !pending.value }))!;

    expect(shown.value).toBe('');
    // 起表帧（真实 rAF 时间戳非 0）+ 推进一小段
    callbacks.shift()?.(100);
    callbacks.shift()?.(150);
    const partial = shown.value;
    expect(partial.length).toBeGreaterThan(0);
    expect(partial.length).toBeLessThan(text.value.length);

    // pending 变为 false，但源文本没变：不突兀闪切，继续平滑收尾
    pending.value = false;
    await nextTick();
    expect(shown.value).toBe(partial);

    scope.stop();
  });
});
