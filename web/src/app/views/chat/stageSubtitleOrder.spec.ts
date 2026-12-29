import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const stageSfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');

/**
 * D1（E2–E5 验收）回归：E2/E3/E5 的订阅式字幕 ref 如果声明在 fullSubtitle / useTypewriter
 * 之后，setup 阶段 useTypewriter 的 immediate watch 首次求值会撞 TDZ，Vue 的 computed
 * 之后永久返回 undefined —— 舞台字幕条整条不显示（专注台词、摸立绘台词、看屏台词、普通回复）。
 */
describe('StageView 字幕 ref 声明顺序（D1 回归）', () => {
  it('订阅式字幕 ref 必须声明在 fullSubtitle / useTypewriter 之前', () => {
    const fullIdx = stageSfc.indexOf('const fullSubtitle = computed(');
    const typewriterIdx = stageSfc.indexOf('useTypewriter(() => fullSubtitle.value');
    expect(fullIdx).toBeGreaterThan(-1);
    expect(typewriterIdx).toBeGreaterThan(fullIdx);
    for (const name of [
      'petTouchSubtitle',
      'petTouchFading',
      'focusSubtitle',
      'focusSubtitleFading',
      'screenPlaySubtitle',
      'screenPlayFading',
    ]) {
      const decl = stageSfc.indexOf(`const ${name} = ref(`);
      expect(decl, `${name} should be declared`).toBeGreaterThan(-1);
      expect(decl, `${name} must be declared before fullSubtitle (TDZ)`).toBeLessThan(fullIdx);
    }
  });

  it('fullSubtitle 读取三路订阅字幕 ref（专注 / 摸立绘 / 看屏）', () => {
    for (const name of ['petTouchSubtitle', 'focusSubtitle', 'screenPlaySubtitle']) {
      expect(stageSfc).toContain(`${name}.value`);
    }
  });
});
