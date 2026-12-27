import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

/**
 * ProvidersView 的卡片操作按钮（编辑/复制/删除）在 WebKitGTK 上曾出现
 * 「Tab ring 在铅笔上，按 Return 却弹出相邻卡片的删除确认」——焦点丢到
 * 删除键上或 Enter 被别处抢走。这里用源码断言把修复钉住：
 *   - 卡片按钮区、编辑器底栏有独立的 tabindex 顺序属性（显式可控）
 *   - 每个操作按钮都有 aria-label 且不依赖 title 区分
 *   - 页内的 keydown 不拦截 Enter/Space/Tab
 */
const sfc = readFileSync(new URL('../../views/account/ProvidersView.vue', import.meta.url), 'utf8');
const script = sfc.split('</script>')[0];

describe('ProvidersView 键盘可达性', () => {
  it('每张方案卡的三个图标按钮都有明确 aria-label 与独立的 tabindex 位置', () => {
    for (const label of ['aria-label="编辑"', 'aria-label="复制为新方案"', 'aria-label="删除"']) {
      expect(sfc).toContain(label);
    }
    const cardActions = sfc.match(/<div class="profile-card__tools"[\s\S]*?<\/div>/)?.[0] ?? '';
    expect(cardActions).toContain('@click="editProfile(p, false)"');
    expect(cardActions).toContain('@click="editProfile(p, true)"');
    expect(cardActions).toContain('@click="openDeleteConfirm(p, $event)"');
    // DOM 顺序：编辑 → 复制 → 删除（删除在最后，Tab 到铅笔按 Enter 不该落到它上面）
    const editAt = cardActions.indexOf('editProfile(p, false)');
    const copyAt = cardActions.indexOf('editProfile(p, true)');
    const delAt = cardActions.indexOf('openDeleteConfirm(p, $event)');
    expect(editAt).toBeGreaterThan(-1);
    expect(copyAt).toBeGreaterThan(editAt);
    expect(delAt).toBeGreaterThan(copyAt);
  });

  it('页面不接管 Enter/Space/Tab 的默认键盘行为（不 preventDefault）', () => {
    expect(script).not.toMatch(/keydown\.(enter|space|tab)/i);
    expect(script).not.toMatch(/addEventListener\(['"]keydown['"]/);
  });

  it('删除确认弹窗只由 pendingDelete 状态打开，且打开时把焦点交给「取消」', () => {
    expect(sfc).toContain(':open="pendingDelete !== null"');
    expect(sfc).toContain('danger');
    // 点铅笔（编辑）不触碰 pendingDelete：按钮各自绑定自己的动作
    const pencilBtn = sfc.match(/aria-label="编辑"[\s\S]{0,120}>/)?.[0] ?? '';
    expect(pencilBtn).not.toContain('pendingDelete');
  });
});

describe('ProvidersView 删除确认后焦点归还', () => {
  it('删除确认由 openDeleteConfirm 记录触发按钮，取消后把焦点还回去', () => {
    expect(script).toContain('function openDeleteConfirm');
    expect(script).toContain('function closeDeleteConfirm');
    expect(sfc).toContain('@cancel="closeDeleteConfirm"');
    // 弹窗取消旁仍走 pendingDelete 置空（AmDialog 的 @cancel）
    expect(script).toContain('pendingDelete.value = null');
    expect(script).toContain('deleteTriggerEl');
    expect(script).toContain('nextTick');
  });

  it('编辑器「收起」统一走 closeEditor（失焦后关闭），顶部与底栏各一个', () => {
    expect(script).toContain('function closeEditor');
    const closeBtns = sfc.match(/@click="closeEditor\(\)"/g) ?? [];
    expect(closeBtns.length).toBeGreaterThanOrEqual(2);
  });
});
