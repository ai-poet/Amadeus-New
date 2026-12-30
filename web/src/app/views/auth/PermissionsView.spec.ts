import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./PermissionsView.vue', import.meta.url), 'utf8');
const script = sfc.split('</script>')[0];
const template = sfc.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? '';
const style = sfc.split('<style scoped>')[1];

describe('权限引导页', () => {
  it('「稍后设置」只出现在滚动容器顶部的标题旁，点击仍调用 done', () => {
    const header = template.match(
      /<div class="page__body">\s*<header class="page__header">([\s\S]*?)<\/header>/,
    )?.[1] ?? '';

    expect(header).toContain('class="page__eyebrow"');
    expect(header).toContain('class="page__title"');
    expect(header).toMatch(
      /<AmButton\b[^>]*variant="chip"[^>]*class="page__skip"[^>]*@click="done"[^>]*>\s*稍后设置\s*<\/AmButton>/,
    );
    expect(template.match(/稍后设置/g)).toHaveLength(1);
    expect(template.split('</header>')[1]).not.toContain('page__skip');
  });

  it('页头吸顶且背景不透出列表，按钮保留至少 44px 的触达高度', () => {
    const header = style.match(/\.page__header\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(header).toMatch(/position:\s*sticky/);
    expect(header).toMatch(/top:\s*0;/);
    expect(header).toMatch(/background:\s*var\(--bg\)/);
    expect(style).not.toMatch(/\.page__skip\s*\{[^}]*margin-top:\s*auto/);
    const height = style.match(/\.page__skip\s*\{[^}]*min-height:\s*(\d+)px/);
    expect(Number(height?.[1])).toBeGreaterThanOrEqual(44);
  });

  it('保留系统权限探测、逐项申请与能力授权开关', () => {
    expect(Array.from(script.matchAll(/\bkey: '([^']+)'/g), (match) => match[1])).toEqual([
      'mic', 'notify', 'camera', 'fullscreen', 'exact-alarm', 'battery', 'autostart', 'overlay', 'usage-stats', 'popup',
    ]);
    expect(script).toContain('onMounted(probe)');
    expect(script).toContain('getOverlayPermission');
    expect(script).toContain('openOverlaySettings');
    expect(script).toContain('getVideoWatchStatus');
    expect(script).toContain('openUsageStatsSettings');
    expect(template).toContain('v-for="it in items"');
    expect(template).toContain(':disabled="busy === it.key" @click="request(it)"');
    expect(template).toContain("it.viaSettings ? '去开启' : '授权'");
    expect(template).toContain('v-for="p in visiblePermissionCatalog"');
    expect(script).toContain('PERMISSION_CATALOG.filter');
    expect(template).toContain(':model-value="perms.isGranted(p.key)"');
    expect(template).toContain('@update:model-value="perms.toggle(p.key)"');
  });

  it('done 仍记录已查看，按历史返回或进入聊天页', () => {
    const done = script.split('const done = () => {')[1];
    expect(done).toContain('markPermissionsSeen()');
    expect(done).toMatch(/if \(window\.history\.state\?\.back\)\s*\{\s*router\.back\(\);\s*return;/);
    expect(done).toContain("router.replace({ name: 'chat' })");
  });
});
