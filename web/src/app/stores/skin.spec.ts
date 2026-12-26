import { readFileSync } from 'node:fs';
import { createPinia, setActivePinia } from 'pinia';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { skinApi } from '@/app/api/skin';
import { useAmSkinStore } from './skin';

beforeEach(() => {
  setActivePinia(createPinia());
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('useAmSkinStore 手选换装与配置同步', () => {
  it('窗口内未选过时 load 返回 christmas 且 selection=null；手选 default 后立即切回 default，再选 christmas 又切回', async () => {
    const store = useAmSkinStore();
    expect(store.effectiveSkin).toBe('default');
    expect(store.selection).toBeNull();

    vi.spyOn(skinApi, 'config').mockResolvedValueOnce({
      current: 'christmas',
      effective: 'christmas',
      selection: null,
      startAt: '2026-12-22T16:00:00Z',
      endAt: '2026-12-26T15:59:59Z',
      skinVersion: 1,
    });
    expect(await store.load()).toBe('christmas');
    expect(store.effectiveSkin).toBe('christmas');
    expect(store.selection).toBeNull();

    const selectSpy = vi.spyOn(skinApi, 'select').mockResolvedValueOnce({
      current: 'christmas',
      effective: 'default',
      selection: 'default',
      startAt: '2026-12-22T16:00:00Z',
      endAt: '2026-12-26T15:59:59Z',
      skinVersion: 1,
    });
    expect(await store.select('default')).toBe('default');
    expect(selectSpy).toHaveBeenCalledWith('default');
    expect(store.effectiveSkin).toBe('default');
    expect(store.selection).toBe('default');

    selectSpy.mockResolvedValueOnce({
      current: 'christmas',
      effective: 'christmas',
      selection: 'christmas',
      startAt: '2026-12-22T16:00:00Z',
      endAt: '2026-12-26T15:59:59Z',
      skinVersion: 1,
    });
    expect(await store.select('christmas')).toBe('christmas');
    expect(selectSpy).toHaveBeenCalledWith('christmas');
    expect(store.effectiveSkin).toBe('christmas');
    expect(store.selection).toBe('christmas');
  });

  it('select 请求失败时抛出异常且保持原状态不变', async () => {
    const store = useAmSkinStore();
    store.applyConfig({
      current: 'christmas',
      effective: 'christmas',
      selection: null,
      startAt: '2026-12-22T16:00:00Z',
      endAt: '2026-12-26T15:59:59Z',
      skinVersion: 1,
    });

    vi.spyOn(skinApi, 'select').mockRejectedValueOnce(new Error('网络错误'));
    await expect(store.select('default')).rejects.toThrow('网络错误');
    expect(store.effectiveSkin).toBe('christmas');
    expect(store.selection).toBeNull();
  });

  it('resetToDefault 会清空 selection 与 effectiveSkin', () => {
    const store = useAmSkinStore();
    store.applyConfig({
      current: 'christmas',
      effective: 'christmas',
      selection: 'christmas',
      startAt: '2026-12-22T16:00:00Z',
      endAt: '2026-12-26T15:59:59Z',
      skinVersion: 2,
    });
    store.resetToDefault();
    expect(store.effectiveSkin).toBe('default');
    expect(store.selection).toBeNull();
    expect(store.startAt).toBeNull();
    expect(store.endAt).toBeNull();
  });

  it('StageView 右侧 HUD 提供小型换装入口、弹层选肤、防连点、错误 toast 与访客登录拦截', () => {
    const stage = readFileSync(new URL('../views/chat/StageView.vue', import.meta.url), 'utf8');
    const stageSettings = readFileSync(new URL('../views/tools/StageSettingsView.vue', import.meta.url), 'utf8');
    const hudRight = stage.match(/<span class="stage__hud-right">([\s\S]*?)<\/div>/)?.[1] ?? '';

    // 换装不再放顶部 HUD 右侧排里（用户要求贴屏幕右边），而是独立的右侧边浮动按钮
    expect(hudRight).not.toContain('class="stage__skin-trigger"');
    expect(stage).toMatch(/<button[^>]*class="stage__skin-trigger"[^>]*title="换装"/);
    expect(stage).toContain('title="换装"');
    expect(stage).toContain('aria-label="换装"');
    expect(stage).toContain('@click="isGuest ? promptLogin() : openSkinPicker()"');
    expect(stage).toContain('<Shirt');

    expect(stage).toMatch(/\.stage__skin-trigger\s*\{[^}]*position: absolute;[^}]*right: 6px;[^}]*min-height: 44px;/);
    expect(stage).toMatch(/\.stage__skin-btn\s*\{[^}]*width: 32px;[^}]*height: 32px;/);

    expect(stage).toContain("{ id: 'default', label: '默认' }");
    expect(stage).toContain("{ id: 'christmas', label: '圣诞' }");
    expect(stage).toContain('skin.effectiveSkin === opt.id');
    expect(stage).toContain('await skin.select(id)');
    expect(stage).toContain("toast(message, 'error')");
    expect(stage).toContain('if (skinSaving.value) return;');
    expect(stage).toContain(':disabled="!!skinSaving"');

    // 设置页不重复加换装入口
    expect(stageSettings).not.toContain('换装');
  });
});
