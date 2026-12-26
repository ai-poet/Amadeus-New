import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const sfc = readFileSync(new URL('./StageView.vue', import.meta.url), 'utf8');
const script = sfc.match(/<script\b[^>]*>([\s\S]*?)<\/script>/)?.[1] ?? '';
const template = sfc.match(/<template>([\s\S]*)<\/template>/)?.[1] ?? '';
const style = sfc.match(/<style\b[^>]*>([\s\S]*)<\/style>/)?.[1] ?? '';

describe('StageView 多行输入框（textarea + 自动增高）', () => {
  it('输入框是 textarea，保留 placeholder 与连接态禁用语义', () => {
    const input = template.match(/<div class="stage__input"[^>]*>([\s\S]*?)<input\b/)?.[1] ?? '';
    expect(input).toMatch(/<textarea\b[^>]*class="stage__field"/);
    expect(input).not.toMatch(/<input\b[^>]*class="stage__field"/);
    expect(input).toContain('rows="1"');
    expect(input).toContain('v-model="draft"');
    expect(input).toContain(":placeholder=\"isGuest ? '登录后开始对话…' : '说点什么…'\"");
    expect(input).toContain(':disabled="!chat.isConnected"');
    // 访客栅栏仍覆盖整行（最后一项）
    const gate = template.slice(template.indexOf('class="stage__input"')).match(/class="stage__input-gate"/)?.[0];
    expect(gate).toBe('class="stage__input-gate"');
  });

  it('Enter 发送走 send()、Shift+Enter 换行、输入法组字中 Enter 不发送', () => {
    const input = template.match(/<textarea\b[^>]*class="stage__field"[^>]*\/>/)?.[0] ?? '';
    // 只拦「回车且无修饰键」：Shift/Ctrl/Alt+Enter 交给默认行为（换行/不发送）
    expect(input).toMatch(/@keydown\.enter\.exact\.prevent="onFieldEnter"/);
    expect(input).not.toMatch(/@keydown\.enter="/);
    expect(input).toContain('@input="autoGrow"');

    // 仓库单测不引 jsdom，键盘行为按源码断言：组字检查必须挡在 preventDefault/send 之前
    const hook = script.match(/function onFieldEnter\(e: KeyboardEvent\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(hook).toMatch(/if \(e\.isComposing \|\| e\.keyCode === 229\) return;/);
    const guardIdx = hook.indexOf('isComposing');
    const preventIdx = hook.indexOf('e.preventDefault()');
    const sendIdx = hook.indexOf('send()');
    expect(guardIdx).toBeGreaterThan(-1);
    expect(preventIdx).toBeGreaterThan(guardIdx);
    expect(sendIdx).toBeGreaterThan(preventIdx);

    // send() 逻辑未改：trim、abort、sendText、清空草稿、重置闲置计时
    const sendFn = script.match(/function send\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(sendFn).toContain('const t = draft.value.trim();');
    expect(sendFn).toContain('if (!t || !chat.isConnected) return;');
    expect(sendFn).toContain('if (chat.speaking || chat.awaitingReply) chat.abort();');
    expect(sendFn).toContain('chat.sendText(t);');
    expect(sendFn).toContain("draft.value = '';");
    expect(sendFn).toContain('stageEngine?.resetIdleTimer();');
  });

  it('自动增高：封顶 120px、高不过 40px 下限；发送清空后 watch(draft) 再量一次回落', () => {
    expect(script).toContain('const FIELD_MIN_HEIGHT = 40;');
    expect(script).toContain('const FIELD_MAX_HEIGHT = 120;');
    const grow = script.match(/function autoGrowField\(el: HTMLTextAreaElement\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(grow).toContain("el.style.height = 'auto';");
    expect(grow).toContain('el.scrollHeight');
    expect(grow).toContain('Math.min(Math.max(content, FIELD_MIN_HEIGHT), FIELD_MAX_HEIGHT)');
    expect(grow).toContain('el.style.overflowY = content > FIELD_MAX_HEIGHT ?');
    expect(script).toMatch(/watch\(draft, async \(\) => \{\s*await nextTick\(\);\s*if \(fieldEl\.value\) autoGrowField\(fieldEl\.value\);/);

    // CSS：单行 40px 胶囊，圆角 20px，上限 120px，field-sizing 首选
    const field = style.match(/\.stage__field\s*\{([^}]*)\}/)?.[1] ?? '';
    expect(field).toContain('min-height: 40px');
    expect(field).toContain('max-height: 120px');
    expect(field).toContain('border-radius: 20px');
    expect(field).toContain('resize: none');
    expect(field).toContain('field-sizing: content');
    // 高度全靠 JS/CSS 撑：不要写死 height，否则 inner 的 height:auto 复位后撑不高
    expect(field).not.toMatch(/^\s*height:/m);
    // 输入区贴底对齐，按钮高度不变
    expect(style.match(/\.stage__input\s*\{([^}]*)\}/)?.[1] ?? '').toContain('align-items: flex-end');
    expect(style.match(/\.stage__input\s*\{([^}]*)\}/)?.[1] ?? '').toContain('flex: none');
    expect(style).toMatch(/\.stage__icon\s*\{[^}]*height: 40px;/);
  });
});
