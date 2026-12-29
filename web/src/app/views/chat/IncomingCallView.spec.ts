import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./IncomingCallView.vue', import.meta.url), 'utf8');
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';
const style = sfc.split('<style scoped>')[1] ?? '';

describe('DEF-05 来电页动作区桌面宽屏不拉伸、不叠字', () => {
  it('call__actions 限宽 420 居中，胶囊不再 flex:1 拉宽', () => {
    const actions = style.match(/\.call__actions\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(actions).toContain('max-width: 420px');
    expect(actions).toContain('margin: 0 auto');
    expect(actions).toContain('justify-content: center');
    const pill = style.match(/\.call__pill\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(pill).not.toMatch(/(^|[;\s])flex:\s*1\s*;/);
    expect(pill).toContain('aspect-ratio: 440 / 100');
    expect(pill).toContain('max-height: 52px');
  });

  it('贴图已烘焙 CANCEL/CONNECT，按钮内容只留 sr-only 文案 + aria-label，不叠中文', () => {
    const actionsBlock = template.match(/<div class="call__actions">([\s\S]*?)<\/div>/)?.[1] ?? '';
    expect(actionsBlock).not.toBe('');
    expect(actionsBlock).toContain('aria-label="稍后，挂断来电"');
    expect(actionsBlock).toContain('aria-label="接通通话"');
    expect(actionsBlock).toMatch(/<span class="sr-only">稍后<\/span>/);
    expect(actionsBlock).toMatch(/<span class="sr-only">接通<\/span>/);
    // 不再把中文放进可见的 <span>（会与贴图里的英文叠成两层）
    expect(actionsBlock).not.toMatch(/<span>稍后<\/span>/);
    expect(actionsBlock).not.toMatch(/<span>接通<\/span>/);
    expect(sfc).not.toContain("from 'lucide-vue-next'");
  });
});
