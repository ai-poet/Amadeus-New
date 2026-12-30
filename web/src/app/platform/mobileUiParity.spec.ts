import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

const stageSfc = read('../views/chat/StageView.vue');
const systemSfc = read('../views/tools/SystemView.vue');
const settingsSfc = read('../views/account/SettingsView.vue');
const permissionsSfc = read('../views/auth/PermissionsView.vue');
const toolsSfc = read('../views/tools/ToolsView.vue');

describe('移动端 UI 平台清理（不偏科、不残留桌面灰钮与错文案）', () => {
  it('StageView 仅在桌面端渲染看屏陪玩胶囊与摄像头指示器，移动端隐藏灰钮', () => {
    expect(stageSfc).toContain('const isDesktop = isNsgoDesktop();');
    expect(stageSfc).toMatch(/v-if="isDesktop"[\s\S]{0,120}class="stage__screen-pill"/);
    expect(stageSfc).toMatch(/v-if="isDesktop && \(screenWatchState\.active \|\| screenLookPhase !== 'idle'\)"/);
    expect(stageSfc).toMatch(/v-if="isDesktop && handTracking\.enabled\.value && handCamIndicatorText"/);
    expect(stageSfc).toContain('if (inNsgo && isDesktop)');
  });

  it('SystemView 区分桌面与移动卡片：手机隐藏摄像头摸立绘/-screen-aware/输入控制，保留她主动来电并展示移动说明', () => {
    expect(systemSfc).toContain(":eyebrow=\"isDesktop ? 'Desktop · System' : 'Mobile · System'\"");
    // 摄像头摸立绘仅桌面
    expect(systemSfc).toMatch(/<AmCard\s+v-if="isDesktop && snapshot\.capabilities\.fun\?\.petTouch"[^>]*data-testid="pet-touch-card"/);
    // 看屏与输入控制（含 -screen-aware）仅桌面
    expect(systemSfc).toMatch(/<AmCard\s+v-if="isDesktop"[^>]*data-testid="desktop-screen-card"/);
    // 她主动来电独立卡片，桌面和手机均可配置
    expect(systemSfc).toMatch(/<AmCard\s+v-if="snapshot\.capabilities\.fun\?\.callMe"[^>]*data-testid="call-me-card"/);
    // 移动端展示专属互动与陪伴卡片
    expect(systemSfc).toMatch(/<AmCard\s+v-if="!isDesktop"[^>]*data-testid="mobile-companion-card"/);
    // 移动端系统权限隐藏桌面专属 screenRecording/accessibility/inputMonitoring
    expect(systemSfc).toContain('DESKTOP_PERMISSION_KEYS');
    expect(systemSfc).toContain('MOBILE_PERMISSION_KEYS');
    expect(systemSfc).toContain('const keys = isDesktop ? DESKTOP_PERMISSION_KEYS : MOBILE_PERMISSION_KEYS;');
  });

  it('SettingsView、PermissionsView、ToolsView 按平台区分文案，不误导手机或桌面用户', () => {
    expect(settingsSfc).toContain("isDesktop ? '系统能力与桌宠' : '系统能力与来电'");
    expect(settingsSfc).toContain("isDesktop ? '权限与能力授权' : '权限与保活'");
    expect(permissionsSfc).toContain('const showAndroidGates = !isIOS() && (!isNsgoHost() || hasNsgoAndroidHost());');
    expect(permissionsSfc).toContain('<AmCard v-if="showAndroidGates" variant="hint">');
    expect(permissionsSfc).toContain('<AmCard v-else-if="isDesktop" variant="hint">');
    expect(toolsSfc).toContain("title: '本机能力'");
    expect(toolsSfc).toContain("titleDesktop: '这台电脑'");
  });
});
