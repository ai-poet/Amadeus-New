import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';

const readSfc = (relativePath: string) =>
  readFileSync(new URL(relativePath, import.meta.url), 'utf8');

function extractSection(sfc: string, tag: 'script' | 'template'): string {
  const match = sfc.match(new RegExp(`<${tag}\\b[^>]*>([\\s\\S]*)</${tag}>`));
  return match?.[1] ?? '';
}

describe('输入框不锁死与发送优先打断（StageView / HistoryView）', () => {
  it('StageView 输入框仅按连接态禁用，有文字时发送钮优先于停止钮，发送和发图前先 abort', () => {
    const sfc = readSfc('./StageView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');

    const inputSection = template.slice(template.indexOf('class="stage__input"'));
    // 输入框已改为多行 textarea（Enter 发送 / Shift+Enter 换行，自动增高）
    expect(inputSection).not.toMatch(/<input\b[^>]*class="stage__field"/);
    const field = inputSection.match(/<textarea\b[^>]*class="stage__field"[^>]*\/>/)?.[0] ?? '';
    expect(field).toContain('v-model="draft"');
    expect(field).toContain('rows="1"');
    expect(field).toContain(":placeholder=\"isGuest ? '登录后开始对话…' : '说点什么…'\"");
    expect(field).toContain(':disabled="!chat.isConnected"');
    expect(field).not.toContain('chat.canSend');

    const imageBtn = inputSection.match(/<button\b[^>]*title="发图"[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(imageBtn).toContain(':disabled="!chat.isConnected || processing"');
    expect(imageBtn).not.toContain('busy');
    expect(imageBtn).not.toContain('chat.canSend');

    const sendIdx = inputSection.indexOf('v-if="draft.trim()"');
    const stopIdx = inputSection.indexOf('v-else-if="busy"');
    expect(sendIdx).toBeGreaterThan(-1);
    expect(stopIdx).toBeGreaterThan(sendIdx);
    // 输入区不再有麦克风按钮（录音入口是立绘上的「聆听」按钮）
    expect(inputSection).not.toContain('stage__icon--mic');
    expect(inputSection).not.toContain('按住说话');
    expect(script).not.toContain('usePushToTalk');

    const sendBtn = inputSection.match(/<button\b[^>]*v-if="draft\.trim\(\)"[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(sendBtn).toContain(':disabled="!chat.isConnected"');
    expect(sendBtn).not.toContain('chat.canSend');

    const sendFn = script.match(/function send\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(sendFn).toContain('!chat.isConnected');
    expect(sendFn).toMatch(/if\s*\(chat\.speaking \|\| chat\.awaitingReply\)\s*chat\.abort\(\);[\s\S]*chat\.sendText\(t\)/);

    const imageCb = script.match(/useChatImage\(async \(dataUrl\) => \{[\s\S]*?\n\}\);/)?.[0] ?? '';
    expect(imageCb).toContain('if (!chat.isConnected)');
    expect(imageCb).not.toContain('busy');
    expect(imageCb).not.toContain('chat.canSend');
    expect(imageCb).toMatch(/if\s*\(chat\.speaking \|\| chat\.awaitingReply\)\s*chat\.abort\(\);[\s\S]*chat\.sendImage\(dataUrl, ''\)/);
  });

  it('StageView 只有「聆听」按钮能开关录音；输入区无麦克风按钮，点立绘不听（长按独处保留）', () => {
    const sfc = readSfc('./StageView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');

    // 「聆听」按钮存在：点击开/关聆听，带正在聆听态与可访问文案
    const listen = template.match(/<button\b[^>]*stage__listen-trigger[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(listen).toContain('@click.stop="toggleListen"');
    expect(listen).toContain(':aria-pressed="chat.recording"');
    expect(listen).toContain("'stage__listen-pill--recording': chat.recording");
    expect(listen).toContain('{{ listenLabel }}');
    const toggle = script.match(/async function toggleListen\(\)\s*\{[\s\S]*?\n\}/)?.[0] ?? '';
    expect(toggle).toContain('chat.startRecording()');
    expect(toggle).toContain('chat.stopRecording()');
    // 录/停只能经 toggleListen（立绘手势不得触发录音）
    expect(script.replace(toggle, '')).not.toMatch(/startRecording|stopRecording|onTap|onStageUp|toggleStageListen/);

    // 输入区没有麦克风按钮 / PTT
    expect(template).not.toContain('stage__icon--mic');
    expect(sfc).not.toContain('usePushToTalk');
    // 立绘热区：点不听，只保留长按独处模式
    const spacer = template.match(/<div\b[^>]*class="stage__spacer"[^>]*>/)?.[0] ?? '';
    expect(spacer).toContain('@pointerdown="startLonerPress"');
    expect(spacer).toContain('@pointerup="cancelLonerPress"');
    expect(spacer).not.toMatch(/@click|toggleListen\(/);
    expect(sfc).toContain('chat.toggleLoner()');
    // 不再有已废弃的聆听标识 coach mark
    expect(sfc).not.toMatch(/stage__coach|listenHintSeen/);
  });

  it('HistoryView 输入框仅按连接态禁用，有内容时送信钮优先于停止钮，发送前先 abort 且实时替换语音占位', () => {
    const sfc = readSfc('./HistoryView.vue');
    const script = extractSection(sfc, 'script');
    const template = extractSection(sfc, 'template');
    const composable = readSfc('../../composables/useRineChat.ts');

    expect(script).toContain('useRineChat(');

    const inputSection = template.slice(template.indexOf('class="rine__input"'));
    const field = inputSection.match(/<input\b[^>]*class="rine__field"[^>]*\/>/)?.[0] ?? '';
    expect(field).toContain(':disabled="!chat.isConnected"');
    expect(field).not.toContain('chat.canSend');

    const sendIdx = inputSection.indexOf('v-if="draft.trim() || pendingImage"');
    const stopIdx = inputSection.indexOf('v-else-if="busy"');
    expect(sendIdx).toBeGreaterThan(-1);
    expect(stopIdx).toBeGreaterThan(sendIdx);

    const sendBtn = inputSection.match(/<button\b[^>]*v-if="draft\.trim\(\) \|\| pendingImage"[^>]*>[\s\S]*?<\/button>/)?.[0] ?? '';
    expect(sendBtn).toContain(':disabled="!chat.isConnected || processing"');
    expect(sendBtn).not.toContain('chat.canSend');

    const sendFn = composable.match(/function send\(\)\s*\{[\s\S]*?\n  \}/)?.[0] ?? '';
    expect(sendFn).toContain('!chat.isConnected');
    expect(sendFn).toContain('processing.value');
    expect(sendFn).not.toContain('chat.canSend');
    expect(composable).toContain('const busy = computed(() => chat.awaitingReply || chat.speaking || !!typing.value)');
    expect(sendFn).not.toMatch(/if\s*\([^)]*busy\.value[^)]*\)\s*return/);
    expect(sendFn).toMatch(/if\s*\(busy\.value\)\s*chat\.abort\(\);[\s\S]*chat\.sendImage[\s\S]*chat\.sendText/);
    expect(sendFn).toContain('chat.sendImage(pendingImage.value, t, { suppressTts: true })');
    expect(sendFn).toContain('chat.sendText(t, { suppressTts: true })');
    expect(composable).toContain('chat.regenerateLast({ suppressTts: true })');

    const appendFn = composable.match(/function append\(list: SessionLogEntry\[\]\)\s*\{[\s\S]*?\n  \}/)?.[0] ?? '';
    expect(appendFn).toContain("e.text !== '[语音输入]'");
    expect(appendFn).toContain("old.text === '[语音输入]'");
    expect(appendFn).toContain('seen.delete(');
  });
});
