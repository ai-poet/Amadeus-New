import { readFileSync, readdirSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const app = new URL('../../', import.meta.url);
const read = (path: string) => readFileSync(new URL(path, app), 'utf8');
const drawer = read('components/am/AmNavDrawer.vue');

function checkSources(dir: URL) {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      checkSources(new URL(entry.name + '/', dir));
    } else if (/\.(vue|ts|css)$/.test(entry.name)) {
      const file = new URL(entry.name, dir);
      const source = readFileSync(file, 'utf8');
      expect(source, file.pathname).not.toContain('Am' + 'BottomNav');
      expect(source, file.pathname).not.toContain('--h-' + 'tabbar');
    }
  }
}

describe('左侧主菜单', () => {
  it('页眉品牌按钮展示官方 logo 和品牌名，点击回到对话并关闭菜单', () => {
    expect(drawer).toContain("import amadeusLogo from '@/app/assets/brand/amadeus-logo.png'");
    const header = drawer.match(/<header\b[^>]*>([\s\S]*?)<\/header>/)?.[1] ?? '';
    const brand = header.match(/<button\b[^>]*class="drawer__brand"[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(brand).toContain('type="button"');
    expect(brand).toContain('aria-label="Amadeus 首页"');
    expect(brand).toMatch(/<img\b[^>]*:src="amadeusLogo"[^>]*alt="Amadeus"/);
    expect(brand).toContain('<span>Amadeus</span>');
    expect(brand).toContain(`@click="go('chat')"`);
    expect(drawer).toMatch(/function go\(name: string\)[^{]*\{[^}]*router.replace\(\{ name \}\);\s*close\(\)/);
  });

  it('品牌区与关闭键居中对齐，窄屏下文字单行收缩，不挤压图标与关闭键', () => {
    expect(drawer).toMatch(/\.drawer__header\s*\{[^}]*display: flex;[^}]*align-items: center;/);
    expect(drawer).toMatch(/\.drawer__logo\s*\{[^}]*flex-shrink: 0;[^}]*width: 36px;[^}]*height: 36px;/);
    expect(drawer).toMatch(/\.drawer__brand\s*\{[^}]*min-width: 0;[^}]*min-height: 44px;/);
    expect(drawer).toMatch(/\.drawer__brand span\s*\{[^}]*overflow: hidden;[^}]*white-space: nowrap;/);
    expect(drawer).toMatch(/\.drawer__close\s*\{[^}]*flex-shrink: 0;[^}]*width: 44px;/);
  });

  it('四个入口按路由顺序排列，只有当前一级页点亮，切图失败回退图标', () => {
    const tabs = [...drawer.matchAll(/name: '(\w+)', label: '([^']+)'[^}]*img: (\w+), fallback: (\w+)/g)];
    expect(tabs.map(match => match.slice(1))).toEqual([
      ['chat', '对话', 'tabChat', 'MessageSquare'],
      ['memory', '记忆', 'tabMemory', 'Brain'],
      ['tools', '能力', 'tabTools', 'Wrench'],
      ['me', '我的', 'tabMe', 'User'],
    ]);
    for (const [, name, , img] of tabs) {
      expect(drawer).toContain(`import ${img} from '@/app/assets/ui/tab-${name}.webp'`);
    }
    expect(drawer).toContain('v-for="tab in TABS"');
    expect(drawer).toContain('@error="broken[tab.name] = true"');
    expect(drawer).toContain(':is="tab.fallback"');
    expect(drawer).toContain(`:aria-current="route.name === tab.name ? 'page' : undefined"`);
    expect(drawer).toMatch(/\[aria-current="page"\]\s*\{[^}]*color: var\(--gold\)/);
  });

  it('把手声明展开状态与受控面板，面板是有名称的模态对话框', () => {
    const trigger = drawer.match(/<button\b[^>]*aria-label="打开菜单"[^>]*>/)?.[0] ?? '';
    expect(trigger).toContain(':aria-expanded="open"');
    expect(trigger).toContain('aria-controls="am-nav-drawer"');
    expect(trigger).toContain('@click="open = true"');
    const panel = drawer.match(/<div\b[^>]*id="am-nav-drawer"[^>]*>/)?.[0] ?? '';
    expect(panel).toContain('role="dialog"');
    expect(panel).toContain('aria-modal="true"');
    expect(panel).toContain('aria-label="主菜单"');
  });

  it('遮罩、关闭键、Escape、路由变化及重选当前页均可关闭', () => {
    expect(drawer).toContain('@click.self="close"');
    expect(drawer).toMatch(/aria-label="关闭菜单"[^>]*@click="close"/);
    expect(drawer).toContain('@keydown.esc.prevent="close"');
    expect(drawer).toContain('watch(() => route.fullPath, close)');
    expect(drawer).toContain('@click="go(tab.name)"');
    expect(drawer).toMatch(/void tapFeedback\(\);\s*void router.replace\(\{ name \}\);\s*close\(\)/);
    expect(drawer).toMatch(/function close\(\)\s*\{\s*open.value = false/);
  });

  it('打开后聚焦关闭键，Tab 双向循环，关闭后还焦并移除面板', () => {
    expect(drawer).toContain('v-if="open"');
    expect(drawer).toContain('closeBtn.value?.focus(');
    expect(drawer).toContain('@keydown.tab="trapTab"');
    expect(drawer).toMatch(/event.shiftKey[^{}]*active === first[^{}]*\{[^}]*last.focus\(\)/);
    expect(drawer).toMatch(/!event.shiftKey[^{}]*active === last[^{}]*\{[^}]*first.focus\(\)/);
    expect(drawer).toMatch(/if \(!visible\)\s*\{\s*trigger.value\?\.focus\(/);
  });

  it('固定浮层不挤占页面高度，舞台只为字幕与输入区留保护线', () => {
    expect(drawer).toMatch(/\.drawer-trigger\s*\{[^}]*position: fixed;[^}]*left: 0;[^}]*top: 50%;/);
    expect(drawer).toMatch(/\.drawer-mask\s*\{[^}]*position: fixed;[^}]*inset: 0;/);
    expect(drawer).toContain('prefers-reduced-motion: reduce');
    expect(read('views/chat/StageView.vue')).toContain(':bottom-inset="114"');
  });

  it('十个相关页面均挂载抽屉，应用源码不再引用旧导航和高度令牌', () => {
    expect(read('components/am/index.ts')).toContain("export { default as AmNavDrawer } from './AmNavDrawer.vue'");
    for (const view of [
      'chat/Stage', 'chat/History', 'chat/SessionArchive', 'memory/Memory',
      'tools/Music', 'tools/Alarms', 'tools/StageSettings', 'tools/Devices',
      'tools/Tools', 'account/Profile',
    ]) {
      const sfc = read(`views/${view}View.vue`);
      expect(sfc, view).toMatch(/import\s*\{[^}]*\bAmNavDrawer\b[^}]*\}\s*from '@\/app\/components\/am'/);
      expect(sfc, view).toContain('<AmNavDrawer />');
    }

    checkSources(app);
  });
});
