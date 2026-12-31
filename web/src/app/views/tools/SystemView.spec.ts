import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./SystemView.vue', import.meta.url), 'utf8');
const script = sfc.match(/<script\b[^>]*>([\s\S]*?)<\/script>/)?.[1] ?? '';
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';

describe('SystemView 全局快捷键与趣味设置', () => {
  it('快捷键状态：taken 显示占用、unsupported 提示平台不支持、registered+shared 给出共用提示', () => {
    const label = script.match(/function hotkeyStateLabel\(state: string\): string\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(label).toContain("case 'taken':");
    expect(label).toContain('已被占用');
    expect(label).toContain("return '当前平台不支持';");
    const tone = script.match(/function hotkeyStateTone\(state: string\)[\s\S]*?\n\}/)?.[0] ?? '';
    expect(tone).toMatch(/case 'taken':\s*return 'danger';/);

    expect(script).toMatch(/const hasUnsupportedHotKey = computed\(\(\) =>[\s\S]*?state === 'unsupported'/);
    expect(script).toMatch(/const hasTakenHotKey = computed\(\(\) =>[\s\S]*?state === 'taken'/);
    expect(script).toMatch(
      /const hasSharedHotKey = computed\(\(\) =>[\s\S]*?state === 'registered' && hk\.sharedCombination/,
    );
    expect(template).toContain('当前平台或桌面会话不支持全局快捷键');
    expect(template).toContain('部分热键组合被系统或其他应用占用');
    expect(template).toContain('同时被桌面环境占用');
  });

  it('快捷键列表带修改入口：保存与开关都走 hotkeys.update，失败时展示错误提示', () => {
    expect(script).toMatch(/nsgoCall\('hotkeys\.update', \{ id: hk\.id, combination: combo \}\)/);
    expect(script).toMatch(/nsgoCall\('hotkeys\.update', \{ id: hk\.id, enabled \}\)/);
    const save = script.match(/async function saveHotKeyCombination[\s\S]*?\n\}/)?.[0] ?? '';
    expect(save).toContain("hotkeyNotice.value = { ...hotkeyNotice.value, [hk.id]: msg }");
    expect(template).toContain('@click="saveHotKeyCombination(hk)"');
    expect(template).toContain('hotkeyNotice[hk.id]');
  });

  it('趣味第一批开关：桌宠冒泡与红莉栖口吻通知都能关闭，冒泡可改免打扰时段与每日上限', () => {
    expect(template).toContain("toggle('fun.petBubbles.enabled', $event)");
    expect(template).toContain("toggle('fun.notifyVoice.enabled', $event)");
    expect(template).toContain(":model-value=\"snapshot.capabilities.fun.petBubbles.enabled\"");
    expect(template).toContain(":model-value=\"snapshot.capabilities.fun.notifyVoice.enabled\"");
    const save = script.match(/async function savePetBubblesSettings[\s\S]*?\n\}/)?.[0] ?? '';
    expect(save).toContain('fun: {');
    expect(save).toContain('petBubbles: {');
    expect(save).toContain('quietHours');
    expect(save).toContain('maxPerDay');
    // 冒泡文案是内置常量，不暴露给用户编辑。
    expect(script).not.toContain('bubbles');
    expect(template).not.toContain('bubbles');
  });

  it('2-3 桌宠互动手势开关：可关，关闭后右键菜单不出现手势项', () => {
    expect(template).toContain("toggle('fun.petGestures.enabled', $event)");
    expect(template).toContain(':model-value="snapshot.capabilities.fun.petGestures.enabled"');
    expect(template).toContain('桌宠互动手势');
    expect(template).toContain('摸摸她');
    expect(template).toContain('戳一下');
  });

  it('2-1 她主动来电：有「她可以打给我」开关，可改可打扰时段/每日上限/最小间隔', () => {
    expect(template).toContain("toggle('fun.callMe.enabled', $event)");
    expect(template).toContain(':model-value="snapshot.capabilities.fun.callMe.enabled"');
    expect(template).toContain('她可以打给我');
    expect(template).toContain('v-model="callWakingHours"');
    expect(template).toContain('v-model.number="callMaxPerDay"');
    expect(template).toContain('v-model.number="callMinGapHours"');
    const save = script.match(/async function saveCallMeSettings[\s\S]*?\n\}/)?.[0] ?? '';
    expect(save).toContain('fun: {');
    expect(save).toContain('callMe: {');
    expect(save).toContain('wakingHours');
    expect(save).toContain('maxPerDay');
    expect(save).toContain('minGapHours');
    expect(template).toContain('今日已打来');
  });

  it('2-2 看屏轻量版：默认关，设置页开关 + 隐私文案照抄「只读应用名 + 是否全屏 + 空闲时长；不截屏、不读窗口标题」', () => {
    expect(script).toContain('SCREEN_AWARE_PRIVACY_NOTE');
    expect(template).toContain("toggle('fun.screenAware.enabled', $event)");
    expect(template).toContain(':model-value="snapshot.capabilities.fun.screenAware.enabled"');
    expect(template).toContain('看屏轻量版「你在干嘛」');
    expect(template).toContain('隐私说明');
    expect(template).toContain('-screen-aware');
    expect(template).toContain('AMADEUS_SCREEN_AWARE=1');
  });

  it('2-2 看屏轻量版：未带 -screen-aware 启动开关时渲染提示（launchEnabled 不为 true 就算未带）', () => {
    const hint = '当前未带 -screen-aware 启动开关，开关打开也不会读取。';
    expect(template).toContain(hint);
    // 提示只由 screenAwareLaunchMissing 控制，且该条件为 launchEnabled !== true：
    // 字段缺失（旧主机）或 false 都显示提示，只有明确 true 才隐藏（双保险）。
    expect(template).toContain('<template v-if="screenAwareLaunchMissing">');
    expect(template).not.toContain('launchEnabled === false');
    const cond = script.match(/const screenAwareLaunchMissing = computed\(\(\) => \{[\s\S]*?\n\}\);/)?.[0] ?? '';
    expect(cond).toContain('capabilities.fun?.screenAware');
    expect(cond).toContain('launchEnabled !== true');
    expect(cond).toMatch(/Boolean\(sa\) && sa\?\.launchEnabled !== true/);

    // 按 Vue 模板同样的表达式求值：缺字段 / false → 提示；true → 不提示；无 screenAware → 不提示。
    type Snapshot = { capabilities: { fun?: { screenAware?: { enabled: boolean; launchEnabled?: boolean } } } };
    const launchMissing = (snap: Snapshot): boolean => {
      const sa = snap.capabilities.fun?.screenAware;
      return Boolean(sa) && sa?.launchEnabled !== true;
    };
    const withScreenAware = (screenAware?: { enabled: boolean; launchEnabled?: boolean }): Snapshot => ({
      capabilities: { fun: screenAware ? { screenAware } : {} },
    });
    expect(launchMissing(withScreenAware({ enabled: true }))).toBe(true);
    expect(launchMissing(withScreenAware({ enabled: true, launchEnabled: false }))).toBe(true);
    expect(launchMissing(withScreenAware({ enabled: true, launchEnabled: true }))).toBe(false);
    expect(launchMissing(withScreenAware({ enabled: false }))).toBe(true);
    expect(launchMissing(withScreenAware(undefined))).toBe(false);
  });

  it('今日已冒泡按冒泡日（02:00 起算）展示，并说明 00:00–02:00 不冒泡', () => {
    expect(template).toContain('今日已冒泡 {{ snapshot.capabilities.fun.petBubbles.firedToday ?? 0 }}');
    expect(template).toContain('02:00 起算一天');
    expect(template).toContain('00:00–02:00 不冒泡');
    expect(template).toContain('通话/播报中自动延后 30 分钟');
  });

  it('E2 摄像头摸立绘：默认关，有开关 + 隐私文案 + 开启后摄像头状态/不可用原因与重试入口', () => {
    expect(script).toContain('PET_TOUCH_PRIVACY_NOTE');
    expect(script).toContain('useHandTracking');
    expect(template).toContain('data-testid="pet-touch-card"');
    expect(template).toContain('摄像头摸立绘');
    expect(template).toContain("toggle('fun.petTouch.enabled', $event)");
    expect(template).toContain(':model-value="snapshot.capabilities.fun.petTouch.enabled"');
    expect(template).toContain('PET_TOUCH_PRIVACY_NOTE');
    expect(template).toContain('petTouchStatusText');
    expect(template).toContain('handTracking.retry()');
    expect(script).toContain('摄像头已开');
  });

  it('E4 看屏（Screen Capture）：不再写死 P3-P1/P4-2，展示状态与原因、隐私文案与「让她看一次」门控和错误反馈', () => {
    expect(template).not.toContain('P3-P1');
    expect(template).not.toContain('P4-2');
    expect(script).toContain('SCREEN_CAPTURE_PRIVACY_NOTE');
    expect(script).toContain('SCREEN_CAPTURE_LOOK_PROMPT');
    expect(script).toContain('captureSystemScreen');
    expect(script).toContain('lookAtScreenOnce');
    expect(script).toContain('getScreenCaptureGateState');
    expect(template).toContain('data-testid="screen-capture-section"');
    expect(template).toContain("toggle('screenCapture.enabled', true)");
    expect(template).not.toContain(':model-value="snapshot.capabilities.screenCapture.enabled"');
    expect(script).toContain("capabilityBroker.get('screen.look')?.agentPolicy");
    expect(template).toContain('SCREEN_CAPTURE_PRIVACY_NOTE');
    expect(template).toContain('data-testid="screen-capture-look-btn"');
    expect(template).toContain('让她看一次');
    expect(template).toContain('截屏中…');
    expect(template).toContain(':disabled="!screenCaptureGate.canLookOnce || screenCapturing"');
    expect(template).toContain('data-testid="screen-capture-disabled-hint"');
    expect(template).toContain('data-testid="screen-capture-error"');
    expect(template).toContain('screenCaptureError');
  });

  it('W1 手机端窄屏布局：AmListRow 与 SystemView .pet-seg 支持窄屏堆叠与自动换行，防标题列挤成 0px 或横向溢出', () => {
    const rowSfc = readFileSync(new URL('../../components/am/AmListRow.vue', import.meta.url), 'utf8');
    const rowStyle = rowSfc.split('<style scoped>')[1] ?? '';
    const sysStyle = sfc.split('<style scoped>')[1] ?? '';

    // AmListRow 支持 stack prop、标题列保底宽度与 <=560px 竖向堆叠
    expect(rowSfc).toContain('stack?: boolean');
    expect(rowSfc).toContain("'row--stack': stack");
    expect(rowStyle).toContain('.row--stack');
    expect(rowStyle).toContain('flex-wrap: wrap');
    expect(rowStyle).toContain('min-width: min(160px, 100%)');
    expect(rowStyle).toMatch(/@media\s*\(max-width:\s*560px\)[\s\S]*?\.row--stack[\s\S]*?flex-direction:\s*column/);

    // SystemView 所有含 .pet-seg 的设置行均启用 stack，并防止 CSS Grid 子项撑破卡片
    expect(template).toContain('<AmListRow bare stack title="连续刷屏提醒阈值（分钟）"');
    expect(template).toMatch(/<AmListRow[\s\S]*?stack[\s\S]*?title="投屏会话释放策略"/);
    expect(template).toContain('<AmListRow bare stack title="悬浮窗样式"');
    expect(template).toContain('<AmListRow bare stack title="悬浮窗服装"');
    expect(template).toContain('<AmListRow bare stack title="桌宠大小"');
    expect(template).toContain('<AmListRow bare stack title="桌宠服装"');

    expect(sysStyle).toContain('.sys-grid > * { min-width: 0; }');
    expect(sysStyle).toMatch(/\.pet-seg\s*\{[\s\S]*?flex-wrap:\s*wrap;[\s\S]*?max-width:\s*100%;/);
    expect(sysStyle).toMatch(/@media\s*\(max-width:\s*560px\)[\s\S]*?\.pet-seg\s*\{[\s\S]*?width:\s*100%;/);
    expect(sysStyle).toMatch(/@media\s*\(max-width:\s*560px\)[\s\S]*?\.pet-seg__btn\s*\{[\s\S]*?flex:\s*1 1 auto;/);

    // M11：她主动来电在 Android 未授精确闹钟时展示非精确 Doze 延迟提示与直达设置入口
    expect(template).toContain('data-testid="call-me-exact-alarm-hint"');
    expect(template).toContain('data-testid="call-me-exact-alarm-btn"');
    expect(script).toContain('openAndroidExactAlarmSettings');
    expect(script).toContain('NativeAlarm.getCapabilities()');
  });
});
