import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');

describe('C：舞台屏无双栏（RINE 聊天移到桌宠小组件对话态 / 历史页）', () => {
  it('StageView 不再有 stage-workbench 双栏、右侧 RINE 面板与展开按钮', () => {
    const sfc = read('./StageView.vue');
    for (const gone of [
      'stage-workbench',
      'stage-workbench__rine',
      'showDualRine',
      'rineOpen',
      'isWideStage',
      'rinePanelRef',
      'stage__rine-expand',
      'RineChatPanel',
      'desktop.stageRineOpen',
    ]) {
      expect(sfc, `StageView still references ${gone}`).not.toContain(gone);
    }
  });

  it('StageView 回到「立绘 + 底部输入」单屏：输入框常显并带鼠标聚焦修复', () => {
    const sfc = read('./StageView.vue');
    expect(sfc).toContain('class="stage__input"');
    expect(sfc).toContain('ref="fieldEl"');
    // 鼠标点输入框显式聚焦（P1-1）
    expect(sfc).toContain('attachFieldFocusRepair(rootEl.value)');
    expect(sfc).toContain('@pointerdown="onFieldPointerDown"');
    expect(sfc).toContain('maxlength="4000"');
  });

  it('HistoryView 保留 RINE 页面并同样带鼠标聚焦修复', () => {
    const sfc = read('./HistoryView.vue');
    expect(sfc).toContain('class="rine__field"');
    expect(sfc).toContain('attachFieldFocusRepair(rootEl.value)');
    expect(sfc).toContain('@pointerdown="onFieldPointer"');
  });

  it('pet-chat 专页路由存在，复用 compact 的 RineChatPanel', () => {
    const routes = read('../../router/routes.ts');
    expect(routes).toContain("path: '/pet-chat'");
    expect(routes).toContain('PetChatView.vue');
    const view = read('./PetChatView.vue');
    expect(view).toContain('<RineChatPanel');
    expect(view).toContain('compact');
  });

  it('RineChatPanel 提供 compact 形态：不发语音、无折叠/清空按钮、输入带显式聚焦', () => {
    const sfc = read('../../components/chat/RineChatPanel.vue');
    expect(sfc).toContain('compact?: boolean');
    expect(sfc).toContain("'rine--compact': compact");
    expect(sfc).toContain('@pointerdown="onInputPointer"');
    expect(sfc).toContain('attachFieldFocusRepair');
  });
});

describe('B-2：底部固定按钮（通话屏挂断 / Providers 底部按钮）', () => {
  it('通话屏操作栏整条可点且有捕获阶段命中兜底', () => {
    const sfc = read('./TogetherView.vue');
    expect(sfc).toContain('@click.capture="onCallCaptureClick"');
    expect(sfc).toContain('pointInside(btn, e.clientX, e.clientY)');
    // 不再对底栏整条设 pointer-events:none
    const actions = sfc.match(/\.tg__actions\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(actions).toContain('pointer-events: auto');
    expect(actions).not.toContain('pointer-events: none');
  });

  it('ProvidersView：测试中不再禁用自身按钮；编辑结果条只在草稿未变时显示', () => {
    const sfc = read('../../views/account/ProvidersView.vue');
    // 测试按钮在 testing 时保持可显示状态文案而非 loading 把自己禁用
    expect(sfc).toContain(':disabled="testing || saving"');
    expect(sfc).toContain("testing ? '测试中…' : '测试连接'");
    // 结果条：fresh 才显示，可关闭；活动卡的结果条移到页面顶部 sticky 区
    expect(sfc).toContain('v-if="freshTestResult"');
    expect(sfc).toContain('probe-banner--top');
    expect(sfc).toContain('aria-label="关闭测试结果"');
    // R-03：把被拒测试的指纹随保存提交
    expect(sfc).toContain('payload.expectedKeyHash = fresh.keyHash');
  });
});

describe('P2 杂项与 D-01 类型', () => {
  it('工具页桌面端不叫「这台手机」', () => {
    const sfc = read('../../views/tools/ToolsView.vue');
    expect(sfc).toContain("titleDesktop: '这台设备'");
    expect(sfc).toContain('usePlatformCapabilities');
    expect(sfc).toContain('caps.isDesktop');
  });

  it('桌面 rail 折叠态有自绘 tooltip 与 title', () => {
    const sfc = read('../../components/am/AmDesktopRail.vue');
    expect(sfc).toContain('class="rail__tip"');
    expect(sfc).toContain(':title="`${tab.label} · ${tab.caption}`"');
  });

  it('nsgo.ts 的 pet 状态带 chatOpen 与 toggleChat；能识别桌宠小窗', () => {
    const src = read('../../platform/nsgo.ts');
    expect(src).toContain('chatOpen?: boolean');
    expect(src).toContain("'status' | 'show' | 'hide' | 'toggle' | 'update' | 'toggleChat'");
    expect(src).toContain('isNsgoPetWindow');
  });
});
