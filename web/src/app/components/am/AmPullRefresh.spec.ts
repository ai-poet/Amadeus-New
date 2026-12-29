import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./AmPullRefresh.vue', import.meta.url), 'utf8');
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';
const style = sfc.split('<style scoped>')[1] ?? '';

describe('DEF-09 桌面静止状态不显示「下拉刷新」', () => {
  it('.pull__hint 默认 opacity:0 + visibility:hidden，只有拉到位移才显示', () => {
    const hint = style.match(/\.pull__hint\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(hint).toContain('opacity: 0');
    expect(hint).toContain('visibility: hidden');
    expect(style).toMatch(/\.pull__hint--show\s*\{[^}]*opacity:\s*1/);
    expect(template).toContain(":class=\"{ 'pull__hint--show': offset > 0 || refreshing }\"");
  });

  it('桌面精确指针设备直接隐藏提示条', () => {
    expect(style).toMatch(/@media \(hover: hover\) and \(pointer: fine\)\s*\{\s*\.pull__hint\s*\{\s*display:\s*none;/);
  });
});
