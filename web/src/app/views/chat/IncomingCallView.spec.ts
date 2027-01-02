import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./IncomingCallView.vue', import.meta.url), 'utf8');
const script = sfc.match(/<script\b[^>]*>([\s\S]*?)<\/script>/)?.[1] ?? '';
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

describe('IncomingCallView 视觉、动画、状态与交互体验', () => {
  it('保留既有资源与视觉层级：暖光、字标脉冲光环、分层入场、安全区与降动效', () => {
    expect(template).toContain('call-glow.webp');
    expect(template).toContain('<AmLogo variant="wordmark"');
    expect(template).toContain('call__halo');
    expect(template).toContain('call__stage');
    expect(template).toContain('实时通话');
    expect(style).toContain('@keyframes mark-flicker');
    expect(style).toContain('@keyframes mark-breathe');
    expect(style).toContain('@keyframes call-halo-wave');
    expect(style).toContain('@keyframes call-stage-in');
    expect(style).toContain('env(safe-area-inset-top)');
    expect(style).toContain('env(safe-area-inset-bottom)');
    expect(style).toContain('@media (hover: hover)');
    expect(style).toMatch(/\.call__pill:not\(:disabled\):active\s*\{[^}]*transform:\s*scale\(0\.96\)/);
    expect(style).toMatch(/@media \(prefers-reduced-motion: reduce\)[\s\S]*animation: none;/);
  });

  it('具备来电状态机、aria-live 播报、防重复点击、确认触觉与正确路由跳转', () => {
    expect(template).toContain('role="status"');
    expect(template).toContain('aria-live="polite"');
    expect(template).toContain(':disabled="isSettling"');
    expect(script).toContain("'来电中…'");
    expect(script).toContain("'正在接通…'");
    expect(script).toContain("'已挂断'");
    expect(script).toContain("if (callPhase.value !== 'ringing') return;");
    expect(script).toContain('confirmFeedback');
    expect(script).toContain('startRingFeedback');
    expect(script).toContain('stopRingFeedback');
    expect(script).toContain("router.replace({ name: 'voice', query: { from: 'call' } })");
    expect(script).toContain("router.replace({ name: 'chat' })");
  });

  it('支持来源友好文案、来源回退、拒绝未校验的原文、60s 自动挂断倒计时与清理', () => {
    expect(script).not.toContain("props.message ||");
    expect(script).toContain('quote.value === ringingQuote');
    expect(script).toContain('if (!answerQuote(ringingQuote))');
    expect(script).not.toContain("fromQuery('message')");
    expect(script).toContain("props.source || fromQuery('source')");
    expect(script).toContain('定时闹钟');
    expect(script).toContain('主动来电');
    expect(script).toContain('const AUTO_DISMISS_MS = 60_000');
    expect(script).toContain('remainingSeconds');
    expect(template).toContain('call__progress-fill');
    expect(template).toContain('后自动挂断');
    expect(script).toMatch(/onUnmounted\(\(\) => \{[\s\S]*clearTimers\(\)[\s\S]*removeEventListener\('keydown', onKeydown\)[\s\S]*stopRingFeedback\(\)[\s\S]*stopSfx\(\)/);
  });

  it('支持键盘无障碍（Enter 接听、Escape 挂断），并避让输入法组合与已聚焦按钮', () => {
    expect(script).toContain("e.isComposing || e.keyCode === 229");
    expect(script).toContain("if (e.key === 'Escape')");
    expect(script).toContain("if (e.key === 'Enter')");
    expect(script).toContain("target?.closest('button, a, [role=\"button\"]')");
  });

  it('接入来电理由卡、4 项快捷拒接理由、未接记录与挂断余韵，同时遵守 D15 脱敏与不叠字约束', () => {
    expect(script).toContain('buildCallReasonCard');
    expect(script).toContain('QUICK_REJECT_REASONS');
    expect(script).toContain('recordQuickReject');
    expect(script).toContain('recordMissedCall');
    expect(script).toContain('callAfterglow');
    expect(template).toContain('data-testid="call-reason-text"');
    expect(template).toContain('data-testid="call-quick-reject"');
  });
});
